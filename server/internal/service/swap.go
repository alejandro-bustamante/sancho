package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
)

// backupSuffix marks the old file while a better one takes its place. It
// stays next to the file until the database says the new one is in use.
const backupSuffix = ".sancho-old"

var audioExts = []string{".mp3", ".flac", ".ogg", ".m4a", ".wav", ".aiff", ".alac"}

// errSimulatedCrash is only returned by tests that stop a swap half way.
var errSimulatedCrash = errors.New("simulated crash")

// SwapParams describes the replacement of the file of a track.
type SwapParams struct {
	TrackID int64
	// NewPath is the verified file, in the same filesystem as the library.
	NewPath string
	New     FileQuality
	NewSize int64
	// Quality is the track_quality row to store together with the new file.
	Quality db.UpsertTrackQualityParams
}

func libraryRoot() string { return filepath.Join(config.SanchoPath, "library") }

func userLibraryDir(user string) string {
	return filepath.Join(config.SanchoPath, fmt.Sprintf("%s_library", user))
}

// userLinkPath is the symlink of a user for a file of the library.
func userLinkPath(user, file string) (string, error) {
	rel, err := filepath.Rel(libraryRoot(), file)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is not inside the library", file)
	}
	return filepath.Join(userLibraryDir(user), rel), nil
}

// ensureLink makes link a symlink to file (relative target) and returns the
// target. A stale symlink is replaced; a regular file is never touched.
func ensureLink(link, file string) (string, error) {
	dir := filepath.Dir(link)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("error creating user directory: %w", err)
	}
	target, err := filepath.Rel(dir, file)
	if err != nil {
		return "", fmt.Errorf("error generating relative symlink target: %w", err)
	}
	if cur, err := os.Readlink(link); err == nil {
		if cur == target {
			return target, nil
		}
		if err := os.Remove(link); err != nil {
			return "", fmt.Errorf("error replacing symlink: %w", err)
		}
	} else if _, serr := os.Lstat(link); serr == nil {
		return "", errors.New("the path of the link is taken by a regular file")
	}
	if err := os.Symlink(target, link); err != nil {
		return "", fmt.Errorf("error creating symlink: %w", err)
	}
	return target, nil
}

func removeIfSymlink(path string) {
	if st, err := os.Lstat(path); err == nil && st.Mode()&os.ModeSymlink != 0 {
		if err := os.Remove(path); err != nil {
			log.Printf("swap: could not remove link %s: %v", path, err)
		}
	}
}

func (fm *FileManager) crash(stage string) bool { return fm.crashAt == stage }

