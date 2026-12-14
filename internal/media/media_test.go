package media

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/sdk/model"
	"hgweb/internal/config"
	"hgweb/internal/store"
)

type sourceFunc func(string) *model.Playback

func (f sourceFunc) Playback(_ context.Context, id string, _ bool) (*model.Playback, error) {
	return f(id), nil
}

type round func(*http.Request) (*http.Response, error)

func (f round) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func gateway(t *testing.T, c *http.Client) *Gateway {
	t.Helper()
	t.Setenv("PUBLIC_ORIGIN", "https://test.local")
	t.Setenv("DEV_INSECURE_COOKIE", "false")
	cfg, e := config.Load()
	if e != nil {
		t.Fatal(e)
	}
	cfg.Data = t.TempDir()
	cfg.Cache = t.TempDir()
	cfg.ReserveMB = 1
	g, e := New(cfg, sourceFunc(func(id string) *model.Playback {
		return &model.Playback{EpisodeID: id, VideoID: id, Streams: []model.Stream{{URL: "https://media.test/" + id, Codec: "h264", Height: 720}}}
	}), c)
	if e != nil {
		t.Fatal(e)
	}
	g.profileDir = t.TempDir()
	t.Cleanup(g.Close)
	return g
}
func profileFile(t *testing.T, g *Gateway, id, container, audio string) {
	t.Helper()
	e := os.WriteFile(filepath.Join(g.profileDir, id+".json"), fmt.Appendf(nil, `{"audio":"%s","container":"%s"}`, audio, container), 0600)
	if e != nil {
		t.Fatal(e)
	}
}
func caps() Request {
	q := Request{SupportHEVC: true}
	q.Capabilities.MP4Types = []string{`video/mp4; codecs="avc1.42e01e,mp4a.40.2"`, `video/mp4; codecs="hvc1,mp4a.40.2"`}
	q.Capabilities.HlsJS = true
	return q
}
func resolve(t *testing.T, g *Gateway, id string, q Request, level int) string {
	t.Helper()
	result, status, e := g.Resolve(t.Context(), id, q)
	if status != 200 || e != nil {
		t.Fatalf("resolve %d %v", status, e)
	}
	parts := strings.Split(result.URL, "/")
	token := parts[3]
	if g.plans[token].level != level || (result.Prepare == nil) != (level == 1) {
		t.Fatalf("unexpected level %v", result)
	}
	return token
}
func TestPlans(t *testing.T) {
	g := gateway(t, nil)
	q := caps()
	profileFile(t, g, "1", "mp4", "aac")
	profileFile(t, g, "2", "mov", "aac")
	profileFile(t, g, "3", "mp4", "ac3")
	profileFile(t, g, "4", "mp4", "none")
	one := resolve(t, g, "1", q, 1)
	resolve(t, g, "2", q, 2)
	resolve(t, g, "3", q, 3)
	resolve(t, g, "4", q, 1)
	q.ForceTranscode = true
	resolve(t, g, "1", q, 3)
	q.Capabilities.HlsJS = false
	if _, status, _ := g.Resolve(t.Context(), "1", q); status != 422 {
		t.Fatal(status)
	}
	for i := len(g.plans); i < 256; i++ {
		resolve(t, g, "1", caps(), 1)
	}
	if _, status, _ := g.Resolve(t.Context(), "1", caps()); status != 429 {
		t.Fatal(status)
	}
	g.plans[one].last = time.Now().Add(-time.Hour)
	if g.Prepare(one) != 410 {
		t.Fatal("expired")
	}
	resolve(t, g, "1", caps(), 1)
}
func TestStream(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("ETag", `"a"`)
		http.ServeContent(w, r, "movie.mp4", time.Time{}, strings.NewReader("0123456789"))
	}))
	defer server.Close()
	g := gateway(t, server.Client())
	g.src = sourceFunc(func(id string) *model.Playback {
		return &model.Playback{EpisodeID: id, Streams: []model.Stream{{URL: server.URL, Codec: "h264"}}}
	})
	profileFile(t, g, "1", "mp4", "aac")
	token := resolve(t, g, "1", caps(), 1)
	read := func(rng, tag string, status int) string {
		t.Helper()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Range", rng)
		r.Header.Set("If-Range", tag)
		w := httptest.NewRecorder()
		result := g.Read(w, r, token, "")
		if result == 0 {
			result = w.Code
		}
		if result != status {
			t.Fatalf("want %d, got %d", status, result)
		}
		return w.Body.String()
	}
	read("", "", 200)
	g.plans[token].expires = 1
	if read("bytes=1-3", `"a"`, 206) != "123" {
		t.Fatal("wrong range")
	}
	read("bytes=90-99", "", 416)
	read("bytes=3-", `"other"`, 200)
	g.plans[token].expires = 1
	g.plans[token].etag = ""
	read("bytes=0-1", "", 409)
	if len(g.direct) != 0 {
		t.Error("slot leaked")
	}
	for i := 0; i < 8; i++ {
		g.direct <- struct{}{}
	}
	read("", "", 429)
	if calls.Load() != 5 {
		t.Fatal(calls.Load())
	}
}
func TestHeaderTimeout(t *testing.T) {
	g := gateway(t, &http.Client{Transport: round(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })})
	g.cfg.StreamIdle = 10 * time.Millisecond
	profileFile(t, g, "1", "mp4", "aac")
	token := resolve(t, g, "1", caps(), 1)
	if status := g.Read(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), token, ""); status != 504 || len(g.direct) > 0 {
		t.Fatal(status)
	}
}
func TestQueueAndCleanup(t *testing.T) {
	hold := make(chan struct{})
	var calls atomic.Int32
	g := gateway(t, &http.Client{Transport: round(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		<-hold
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", 1048577))), ContentLength: -1}, nil
	})})
	g.cfg.InputMB = 1
	var first string
	for i := 0; i < 7; i++ {
		id := fmt.Sprint(i)
		profileFile(t, g, id, "mov", "aac")
		token := resolve(t, g, id, caps(), 2)
		if i == 0 {
			first = token
		}
		expected := 202
		if i == 6 {
			expected = 429
		}
		if code := g.Prepare(token); code != expected {
			close(hold)
			t.Fatal(i, code)
		}
	}
	dup := resolve(t, g, "0", caps(), 2)
	status := g.Prepare(dup)
	close(hold)
	g.wg.Wait()
	if status != 202 || g.Prepare(first) != 422 || g.Prepare(dup) != 422 || calls.Load() != 6 || g.disk.used != 0 || g.disk.inputs != 0 {
		t.Fatalf("status %d calls %d used %d", status, calls.Load(), g.disk.used)
	}
	g.disk.budget = 1
	noSpace := resolve(t, g, "8", caps(), 3)
	if g.Prepare(noSpace) != 202 {
		t.Fatal("unexpected rejection")
	}
	g.wg.Wait()
	if g.Prepare(noSpace) != 503 || g.Prepare(noSpace) != 503 || len(g.disk.assets) > 0 {
		t.Fatal("storage failure was not terminal")
	}
}
func TestImages(t *testing.T) {
	hold := make(chan struct{})
	var calls atomic.Int32
	g := gateway(t, &http.Client{Transport: round(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		<-hold
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(strings.NewReader("\x89PNG\r\n\x1a\ncontent"))}, nil
	})})
	fetch := func(i int) int {
		return g.Image(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), fmt.Sprintf("https://p1.byteimg.com/img?i=%d", i))
	}
	var wg sync.WaitGroup
	for i := 0; i < 30; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n := fetch(i); n != 0 {
				t.Error(n)
			}
		}()
	}
	timeout := time.Now().Add(3 * time.Second)
	for (len(g.imageSlots) != 30 || calls.Load() != 6) && time.Now().Before(timeout) {
		time.Sleep(time.Millisecond)
	}
	if len(g.imageSlots) != 30 || calls.Load() != 6 {
		close(hold)
		t.Fatal("failed to saturate")
	}
	if fetch(31) != 429 {
		t.Error("overload")
	}
	wg.Add(1)
	go func() { defer wg.Done(); fetch(0) }()
	close(hold)
	wg.Wait()
	fetch(1)
	if calls.Load() != 30 {
		t.Fatal(calls.Load())
	}
	if g.Image(nil, nil, "https://p1.byteimg.com.invalid/") != 400 {
		t.Fatal("bad domain")
	}
}
func TestDisk(t *testing.T) {
	d := gateway(t, nil).disk
	a, _ := d.allocate("A", 0, 8)
	if a == nil {
		t.Fatal("allocation")
	}
	os.WriteFile(filepath.Join(a.path, "part"), []byte("12345678"), 0600)
	d.finish(a, true)
	d.budget = 8
	d.pin(a)
	a.touched = time.Now().Add(-time.Hour)
	if next, _ := d.allocate("B", 0, 8); next != nil {
		t.Fatal("active victim")
	}
	d.release(a)
	a.touched = time.Now().Add(-time.Hour)
	next, _ := d.allocate("B", 0, 8)
	if next == nil || d.valid(a) {
		t.Fatal("eviction")
	}
	d.finish(next, false)
}

