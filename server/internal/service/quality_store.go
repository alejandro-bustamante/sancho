package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"log"
	"strconv"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
)

func nullInt(n int) sql.NullInt64 { return sql.NullInt64{Int64: int64(n), Valid: true} }

// qualityParams builds the track_quality row of a file. old (may be nil)
// provides what a read of the file cannot: the maximum the source offers and
// the source ids. wanted < 0 keeps the wanted level of old (or the default).
func qualityParams(trackID int64, fq FileQuality, readErr string, wanted int, source, sourceID string,
	old *db.TrackQuality, now time.Time) db.UpsertTrackQualityParams {
	p := db.UpsertTrackQualityParams{TrackID: trackID, CheckedAt: now.UTC(), WantedLevel: DefaultWantedLevel}
	if old != nil {
		p.WantedLevel = old.WantedLevel
		p.MaxAvailableLevel, p.MaxCheckedAt = old.MaxAvailableLevel, old.MaxCheckedAt
		p.Source, p.SourceTrackID = old.Source, old.SourceTrackID
	}
	if wanted >= 0 {
		// Lossless is the minimum goal: a lossy file capped by the plan (a
		// Deezer download, say) stays "below" so a later upgrade finds it.
		p.WantedLevel = int64(max(wanted, DefaultWantedLevel))
	}
	if source != "" {
		p.Source, p.SourceTrackID = nullStr(source), nullStr(sourceID)
	}
	level := -1
	if readErr == "" {
		level = fq.Level
		p.Codec = nullStr(fq.Codec)
		if fq.BitDepth > 0 {
			p.BitDepth = nullInt(fq.BitDepth)
		}
		if fq.SampleRate > 0 {
			p.SampleRate = nullInt(fq.SampleRate)
		}
		if fq.Bitrate > 0 {
			p.Bitrate = nullInt(fq.Bitrate)
		}
		p.Level = nullInt(level)
	} else {
		p.Error = nullStr(readErr)
	}
	var max *int
	if p.MaxAvailableLevel.Valid {
		m := int(p.MaxAvailableLevel.Int64)
		max = &m
	}
	p.Status = qualityStatus(level, int(p.WantedLevel), max)
	return p
}

// recordQuality reads the file of a track (headers only, read only) and
// stores its quality row. A file that cannot be read gives a row with status
// unknown and the reason in error. It returns the status stored.
func (q *Queue) recordQuality(ctx context.Context, trackID int64, wanted int, source, sourceID string) (string, error) {
	track, err := q.queries.GetTrackByID(ctx, trackID)
	if err != nil {
		return "", err
	}
	var old *db.TrackQuality
	if o, err := q.queries.GetTrackQuality(ctx, trackID); err == nil {
		old = &o
	}
	fq, readErr := fileQualityOrError(track.FilePath)
	p := qualityParams(trackID, fq, readErr, wanted, source, sourceID, old, q.Now())
	if err := q.queries.UpsertTrackQuality(ctx, p); err != nil {
		return "", err
	}
	return p.Status, nil
}

// noteQuality records the quality of a track after a job. It never fails the
// job: the library works without it and the scan fills the gap later.
// fresh = the file was just downloaded (the row is rewritten); otherwise an
// existing row is kept.
func (q *Queue) noteQuality(trackID int64, fresh bool, wanted int, source, sourceID string) {
	bg := context.Background()
	if !fresh {
		if _, err := q.queries.GetTrackQuality(bg, trackID); err == nil {
			return
		}
		source, sourceID = "", "" // the file did not come from this job
	}
	if _, err := q.recordQuality(bg, trackID, wanted, source, sourceID); err != nil {
		log.Printf("quality: could not record track %d: %v", trackID, err)
	}
}

// setMaxAvailable stores what the source offers for a track (max may be nil:
// only the time of the look-up is stored) and recomputes the status.
func (q *Queue) setMaxAvailable(ctx context.Context, trackID int64, max *int) error {
	row, err := q.queries.GetTrackQuality(ctx, trackID)
	if err != nil {
		return err
	}
	p := db.SetTrackQualityMaxParams{
		TrackID: trackID, MaxAvailableLevel: row.MaxAvailableLevel,
		MaxCheckedAt: nullTime(q.Now().UTC()),
	}
	if max != nil {
		p.MaxAvailableLevel = nullInt(*max)
	}
	level := -1
	if row.Level.Valid {
		level = int(row.Level.Int64)
	}
	var m *int
	if p.MaxAvailableLevel.Valid {
		v := int(p.MaxAvailableLevel.Int64)
		m = &v
	}
	p.Status = qualityStatus(level, int(row.WantedLevel), m)
	return q.queries.SetTrackQualityMax(ctx, p)
}

