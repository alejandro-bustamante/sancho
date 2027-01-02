package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	model "github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	"github.com/google/uuid"
	tag "go.senan.xyz/taglib"
)

// Highest quality rip accepts for each source
var maxRipQuality = map[string]string{"qobuz": "4", "deezer": "2"}

// qualityLevel is the same rule as the quality column in the SQL queries
func qualityLevel(path string, sampleRate, bitrate int64) int64 {
	if strings.EqualFold(filepath.Ext(path), ".flac") {
		switch {
		case sampleRate > 96000:
			return 4
		case sampleRate > 48000:
			return 3
		}
		return 2
	}
	if bitrate >= 320 {
		return 1
	}
	return 0
}

// UpgradeTrack downloads songID in background and replaces the track's file
// if the new one has a better quality level
func (s *Streamrip) UpgradeTrack(ctx context.Context, trackID int64, songID, source string) (string, error) {
	// Fails with sql.ErrNoRows if the track does not exist
	if _, err := s.queries.GetTrackByID(ctx, trackID); err != nil {
		return "", err
	}

	downloadID := uuid.New().String()
	s.tracker.SetStatus(downloadID, model.StatusDownloading)

	go func() {
		defer s.forgetLater(downloadID)

		level, err := s.upgrade(downloadID, trackID, songID, source)

		history := db.InsertDownloadHistoryParams{
			ID:          downloadID,
			TrackID:     sql.NullInt64{Int64: trackID, Valid: true},
			Service:     sql.NullString{String: source, Valid: true},
			Status:      sql.NullString{String: string(model.StatusSuccess), Valid: true},
			CompletedAt: sql.NullTime{Time: time.Now().UTC(), Valid: true},
		}
		if err != nil {
			log.Printf("Upgrade of track %d failed: %v", trackID, err)
			s.tracker.SetError(downloadID, err.Error())
			history.Status.String = string(model.StatusFailed)
			history.ErrorMessage = sql.NullString{String: err.Error(), Valid: true}
		} else {
			log.Printf("Track %d upgraded to quality %d", trackID, level)
			s.tracker.SetStatus(downloadID, model.StatusSuccess)
			// download_history only accepts 0 to 3
			history.Quality = sql.NullInt64{Int64: min(level, 3), Valid: true}
		}
		if _, err := s.queries.InsertDownloadHistory(context.Background(), history); err != nil {
			log.Printf("Error guardando historial de descarga: %v", err)
		}
	}()

	return downloadID, nil
}

func (s *Streamrip) upgrade(downloadID string, trackID int64, songID, source string) (int64, error) {
	// Held until the file is replaced, so two upgrades never touch the same file
	s.ripMu.Lock()
	defer s.ripMu.Unlock()
	ctx := context.Background()

	track, err := s.queries.GetTrackByID(ctx, trackID)
	if err != nil {
		return 0, fmt.Errorf("error getting track: %w", err)
	}

	tmp, err := os.MkdirTemp(config.SanchoPath, "upgrade-*")
	if err != nil {
		return 0, fmt.Errorf("error creating temp folder: %w", err)
	}
	defer os.RemoveAll(tmp)

	cmd := exec.Command("rip", "--folder", tmp, "--no-db", "-q", maxRipQuality[source], "id", source, "track", songID)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	log.Printf("Executing command: %v", cmd.Args)
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("rip error: %v\n%s", err, ripOutput(&stdout, &stderr))
	}
	// rip still reports a path when the download broke halfway
	if strings.Contains(stdout.String(), "Persistent error") {
		return 0, errors.New("incomplete download")
	}
	path, err := extractDownloadPath(stdout.String())
	if err != nil {
		return 0, fmt.Errorf("parse error: %v\n%s", err, ripOutput(&stdout, &stderr))
	}

	s.tracker.SetStatus(downloadID, model.StatusIndexing)

	file, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("file not found: %w", err)
	}
	props, err := tag.ReadProperties(path)
	if err != nil {
		return 0, fmt.Errorf("error reading properties: %w", err)
	}

	// A different song would have a different length (duration is in ms)
	if track.Duration.Valid {
		diff := props.Length.Milliseconds() - track.Duration.Int64
		if diff < -5000 || diff > 5000 {
			return 0, errors.New("not the same song: length differs by more than 5s")
		}
	}

	level := qualityLevel(path, int64(props.SampleRate), int64(props.Bitrate))
	if level <= qualityLevel(track.FilePath, track.SampleRate.Int64, track.Bitrate.Int64) {
		return 0, errors.New("not better")
	}

	return level, s.fileManager.ReplaceTrackFile(ctx, track, path, db.UpdateTrackFileParams{
		SampleRate: sql.NullInt64{Int64: int64(props.SampleRate), Valid: props.SampleRate > 0},
		Bitrate:    sql.NullInt64{Int64: int64(props.Bitrate), Valid: props.Bitrate > 0},
		Channels:   sql.NullInt64{Int64: int64(props.Channels), Valid: props.Channels > 0},
		FileSize:   sql.NullInt64{Int64: file.Size(), Valid: true},
	})
}