// SwapTrackFile puts a better file in place of the one of a track. The track
// keeps its id, its user_track rows and its history. Order, so that no
// moment loses the song:
//
//  1. the old file is renamed to <name>.sancho-old (kept until the end)
//  2. the new file is moved to its place (same name, its own extension)
//  3. links for the new path are created (old ones stay for now)
//  4. one transaction: track row, user_track.symlink_path, track_quality
//  5. old links and the backup are removed
//
// Any failure up to step 4 puts everything back. A crash is repaired by
// RecoverSwaps at the next start.
func (fm *FileManager) SwapTrackFile(ctx context.Context, p SwapParams) error {
	ctx = context.Background() // the swap is never half done because a request ended
	track, err := fm.queries.GetTrackByID(ctx, p.TrackID)
	if err != nil {
		return fmt.Errorf("error searching for track: %w", err)
	}
	oldPath := track.FilePath
	if _, err := userLinkPath("x", oldPath); err != nil {
		return err
	}
	if _, err := os.Stat(oldPath); err != nil {
		return fmt.Errorf("current file: %w", err)
	}
	newPath := strings.TrimSuffix(oldPath, filepath.Ext(oldPath)) + strings.ToLower(filepath.Ext(p.NewPath))
	extChanged := newPath != oldPath
	backup := oldPath + backupSuffix
	if _, err := os.Lstat(backup); err == nil {
		return fmt.Errorf("a backup of %s already exists", filepath.Base(oldPath))
	}
	if extChanged {
		if _, err := os.Lstat(newPath); err == nil {
			return fmt.Errorf("%s already exists", filepath.Base(newPath))
		}
	}
	owners, err := fm.queries.ListTrackOwners(ctx, sql.NullInt64{Int64: p.TrackID, Valid: true})
	if err != nil {
		return fmt.Errorf("error listing the users of the track: %w", err)
	}

	var backedUp, placed bool
	var newLinks []string
	undo := func() {
		for _, l := range newLinks {
			removeIfSymlink(l)
		}
		if placed && extChanged {
			os.Remove(newPath)
		}
		if backedUp {
			if err := os.Rename(backup, oldPath); err != nil { // replaces the new file when the path is the same
				log.Printf("swap: COULD NOT RESTORE %s from %s: %v", oldPath, backup, err)
			}
		}
	}

	if err := os.Rename(oldPath, backup); err != nil {
		return fmt.Errorf("error saving the old file: %w", err)
	}
	backedUp = true
	if fm.crash("backup") {
		return errSimulatedCrash
	}
	if err := os.Rename(p.NewPath, newPath); err != nil {
		undo()
		return fmt.Errorf("error placing the new file: %w", err)
	}
	placed = true
	if fm.crash("placed") {
		return errSimulatedCrash
	}

	targets := map[int64]string{}
	if extChanged {
		for _, o := range owners {
			link, err := userLinkPath(o.Username, newPath)
			if err != nil {
				undo()
				return err
			}
			target, err := ensureLink(link, newPath)
			if err != nil {
				undo()
				return err
			}
			newLinks = append(newLinks, link)
			targets[o.UserID.Int64] = target
		}
	}
	if fm.crash("links") {
		return errSimulatedCrash
	}

	if err := fm.commitSwap(ctx, p, newPath, owners, targets); err != nil {
		undo()
		return err
	}
	if fm.crash("db") {
		return errSimulatedCrash
	}

	// Done: the database points to the new file.
	if extChanged {
		for _, o := range owners {
			if link, err := userLinkPath(o.Username, oldPath); err == nil {
				removeIfSymlink(link)
			}
		}
	}
	if err := os.Remove(backup); err != nil {
		log.Printf("swap: could not remove the backup %s: %v", backup, err)
	}
	return nil
}

func (fm *FileManager) commitSwap(ctx context.Context, p SwapParams, newPath string, owners []db.ListTrackOwnersRow, targets map[int64]string) error {
	tx, err := fm.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("could not begin transaction: %w", err)
	}
	defer tx.Rollback()
	qtx := fm.queries.WithTx(tx)
	nz := func(n int) sql.NullInt64 { return sql.NullInt64{Int64: int64(n), Valid: n > 0} }
	err = qtx.UpdateTrackFile(ctx, db.UpdateTrackFileParams{
		ID: p.TrackID, FilePath: newPath, FileSize: sql.NullInt64{Int64: p.NewSize, Valid: true},
		Duration:   sql.NullInt64{Int64: p.New.Duration.Milliseconds(), Valid: p.New.Duration > 0},
		SampleRate: nz(p.New.SampleRate), Bitrate: nz(p.New.Bitrate), Channels: nz(p.New.Channels),
	})
	if err != nil {
		return fmt.Errorf("error updating the track: %w", err)
	}
	for _, o := range owners {
		target, ok := targets[o.UserID.Int64]
		if !ok {
			continue
		}
		err = qtx.UpdateUserTrackSymlink(ctx, db.UpdateUserTrackSymlinkParams{
			SymlinkPath: target, UserID: o.UserID, TrackID: sql.NullInt64{Int64: p.TrackID, Valid: true}})
		if err != nil {
			return fmt.Errorf("error updating the link of %s: %w", o.Username, err)
		}
	}
	p.Quality.TrackID = p.TrackID
	if err := qtx.UpsertTrackQuality(ctx, p.Quality); err != nil {
		return fmt.Errorf("error storing the quality: %w", err)
	}
	return tx.Commit()
}