// TrackFilter selects tracks in ListTracks. Empty fields do not filter.
type TrackFilter struct {
	User   string
	ISRC   string
	Status string // quality status
	Limit  int    // 0 = default
	Cursor string
}

func toQualityTrack(r db.GetTrackWithQualityRow) model.QualityTrack {
	t := model.QualityTrack{
		ID: r.ID, Title: r.Title, Artist: ptrStr(r.Artist), Album: ptrStr(r.Album), ISRC: ptrStr(r.Isrc),
		DurationMS: ptrInt(r.Duration), FileSize: ptrInt(r.FileSize),
	}
	if r.Status.Valid {
		t.Quality = &model.Quality{
			Codec: ptrStr(r.Codec), BitDepth: ptrInt(r.BitDepth), SampleRate: ptrInt(r.SampleRate),
			Bitrate: ptrInt(r.Bitrate), Level: ptrInt(r.Level), WantedLevel: r.WantedLevel.Int64,
			MaxAvailableLevel: ptrInt(r.MaxAvailableLevel), Status: r.Status.String,
			Source: ptrStr(r.Source), SourceTrackID: ptrStr(r.SourceTrackID), CheckedAt: r.CheckedAt.Time,
			Error: ptrStr(r.Error),
		}
	}
	return t
}

// ListTracks returns a page of tracks by id with the quality of their file
// and the cursor of the next page ("" when there is none).
func (q *Queue) ListTracks(ctx context.Context, f TrackFilter) ([]model.QualityTrack, string, error) {
	if f.Limit == 0 {
		f.Limit = 100
	}
	if f.Limit < 0 || f.Limit > 500 {
		return nil, "", invalid("limit debe estar entre 1 y 500.")
	}
	p := db.ListTracksPageParams{}
	if f.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(f.Cursor)
		after, _ := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || after <= 0 {
			return nil, "", invalid("cursor no es válido.")
		}
		p.AfterID = after
	}
	if f.User != "" {
		u, err := q.userByName(ctx, f.User)
		if err != nil {
			return nil, "", err
		}
		p.UserID = u.ID
	}
	if f.ISRC != "" {
		if !checkField(f.ISRC) {
			return nil, "", invalid("isrc no es válido.")
		}
		p.Isrc = f.ISRC
	}
	if f.Status != "" {
		if !qualityStatuses[f.Status] {
			return nil, "", invalid("quality_status debe ser ok, below, max_available o unknown.")
		}
		p.Status = f.Status
	}
	p.MaxRows = int64(f.Limit) + 1
	rows, err := q.queries.ListTracksPage(ctx, p)
	if err != nil {
		return nil, "", internal(err, "list tracks")
	}
	next := ""
	if len(rows) > f.Limit {
		rows = rows[:f.Limit]
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(rows[len(rows)-1].ID, 10)))
	}
	out := make([]model.QualityTrack, 0, len(rows))
	for _, r := range rows {
		out = append(out, toQualityTrack(db.GetTrackWithQualityRow(r)))
	}
	return out, next, nil
}

// GetTrack returns one track with its quality and the users that have it.
func (q *Queue) GetTrack(ctx context.Context, id int64) (model.QualityTrack, error) {
	r, err := q.queries.GetTrackWithQuality(ctx, id)
	if err == sql.ErrNoRows {
		return model.QualityTrack{}, apierr.New(apierr.NotFound, "Canción no encontrada.")
	}
	if err != nil {
		return model.QualityTrack{}, internal(err, "get track")
	}
	t := toQualityTrack(r)
	owners, err := q.queries.ListTrackOwners(ctx, sql.NullInt64{Int64: id, Valid: true})
	if err != nil {
		return model.QualityTrack{}, internal(err, "track owners")
	}
	t.Users = make([]string, 0, len(owners))
	for _, o := range owners {
		t.Users = append(t.Users, o.Username)
	}
	return t, nil
}
