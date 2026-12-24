package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alejandro-bustamante/sancho/server/internal/config"
)

const qobuzSearchJSON = `[{"source":"qobuz","media_type":"track","id":"19512574","desc":"x","data":{
 "title":"Bohemian Rhapsody","duration":355,"isrc":"GBUM71029604",
 "performer":{"name":"Queen","id":1},"album":{"title":"A Night at the Opera","image":{"small":"http://img/s.jpg","large":"http://img/l.jpg"}},
 "maximum_bit_depth":24,"maximum_sampling_rate":192}},
 {"source":"qobuz","media_type":"track","id":"2","desc":"x","data":{"title":"B","duration":10,"isrc":"",
 "performer":{"name":"P"},"album":{"title":"AL","image":{}},"maximum_bit_depth":16,"maximum_sampling_rate":44.1}},
 {"source":"qobuz","media_type":"track","id":"3","desc":"x","data":{"title":"C","duration":10,"isrc":"I3",
 "performer":{"name":"P"},"album":{"title":"AL","image":{}},"maximum_bit_depth":24,"maximum_sampling_rate":96}}]`

const deezerSearchJSON = `[{"source":"deezer","media_type":"track","id":4091936611,"desc":"x","data":{
 "id":4091936611,"title":"Somebody To Love","duration":298,"isrc":"GBUM71029613",
 "artist":{"id":412,"name":"Queen"},"album":{"title":"Bohemian Rhapsody OST","cover_small":"http://img/small.jpg","cover_medium":"http://img/med.jpg"}}},
 {"source":"deezer","media_type":"track","id":777,"desc":"x","data":{
 "id":777,"title":"No Isrc","duration":100,"artist":{"name":"Z"},"album":{"title":"Q","cover_medium":"http://img/m.jpg"}}},
 {"source":"deezer","media_type":"track","id":778,"desc":"x","data":{"id":778,"title":"No Isrc 2","duration":1,"artist":{"name":"Z"},"album":{}}}]`

func TestSearchQobuzNormalized(t *testing.T) {
	e := newEnv(t, envCfg())
	var gotArgs []string
	e.s.runner = fakeRunner(func(ctx context.Context, args ...string) (RipResult, error) {
		gotArgs = args
		return RipResult{Stdout: qobuzSearchJSON}, nil
	})
	res, err := e.s.Search(context.Background(), "", "queen", 2)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(gotArgs, " ")
	if !strings.Contains(line, "--no-db search --stdout -n 2 -- qobuz track queen") || !strings.Contains(line, "--config-path") {
		t.Errorf("unexpected args: %s", line)
	}
	if strings.Contains(line, tToken) || strings.Contains(line, tUser) {
		t.Errorf("credentials in command line: %s", line)
	}
	if len(res) != 2 {
		t.Fatalf("limit not applied: %d results", len(res))
	}
	r := res[0]
	if r.Source != "qobuz" || r.ID != "19512574" || r.Artist != "Queen" || r.Album != "A Night at the Opera" || r.Duration != 355 {
		t.Errorf("bad result: %+v", r)
	}
	if r.ISRC == nil || *r.ISRC != "GBUM71029604" || r.Image == nil || *r.Image != "http://img/s.jpg" {
		t.Errorf("isrc/image: %+v", r)
	}
	if *r.MaxQuality != 4 || *r.MaxBitDepth != 24 || *r.MaxSampleRate != 192000 {
		t.Errorf("quality fields: %d %d %d", *r.MaxQuality, *r.MaxBitDepth, *r.MaxSampleRate)
	}
	r2 := res[1]
	if r2.ISRC != nil || r2.Image != nil || *r2.MaxQuality != 2 || *r2.MaxSampleRate != 44100 {
		t.Errorf("second result: %+v", r2)
	}
	if l := leftoverConfigs(t, e.dir); len(l) != 0 {
		t.Errorf("temp config not removed: %v", l)
	}
}

func TestQobuzLevels(t *testing.T) {
	if qobuzLevel(24, 96) != 3 || qobuzLevel(24, 88.2) != 3 || qobuzLevel(24, 176.4) != 4 || qobuzLevel(16, 44.1) != 2 {
		t.Error("wrong level mapping")
	}
}

func TestSearchDeezerNormalizedAndISRCFill(t *testing.T) {
	var calls, maxActive, active int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		n := atomic.AddInt32(&active, 1)
		for {
			m := atomic.LoadInt32(&maxActive)
			if n <= m || atomic.CompareAndSwapInt32(&maxActive, m, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		atomic.AddInt32(&active, -1)
		switch r.URL.Path {
		case "/track/777":
			w.Write([]byte(`{"id":777,"isrc":"ISRC777"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer api.Close()

	cfg := envCfg()
	cfg.Source = config.SourceDeezer
	e := newEnv(t, cfg)
	e.s.deezerAPI = api.URL
	var gotArgs []string
	e.s.runner = fakeRunner(func(ctx context.Context, args ...string) (RipResult, error) {
		gotArgs = args
		return RipResult{Stdout: deezerSearchJSON}, nil
	})
	res, err := e.s.Search(context.Background(), "", "queen", 20)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(gotArgs, " "), "-- deezer track queen") {
		t.Errorf("default source not used: %v", gotArgs)
	}
	if len(res) != 3 {
		t.Fatalf("%d results", len(res))
	}
	a := res[0]
	if a.ID != "4091936611" || a.Artist != "Queen" || *a.ISRC != "GBUM71029613" || *a.Image != "http://img/small.jpg" {
		t.Errorf("first: %+v", a)
	}
	if a.MaxQuality != nil || a.MaxBitDepth != nil || a.MaxSampleRate != nil {
		t.Errorf("deezer quality must be null: %+v", a)
	}
	if res[1].ISRC == nil || *res[1].ISRC != "ISRC777" || *res[1].Image != "http://img/m.jpg" {
		t.Errorf("isrc not completed: %+v", res[1])
	}
	if res[2].ISRC != nil {
		t.Errorf("missing isrc must stay null")
	}
	if calls != 2 {
		t.Errorf("only results without isrc may be looked up, got %d calls", calls)
	}
	if maxActive > 4 {
		t.Errorf("concurrency %d > 4", maxActive)
	}
}

func TestSearchRejectsUnknownSource(t *testing.T) {
	e := newEnv(t, envCfg())
	if _, err := e.s.Search(context.Background(), "tidal", "x", 1); err == nil {
		t.Fatal("expected error")
	}
}