// RecoverSwaps runs at startup. A <name>.sancho-old file means a swap was cut
// short. If the database already points to the new file, the swap is
// finished (links fixed, backup removed). If not, the old file is put back
// and the leftovers of the new one are removed. The song is never lost.
func (fm *FileManager) RecoverSwaps() {
	var backups []string
	_ = filepath.WalkDir(libraryRoot(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, backupSuffix) {
			backups = append(backups, path)
		}
		return nil
	})
	for _, b := range backups {
		fm.recoverBackup(context.Background(), b)
	}
}

func (fm *FileManager) recoverBackup(ctx context.Context, backup string) {
	orig := strings.TrimSuffix(backup, backupSuffix)
	base := strings.TrimSuffix(orig, filepath.Ext(orig))
	var track *db.Track
	for _, e := range audioExts {
		if t, err := fm.queries.GetTrackByFilePath(ctx, base+e); err == nil {
			track = &t
			break
		}
	}
	if track == nil {
		log.Printf("swap: no track uses %s; the backup is kept", backup)
		return
	}
	committed := track.FilePath != orig
	if !committed { // same path: the new file is in use when it is the one the row describes
		st, err := os.Stat(orig)
		committed = err == nil && track.FileSize.Valid && track.FileSize.Int64 == st.Size()
	}
	owners, err := fm.queries.ListTrackOwners(ctx, sql.NullInt64{Int64: track.ID, Valid: true})
	if err != nil {
		log.Printf("swap: could not list the users of track %d: %v", track.ID, err)
		return
	}

	// Links and files of the other extensions are leftovers of the side not used.
	for _, e := range audioExts {
		sibling := base + e
		if sibling == track.FilePath || (!committed && sibling == orig) {
			continue
		}
		for _, o := range owners {
			if link, err := userLinkPath(o.Username, sibling); err == nil {
				removeIfSymlink(link)
			}
		}
		if !committed {
			if _, err := fm.queries.GetTrackByFilePath(ctx, sibling); err == sql.ErrNoRows {
				if st, err := os.Lstat(sibling); err == nil && st.Mode().IsRegular() {
					os.Remove(sibling) // the new file that never got to be used
				}
			}
		}
	}

	if committed {
		fm.repairLinks(ctx, *track, owners)
		if err := os.Remove(backup); err != nil {
			log.Printf("swap: could not remove the backup %s: %v", backup, err)
			return
		}
		log.Printf("swap: finished the upgrade of track %d", track.ID)
		return
	}
	if err := os.Rename(backup, orig); err != nil {
		log.Printf("swap: COULD NOT RESTORE %s from %s: %v", orig, backup, err)
		return
	}
	fm.repairLinks(ctx, *track, owners)
	log.Printf("swap: restored the old file of track %d", track.ID)
}

// repairLinks makes every user's link point to the file of the row.
func (fm *FileManager) repairLinks(ctx context.Context, track db.Track, owners []db.ListTrackOwnersRow) {
	for _, o := range owners {
		link, err := userLinkPath(o.Username, track.FilePath)
		if err != nil {
			log.Printf("swap: track %d: %v", track.ID, err)
			continue
		}
		target, err := ensureLink(link, track.FilePath)
		if err != nil {
			log.Printf("swap: could not fix the link of %s for track %d: %v", o.Username, track.ID, err)
			continue
		}
		if o.SymlinkPath != target {
			_ = fm.queries.UpdateUserTrackSymlink(ctx, db.UpdateUserTrackSymlinkParams{
				SymlinkPath: target, UserID: o.UserID, TrackID: sql.NullInt64{Int64: track.ID, Valid: true}})
		}
	}
}
