package service

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/apierr"
	"github.com/alejandro-bustamante/sancho/server/internal/config"
	"github.com/alejandro-bustamante/sancho/server/internal/model"
	db "github.com/alejandro-bustamante/sancho/server/internal/repository"
	_ "github.com/mattn/go-sqlite3"
	tag "go.senan.xyz/taglib"
)

// requireSymlinks skips the test where the OS does not allow symlinks (on
// Windows they need developer mode or privileges).
func requireSymlinks(t *testing.T) {
	t.Helper()
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "a"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a", filepath.Join(d, "b")); err != nil {
		t.Skipf("symlinks are not available here: %v", err)
	}
}

type fakeAcc struct {
	mu   sync.Mutex
	acc  map[string]model.Account
	asks map[string]int
}

func newFakeAcc() *fakeAcc {
	f := &fakeAcc{acc: map[string]model.Account{}, asks: map[string]int{}}
	f.set("qobuz", model.AccountOK)
	f.set("deezer", model.AccountOK)
	return f
}

func (f *fakeAcc) set(source, status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	max := 4
	f.acc[source] = model.Account{Source: source, Status: status, CanDownload: status == model.AccountOK,
		MaxQuality: &max, Message: "cuenta " + status}
}

func (f *fakeAcc) Get(ctx context.Context, source string, refresh bool) model.Account {
	f.mu.Lock()
	defer f.mu.Unlock()
	if refresh {
		f.asks[source]++
	}
	return f.acc[source]
}

// fakeRip plays rip: it writes a tagged FLAC in the folder it is given and
// prints the JSON block. Nothing is downloaded.
type fakeRip struct {
	t  *testing.T
	mu sync.Mutex
	// Track ids in the order rip was started, with the start time.
	order  []string
	starts []time.Time
	folder map[string]string // track id -> folder given
	// isrcOf is the ISRC written in the file of a track id (default: "ISRC-"+id).
	isrcOf map[string]string
	// script, when set, decides the outcome of the nth run (0 based) of an id.
	script func(id string, n int) *RipResult
	// hook runs inside every run, before the file is written.
	hook func(ctx context.Context, id string) error

	active, maxActive atomic.Int32
	runs              map[string]int
}

func newFakeRip(t *testing.T) *fakeRip {
	return &fakeRip{t: t, folder: map[string]string{}, isrcOf: map[string]string{}, runs: map[string]int{}}
}

func (f *fakeRip) Run(ctx context.Context, args ...string) (RipResult, error) {
	id := args[len(args)-1]
	var folder string
	for i, a := range args {
		if a == "--folder" {
			folder = args[i+1]
		}
	}
	n := f.active.Add(1)
	defer f.active.Add(-1)
	if n > f.maxActive.Load() {
		f.maxActive.Store(n)
	}
	f.mu.Lock()
	f.order = append(f.order, id)
	f.starts = append(f.starts, time.Now())
	f.folder[id] = folder
	run := f.runs[id]
	f.runs[id]++
	isrc, ok := f.isrcOf[id]
	f.mu.Unlock()
	if !ok {
		isrc = "ISRC-" + id
	}
	if f.hook != nil {
		if err := f.hook(ctx, id); err != nil {
			return RipResult{}, err
		}
	}
	if f.script != nil {
		if r := f.script(id, run); r != nil {
			return *r, nil
		}
	}
	// Half-downloaded junk next to the real file, like rip leaves covers.
	path := filepath.Join(folder, "Artist A - Album A", "01. "+id+".flac")
	writeFLAC(f.t, path, map[string][]string{
		tag.ISRC: {isrc}, tag.Title: {"Song " + id}, tag.Artist: {"Artist A"}, tag.Album: {"Album A"},
		tag.TrackNumber: {"1"},
	})
	os.WriteFile(filepath.Join(folder, "Artist A - Album A", "cover.jpg"), []byte("img"), 0o644)
	return RipResult{Stdout: "log\n---BEGIN JSON---\n{\"downloadPath\": " + quoteJSON(path) + "}\n---END JSON---\n"}, nil
}

func quoteJSON(s string) string { return `"` + strings.ReplaceAll(s, `\`, `\\`) + `"` }

func (f *fakeRip) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.order...)
}

type qenv struct {
	t       *testing.T
	conn    *sql.DB
	qr      *db.Queries
	root    string
	acc     *fakeAcc
	rip     *fakeRip
	s       *Streamrip
	q       *Queue
	fm      *FileManager
	e       *env
	library string
}

func newQEnv(t *testing.T) *qenv {
	t.Helper()
	requireSymlinks(t)
	root := t.TempDir()
	old := config.SanchoPath
	config.SanchoPath = root
	t.Cleanup(func() { config.SanchoPath = old })

	conn, err := sql.Open("sqlite3", filepath.Join(root, "database.sancho")+"?_synchronous=OFF") // no fsync: faster tests
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	applyMigrations(t, conn, 0)
	for _, u := range []string{"alice", "bob"} {
		if _, err := conn.Exec(`INSERT INTO user (username, password_hash) VALUES (?, 'x')`, u); err != nil {
			t.Fatal(err)
		}
	}
	qr := db.New(conn)

	deezer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/track/isrc:"):
			w.Write([]byte(`{"artist":{"id":100},"album":{"id":200}}`))
		case r.URL.Path == "/album/200":
			w.Write([]byte(`{"nb_tracks":10}`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(deezer.Close)

	cfg := envCfg()
	e := newEnv(t, cfg)
	fm := NewFileManager(conn, qr)
	idx := NewIndexer(qr, fm)
	idx.DeezerBase = deezer.URL
	acc := newFakeAcc()
	s := NewStreamrip(idx, fm, qr, cfg, e.rip, e.store, acc, e.red)
	rip := newFakeRip(t)
	s.runner = rip
	q := NewQueue(qr, s, idx, fm, acc, e.store, e.red)
	q.Backoff = []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}
	q.PauseRecheck = time.Hour
	return &qenv{t: t, conn: conn, qr: qr, root: root, acc: acc, rip: rip, s: s, q: q, fm: fm, e: e,
		library: filepath.Join(root, "library")}
}

// applyMigrations runs the .up.sql files up to and including version max
// (0 = all) the way tests for the other packages do.
func applyMigrations(t *testing.T, conn *sql.DB, max int) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("..", "..", "migrations", "*.up.sql"))
	sort.Strings(files)
	if len(files) == 0 {
		t.Fatal("no migrations found")
	}
	for i, f := range files {
		if max > 0 && i+1 > max {
			break
		}
		text, _ := os.ReadFile(f)
		if _, err := conn.Exec(string(text)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
}

// start runs the worker until the test ends.
func (v *qenv) start() (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); v.q.Run(ctx) }()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done }) }
	v.t.Cleanup(stop)
	return stop
}