func TestDiskPressureAndRestart(t *testing.T) {
	g := gateway(t, nil)
	db, err := store.Open(g.cfg.Data)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := g.disk
	d.budget = 1024
	a, _ := d.allocate("working", 512, 512)
	if a == nil {
		t.Fatal("reserve")
	}
	for i := 0; i < 64; i++ {
		if b, _ := d.allocate("rejected", 1, 1); b != nil {
			t.Fatal("overcommit")
		}
		id := fmt.Sprint(i)
		if err := db.Put(store.Card{ID: id, Title: "写入测试"}); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Card(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a.path, "partial.mp4"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := openDisk(g.cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a.path); !os.IsNotExist(err) {
		t.Fatal("orphan")
	}
}

func TestPlanLimitAndLostOutput(t *testing.T) {
	g := gateway(t, nil)
	g.src = sourceFunc(func(id string) *model.Playback {
		return &model.Playback{EpisodeID: id, Streams: []model.Stream{{URL: "https://media.test/" + strings.Repeat("x", 8192), Codec: "hevc"}}}
	})
	if _, code, _ := g.Resolve(t.Context(), "1000", caps()); code != 502 || len(g.plans) != 0 {
		t.Fatal(code)
	}
	a, _ := g.disk.allocate("key", 0, 65536)
	if a == nil {
		t.Fatal("reserve")
	}
	p := &Plan{level: 3, last: time.Now(), job: &job{status: 200, asset: a}}
	g.plans["lost"] = p
	if g.Prepare("lost") != 200 {
		t.Fatal("not ready")
	}
	g.disk.finish(a, false)
	if g.Prepare("lost") != 410 || g.Read(nil, nil, "lost", "index.m3u8") != 410 {
		t.Fatal("stale output")
	}
}
