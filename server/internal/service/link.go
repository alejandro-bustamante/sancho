package service

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	model "github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
)

// PlaceNewTrack renames a freshly indexed track and moves it into the
// library. Only for tracks that are not in the library yet.
func (fm *FileManager) PlaceNewTrack(ctx context.Context, trackID int64) (string, error) {
	ctx = context.Background()
	trackDB, err := fm.queries.GetTrackByID(ctx, trackID)
	if err != nil {
		return "", fmt.Errorf("error searching for track: %w", err)
	}
	artist, err := fm.queries.GetArtistByTrackID(ctx, trackID)
	if err != nil {
		return "", fmt.Errorf("error fetching artist: %w", err)
	}
	trackModel := model.TrackFromDB(trackDB)
	renamed, err := fm.renameTrack(ctx, trackModel, artist.Name)
	if err != nil {
		return "", err
	}
	trackModel.FilePath = renamed
	return fm.moveTrackToLibrary(ctx, trackModel)
}

// LinkExistingTrack gives user a link to a track that is already in the
// library. It never renames or moves the library file: it only creates the
// symlink of the user (a correct one is reused) and the user_track row.
func (fm *FileManager) LinkExistingTrack(ctx context.Context, trackID int64, user string) (string, error) {
	ctx = context.Background()
	track, err := fm.queries.GetTrackByID(ctx, trackID)
	if err != nil {
		return "", fmt.Errorf("error searching for track: %w", err)
	}
	userDB, err := fm.queries.GetUserByUsername(ctx, user)
	if err != nil {
		return "", fmt.Errorf("error searching user in the DB: %w", err)
	}

	sanchoRoot := config.SanchoPath
	libraryRoot := filepath.Join(sanchoRoot, "library")
	rel, err := filepath.Rel(libraryRoot, track.FilePath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("track %d is not inside the library", trackID)
	}
	userFilePath := filepath.Join(sanchoRoot, fmt.Sprintf("%s_library", user), rel)
	userDir := filepath.Dir(userFilePath)
	if err := os.MkdirAll(userDir, 0755); err != nil {
		return "", fmt.Errorf("error creating user directory: %w", err)
	}
	target, err := filepath.Rel(userDir, track.FilePath)
	if err != nil {
		return "", fmt.Errorf("error generating relative symlink target: %w", err)
	}

	if cur, err := os.Readlink(userFilePath); err == nil {
		if cur != target { // a stale link: point it to the right file
			if err := os.Remove(userFilePath); err != nil {
				return "", fmt.Errorf("error replacing symlink: %w", err)
			}
			if err := os.Symlink(target, userFilePath); err != nil {
				return "", fmt.Errorf("error creating symlink: %w", err)
			}
		}
	} else if _, serr := os.Lstat(userFilePath); serr == nil {
		return "", fmt.Errorf("the path of the link is taken by a regular file")
	} else if err := os.Symlink(target, userFilePath); err != nil {
		return "", fmt.Errorf("error creating symlink: %w", err)
	}

	_, err = fm.queries.GetUserTrack(ctx, db.GetUserTrackParams{
		UserID:  sql.NullInt64{Int64: userDB.ID, Valid: true},
		TrackID: sql.NullInt64{Int64: trackID, Valid: true},
	})
	if err == sql.ErrNoRows {
		err = fm.queries.AddTrackToUser(ctx, db.AddTrackToUserParams{
			UserID:      sql.NullInt64{Int64: userDB.ID, Valid: true},
			TrackID:     sql.NullInt64{Int64: trackID, Valid: true},
			SymlinkPath: target,
		})
		if err != nil {
			return "", fmt.Errorf("error adding row to user_track table: %w", err)
		}
	} else if err != nil {
		return "", fmt.Errorf("error checking user_track: %w", err)
	}
	return userFilePath, nil
}
