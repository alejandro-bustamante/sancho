package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	tag "go.senan.xyz/taglib"
)

// buildFLAC returns a FLAC stream with only STREAMINFO.
func buildFLAC(rate, bits, channels int, samples int64) []byte {
	b := []byte("fLaC")
	b = append(b, 0x80, 0, 0, 34)
	b = append(b, 0x10, 0x00, 0x10, 0x00)
	b = append(b, 0, 0, 0, 0, 0, 0)
	v := uint64(rate)<<44 | uint64(channels-1)<<41 | uint64(bits-1)<<36 | uint64(samples)
	for i := 7; i >= 0; i-- {
		b = append(b, byte(v>>(8*uint(i))))
	}
	return append(b, make([]byte, 16)...)
}

// buildMP3 returns frames of MPEG-1 Layer III, 128 kbps (or 320), 44.1 kHz.
func buildMP3(frames int, kbps int) []byte {
	hdr := []byte{0xFF, 0xFB, 0x90, 0x00} // 128 kbps
	size := 417
	if kbps == 320 {
		hdr = []byte{0xFF, 0xFB, 0xE0, 0x00}
		size = 1044
	}
	var b []byte
	for i := 0; i < frames; i++ {
		f := make([]byte, size)
		copy(f, hdr)
		b = append(b, f...)
	}
	return b
}

func TestLevelsAndStatus(t *testing.T) {
	for _, c := range []struct {
		lossless             bool
		bits, rate, kbps, lv int
	}{
		{false, 0, 44100, 128, 0}, {false, 0, 44100, 256, 0}, {false, 0, 44100, 320, 1},
		{true, 16, 44100, 0, 2}, {true, 16, 48000, 0, 2}, {true, 24, 44100, 0, 3}, {true, 24, 48000, 0, 3},
		{true, 24, 96000, 0, 3}, {true, 16, 96000, 0, 3}, {true, 24, 192000, 0, 4}, {true, 24, 176400, 0, 4},
	} {
		if got := levelOf(c.lossless, c.bits, c.rate, c.kbps); got != c.lv {
			t.Errorf("levelOf(%+v) = %d, want %d", c, got, c.lv)
		}
	}
	three, two, four := 3, 2, 4
	for _, c := range []struct {
		level, wanted int
		max           *int
		want          string
	}{
		{-1, 2, nil, "unknown"}, {-1, 2, &three, "unknown"},
		{2, 2, nil, "ok"}, {3, 2, nil, "ok"}, {0, 2, nil, "below"},
		{2, 2, &three, "below"}, {3, 2, &three, "max_available"}, {2, 4, &two, "max_available"},
		{3, 4, &four, "below"}, {4, 4, &four, "max_available"}, {0, 0, nil, "ok"},
	} {
		if got := qualityStatus(c.level, c.wanted, c.max); got != c.want {
			t.Errorf("qualityStatus(%d,%d,%v) = %s, want %s", c.level, c.wanted, c.max, got, c.want)
		}
	}
}

func TestReadFileQuality(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, b []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for _, c := range []struct {
		name            string
		rate, bits, lv  int
		secs            int64
		withID3, tagged bool
	}{
		{"cd.flac", 44100, 16, 2, 3, false, false},
		{"k48.flac", 48000, 16, 2, 3, false, false},
		{"hi.flac", 96000, 24, 3, 3, false, false},
		{"uhi.flac", 192000, 24, 4, 3, false, false},
		{"id3.flac", 44100, 24, 3, 3, true, false},
		{"tagged.flac", 44100, 16, 2, 3, false, true},
	} {
		b := buildFLAC(c.rate, c.bits, 2, c.secs*int64(c.rate))
		if c.withID3 { // ID3v2 header with a 20 byte body
			b = append([]byte{'I', 'D', '3', 3, 0, 0, 0, 0, 0, 20}, append(make([]byte, 20), b...)...)
		}
		p := write(c.name, b)
		if c.tagged {
			if err := tag.WriteTags(p, map[string][]string{tag.Title: {"x"}}, 0); err != nil {
				t.Fatal(err)
			}
		}
		fq, err := ReadFileQuality(p)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if fq.Level != c.lv || fq.BitDepth != c.bits || fq.SampleRate != c.rate || fq.Codec != "flac" ||
			fq.Duration != time.Duration(c.secs)*time.Second || fq.Channels != 2 {
			t.Errorf("%s: %+v", c.name, fq)
		}
	}
	for name, b := range map[string][]byte{"empty.flac": nil, "text.flac": []byte("hello world, not audio"), "short.flac": []byte("fLaC\x00")} {
		if _, err := ReadFileQuality(write(name, b)); err == nil {
			t.Errorf("%s must not be readable", name)
		}
	}
	// MP3 through TagLib.
	for _, kbps := range []int{128, 320} {
		p := write(fmt.Sprintf("a%d.mp3", kbps), buildMP3(30, kbps))
		fq, err := ReadFileQuality(p)
		if err != nil {
			t.Fatalf("mp3 %d: %v", kbps, err)
		}
		want := map[int]int{128: 0, 320: 1}[kbps]
		if fq.Level != want || fq.Codec != "mp3" || fq.Bitrate != kbps {
			t.Errorf("mp3 %d: %+v", kbps, fq)
		}
	}
}

// upRip plays rip for searches and for downloads of better files.
type upRip struct {
	t  *testing.T
	mu sync.Mutex
	// searchItems is what a search for an ISRC finds: id, max bit depth, max rate (kHz).
	searchItems map[string][3]any
	searches    []string
	downloads   []string // "id@quality"
	// files is what the download of a source id writes.
	files map[string]upFile
}

type upFile struct {
	rate, bits int
	secs       int64
	isrc       string
}

func newUpRip(t *testing.T) *upRip {
	return &upRip{t: t, searchItems: map[string][3]any{}, files: map[string]upFile{}}
}

