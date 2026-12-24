package service

import (
	"context"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
)

const (
	scanPage = 200
	// MaxAvailableChecks is the most tracks one scan asks the source about.
	MaxAvailableChecks = 200
	// recheckAfter is how long a look-up of the maximum is trusted, found or not.
	recheckAfter = 30 * 24 * time.Hour
)

// ScanOptions says what a quality scan does.
type ScanOptions struct {
	// All reads every track again; otherwise only the ones without a row.
	All bool
	// CheckAvailable also asks Qobuz for the best quality of tracks whose
	// maximum is not known (capped and throttled; opt in).
	CheckAvailable bool
}

type scanState struct {
	mu     sync.Mutex
	status model.ScanStatus
	// ctx stops a scan started by a request when the server shuts down.
	ctx context.Context
}

// SetBackground sets the context that bounds scans started from requests.
func (q *Queue) SetBackground(ctx context.Context) {
	q.scan.mu.Lock()
	q.scan.ctx = ctx
	q.scan.mu.Unlock()
}

// ScanState returns the progress of the current or last scan.
func (q *Queue) ScanState() model.ScanStatus {
	q.scan.mu.Lock()
	defer q.scan.mu.Unlock()
	return q.scan.status
}

// beginScan marks a scan as running. It is false when one already runs.
func (q *Queue) beginScan(o ScanOptions) bool {
	q.scan.mu.Lock()
	defer q.scan.mu.Unlock()
	if q.scan.status.Running {
		return false
	}
	now := q.Now().UTC()
	mode := "missing"
	if o.All {
		mode = "all"
	}
	q.scan.status = model.ScanStatus{Running: true, Mode: mode, CheckAvailable: o.CheckAvailable, StartedAt: &now}
	return true
}

func (q *Queue) scanUpdate(f func(s *model.ScanStatus)) {
	q.scan.mu.Lock()
	f(&q.scan.status)
	q.scan.mu.Unlock()
}

// StartScan starts a scan in the background and returns its state. When one
// is already running nothing starts and that one is returned.
func (q *Queue) StartScan(o ScanOptions) model.ScanStatus {
	if !q.beginScan(o) {
		return q.ScanState()
	}
	q.scan.mu.Lock()
	ctx := q.scan.ctx
	q.scan.mu.Unlock()
	if ctx == nil {
		ctx = context.Background()
	}
	go q.runScan(ctx, o)
	return q.ScanState()
}

// Backfill is the scan of startup: it reads only the tracks without a row and
// returns when it is done.
func (q *Queue) Backfill(ctx context.Context) {
	o := ScanOptions{}
	if q.beginScan(o) {
		q.runScan(ctx, o)
	}
}

func (q *Queue) runScan(ctx context.Context, o ScanOptions) {
	defer q.scanUpdate(func(s *model.ScanStatus) {
		now := q.Now().UTC()
		s.Running, s.FinishedAt = false, &now
	})
	var total int64
	var err error
	if o.All {
		total, err = q.queries.CountTracks(ctx)
	} else {
		total, err = q.queries.CountTracksWithoutQuality(ctx)
	}
	if err != nil {
		log.Printf("scan: could not count tracks: %v", err)
		return
	}
	q.scanUpdate(func(s *model.ScanStatus) { s.Total = total })

	var after int64
	for ctx.Err() == nil {
		type item struct {
			id   int64
			path string
		}
		var batch []item
		if o.All {
			rows, err := q.queries.ListTracksForScan(ctx, db.ListTracksForScanParams{AfterID: after, MaxRows: scanPage})
			if err != nil {
				log.Printf("scan: %v", err)
				return
			}
			for _, r := range rows {
				batch = append(batch, item{r.ID, r.FilePath})
			}
		} else {
			rows, err := q.queries.ListTracksWithoutQuality(ctx, db.ListTracksWithoutQualityParams{AfterID: after, MaxRows: scanPage})
			if err != nil {
				log.Printf("scan: %v", err)
				return
			}
			for _, r := range rows {
				batch = append(batch, item{r.ID, r.FilePath})
			}
		}
		if len(batch) == 0 {
			break
		}
		for _, it := range batch {
			if ctx.Err() != nil {
				return
			}
			status, err := q.recordQuality(ctx, it.id, -1, "", "")
			if err != nil {
				log.Printf("scan: track %d: %v", it.id, err)
			}
			q.scanUpdate(func(s *model.ScanStatus) {
				s.Processed++
				if status == QualityUnknown {
					s.Unreadable++
				}
			})
			after = it.id
		}
	}
	if o.CheckAvailable && ctx.Err() == nil {
		q.checkAvailable(ctx)
	}
}

// checkAvailable asks Qobuz (through rip's search, one call per track, spaced
// by CheckInterval and capped at CheckLimit) for the best quality of tracks
// whose maximum is not known. A track that Qobuz does not know is not asked
// again for 30 days.
func (q *Queue) checkAvailable(ctx context.Context) {
	note := func(s string) { q.scanUpdate(func(st *model.ScanStatus) { st.AvailableNote = s }) }
	if q.rip == nil {
		note("no_search")
		return
	}
	acc := q.accounts.Get(ctx, config.SourceQobuz, false)
	if acc.Status != model.AccountOK { // ok is the only status that can search
		note("qobuz_" + acc.Status)
		return
	}
	limit := q.CheckLimit
	if limit <= 0 || limit > MaxAvailableChecks {
		limit = MaxAvailableChecks
	}
	cands, err := q.queries.ListTracksToCheckAvailable(ctx, db.ListTracksToCheckAvailableParams{OlderThan: nullTime(q.Now().UTC().Add(-recheckAfter)), MaxRows: int64(limit)})
	if err != nil {
		log.Printf("scan: could not list tracks to check: %v", err)
		note("error")
		return
	}
	failures := 0
	for i, c := range cands {
		if i > 0 && q.CheckInterval > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(q.CheckInterval):
			}
		}
		if ctx.Err() != nil {
			return
		}
		_, max, err := q.searchSource(ctx, config.SourceQobuz, c.Isrc.String)
		if err != nil {
			e := apierr.As(err)
			if isAccountCode(e.Code) {
				note(string(e.Code))
				return
			}
			if e.Code != apierr.SourceTrackNotFound {
				if failures++; failures >= 3 {
					note("search_failing")
					return
				}
				continue
			}
			max = nil // not in Qobuz: remembered so it is not asked again soon
		}
		failures = 0
		if err := q.setMaxAvailable(ctx, c.ID, max); err != nil {
			log.Printf("scan: track %d: %v", c.ID, err)
			continue
		}
		q.scanUpdate(func(s *model.ScanStatus) { s.AvailableChecked++ })
	}
}

// searchSource finds a track of the library in a source by its ISRC. It
// returns the id in the source and, when the source says it, the best level
// it offers. A track that is not there gives source_track_not_found.
func (q *Queue) searchSource(ctx context.Context, source, isrc string) (string, *int, error) {
	if source == config.SourceDeezer {
		if id := q.rip.deezerTrackByISRC(ctx, isrc); id != "" {
			return id, nil, nil
		}
	}
	results, err := q.rip.Search(ctx, source, isrc, 10)
	if err != nil {
		return "", nil, err
	}
	for _, r := range results {
		if r.ISRC != nil && strings.EqualFold(*r.ISRC, isrc) {
			return r.ID, r.MaxQuality, nil
		}
	}
	return "", nil, apierr.New(apierr.SourceTrackNotFound, "La canción no está en la fuente.")
}