func (v *qenv) enqueue(user string, ids ...string) []model.Job {
	v.t.Helper()
	items := make([]QueueItem, len(ids))
	for i, id := range ids {
		items[i] = QueueItem{ID: id, ISRC: "ISRC-" + id}
	}
	_, jobs, err := v.q.Enqueue(context.Background(), user, "qobuz", 2, items)
	if err != nil {
		v.t.Fatalf("enqueue: %v", err)
	}
	return jobs
}

func (v *qenv) job(id string) db.DownloadJob {
	v.t.Helper()
	j, err := v.qr.GetDownloadJob(context.Background(), id)
	if err != nil {
		v.t.Fatal(err)
	}
	return j
}

// wait polls until the job has one of the statuses.
func (v *qenv) wait(id string, statuses ...string) db.DownloadJob {
	v.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		j := v.job(id)
		for _, s := range statuses {
			if j.Status == s {
				return j
			}
		}
		if time.Now().After(deadline) {
			v.t.Fatalf("job %s stuck in %q (error %q), wanted %v", id, j.Status, j.ErrorCode.String, statuses)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (v *qenv) eventually(what string, cond func() bool) {
	v.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			v.t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (v *qenv) stagingEmpty() bool {
	entries, err := os.ReadDir(filepath.Join(v.root, ".staging"))
	return os.IsNotExist(err) || (err == nil && len(entries) == 0)
}

// seedTrack puts a track with its file in the library (not linked to anyone).
func (v *qenv) seedTrack(isrc, fileName string) (int64, string) {
	v.t.Helper()
	exec := func(q string, a ...any) sql.Result {
		r, err := v.conn.Exec(q, a...)
		if err != nil {
			v.t.Fatal(err)
		}
		return r
	}
	v.conn.Exec(`INSERT OR IGNORE INTO artist (id, deezer_id, name, normalized_name) VALUES (50, '50', 'Artist A', 'artist a')`)
	v.conn.Exec(`INSERT OR IGNORE INTO album (id, deezer_id, title, normalized_title, artist_id) VALUES (50, '50', 'Album A', 'album a', 50)`)
	file := filepath.Join(v.library, "Artist A", "Album A", fileName)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		v.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("audio"), 0o644); err != nil {
		v.t.Fatal(err)
	}
	r := exec(`INSERT INTO track (title, normalized_title, artist_id, album_id, file_path, isrc) VALUES (?, ?, 50, 50, ?, ?)`,
		"Seed "+isrc, "seed", file, isrc)
	id, _ := r.LastInsertId()
	return id, file
}

func (v *qenv) count(query string, args ...any) int {
	var n int
	if err := v.conn.QueryRow(query, args...).Scan(&n); err != nil {
		v.t.Fatal(err)
	}
	return n
}

func TestWorkerRunsJobsInOrderOneAtATime(t *testing.T) {
	v := newQEnv(t)
	v.rip.hook = func(ctx context.Context, id string) error { time.Sleep(15 * time.Millisecond); return nil }
	jobs := v.enqueue("alice", "t1", "t2", "t3")
	if len(jobs) != 3 || jobs[0].Status != "queued" || jobs[0].Action != "download" {
		t.Fatalf("jobs: %+v", jobs)
	}
	v.start()
	for _, j := range jobs {
		v.wait(j.ID, "success")
	}
	if got := strings.Join(v.rip.calls(), ","); got != "t1,t2,t3" {
		t.Errorf("order = %s", got)
	}
	if m := v.rip.maxActive.Load(); m != 1 {
		t.Errorf("rip ran %d at once, want 1", m)
	}
	// Each job downloaded in a folder of its own inside SanchoPath, now gone.
	for id, folder := range v.rip.folder {
		if !strings.HasPrefix(folder, filepath.Join(v.root, ".staging")) {
			t.Errorf("%s downloaded in %s", id, folder)
		}
	}
	if !v.stagingEmpty() {
		t.Error("staging folders were not removed")
	}
	// Indexed, moved to the library and linked.
	for _, id := range []string{"t1", "t2", "t3"} {
		var path string
		if err := v.conn.QueryRow(`SELECT file_path FROM track WHERE isrc = ?`, "ISRC-"+id).Scan(&path); err != nil {
			t.Fatalf("%s not indexed: %v", id, err)
		}
		if !strings.HasPrefix(path, v.library) || !strings.HasSuffix(path, fmt.Sprintf("01. Song %s - Artist A.flac", id)) {
			t.Errorf("library path: %s", path)
		}
		if _, err := os.Stat(path); err != nil {
			t.Errorf("file missing: %v", err)
		}
		link := filepath.Join(v.root, "alice_library", "Artist A", "Album A", filepath.Base(path))
		if target, err := os.Readlink(link); err != nil || filepath.Base(target) != filepath.Base(path) {
			t.Errorf("symlink %s: %v %v", link, target, err)
		}
	}
	if n := v.count(`SELECT COUNT(*) FROM user_track`); n != 3 {
		t.Errorf("user_track rows = %d", n)
	}
	// One history row per finished job, with the job id and a quality 0..3.
	if n := v.count(`SELECT COUNT(*) FROM download_history WHERE status = 'success' AND quality = 2 AND id IN (?, ?, ?)`, jobs[0].ID, jobs[1].ID, jobs[2].ID); n != 3 {
		t.Errorf("history rows = %d", n)
	}
	// Asking again now is a noop job that finishes at once.
	again := v.enqueue("alice", "t1")
	if again[0].Action != "noop" || again[0].Status != "success" || again[0].TrackID == nil {
		t.Errorf("noop job: %+v", again[0])
	}
}

func TestQualityAbove3IsStoredAsNullInHistory(t *testing.T) {
	v := newQEnv(t)
	_, jobs, err := v.q.Enqueue(context.Background(), "alice", "qobuz", 4, []QueueItem{{ID: "hi", ISRC: "ISRC-hi"}})
	if err != nil {
		t.Fatal(err)
	}
	v.start()
	v.wait(jobs[0].ID, "success")
	v.eventually("history row", func() bool {
		return v.count(`SELECT COUNT(*) FROM download_history WHERE id = ? AND quality IS NULL AND status = 'success'`, jobs[0].ID) == 1
	})
}

func TestRecoverInterruptedJobs(t *testing.T) {
	v := newQEnv(t)
	jobs := v.enqueue("alice", "a", "b", "c")
	// "a" was downloading, "b" was indexing with every attempt spent, "c" waits.
	v.conn.Exec(`UPDATE download_job SET status = 'downloading', started_at = CURRENT_TIMESTAMP WHERE id = ?`, jobs[0].ID)
	v.conn.Exec(`UPDATE download_job SET status = 'indexing', attempts = 3 WHERE id = ?`, jobs[1].ID)
	half := filepath.Join(v.root, ".staging", jobs[0].ID, "half.flac")
	os.MkdirAll(filepath.Dir(half), 0o755)
	os.WriteFile(half, []byte("partial"), 0o644)

	v.q.Recover()

	a := v.job(jobs[0].ID)
	if a.Status != "queued" || a.Attempts != 1 || a.ErrorCode.String != "interrupted" {
		t.Errorf("a: %+v", a)
	}
	b := v.job(jobs[1].ID)
	if b.Status != "failed" || b.ErrorCode.String != "interrupted" || !b.FinishedAt.Valid {
		t.Errorf("b: %+v", b)
	}
	if c := v.job(jobs[2].ID); c.Status != "queued" || c.Attempts != 0 {
		t.Errorf("c: %+v", c)
	}
	if _, err := os.Stat(half); !os.IsNotExist(err) {
		t.Error("half-downloaded files were not cleaned")
	}
	if n := v.count(`SELECT COUNT(*) FROM download_history WHERE id = ? AND status = 'failed'`, jobs[1].ID); n != 1 {
		t.Errorf("history of the failed job: %d", n)
	}
	// And the recovered job completes normally.
	v.start()
	v.wait(jobs[0].ID, "success")
}

func TestShutdownMidDownloadRequeuesWithoutSpendingAnAttempt(t *testing.T) {
	v := newQEnv(t)
	inRip := make(chan struct{})
	v.rip.hook = func(ctx context.Context, id string) error {
		close(inRip)
		<-ctx.Done() // rip is killed with its context
		return ctx.Err()
	}
	jobs := v.enqueue("alice", "slow")
	stop := v.start()
	<-inRip
	v.wait(jobs[0].ID, "downloading")
	stop() // SIGTERM: the worker context ends

	j := v.job(jobs[0].ID)
	if j.Status != "queued" || j.Attempts != 0 || j.RetryAt.Valid {
		t.Fatalf("after shutdown: %+v", j)
	}
	if !v.stagingEmpty() {
		t.Error("the temporary folder was not removed")
	}
	// Next start: it runs again and succeeds.
	v.rip.hook = nil
	v.start()
	v.wait(jobs[0].ID, "success")
}

func TestCancelQueuedAndInProgress(t *testing.T) {
	v := newQEnv(t)
	inRip := make(chan struct{})
	v.rip.hook = func(ctx context.Context, id string) error {
		if id == "first" {
			close(inRip)
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}
	jobs := v.enqueue("alice", "first", "second")
	// A queued job is canceled without ever running.
	got, err := v.q.CancelJob(context.Background(), jobs[1].ID)
	if err != nil || got.Status != "canceled" || got.FinishedAt == nil {
		t.Fatalf("cancel queued: %+v %v", got, err)
	}
	v.start()
	<-inRip
	v.wait(jobs[0].ID, "downloading")
	if st, _ := v.q.State(context.Background()); st.Current == nil || st.Current.ID != jobs[0].ID {
		t.Errorf("current job: %+v", st.Current)
	}
	// The one in progress: rip is killed and the files are removed.
	got, err = v.q.CancelJob(context.Background(), jobs[0].ID)
	if err != nil || got.Status != "canceled" {
		t.Fatalf("cancel running: %+v %v", got, err)
	}
	if !v.stagingEmpty() {
		t.Error("the temporary folder was not removed")
	}
	if calls := v.rip.calls(); len(calls) != 1 {
		t.Errorf("rip calls: %v (the canceled one must not run)", calls)
	}
	if n := v.count(`SELECT COUNT(*) FROM track`); n != 0 {
		t.Errorf("tracks = %d", n)
	}
	if _, err := v.q.CancelJob(context.Background(), jobs[0].ID); apierr.As(err).Code != apierr.Conflict {
		t.Errorf("cancel of a finished job: %v", err)
	}
	if _, err := v.q.CancelJob(context.Background(), "nope"); apierr.As(err).Code != apierr.NotFound {
		t.Errorf("cancel of an unknown job: %v", err)
	}
	// A canceled job can be retried and then runs.
	v.rip.hook = nil
	r, err := v.q.RetryJob(context.Background(), jobs[1].ID)
	if err != nil || r.Status != "queued" || r.Attempts != 0 || r.FinishedAt != nil {
		t.Fatalf("retry: %+v %v", r, err)
	}
	v.wait(jobs[1].ID, "success")
	if _, err := v.q.RetryJob(context.Background(), jobs[1].ID); apierr.As(err).Code != apierr.Conflict {
		t.Errorf("retry of a successful job: %v", err)
	}
}

func TestPausesWithoutSubscriptionAndResumesWhenCredentialsChange(t *testing.T) {
	v := newQEnv(t)
	v.acc.set("qobuz", "no_subscription")
	jobs := v.enqueue("alice", "x1", "x2")
	v.start()
	v.eventually("pause", func() bool {
		st, _ := v.q.State(context.Background())
		return st.Sources[0].Paused && st.Current == nil
	})
	st, _ := v.q.State(context.Background())
	if r := st.Sources[0].Reason; r == nil || *r != "no_subscription" || st.Queued != 2 || st.Current != nil || st.Sources[1].Paused {
		t.Fatalf("state: %+v", st)
	}
	for _, j := range jobs {
		if got := v.job(j.ID); got.Status != "queued" || got.Attempts != 0 {
			t.Errorf("job must wait untouched: %+v", got)
		}
	}
	if len(v.rip.calls()) != 0 {
		t.Fatal("rip must not run with a broken account")
	}
	// A key that works: the store tells the queue.
	v.acc.set("qobuz", model.AccountOK)
	if err := v.e.store.Save("qobuz", &QobuzCreds{UserID: "u", Token: "TESTNEWTOKEN1"}); err != nil {
		t.Fatal(err)
	}
	for _, j := range jobs {
		v.wait(j.ID, "success")
	}
	if st, _ := v.q.State(context.Background()); st.Sources[0].Paused {
		t.Error("still paused")
	}
}

func TestPausesWhenRipReportsAnAccountProblem(t *testing.T) {
	v := newQEnv(t)
	v.rip.script = func(id string, n int) *RipResult {
		if n == 0 {
			return &RipResult{Stdout: ineligibleTraceback, ExitCode: 1}
		}
		return nil
	}
	jobs := v.enqueue("alice", "y1")
	v.start()
	v.eventually("pause", func() bool {
		st, _ := v.q.State(context.Background())
		return st.Sources[0].Paused
	})
	if j := v.job(jobs[0].ID); j.Status != "queued" || j.Attempts != 0 {
		t.Fatalf("no attempt may be spent: %+v", j)
	}
	v.q.Resume("qobuz") // as after a refresh that gives ok
	v.wait(jobs[0].ID, "success")
}

func TestPausedSourceIsCheckedAgainByItself(t *testing.T) {
	v := newQEnv(t)
	v.q.PauseRecheck = 30 * time.Millisecond
	v.acc.set("qobuz", "login_failed")
	jobs := v.enqueue("alice", "z1")
	v.start()
	v.eventually("pause", func() bool {
		st, _ := v.q.State(context.Background())
		return st.Sources[0].Paused
	})
	v.acc.set("qobuz", model.AccountOK) // fixed outside, nobody tells the queue
	v.wait(jobs[0].ID, "success")
	v.acc.mu.Lock()
	defer v.acc.mu.Unlock()
	if v.acc.asks["qobuz"] == 0 {
		t.Error("the account was not asked again with refresh")
	}
}

func TestSongFailuresDoNotRetry(t *testing.T) {
	for _, c := range []struct {
		name string
		res  *RipResult
		want string
	}{
		{"not available", &RipResult{Stdout: "NonStreamableError: nope", ExitCode: 1}, "not_available"},
		{"quality", &RipResult{Stdout: "NonStreamableError: The requested quality is not available", ExitCode: 1}, "quality_not_allowed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			v := newQEnv(t)
			v.rip.script = func(id string, n int) *RipResult { return c.res }
			jobs := v.enqueue("alice", "f1")
			v.start()
			j := v.wait(jobs[0].ID, "failed")
			if j.ErrorCode.String != c.want || j.Attempts != 1 || len(v.rip.calls()) != 1 {
				t.Errorf("job %+v, calls %v", j, v.rip.calls())
			}
			if n := v.count(`SELECT COUNT(*) FROM download_history WHERE id = ? AND status = 'failed'`, j.ID); n != 1 {
				t.Errorf("history: %d", n)
			}
			if !v.stagingEmpty() {
				t.Error("staging left")
			}
		})
	}
}

func TestFileWithoutISRCFails(t *testing.T) {
	v := newQEnv(t)
	v.rip.isrcOf["n1"] = ""
	jobs := v.enqueue("alice", "n1")
	v.start()
	if j := v.wait(jobs[0].ID, "failed"); j.ErrorCode.String != "isrc_not_found" || len(v.rip.calls()) != 1 {
		t.Errorf("%+v", j)
	}
}

func TestTransientFailureRetriesWithBackoff(t *testing.T) {
	v := newQEnv(t)
	v.q.Backoff = []time.Duration{80 * time.Millisecond, 160 * time.Millisecond}
	timeout := apierr.New(apierr.Timeout, "tardó demasiado")
	v.rip.hook = func(ctx context.Context, id string) error {
		v.rip.mu.Lock()
		n := v.rip.runs[id] // already counted this run
		v.rip.mu.Unlock()
		if n <= 2 {
			return timeout
		}
		return nil
	}
	jobs := v.enqueue("alice", "r1")
	v.start()
	j := v.wait(jobs[0].ID, "success")
	if j.Attempts != 2 {
		t.Errorf("attempts = %d, want 2 failed tries", j.Attempts)
	}
	starts := v.rip.starts
	if len(starts) != 3 {
		t.Fatalf("rip runs: %d", len(starts))
	}
	if d := starts[1].Sub(starts[0]); d < 80*time.Millisecond {
		t.Errorf("first wait %v", d)
	}
	if d := starts[2].Sub(starts[1]); d < 160*time.Millisecond {
		t.Errorf("second wait %v", d)
	}
}

func TestTransientFailureEndsAfterMaxAttempts(t *testing.T) {
	v := newQEnv(t)
	v.rip.hook = func(ctx context.Context, id string) error { return apierr.New(apierr.Unavailable, "no responde") }
	jobs := v.enqueue("alice", "r2")
	v.start()
	j := v.wait(jobs[0].ID, "failed")
	if j.Attempts != 3 || j.ErrorCode.String != "unavailable" || len(v.rip.calls()) != 3 {
		t.Errorf("%+v calls=%v", j, v.rip.calls())
	}
	// Retry starts over with zero attempts.
	v.rip.hook = nil
	if r, err := v.q.RetryJob(context.Background(), j.ID); err != nil || r.Attempts != 0 || r.ErrorCode != nil {
		t.Fatalf("retry: %+v %v", r, err)
	}
	v.wait(j.ID, "success")
}

func TestOneBackoffDoesNotBlockOtherJobs(t *testing.T) {
	v := newQEnv(t)
	v.q.Backoff = []time.Duration{300 * time.Millisecond}
	v.rip.hook = func(ctx context.Context, id string) error {
		v.rip.mu.Lock()
		n := v.rip.runs[id]
		v.rip.mu.Unlock()
		if id == "w1" && n == 1 {
			return apierr.New(apierr.Timeout, "x")
		}
		return nil
	}
	jobs := v.enqueue("alice", "w1", "w2")
	v.start()
	v.wait(jobs[1].ID, "success")
	if j := v.job(jobs[0].ID); j.Status == "success" {
		t.Error("w2 should finish while w1 waits for its retry")
	}
	v.wait(jobs[0].ID, "success")
}

func TestLiveDuplicateReturnsTheSameJob(t *testing.T) {
	v := newQEnv(t)
	a := v.enqueue("alice", "d1")
	b := v.enqueue("alice", "d1")
	if a[0].ID != b[0].ID {
		t.Fatalf("different jobs: %s %s", a[0].ID, b[0].ID)
	}
	// Even inside one request.
	_, jobs, err := v.q.Enqueue(context.Background(), "alice", "qobuz", 2, []QueueItem{{ID: "d2", ISRC: "ISRC-d2"}, {ID: "d2", ISRC: "ISRC-d2"}})
	if err != nil || jobs[0].ID != jobs[1].ID {
		t.Fatalf("%+v %v", jobs, err)
	}
	if n := v.count(`SELECT COUNT(*) FROM download_job`); n != 2 {
		t.Errorf("rows = %d", n)
	}
	// Another user may ask for the same song.
	if c := v.enqueue("bob", "d1"); c[0].ID == a[0].ID {
		t.Error("bob must get his own job")
	}
	// The database refuses a second live job by itself.
	_, err = v.conn.Exec(`INSERT INTO download_job (id, user_id, source, source_track_id, quality, status, action, created_at, updated_at)
		VALUES ('dup', 1, 'qobuz', 'd1', 2, 'queued', 'download', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`)
	if err == nil {
		t.Error("unique index on live jobs missing")
	}
	// A finished job does not block a new one.
	v.conn.Exec(`UPDATE download_job SET status = 'failed' WHERE id = ?`, a[0].ID)
	if d := v.enqueue("alice", "d1"); d[0].ID == a[0].ID {
		t.Error("a failed job must not be reused")
	}
}

func TestEnqueueValidation(t *testing.T) {
	v := newQEnv(t)
	ctx := context.Background()
	ok := []QueueItem{{ID: "1", ISRC: "I"}}
	cases := []struct {
		name    string
		user    string
		source  string
		quality int
		items   []QueueItem
		code    apierr.Code
	}{
		{"unknown user", "ghost", "qobuz", 2, ok, apierr.UserNotFound},
		{"bad source", "alice", "tidal", 2, ok, apierr.InvalidRequest},
		{"qobuz quality 0", "alice", "qobuz", 0, ok, apierr.InvalidRequest},
		{"qobuz quality 5", "alice", "qobuz", 5, ok, apierr.InvalidRequest},
		{"deezer quality 3", "alice", "deezer", 3, ok, apierr.InvalidRequest},
		{"no items", "alice", "qobuz", 2, nil, apierr.InvalidRequest},
		{"too many", "alice", "qobuz", 2, make([]QueueItem, 101), apierr.InvalidRequest},
		{"no isrc", "alice", "qobuz", 2, []QueueItem{{ID: "1"}}, apierr.InvalidRequest},
	}
	for _, c := range cases {
		if _, _, err := v.q.Enqueue(ctx, c.user, c.source, c.quality, c.items); apierr.As(err).Code != c.code {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	if n := v.count(`SELECT COUNT(*) FROM download_job`); n != 0 {
		t.Errorf("nothing may be queued after an invalid request: %d", n)
	}
	// Deezer quality 0 is valid there; quality above the plan is lowered.
	if _, jobs, err := v.q.Enqueue(ctx, "alice", "deezer", 0, ok); err != nil || jobs[0].Quality != 0 {
		t.Errorf("deezer 0: %+v %v", jobs, err)
	}
	v.acc.mu.Lock()
	two := 2
	a := v.acc.acc["qobuz"]
	a.MaxQuality = &two
	v.acc.acc["qobuz"] = a
	v.acc.mu.Unlock()
	if _, jobs, err := v.q.Enqueue(ctx, "alice", "qobuz", 4, ok); err != nil || jobs[0].Quality != 2 {
		t.Errorf("plan cap: %+v %v", jobs, err)
	}
}

func TestLinkExistingTrackDoesNotRenameOrMove(t *testing.T) {
	v := newQEnv(t)
	// The name does not follow "NN. Title - Artist": LinkTrackToUser would rename it.
	id, file := v.seedTrack("ISRC-L1", "odd name.flac")
	before, _ := os.Stat(file)

	_, linkJobs, err := v.q.Enqueue(context.Background(), "alice", "qobuz", 2, []QueueItem{{ID: "L1", ISRC: "ISRC-L1"}})
	if err != nil || linkJobs[0].Action != "link" || linkJobs[0].Status != "queued" {
		t.Fatalf("%+v %v", linkJobs, err)
	}
	v.start()
	j := v.wait(linkJobs[0].ID, "success")
	if j.TrackID.Int64 != id {
		t.Errorf("job track = %v, want %d", j.TrackID, id)
	}
	if calls := v.rip.calls(); contains(strings.Join(calls, ","), "L1") != "" {
		t.Errorf("a link job must not run rip: %v", calls)
	}
	after, err := os.Stat(file)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("the library file was moved or renamed: %v", err)
	}
	if got := v.count(`SELECT COUNT(*) FROM track WHERE id = ? AND file_path = ?`, id, file); got != 1 {
		t.Error("track path changed in the database")
	}
	link := filepath.Join(v.root, "alice_library", "Artist A", "Album A", "odd name.flac")
	if target, err := os.Readlink(link); err != nil || filepath.Join(filepath.Dir(link), target) != file {
		t.Errorf("symlink: %q %v", target, err)
	}
	if n := v.count(`SELECT COUNT(*) FROM user_track WHERE track_id = ?`, id); n != 1 {
		t.Errorf("user_track rows = %d", n)
	}
	if n := v.count(`SELECT COUNT(*) FROM download_history WHERE id = ? AND status = 'success'`, j.ID); n != 1 {
		t.Errorf("history rows = %d", n)
	}

	// The link already exists on disk and in the database: reused, no error.
	if _, err := v.fm.LinkExistingTrack(context.Background(), id, "alice"); err != nil {
		t.Errorf("second link: %v", err)
	}
	// Link on disk but no row (the case that made AddTrackToUser fail): the row is made.
	v.conn.Exec(`DELETE FROM user_track`)
	if _, err := v.fm.LinkExistingTrack(context.Background(), id, "alice"); err != nil {
		t.Errorf("link with no row: %v", err)
	}
	if n := v.count(`SELECT COUNT(*) FROM user_track WHERE track_id = ?`, id); n != 1 {
		t.Errorf("user_track rows = %d", n)
	}
	// A wrong symlink is corrected.
	os.Remove(link)
	os.Symlink("nowhere.flac", link)
	if _, err := v.fm.LinkExistingTrack(context.Background(), id, "alice"); err != nil {
		t.Errorf("stale link: %v", err)
	}
	if target, _ := os.Readlink(link); filepath.Join(filepath.Dir(link), target) != file {
		t.Errorf("stale link not fixed: %s", target)
	}
	// A regular file in the way is not overwritten.
	os.Remove(link)
	os.WriteFile(link, []byte("mine"), 0o644)
	if _, err := v.fm.LinkExistingTrack(context.Background(), id, "alice"); err == nil {
		t.Error("a regular file must not be replaced")
	}
}

func TestSecondUserLinksWithoutDownloading(t *testing.T) {
	v := newQEnv(t)
	first := v.enqueue("alice", "s1")
	v.start()
	v.wait(first[0].ID, "success")
	var path string
	v.conn.QueryRow(`SELECT file_path FROM track WHERE isrc = 'ISRC-s1'`).Scan(&path)
	before, _ := os.Stat(path)

	second := v.enqueue("bob", "s1")
	if second[0].Action != "link" {
		t.Fatalf("action = %s", second[0].Action)
	}
	v.wait(second[0].ID, "success")
	if n := len(v.rip.calls()); n != 1 {
		t.Errorf("rip calls = %d, want 1", n)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) {
		t.Error("the shared file moved")
	}
	if n := v.count(`SELECT COUNT(*) FROM user_track WHERE track_id = (SELECT id FROM track WHERE isrc = 'ISRC-s1')`); n != 2 {
		t.Errorf("user_track rows = %d", n)
	}
	if _, err := os.Lstat(filepath.Join(v.root, "bob_library", "Artist A", "Album A", filepath.Base(path))); err != nil {
		t.Errorf("bob's link: %v", err)
	}
}

func TestISRCMismatchStillLinks(t *testing.T) {
	v := newQEnv(t)
	v.rip.isrcOf["m1"] = "OTHER-ISRC" // the file carries another ISRC than the one asked
	jobs := v.enqueue("alice", "m1")
	v.start()
	j := v.wait(jobs[0].ID, "success")
	if j.Warning.String != "isrc_mismatch" || !j.TrackID.Valid {
		t.Fatalf("%+v", j)
	}
	if n := v.count(`SELECT COUNT(*) FROM track WHERE isrc = 'OTHER-ISRC'`); n != 1 {
		t.Errorf("indexed with the ISRC of the file: %d", n)
	}
	if n := v.count(`SELECT COUNT(*) FROM user_track WHERE track_id = ?`, j.TrackID.Int64); n != 1 {
		t.Errorf("linked: %d", n)
	}
}

func TestDownloadedISRCAlreadyInTheLibraryLinksTheExistingOne(t *testing.T) {
	v := newQEnv(t)
	id, file := v.seedTrack("EXISTING", "keep.flac")
	v.rip.isrcOf["e1"] = "EXISTING" // asked as ISRC-e1, the file is a track we already have
	jobs := v.enqueue("alice", "e1")
	v.start()
	j := v.wait(jobs[0].ID, "success")
	if j.TrackID.Int64 != id || j.Warning.String != "isrc_mismatch" {
		t.Fatalf("%+v", j)
	}
	if n := v.count(`SELECT COUNT(*) FROM track`); n != 1 {
		t.Errorf("tracks = %d, the download must be dropped", n)
	}
	if _, err := os.Stat(file); err != nil {
		t.Error("the existing file must stay")
	}
	entries, _ := filepath.Glob(filepath.Join(v.library, "Artist A", "Album A", "*"))
	if len(entries) != 1 {
		t.Errorf("library files: %v", entries)
	}
	if n := v.count(`SELECT COUNT(*) FROM user_track WHERE track_id = ?`, id); n != 1 {
		t.Errorf("linked: %d", n)
	}
	if !v.stagingEmpty() {
		t.Error("staging left")
	}
}

func TestLibraryCheck(t *testing.T) {
	v := newQEnv(t)
	owned, _ := v.seedTrack("OWNED", "a.flac")
	other, _ := v.seedTrack("OTHERS", "b.flac")
	queuedTrack, _ := v.seedTrack("INLIB-QUEUED", "c.flac")
	v.conn.Exec(`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, ?, 'x')`, owned)
	v.conn.Exec(`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (2, ?, 'x')`, other)
	// A live job for a song nobody has, and one for a song that is in the library.
	v.q.Enqueue(context.Background(), "alice", "qobuz", 2, []QueueItem{{ID: "q1", ISRC: "QUEUED"}, {ID: "q2", ISRC: "INLIB-QUEUED"}})

	res, err := v.q.CheckLibrary(context.Background(), "alice", []string{"OWNED", "OTHERS", "QUEUED", "INLIB-QUEUED", "NOPE", " OWNED "})
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		state string
		track int64
	}
	exp := []want{{"owned", owned}, {"in_library", other}, {"queued", 0}, {"queued", queuedTrack}, {"missing", 0}, {"owned", owned}}
	for i, w := range exp {
		got := res[i]
		var tid int64
		if got.TrackID != nil {
			tid = *got.TrackID
		}
		if got.State != w.state || tid != w.track {
			t.Errorf("%d %s: got %s/%d want %s/%d", i, got.ISRC, got.State, tid, w.state, w.track)
		}
	}
	if res[5].ISRC != " OWNED " {
		t.Errorf("the isrc must be echoed as sent: %q", res[5].ISRC)
	}
	// What bob sees is his own.
	res, _ = v.q.CheckLibrary(context.Background(), "bob", []string{"OWNED", "OTHERS", "QUEUED"})
	if res[0].State != "in_library" || res[1].State != "owned" || res[2].State != "missing" {
		t.Errorf("bob: %+v", res)
	}
	big := make([]string, 501)
	for i := range big {
		big[i] = fmt.Sprint("I", i)
	}
	for name, c := range map[string]struct {
		user  string
		isrcs []string
		code  apierr.Code
	}{
		"unknown user": {"ghost", []string{"A"}, apierr.UserNotFound},
		"empty":        {"alice", nil, apierr.InvalidRequest},
		"too many":     {"alice", big, apierr.InvalidRequest},
		"blank isrc":   {"alice", []string{"A", " "}, apierr.InvalidRequest},
	} {
		if _, err := v.q.CheckLibrary(context.Background(), c.user, c.isrcs); apierr.As(err).Code != c.code {
			t.Errorf("%s: %v", name, err)
		}
	}
	// 500 is fine.
	if res, err := v.q.CheckLibrary(context.Background(), "alice", big[:500]); err != nil || len(res) != 500 {
		t.Errorf("500 isrcs: %d %v", len(res), err)
	}
}

func TestUserTracksPages(t *testing.T) {
	v := newQEnv(t)
	var ids []int64
	for i := 0; i < 5; i++ {
		id, _ := v.seedTrack(fmt.Sprint("U", i), fmt.Sprintf("%d.flac", i))
		v.conn.Exec(`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, ?, 'x')`, id)
		ids = append(ids, id)
	}
	v.conn.Exec(`UPDATE track SET duration = 1000, sample_rate = 44100 WHERE id = ?`, ids[0])
	v.conn.Exec(`INSERT INTO user_track (user_id, track_id, symlink_path) VALUES (1, 999, 'x')`) // broken reference
	var all []int64
	cursor := ""
	for pages := 0; ; pages++ {
		tracks, next, err := v.q.UserTracks(context.Background(), "alice", 2, cursor)
		if err != nil {
			t.Fatal(err)
		}
		for _, tr := range tracks {
			all = append(all, tr.ID)
		}
		if pages == 0 {
			tr := tracks[0]
			if tr.Artist == nil || *tr.Artist != "Artist A" || tr.Album == nil || tr.DurationMS == nil || *tr.DurationMS != 1000 ||
				tr.SampleRate == nil || tr.Bitrate != nil || tr.LinkedAt.IsZero() || tr.ISRC == nil {
				t.Errorf("fields: %+v", tr)
			}
		}
		if next == "" {
			break
		}
		cursor = next
		if pages > 5 {
			t.Fatal("pagination does not end")
		}
	}
	if fmt.Sprint(all) != fmt.Sprint(ids) {
		t.Errorf("tracks %v, want %v", all, ids)
	}
	if tr, next, err := v.q.UserTracks(context.Background(), "bob", 0, ""); err != nil || len(tr) != 0 || next != "" {
		t.Errorf("bob: %v %q %v", tr, next, err)
	}
	if _, _, err := v.q.UserTracks(context.Background(), "ghost", 0, ""); apierr.As(err).Code != apierr.UserNotFound {
		t.Errorf("ghost: %v", err)
	}
	if _, _, err := v.q.UserTracks(context.Background(), "alice", 0, "###"); apierr.As(err).Code != apierr.InvalidRequest {
		t.Errorf("bad cursor: %v", err)
	}
}

func TestListJobsPagesAndFilters(t *testing.T) {
	v := newQEnv(t)
	a := v.enqueue("alice", "p1", "p2", "p3", "p4", "p5")
	b := v.enqueue("bob", "p1")
	v.conn.Exec(`UPDATE download_job SET status = 'failed' WHERE id = ?`, a[1].ID)
	ctx := context.Background()

	var got []string
	cursor := ""
	for i := 0; i < 10; i++ {
		jobs, next, err := v.q.ListJobs(ctx, JobFilter{User: "alice", Limit: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, j := range jobs {
			got = append(got, j.ID)
			if j.User != "alice" {
				t.Errorf("user %q", j.User)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	var want []string
	for _, j := range a {
		want = append(want, j.ID)
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("pages %v want %v", got, want)
	}
	if jobs, _, _ := v.q.ListJobs(ctx, JobFilter{Status: "failed"}); len(jobs) != 1 || jobs[0].ID != a[1].ID {
		t.Errorf("status filter: %+v", jobs)
	}
	if jobs, _, _ := v.q.ListJobs(ctx, JobFilter{BatchID: *b[0].BatchID}); len(jobs) != 1 || jobs[0].ID != b[0].ID {
		t.Errorf("batch filter: %+v", jobs)
	}
	if _, _, err := v.q.ListJobs(ctx, JobFilter{Status: "weird"}); apierr.As(err).Code != apierr.InvalidRequest {
		t.Errorf("bad status: %v", err)
	}
	if _, _, err := v.q.ListJobs(ctx, JobFilter{Limit: 201}); apierr.As(err).Code != apierr.InvalidRequest {
		t.Errorf("bad limit: %v", err)
	}
	if _, _, err := v.q.ListJobs(ctx, JobFilter{User: "ghost"}); apierr.As(err).Code != apierr.UserNotFound {
		t.Errorf("ghost: %v", err)
	}
}

func TestLegacyEnsureTrackForUser(t *testing.T) {
	v := newQEnv(t)
	ctx := context.Background()
	// Not in the library: a job in the queue, reported as downloading.
	r, err := v.s.EnsureTrackForUser(ctx, "g1", "alice", "ISRC-g1", 4)
	if err != nil || r.Action != model.ActionDownloading {
		t.Fatalf("%+v %v", r, err)
	}
	if st, _ := v.s.GetDownloadStatus(r.ID); st != model.StatusDownloading {
		t.Errorf("queued must read as downloading, got %q", st)
	}
	if j := v.job(r.ID); j.Quality != 4 || j.Action != "download" {
		t.Errorf("quality asked is kept: %+v", j)
	}
	// Asked twice: the same job.
	if r2, _ := v.s.EnsureTrackForUser(ctx, "g1", "alice", "ISRC-g1", 2); r2.ID != r.ID {
		t.Error("duplicate must return the same download")
	}
	v.start()
	v.wait(r.ID, "success")
	if st, msg := v.s.GetDownloadStatus(r.ID); st != model.StatusSuccess || msg != "" {
		t.Errorf("status %q %q", st, msg)
	}
	// Already linked: exists, no row.
	if r, err := v.s.EnsureTrackForUser(ctx, "g1", "alice", "ISRC-g1", 2); err != nil || r.Action != model.ActionNoop {
		t.Errorf("noop: %+v %v", r, err)
	}
	// In the library but not linked: linking.
	r, err = v.s.EnsureTrackForUser(ctx, "g1", "bob", "ISRC-g1", 2)
	if err != nil || r.Action != model.ActionLinked {
		t.Fatalf("link: %+v %v", r, err)
	}
	v.wait(r.ID, "success")
	// A failed job shows its message and code as before.
	v.rip.script = func(id string, n int) *RipResult { return &RipResult{Stdout: "NonStreamableError", ExitCode: 1} }
	r, _ = v.s.EnsureTrackForUser(ctx, "g2", "alice", "ISRC-g2", 2)
	v.wait(r.ID, "failed")
	st, msg := v.s.GetDownloadStatus(r.ID)
	if st != model.StatusFailed || msg == "" || v.s.GetDownloadErrorCode(r.ID) != "not_available" {
		t.Errorf("failed status: %q %q %q", st, msg, v.s.GetDownloadErrorCode(r.ID))
	}
	if st, _ := v.s.GetDownloadStatus("unknown"); st != "" {
		t.Errorf("unknown id: %q", st)
	}
	// Account problems still fail at once for a song that has to be downloaded.
	v.acc.set("qobuz", "no_subscription")
	if _, err := v.s.EnsureTrackForUser(ctx, "g3", "alice", "ISRC-g3", 2); apierr.As(err).Code != apierr.NoSubscription {
		t.Errorf("legacy account error: %v", err)
	}
}

func TestFailedJobStoresRedactedMessage(t *testing.T) {
	v := newQEnv(t)
	v.rip.script = func(id string, n int) *RipResult {
		return &RipResult{Stdout: "params: {'user_auth_token': '" + tToken + "', 'user_id': '" + tUser + "'}\nboom", ExitCode: 1}
	}
	jobs := v.enqueue("alice", "k1")
	v.start()
	j := v.wait(jobs[0].ID, "failed")
	if l := contains(j.ErrorMessage.String, tToken, tUser, tApp, tSecA); l != "" {
		t.Errorf("job message leaks %q: %s", l, j.ErrorMessage.String)
	}
	var hist string
	v.conn.QueryRow(`SELECT error_message FROM download_history WHERE id = ?`, j.ID).Scan(&hist)
	if l := contains(hist, tToken, tUser); l != "" || hist == "" {
		t.Errorf("history message %q", hist)
	}
}
