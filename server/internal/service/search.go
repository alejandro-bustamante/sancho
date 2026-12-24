package service

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
)

// flexID reads an id that may be a JSON string or number.
type flexID string

func (f *flexID) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "null" {
		s = ""
	}
	*f = flexID(s)
	return nil
}

// ripItem is one entry of `rip search --stdout`. The shape of data depends
// on the source: Qobuz uses performer and album.image, Deezer uses artist
// and album.cover_*.
type ripItem struct {
	Source string `json:"source"`
	ID     flexID `json:"id"`
	Data   struct {
		ID        flexID  `json:"id"`
		Title     string  `json:"title"`
		Duration  float64 `json:"duration"`
		ISRC      string  `json:"isrc"`
		Performer struct {
			Name string `json:"name"`
		} `json:"performer"`
		Artist struct {
			Name string `json:"name"`
		} `json:"artist"`
		Album struct {
			Title string `json:"title"`
			Image struct {
				Small string `json:"small"`
			} `json:"image"`
			CoverSmall  string `json:"cover_small"`
			CoverMedium string `json:"cover_medium"`
		} `json:"album"`
		MaximumBitDepth     float64 `json:"maximum_bit_depth"`
		MaximumSamplingRate float64 `json:"maximum_sampling_rate"` // kHz
	} `json:"data"`
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func intPtr(n int) *int { return &n }

// qobuzLevel maps the best format of a track to a Qobuz quality level.
func qobuzLevel(bitDepth int, rateKHz float64) int {
	switch {
	case bitDepth >= 24 && rateKHz > 96:
		return 4
	case bitDepth >= 24:
		return 3
	default:
		return 2
	}
}

// normalizeSearch converts rip output to the common result format.
func normalizeSearch(source string, items []ripItem) []model.TrackResult {
	out := make([]model.TrackResult, 0, len(items))
	for _, it := range items {
		d := it.Data
		r := model.TrackResult{
			Source:   source,
			ID:       string(it.ID),
			Title:    d.Title,
			Artist:   d.Performer.Name,
			Album:    d.Album.Title,
			Duration: int(d.Duration),
			ISRC:     nonEmpty(d.ISRC),
		}
		if r.ID == "" {
			r.ID = string(d.ID)
		}
		if r.Artist == "" {
			r.Artist = d.Artist.Name
		}
		img := d.Album.Image.Small
		if img == "" {
			img = d.Album.CoverSmall
		}
		if img == "" {
			img = d.Album.CoverMedium
		}
		r.Image = nonEmpty(img)
		if source == config.SourceQobuz {
			if d.MaximumBitDepth > 0 {
				r.MaxBitDepth = intPtr(int(d.MaximumBitDepth))
				r.MaxQuality = intPtr(qobuzLevel(int(d.MaximumBitDepth), d.MaximumSamplingRate))
			}
			if d.MaximumSamplingRate > 0 {
				r.MaxSampleRate = intPtr(int(math.Round(d.MaximumSamplingRate * 1000)))
			}
		}
		out = append(out, r)
	}
	return out
}

// fillDeezerISRC completes missing ISRCs with the public Deezer API, with at
// most 4 requests at a time and only for the results given.
func (s *Streamrip) fillDeezerISRC(ctx context.Context, results []model.TrackResult) {
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i := range results {
		if results[i].ISRC != nil || results[i].ID == "" {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(r *model.TrackResult) {
			defer wg.Done()
			defer func() { <-sem }()
			if isrc := s.deezerISRC(ctx, r.ID); isrc != "" {
				r.ISRC = &isrc
			}
		}(&results[i])
	}
	wg.Wait()
}

func (s *Streamrip) deezerISRC(ctx context.Context, id string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.deezerAPI+"/track/"+url.PathEscape(id), nil)
	if err != nil {
		return ""
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var t struct {
		ISRC string `json:"isrc"`
	}
	if json.NewDecoder(resp.Body).Decode(&t) != nil {
		return ""
	}
	return t.ISRC
}

// deezerTrackByISRC asks the public Deezer API for the id of a track ("" if
// it is not there or the API does not answer).
func (s *Streamrip) deezerTrackByISRC(ctx context.Context, isrc string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.deezerAPI+"/track/isrc:"+url.PathEscape(isrc), nil)
	if err != nil {
		return ""
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var t struct {
		ID flexID `json:"id"`
	}
	if json.NewDecoder(resp.Body).Decode(&t) != nil {
		return ""
	}
	return string(t.ID)
}

// Search looks tracks up in source ("" = default source). limit <= 0 leaves
// rip's own default. Errors are *apierr.Error.
func (s *Streamrip) Search(ctx context.Context, source, query string, limit int) ([]model.TrackResult, error) {
	if source == "" {
		source = s.cfg.Source
	}
	if !config.ValidSource(source) {
		return nil, invalid("Fuente desconocida.")
	}
	args := []string{"--no-db", "search", "--stdout"}
	if limit > 0 {
		args = append(args, "-n", strconv.Itoa(limit))
	}
	// "--" keeps a query that starts with "-" from being read as an option.
	args = append(args, "--", source, "track", query)

	res, err := s.run(ctx, s.searchTimeout, args...)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != 0 {
		return nil, s.ripFailure(source, res, "La búsqueda falló.")
	}
	var items []ripItem
	if err := json.NewDecoder(strings.NewReader(res.Stdout)).Decode(&items); err != nil {
		return nil, s.ripFailure(source, res, "La búsqueda devolvió una respuesta inesperada.")
	}
	results := normalizeSearch(source, items)
	if limit > 0 && len(results) > limit {
		results = results[:limit]
	}
	if source == config.SourceDeezer {
		s.fillDeezerISRC(ctx, results)
	}
	return results, nil
}
