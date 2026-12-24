package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
)

// MaxCheckISRCs is the most ISRCs one library check accepts.
const MaxCheckISRCs = 500

func (q *Queue) userByName(ctx context.Context, name string) (db.User, error) {
	u, err := q.queries.GetUserByUsername(ctx, name)
	if err == sql.ErrNoRows {
		return u, apierr.New(apierr.UserNotFound, "El usuario no existe.")
	}
	if err != nil {
		return u, internal(err, "user lookup")
	}
	return u, nil
}

// CheckLibrary tells, for each ISRC and in the same order, whether the user
// has it (owned), has a live job for it (queued), another user downloaded it
// (in_library) or it is missing.
func (q *Queue) CheckLibrary(ctx context.Context, user string, isrcs []string) ([]model.LibraryCheckItem, error) {
	if len(isrcs) == 0 || len(isrcs) > MaxCheckISRCs {
		return nil, invalid(fmt.Sprintf("isrcs debe tener entre 1 y %d elementos.", MaxCheckISRCs))
	}
	clean := make([]string, len(isrcs))
	for i, s := range isrcs {
		clean[i] = strings.TrimSpace(s)
		if clean[i] == "" || !checkField(clean[i]) {
			return nil, invalid("Cada isrc debe ser un texto no vacío.")
		}
	}
	u, err := q.userByName(ctx, user)
	if err != nil {
		return nil, err
	}
	nulls := make([]sql.NullString, len(clean))
	for i, s := range clean {
		nulls[i] = sql.NullString{String: s, Valid: true}
	}

	inLib, err := q.queries.ListISRCsInLibrary(ctx, nulls)
	if err != nil {
		return nil, internal(err, "check library")
	}
	owned, err := q.queries.ListISRCsOwnedByUser(ctx, db.ListISRCsOwnedByUserParams{
		UserID: sql.NullInt64{Int64: u.ID, Valid: true}, Isrcs: nulls})
	if err != nil {
		return nil, internal(err, "check owned")
	}
	live, err := q.queries.ListISRCsWithLiveJob(ctx, db.ListISRCsWithLiveJobParams{UserID: u.ID, Isrcs: clean})
	if err != nil {
		return nil, internal(err, "check jobs")
	}

	trackOf := map[string]int64{}
	for _, r := range inLib {
		if _, ok := trackOf[r.Isrc.String]; !ok {
			trackOf[r.Isrc.String] = r.ID
		}
	}
	ownedSet, liveSet := map[string]bool{}, map[string]bool{}
	for _, s := range owned {
		ownedSet[s.String] = true
	}
	for _, s := range live {
		liveSet[s] = true
	}
	out := make([]model.LibraryCheckItem, len(clean))
	for i, s := range clean {
		it := model.LibraryCheckItem{ISRC: isrcs[i], State: model.LibMissing}
		id, inLibrary := trackOf[s]
		if inLibrary {
			it.TrackID = &id
		}
		switch {
		case ownedSet[s]:
			it.State = model.LibOwned
		case liveSet[s]:
			it.State = model.LibQueued
		case inLibrary:
			it.State = model.LibInLibrary
		}
		out[i] = it
	}
	return out, nil
}

// UserTracks returns a page of the tracks of a user ordered by track id and
// the cursor of the next page ("" when there is none).
func (q *Queue) UserTracks(ctx context.Context, user string, limit int, cursor string) ([]model.LibraryTrack, string, error) {
	if limit == 0 {
		limit = 100
	}
	if limit < 0 || limit > 500 {
		return nil, "", invalid("limit debe estar entre 1 y 500.")
	}
	var after int64
	if cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		after, _ = strconv.ParseInt(string(raw), 10, 64)
		if err != nil || after <= 0 {
			return nil, "", invalid("cursor no es válido.")
		}
	}
	u, err := q.userByName(ctx, user)
	if err != nil {
		return nil, "", err
	}
	rows, err := q.queries.ListUserTracksPage(ctx, db.ListUserTracksPageParams{
		UserID: sql.NullInt64{Int64: u.ID, Valid: true}, AfterID: after, MaxRows: int64(limit) + 1})
	if err != nil {
		return nil, "", internal(err, "list user tracks")
	}
	next := ""
	if len(rows) > limit {
		rows = rows[:limit]
		next = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(rows[len(rows)-1].ID, 10)))
	}
	out := make([]model.LibraryTrack, 0, len(rows))
	for _, r := range rows {
		out = append(out, model.LibraryTrack{
			ID: r.ID, Title: r.Title, Artist: ptrStr(r.Artist), Album: ptrStr(r.Album), ISRC: ptrStr(r.Isrc),
			DurationMS: ptrInt(r.Duration), SampleRate: ptrInt(r.SampleRate), Bitrate: ptrInt(r.Bitrate),
			Channels: ptrInt(r.Channels), FileSize: ptrInt(r.FileSize), LinkedAt: r.LinkedDate,
		})
	}
	return out, next, nil
}

func ptrInt(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}