func (r *upRip) Run(ctx context.Context, args ...string) (RipResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range args {
		if a == "search" {
			isrc := args[len(args)-1]
			r.searches = append(r.searches, isrc)
			it, ok := r.searchItems[isrc]
			if !ok {
				return RipResult{Stdout: "[]"}, nil
			}
			out, _ := json.Marshal([]map[string]any{{"source": "qobuz", "id": it[0], "data": map[string]any{
				"id": it[0], "title": "T", "isrc": isrc, "maximum_bit_depth": it[1], "maximum_sampling_rate": it[2],
				"performer": map[string]any{"name": "Artist A"}, "album": map[string]any{"title": "Album A"}}}})
			return RipResult{Stdout: string(out)}, nil
		}
	}
	var folder, quality string
	for i, a := range args {
		switch a {
		case "--folder":
			folder = args[i+1]
		case "--quality":
			quality = args[i+1]
		}
	}
	id := args[len(args)-1]
	r.downloads = append(r.downloads, id+"@"+quality)
	f, ok := r.files[id]
	if !ok {
		return RipResult{Stdout: "nothing\n"}, nil
	}
	path := filepath.Join(folder, "dl", id+".flac")
	os.MkdirAll(filepath.Dir(path), 0o755)
	os.WriteFile(path, buildFLAC(f.rate, f.bits, 2, f.secs*int64(f.rate)), 0o644)
	if err := tag.WriteTags(path, map[string][]string{tag.ISRC: {f.isrc}, tag.Title: {"T"}}, 0); err != nil {
		r.t.Fatal(err)
	}
	return RipResult{Stdout: "log\n---BEGIN JSON---\n{\"downloadPath\": " + quoteJSON(path) + "}\n---END JSON---\n"}, nil
}

func (r *upRip) downloadCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.downloads...)
}

func (r *upRip) searchCalls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.searches...)
}

// upEnv is the queue environment with the rip of upgrade tests.
type upEnv struct {
	*qenv
	up *upRip
}

func newUpEnv(t *testing.T) *upEnv {
	v := newQEnv(t)
	up := newUpRip(t)
	v.s.runner = up
	return &upEnv{qenv: v, up: up}
}

// seedAudio puts a track with a real file in the library, linked to users.
func (v *upEnv) seedAudio(isrc, base, ext string, content []byte, users ...string) (int64, string) {
	v.t.Helper()
	v.conn.Exec(`INSERT OR IGNORE INTO artist (id, deezer_id, name, normalized_name) VALUES (50, '50', 'Artist A', 'artist a')`)
	v.conn.Exec(`INSERT OR IGNORE INTO album (id, deezer_id, title, normalized_title, artist_id) VALUES (50, '50', 'Album A', 'album a', 50)`)
	file := filepath.Join(v.library, "Artist A", "Album A", base+ext)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		v.t.Fatal(err)
	}
	if err := os.WriteFile(file, content, 0o644); err != nil {
		v.t.Fatal(err)
	}
	if err := tag.WriteTags(file, map[string][]string{tag.ISRC: {isrc}, tag.Title: {"Seed"}}, 0); err != nil {
		v.t.Fatal(err)
	}
	st, _ := os.Stat(file)
	fq, err := ReadFileQuality(file)
	if err != nil {
		v.t.Fatal(err)
	}
	r, err := v.conn.Exec(`INSERT INTO track (title, normalized_title, artist_id, album_id, file_path, file_size, duration, isrc) VALUES (?, 'seed', 50, 50, ?, ?, ?, ?)`,
		"Seed "+isrc, file, st.Size(), fq.Duration.Milliseconds(), isrc)
	if err != nil {
		v.t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	for _, u := range users {
		if _, err := v.fm.LinkExistingTrack(context.Background(), id, u); err != nil {
			v.t.Fatal(err)
		}
	}
	return id, file
}

func (v *upEnv) userLink(user, file string) string {
	l, err := userLinkPath(user, file)
	if err != nil {
		v.t.Fatal(err)
	}
	return l
}

func (v *upEnv) quality(id int64) db.TrackQuality {
	v.t.Helper()
	q, err := v.qr.GetTrackQuality(context.Background(), id)
	if err != nil {
		v.t.Fatalf("no quality row for track %d: %v", id, err)
	}
	return q
}

func (v *upEnv) noBackups() {
	v.t.Helper()
	filepath.WalkDir(v.library, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(p, backupSuffix) {
			v.t.Errorf("leftover backup %s", p)
		}
		return nil
	})
}

func (v *upEnv) upgradeJob(trackID int64, quality *int) model.Job {
	v.t.Helper()
	job, err := v.q.UpgradeTrack(context.Background(), trackID, "qobuz", quality)
	if err != nil {
		v.t.Fatalf("UpgradeTrack: %v", err)
	}
	return job
}

func readBytes(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestUpgradeFLACInPlace(t *testing.T) {
	v := newUpEnv(t)
	cd := buildFLAC(44100, 16, 2, 2*44100)
	id, file := v.seedAudio("ISRC-U1", "01. Seed - Artist A", ".flac", cd, "alice", "bob")
	v.up.searchItems["ISRC-U1"] = [3]any{"Q-U1", 24, 96.0}
	v.up.files["Q-U1"] = upFile{96000, 24, 2, "ISRC-U1"}
	linkBefore, _ := os.Readlink(v.userLink("alice", file))
	v.start()

	job := v.upgradeJob(id, nil)
	if job.Action != "upgrade" || job.Status != "queued" || job.Quality != 4 || job.User != "alice" || job.TrackID == nil || *job.TrackID != id {
		t.Fatalf("job: %+v", job)
	}
	// Repeating returns the same job while it is live.
	if again := v.upgradeJob(id, nil); again.ID != job.ID {
		t.Errorf("a second upgrade of the same track gave another job: %s vs %s", again.ID, job.ID)
	}
	j := v.wait(job.ID, "success", "failed")
	if j.Status != "success" {
		t.Fatalf("job: %+v", j)
	}
	fq, err := ReadFileQuality(file)
	if err != nil || fq.Level != 3 || fq.SampleRate != 96000 || fq.BitDepth != 24 {
		t.Fatalf("file after upgrade: %+v %v", fq, err)
	}
	q := v.quality(id)
	if q.Level.Int64 != 3 || q.Status != QualityMaxAvailable || q.MaxAvailableLevel.Int64 != 3 ||
		q.Source.String != "qobuz" || q.SourceTrackID.String != "Q-U1" || q.BitDepth.Int64 != 24 || q.WantedLevel != 3 {
		t.Errorf("quality row: %+v", q)
	}
	// The job asked for 4; the search said Qobuz has 3 at most, so 3 is asked.
	if got := v.up.downloadCalls(); len(got) != 1 || got[0] != "Q-U1@3" {
		t.Errorf("downloads: %v", got)
	}
	// Same id, same links, same history; the track row describes the new file.
	if n := v.count(`SELECT COUNT(*) FROM user_track WHERE track_id = ?`, id); n != 2 {
		t.Errorf("user_track rows: %d", n)
	}
	for _, u := range []string{"alice", "bob"} {
		l := v.userLink(u, file)
		if target, err := os.Readlink(l); err != nil || target != linkBefore {
			t.Errorf("link of %s: %q %v", u, target, err)
		}
		if _, err := os.Stat(l); err != nil {
			t.Errorf("link of %s is broken: %v", u, err)
		}
	}
	var size, sr int64
	v.conn.QueryRow(`SELECT file_size, sample_rate FROM track WHERE id = ?`, id).Scan(&size, &sr)
	if st, _ := os.Stat(file); size != st.Size() || sr != 96000 {
		t.Errorf("track row: size %d sample_rate %d", size, sr)
	}
	if n := v.count(`SELECT COUNT(*) FROM download_history WHERE id = ? AND status = 'success' AND track_id = ? AND quality = 3`, job.ID, id); n != 1 {
		t.Error("the history row of the upgrade is missing")
	}
	v.noBackups()
	if !v.stagingEmpty() {
		t.Error("staging must be empty")
	}

	// Now the track is at its maximum: no new upgrade is queued.
	if _, err := v.q.UpgradeTrack(context.Background(), id, "qobuz", nil); err == nil || apierr.As(err).Code != apierr.Conflict {
		t.Errorf("upgrade at the maximum: %v", err)
	}
}

func TestUpgradeMP3ToFLACChangesExtensionAndLinks(t *testing.T) {
	v := newUpEnv(t)
	mp3 := buildMP3(40, 128)
	id, file := v.seedAudio("ISRC-U2", "02. Seed - Artist A", ".mp3", mp3, "alice", "bob")
	if q, _ := ReadFileQuality(file); q.Level != 0 {
		t.Fatalf("test file: %+v", q)
	}
	v.up.searchItems["ISRC-U2"] = [3]any{"Q-U2", 16, 44.1}
	v.up.files["Q-U2"] = upFile{44100, 16, 1, "ISRC-U2"}
	oldLinks := map[string]string{"alice": v.userLink("alice", file), "bob": v.userLink("bob", file)}
	v.start()

	job := v.upgradeJob(id, nil)
	if j := v.wait(job.ID, "success", "failed"); j.Status != "success" {
		t.Fatalf("job: %+v", j)
	}
	newFile := strings.TrimSuffix(file, ".mp3") + ".flac"
	var path string
	v.conn.QueryRow(`SELECT file_path FROM track WHERE id = ?`, id).Scan(&path)
	if path != newFile {
		t.Fatalf("track.file_path = %s", path)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("the old mp3 must be gone")
	}
	v.noBackups()
	for u, old := range oldLinks {
		if _, err := os.Lstat(old); !os.IsNotExist(err) {
			t.Errorf("the old link of %s must be gone", u)
		}
		l := v.userLink(u, newFile)
		target, err := os.Readlink(l)
		if err != nil {
			t.Fatalf("new link of %s: %v", u, err)
		}
		if _, err := os.Stat(l); err != nil {
			t.Errorf("new link of %s is broken: %v", u, err)
		}
		var sp string
		v.conn.QueryRow(`SELECT symlink_path FROM user_track ut JOIN user ON user.id = ut.user_id WHERE ut.track_id = ? AND user.username = ?`, id, u).Scan(&sp)
		if sp != target {
			t.Errorf("symlink_path of %s = %q, link target %q", u, sp, target)
		}
	}
	q := v.quality(id)
	if q.Level.Int64 != 2 || q.Codec.String != "flac" || q.Status != QualityMaxAvailable {
		t.Errorf("quality row: %+v", q)
	}
	var dur int64
	v.conn.QueryRow(`SELECT duration FROM track WHERE id = ?`, id).Scan(&dur)
	if dur != 1000 {
		t.Errorf("duration = %d", dur)
	}
}

// Whatever the new file is, the current one must be left as it was.
func TestUpgradeLeavesFileUntouchedWhenChecksFail(t *testing.T) {
	cases := []struct {
		name string
		file upFile
		code apierr.Code
	}{
		{"other isrc", upFile{96000, 24, 2, "OTHER-ISRC"}, apierr.ISRCMismatch},
		{"longer", upFile{96000, 24, 9, "ISRC-U3"}, apierr.DurationMismatch},
		{"shorter", upFile{96000, 24, 0, "ISRC-U3"}, apierr.DurationMismatch},
		{"not better", upFile{44100, 16, 2, "ISRC-U3"}, apierr.NotBetter},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := newUpEnv(t)
			cd := buildFLAC(44100, 16, 2, 2*44100)
			id, file := v.seedAudio("ISRC-U3", "03. Seed - Artist A", ".flac", cd, "alice")
			before := readBytes(t, file)
			v.up.searchItems["ISRC-U3"] = [3]any{"Q-U3", 24, 96.0}
			v.up.files["Q-U3"] = c.file
			v.start()

			job := v.upgradeJob(id, nil)
			j := v.wait(job.ID, "success", "failed")
			if j.Status != "failed" || j.ErrorCode.String != string(c.code) {
				t.Fatalf("job: status %s code %s msg %s", j.Status, j.ErrorCode.String, j.ErrorMessage.String)
			}
			if j.Attempts != 1 {
				t.Errorf("attempts = %d (no retry expected)", j.Attempts)
			}
			if !bytes.Equal(readBytes(t, file), before) {
				t.Error("the current file changed")
			}
			if _, err := os.Stat(v.userLink("alice", file)); err != nil {
				t.Errorf("link: %v", err)
			}
			if got := v.up.downloadCalls(); len(got) != 1 {
				t.Errorf("downloads: %v (no retry expected)", got)
			}
			v.noBackups()
			if !v.stagingEmpty() {
				t.Error("staging must be empty")
			}
			if n := v.count(`SELECT COUNT(*) FROM download_history WHERE id = ? AND status = 'failed'`, job.ID); n != 1 {
				t.Error("the history row of the failure is missing")
			}
		})
	}
}

func TestUpgradeSourceTrackNotFound(t *testing.T) {
	v := newUpEnv(t)
	id, file := v.seedAudio("ISRC-U4", "04. Seed - Artist A", ".flac", buildFLAC(44100, 16, 2, 44100), "alice")
	before := readBytes(t, file)
	v.start()
	job := v.upgradeJob(id, nil)
	j := v.wait(job.ID, "success", "failed")
	if j.Status != "failed" || j.ErrorCode.String != string(apierr.SourceTrackNotFound) {
		t.Fatalf("job: %+v", j)
	}
	if len(v.up.downloadCalls()) != 0 || len(v.up.searchCalls()) != 1 || v.up.searchCalls()[0] != "ISRC-U4" {
		t.Errorf("rip calls: searches %v downloads %v", v.up.searchCalls(), v.up.downloadCalls())
	}
	if !bytes.Equal(readBytes(t, file), before) {
		t.Error("file changed")
	}
}

func TestUpgradeUsesStoredSourceIDAndSkipsPointlessDownload(t *testing.T) {
	v := newUpEnv(t)
	id, _ := v.seedAudio("ISRC-U5", "05. Seed - Artist A", ".flac", buildFLAC(44100, 16, 2, 44100), "alice")
	// Qobuz offers nothing better than 16/44.1 for it.
	v.up.searchItems["ISRC-U5"] = [3]any{"Q-U5", 16, 44.1}
	v.start()
	job := v.upgradeJob(id, nil)
	j := v.wait(job.ID, "success", "failed")
	if j.Status != "failed" || j.ErrorCode.String != string(apierr.NotBetter) {
		t.Fatalf("job: %+v", j)
	}
	if len(v.up.downloadCalls()) != 0 {
		t.Errorf("nothing must be downloaded when the source has no better file: %v", v.up.downloadCalls())
	}
	q := v.quality(id)
	if q.Status != QualityMaxAvailable || q.MaxAvailableLevel.Int64 != 2 || q.SourceTrackID.String != "Q-U5" {
		t.Errorf("quality row: %+v", q)
	}
	// A second try does not search again: the id is stored (and the track is at its maximum).
	if _, err := v.q.UpgradeTrack(context.Background(), id, "qobuz", nil); err == nil {
		t.Error("a track at its maximum must not be queued again")
	}
	if n := len(v.up.searchCalls()); n != 1 {
		t.Errorf("searches: %d", n)
	}
}

func TestUpgradePlanCapAndAccountPause(t *testing.T) {
	v := newUpEnv(t)
	id, _ := v.seedAudio("ISRC-U6", "06. Seed - Artist A", ".flac", buildFLAC(44100, 16, 2, 44100), "alice")
	v.up.searchItems["ISRC-U6"] = [3]any{"Q-U6", 24, 96.0}
	v.up.files["Q-U6"] = upFile{96000, 24, 1, "ISRC-U6"}

	// A plan that stops at level 2 cannot improve a 16/44.1 file.
	two := 2
	v.acc.mu.Lock()
	v.acc.acc["qobuz"] = model.Account{Source: "qobuz", Status: model.AccountOK, CanDownload: true, MaxQuality: &two}
	v.acc.mu.Unlock()
	stop := v.start()
	job := v.upgradeJob(id, nil)
	if job.Quality != 2 {
		t.Errorf("quality must be capped to the plan: %d", job.Quality)
	}
	j := v.wait(job.ID, "failed")
	if j.ErrorCode.String != string(apierr.NotBetter) || len(v.up.downloadCalls()) != 0 {
		t.Errorf("job %+v downloads %v", j, v.up.downloadCalls())
	}

	// An account without subscription pauses the queue; the job waits.
	v.acc.set("qobuz", "no_subscription")
	job = v.upgradeJob(id, nil)
	v.eventually("the source to pause", func() bool {
		st, _ := v.q.State(context.Background())
		return len(st.Sources) > 0 && st.Sources[0].Paused
	})
	if j := v.job(job.ID); j.Status != "queued" || j.Attempts != 0 {
		t.Errorf("job must wait: %+v", j)
	}
	if len(v.up.downloadCalls()) != 0 {
		t.Error("nothing must be downloaded")
	}
	stop()
}

func TestUpgradeEnqueueRules(t *testing.T) {
	v := newUpEnv(t)
	ctx := context.Background()
	flac := buildFLAC(44100, 16, 2, 44100)
	a, _ := v.seedAudio("ISRC-E1", "01. A", ".flac", flac, "alice")
	b, _ := v.seedAudio("ISRC-E2", "02. B", ".flac", flac) // nobody has it
	c, _ := v.seedAudio("ISRC-E3", "03. C", ".flac", flac, "bob")
	v.conn.Exec(`INSERT INTO track (title, normalized_title, file_path, isrc) VALUES ('no isrc', 'x', '/x.flac', NULL)`)
	var noISRC int64
	v.conn.QueryRow(`SELECT id FROM track WHERE title = 'no isrc'`).Scan(&noISRC)
	// c is at its maximum.
	v.conn.Exec(`INSERT INTO track_quality (track_id, level, wanted_level, status, checked_at, max_available_level) VALUES (?, 2, 2, 'max_available', CURRENT_TIMESTAMP, 2)`, c)

	res, err := v.q.UpgradeTracks(ctx, UpgradeRequest{TrackIDs: []int64{a, b, c, noISRC, 9999, a}, Source: "qobuz"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Jobs) != 1 || res.Jobs[0].User != "alice" || res.BatchID == "" {
		t.Errorf("jobs: %+v", res.Jobs)
	}
	reasons := map[int64]string{}
	for _, s := range res.Skipped {
		reasons[s.TrackID] = s.Reason
	}
	want := map[int64]string{b: "no_owner", c: "max_available", noISRC: "no_isrc", 9999: "not_found"}
	for id, r := range want {
		if reasons[id] != r {
			t.Errorf("track %d: %q, want %q (all: %v)", id, reasons[id], r, reasons)
		}
	}
	// The same live job comes back, from the batch route too.
	again, err := v.q.UpgradeTracks(ctx, UpgradeRequest{TrackIDs: []int64{a}, Source: "qobuz"})
	if err != nil || len(again.Jobs) != 1 || again.Jobs[0].ID != res.Jobs[0].ID {
		t.Errorf("repeat: %+v %v", again, err)
	}
	if n := v.count(`SELECT COUNT(*) FROM download_job WHERE action = 'upgrade'`); n != 1 {
		t.Errorf("upgrade jobs: %d", n)
	}

	// By status: only rows with that status, capped.
	v.conn.Exec(`INSERT INTO track_quality (track_id, level, wanted_level, status, checked_at) VALUES (?, 0, 2, 'below', CURRENT_TIMESTAMP)`, b)
	v.conn.Exec(`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (2, ?, 'x')`, b)
	res, err = v.q.UpgradeTracks(ctx, UpgradeRequest{QualityStatus: "below", Source: "qobuz"})
	if err != nil || len(res.Jobs) != 1 || res.Matched == nil || *res.Matched != 1 || res.Jobs[0].TrackID == nil || *res.Jobs[0].TrackID != b {
		t.Errorf("by status: %+v %v", res, err)
	}

	for name, req := range map[string]UpgradeRequest{
		"both":        {TrackIDs: []int64{1}, QualityStatus: "below", Source: "qobuz"},
		"none":        {Source: "qobuz"},
		"bad status":  {QualityStatus: "great", Source: "qobuz"},
		"bad source":  {TrackIDs: []int64{1}, Source: "tidal"},
		"negative id": {TrackIDs: []int64{-1}, Source: "qobuz"},
		"quality 9":   {TrackIDs: []int64{1}, Source: "qobuz", Quality: func() *int { n := 9; return &n }()},
		"too many": {TrackIDs: func() []int64 {
			s := make([]int64, MaxUpgradeBatch+1)
			for i := range s {
				s[i] = int64(i + 1)
			}
			return s
		}(), Source: "qobuz"},
	} {
		if _, err := v.q.UpgradeTracks(ctx, req); err == nil || apierr.As(err).Code != apierr.InvalidRequest {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 100 fit.
	ids := make([]int64, MaxUpgradeBatch)
	for i := range ids {
		ids[i] = int64(i + 1)
	}
	if _, err := v.q.UpgradeTracks(ctx, UpgradeRequest{TrackIDs: ids, Source: "qobuz"}); err != nil {
		t.Errorf("100 ids: %v", err)
	}
	// One track: errors map to codes.
	if _, err := v.q.UpgradeTrack(ctx, 9999, "qobuz", nil); apierr.As(err).Code != apierr.NotFound {
		t.Errorf("unknown track: %v", err)
	}
}

// --- crashes in the middle of a swap ---

func TestRecoverSwapAfterCrash(t *testing.T) {
	type tc struct {
		stage     string
		sameExt   bool
		committed bool // the new file must be the one in use after recovery
	}
	var cases []tc
	for _, same := range []bool{true, false} {
		cases = append(cases, tc{"backup", same, false}, tc{"placed", same, false}, tc{"links", same, false}, tc{"db", same, true})
	}
	for _, c := range cases {
		name := fmt.Sprintf("%s same ext %v", c.stage, c.sameExt)
		t.Run(name, func(t *testing.T) {
			v := newUpEnv(t)
			var oldBytes []byte
			ext := ".mp3"
			oldBytes = buildMP3(40, 128)
			if c.sameExt {
				ext = ".flac"
				oldBytes = buildFLAC(44100, 16, 2, 44100)
			}
			id, file := v.seedAudio("ISRC-R1", "01. Seed - Artist A", ext, oldBytes, "alice", "bob")
			oldBytes = readBytes(t, file) // with the tags
			oldLink := v.userLink("alice", file)
			oldTarget, _ := os.Readlink(oldLink)

			// A verified new file in the staging folder.
			staged := filepath.Join(v.root, ".staging", "job", "new.flac")
			writeNew := buildFLAC(96000, 24, 2, 96000)
			os.MkdirAll(filepath.Dir(staged), 0o755)
			os.WriteFile(staged, writeNew, 0o644)
			tag.WriteTags(staged, map[string][]string{tag.ISRC: {"ISRC-R1"}}, 0)
			fresh, err := ReadFileQuality(staged)
			if err != nil {
				t.Fatal(err)
			}
			st, _ := os.Stat(staged)
			newBytes := readBytes(t, staged)
			params := qualityParams(id, fresh, "", 4, "qobuz", "Q-R1", nil, time.Now())

			v.fm.crashAt = c.stage
			err = v.fm.SwapTrackFile(context.Background(), SwapParams{TrackID: id, NewPath: staged, New: fresh, NewSize: st.Size(), Quality: params})
			if err != errSimulatedCrash {
				t.Fatalf("swap: %v", err)
			}
			v.fm.crashAt = ""

			// The server starts again.
			v.q.Recover()

			v.noBackups()
			var path string
			v.conn.QueryRow(`SELECT file_path FROM track WHERE id = ?`, id).Scan(&path)
			base := strings.TrimSuffix(file, ext)
			if c.committed {
				if path != base+".flac" || !bytes.Equal(readBytes(t, path), newBytes) {
					t.Fatalf("the new file must be in use: %s", path)
				}
				if v.quality(id).Level.Int64 != 3 {
					t.Error("quality row must describe the new file")
				}
			} else {
				if path != file || !bytes.Equal(readBytes(t, file), oldBytes) {
					t.Fatalf("the old file must be back: %s", path)
				}
				if !c.sameExt {
					if _, err := os.Stat(base + ".flac"); !os.IsNotExist(err) {
						t.Error("the new file must not stay behind")
					}
				}
				if _, err := v.qr.GetTrackQuality(context.Background(), id); err == nil {
					t.Error("no quality row expected: the swap never committed")
				}
				if tgt, err := os.Readlink(oldLink); err != nil || tgt != oldTarget {
					t.Errorf("old link: %q %v", tgt, err)
				}
			}
			// In both cases every user reaches the song through a good link.
			for _, u := range []string{"alice", "bob"} {
				l := v.userLink(u, path)
				target, err := os.Readlink(l)
				if err != nil {
					t.Fatalf("link of %s: %v", u, err)
				}
				if got := readBytes(t, l); len(got) == 0 {
					t.Errorf("link of %s is empty", u)
				}
				var sp string
				v.conn.QueryRow(`SELECT symlink_path FROM user_track ut JOIN user ON user.id = ut.user_id WHERE ut.track_id = ? AND user.username = ?`, id, u).Scan(&sp)
				if sp != target {
					t.Errorf("symlink_path of %s = %q, target %q", u, sp, target)
				}
			}
			// No link of the other extension is left.
			other := ".mp3"
			if path != base+".flac" || !c.committed {
				other = ".flac"
			}
			if !c.sameExt {
				if l, err := userLinkPath("alice", base+other); err == nil {
					if _, err := os.Lstat(l); !os.IsNotExist(err) {
						t.Errorf("a leftover link %s", l)
					}
				}
			}
		})
	}
}

// A failure while the swap is in progress must put everything back.
func TestSwapRollsBackWhenTheDatabaseFails(t *testing.T) {
	v := newUpEnv(t)
	id, file := v.seedAudio("ISRC-R2", "01. Seed - Artist A", ".mp3", buildMP3(40, 128), "alice")
	before := readBytes(t, file)
	staged := filepath.Join(v.root, ".staging", "job", "new.flac")
	os.MkdirAll(filepath.Dir(staged), 0o755)
	os.WriteFile(staged, buildFLAC(44100, 16, 2, 44100), 0o644)
	fresh, _ := ReadFileQuality(staged)
	params := qualityParams(id, fresh, "", 2, "", "", nil, time.Now())
	if _, err := v.conn.Exec(`DROP TABLE track_quality`); err != nil { // makes the transaction fail
		t.Fatal(err)
	}
	// A trigger on track refers to the dropped table, so recreate nothing: the upsert fails.
	err := v.fm.SwapTrackFile(context.Background(), SwapParams{TrackID: id, NewPath: staged, New: fresh, NewSize: 1, Quality: params})
	if err == nil {
		t.Fatal("the swap must fail")
	}
	if !bytes.Equal(readBytes(t, file), before) {
		t.Error("the old file must be back")
	}
	if _, err := os.Stat(strings.TrimSuffix(file, ".mp3") + ".flac"); !os.IsNotExist(err) {
		t.Error("the new file must not stay in the library")
	}
	if _, err := os.Lstat(v.userLink("alice", strings.TrimSuffix(file, ".mp3")+".flac")); !os.IsNotExist(err) {
		t.Error("the new link must be removed")
	}
	if _, err := os.Stat(v.userLink("alice", file)); err != nil {
		t.Errorf("the old link must work: %v", err)
	}
	v.noBackups()
	var path string
	v.conn.QueryRow(`SELECT file_path FROM track WHERE id = ?`, id).Scan(&path)
	if path != file {
		t.Errorf("track.file_path = %s", path)
	}
}

func TestRecoverKeepsBackupOfUnknownTrack(t *testing.T) {
	v := newUpEnv(t)
	orphan := filepath.Join(v.library, "Artist A", "Album A", "09. Lost - Artist A.flac"+backupSuffix)
	os.MkdirAll(filepath.Dir(orphan), 0o755)
	os.WriteFile(orphan, []byte("song"), 0o644)
	v.q.Recover()
	if _, err := os.Stat(orphan); err != nil {
		t.Errorf("a backup nobody uses must be kept: %v", err)
	}
}

// --- recording quality after downloads and links ---

func TestQualityRecordedAfterDownloadAndLink(t *testing.T) {
	v := newUpEnv(t)
	// The fake rip of the queue tests writes 44.1/16 FLACs.
	v.s.runner = v.rip
	v.start()
	jobs := v.enqueue("alice", "d1")
	j := v.wait(jobs[0].ID, "success", "failed")
	if j.Status != "success" {
		t.Fatalf("job: %+v", j)
	}
	q := v.quality(j.TrackID.Int64)
	if q.Level.Int64 != 2 || q.Status != QualityOK || q.WantedLevel != 2 || q.Source.String != "qobuz" ||
		q.SourceTrackID.String != "d1" || q.Codec.String != "flac" || q.SampleRate.Int64 != 44100 || q.BitDepth.Int64 != 16 {
		t.Errorf("row: %+v", q)
	}
	// Another user links the same file: the row stays as it is.
	jobs = v.enqueue("bob", "d1")
	j2 := v.wait(jobs[0].ID, "success", "failed")
	if j2.Status != "success" || j2.TrackID.Int64 != j.TrackID.Int64 {
		t.Fatalf("link job: %+v", j2)
	}
	if q2 := v.quality(j.TrackID.Int64); q2.CheckedAt != q.CheckedAt {
		t.Error("a link must not rewrite the quality row")
	}
	if n := v.count(`SELECT COUNT(*) FROM track_quality`); n != 1 {
		t.Errorf("rows: %d", n)
	}
}

// --- the scan ---

func waitScan(t *testing.T, q *Queue) model.ScanStatus {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		st := q.ScanState()
		if !st.Running && st.FinishedAt != nil {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("scan did not finish: %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBackfillIsReadOnlyAndIdempotent(t *testing.T) {
	v := newUpEnv(t)
	flac := buildFLAC(48000, 16, 2, 48000)
	okID, okFile := v.seedAudio("ISRC-S1", "01. A", ".flac", flac)
	mp3ID, mp3File := v.seedAudio("ISRC-S2", "02. B", ".mp3", buildMP3(40, 128))
	missingID, missingFile := v.seedAudio("ISRC-S3", "03. C", ".flac", flac)
	os.Remove(missingFile)
	brokenID, brokenFile := v.seedAudio("ISRC-S4", "04. D", ".flac", flac)
	os.WriteFile(brokenFile, []byte("not audio at all"), 0o644)

	snap := func(p string) (string, time.Time) {
		b, err := os.ReadFile(p)
		st, serr := os.Stat(p)
		if err != nil || serr != nil {
			return "", time.Time{}
		}
		return string(b), st.ModTime()
	}
	type state struct {
		data string
		mod  time.Time
	}
	before := map[string]state{}
	for _, f := range []string{okFile, mp3File, brokenFile} {
		d, m := snap(f)
		before[f] = state{d, m}
	}

	v.q.Backfill(context.Background())
	st := v.q.ScanState()
	if st.Running || st.Mode != "missing" || st.Total != 4 || st.Processed != 4 || st.Unreadable != 2 || st.FinishedAt == nil {
		t.Errorf("state: %+v", st)
	}
	r := v.quality(okID)
	if r.Level.Int64 != 2 || r.Status != QualityOK || r.SampleRate.Int64 != 48000 || r.WantedLevel != DefaultWantedLevel || r.Error.Valid {
		t.Errorf("flac row: %+v", r)
	}
	r = v.quality(mp3ID)
	if r.Level.Int64 != 0 || r.Status != QualityBelow || r.Codec.String != "mp3" || r.Bitrate.Int64 != 128 {
		t.Errorf("mp3 row: %+v", r)
	}
	r = v.quality(missingID)
	if r.Status != QualityUnknown || r.Error.String != "file_missing" || r.Level.Valid {
		t.Errorf("missing row: %+v", r)
	}
	r = v.quality(brokenID)
	if r.Status != QualityUnknown || !strings.HasPrefix(r.Error.String, "unreadable_file") {
		t.Errorf("broken row: %+v", r)
	}
	for f, b := range before {
		d, m := snap(f)
		if d != b.data || !m.Equal(b.mod) {
			t.Errorf("%s was modified", f)
		}
	}
	if _, err := os.Stat(missingFile); !os.IsNotExist(err) {
		t.Error("a missing file must stay missing")
	}

	// Idempotent: a second backfill finds nothing to do and rewrites nothing.
	checked := v.quality(okID).CheckedAt
	v.q.Backfill(context.Background())
	if st := v.q.ScanState(); st.Total != 0 || st.Processed != 0 {
		t.Errorf("second backfill: %+v", st)
	}
	if !v.quality(okID).CheckedAt.Equal(checked) {
		t.Error("the second backfill rewrote a row")
	}
	if n := v.count(`SELECT COUNT(*) FROM track_quality`); n != 4 {
		t.Errorf("rows: %d", n)
	}

	// A forced scan reads everything again, keeps wanted_level and the maximum.
	v.conn.Exec(`UPDATE track_quality SET wanted_level = 3, max_available_level = 4 WHERE track_id = ?`, okID)
	os.WriteFile(missingFile, flac, 0o644) // the file came back
	if st := v.q.StartScan(ScanOptions{All: true}); !st.Running && st.FinishedAt == nil {
		t.Errorf("start: %+v", st)
	}
	st = waitScan(t, v.q)
	if st.Mode != "all" || st.Processed != 4 {
		t.Errorf("forced scan: %+v", st)
	}
	r = v.quality(okID)
	if r.WantedLevel != 3 || r.MaxAvailableLevel.Int64 != 4 || r.Status != QualityBelow {
		t.Errorf("forced scan lost data: %+v", r)
	}
	if r = v.quality(missingID); r.Status != QualityOK || r.Error.Valid {
		t.Errorf("the file came back: %+v", r)
	}
}

func TestScanCheckAvailableIsCappedThrottledAndOptIn(t *testing.T) {
	v := newUpEnv(t)
	flac := buildFLAC(44100, 16, 2, 44100)
	var ids []int64
	for i := 1; i <= 4; i++ {
		id, _ := v.seedAudio(fmt.Sprintf("ISRC-A%d", i), fmt.Sprintf("%02d. T", i), ".flac", flac)
		ids = append(ids, id)
	}
	v.up.searchItems["ISRC-A1"] = [3]any{"QA1", 24, 96.0}
	v.up.searchItems["ISRC-A2"] = [3]any{"QA2", 16, 44.1}
	v.up.searchItems["ISRC-A3"] = [3]any{"QA3", 24, 192.0}
	// ISRC-A4 is not in Qobuz.
	v.q.CheckInterval = 20 * time.Millisecond
	v.q.CheckLimit = 3

	// Without the option nothing is asked.
	v.q.StartScan(ScanOptions{All: true})
	waitScan(t, v.q)
	if n := len(v.up.searchCalls()); n != 0 {
		t.Fatalf("searches without opt-in: %d", n)
	}

	start := time.Now()
	v.q.StartScan(ScanOptions{All: true, CheckAvailable: true})
	st := waitScan(t, v.q)
	if st.AvailableChecked != 3 || len(v.up.searchCalls()) != 3 {
		t.Fatalf("checked %d, searches %v", st.AvailableChecked, v.up.searchCalls())
	}
	if el := time.Since(start); el < 40*time.Millisecond {
		t.Errorf("calls were not spaced: %v", el)
	}
	want := map[int64]struct {
		max    int64
		status string
	}{ids[0]: {3, QualityBelow}, ids[1]: {2, QualityMaxAvailable}, ids[2]: {4, QualityBelow}}
	for id, w := range want {
		r := v.quality(id)
		if r.MaxAvailableLevel.Int64 != w.max || r.Status != w.status || !r.MaxCheckedAt.Valid {
			t.Errorf("track %d: %+v", id, r)
		}
	}
	if r := v.quality(ids[3]); r.MaxAvailableLevel.Valid || r.MaxCheckedAt.Valid {
		t.Errorf("the fourth was over the cap: %+v", r)
	}
	// The next scan asks only about the one left; the others are known.
	v.q.StartScan(ScanOptions{All: true, CheckAvailable: true})
	st = waitScan(t, v.q)
	if st.AvailableChecked != 1 || len(v.up.searchCalls()) != 4 {
		t.Errorf("second pass: checked %d searches %v", st.AvailableChecked, v.up.searchCalls())
	}
	// Not in Qobuz: remembered, so it is not asked again for a month.
	if r := v.quality(ids[3]); r.MaxAvailableLevel.Valid || !r.MaxCheckedAt.Valid || r.Status != QualityOK {
		t.Errorf("unknown track: %+v", r)
	}
	v.q.StartScan(ScanOptions{All: true, CheckAvailable: true})
	waitScan(t, v.q)
	if n := len(v.up.searchCalls()); n != 4 {
		t.Errorf("searches after the third pass: %d", n)
	}
}

func TestScanCheckAvailableNeedsAWorkingQobuzAccount(t *testing.T) {
	v := newUpEnv(t)
	v.seedAudio("ISRC-B1", "01. T", ".flac", buildFLAC(44100, 16, 2, 44100))
	v.acc.set("qobuz", "no_subscription")
	v.q.StartScan(ScanOptions{All: true, CheckAvailable: true})
	st := waitScan(t, v.q)
	if len(v.up.searchCalls()) != 0 || st.AvailableNote != "qobuz_no_subscription" {
		t.Errorf("searches %v note %q", v.up.searchCalls(), st.AvailableNote)
	}
}

func TestListAndGetTracksWithQuality(t *testing.T) {
	v := newUpEnv(t)
	flac := buildFLAC(44100, 16, 2, 44100)
	a, _ := v.seedAudio("ISRC-L1", "01. A", ".flac", flac, "alice")
	b, _ := v.seedAudio("ISRC-L2", "02. B", ".mp3", buildMP3(40, 128), "alice", "bob")
	c, _ := v.seedAudio("ISRC-L3", "03. C", ".flac", flac, "bob")
	v.q.Backfill(context.Background())
	ctx := context.Background()

	ids := func(f TrackFilter) []int64 {
		t.Helper()
		ts, _, err := v.q.ListTracks(ctx, f)
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		var out []int64
		for _, x := range ts {
			out = append(out, x.ID)
		}
		return out
	}
	eq := func(got []int64, want ...int64) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
	eq(ids(TrackFilter{}), a, b, c)
	eq(ids(TrackFilter{User: "bob"}), b, c)
	eq(ids(TrackFilter{ISRC: "ISRC-L3"}), c)
	eq(ids(TrackFilter{Status: "below"}), b)
	eq(ids(TrackFilter{Status: "ok", User: "alice"}), a)
	eq(ids(TrackFilter{Status: "unknown"}))

	// Paging.
	page1, next, err := v.q.ListTracks(ctx, TrackFilter{Limit: 2})
	if err != nil || len(page1) != 2 || next == "" {
		t.Fatalf("page 1: %v %q %v", page1, next, err)
	}
	page2, next2, err := v.q.ListTracks(ctx, TrackFilter{Limit: 2, Cursor: next})
	if err != nil || len(page2) != 1 || page2[0].ID != c || next2 != "" {
		t.Fatalf("page 2: %v %q %v", page2, next2, err)
	}
	for name, f := range map[string]TrackFilter{
		"bad limit": {Limit: 501}, "bad cursor": {Cursor: "%%%"}, "bad status": {Status: "x"},
		"unknown user": {User: "ghost"},
	} {
		if _, _, err := v.q.ListTracks(ctx, f); err == nil {
			t.Errorf("%s must fail", name)
		}
	}

	tr, err := v.q.GetTrack(ctx, b)
	if err != nil || tr.Quality == nil || tr.Quality.Status != "below" || *tr.Quality.Level != 0 || len(tr.Users) != 2 ||
		tr.ISRC == nil || *tr.ISRC != "ISRC-L2" || tr.Quality.WantedLevel != 2 {
		t.Errorf("track: %+v %v", tr, err)
	}
	if _, err := v.q.GetTrack(ctx, 9999); apierr.As(err).Code != apierr.NotFound {
		t.Errorf("unknown track: %v", err)
	}
	// A track without a row has quality null.
	v.conn.Exec(`DELETE FROM track_quality WHERE track_id = ?`, c)
	if tr, _ := v.q.GetTrack(ctx, c); tr.Quality != nil {
		t.Errorf("quality must be null: %+v", tr.Quality)
	}
}
