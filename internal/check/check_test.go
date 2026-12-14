package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
)

type fake func(context.Context, string) (*model.Playback, error)

func (f fake) ResolvePlayback(ctx context.Context, id string, _ sdk.PlaybackOptions) (*model.Playback, error) {
	return f(ctx, id)
}

func TestReadIDs(t *testing.T) {
	for _, s := range []string{"", "0001", "1", "1234\n1234", "1234\n5678", "1234?secret"} {
		if _, err := ReadIDs(strings.NewReader(s)); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if ids, err := ReadIDs(strings.NewReader(" 1234\n")); err != nil || ids[0] != "1234" {
		t.Fatal(ids, err)
	}
}

func TestBatch(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=0-4095" {
			t.Error("missing range")
		}
		if r.URL.Path == "/bad" {
			http.Error(w, "SECRET", 403)
			return
		}
		if r.URL.Path == "/html" {
			fmt.Fprint(w, strings.Repeat("html", 200))
			return
		}
		w.Header().Set("Content-Range", "bytes 0-511/1024")
		w.WriteHeader(http.StatusPartialContent)
		fmt.Fprint(w, "\x00\x00\x00\x18ftypisom", strings.Repeat("x", 500))
	}))
	defer server.Close()
	var input strings.Builder
	for i := 1000; i < 1020; i++ {
		fmt.Fprintln(&input, i)
	}
	ids, err := ReadIDs(strings.NewReader(input.String()))
	if err != nil {
		t.Fatal(err)
	}
	for _, failures := range []int{1, 2} {
		r, _ := New(Config{})
		start := make(chan struct{})
		var mu sync.Mutex
		arrived := 0
		for lane := range r.clients {
			calls := 0
			r.clients[lane] = fake(func(ctx context.Context, id string) (*model.Playback, error) {
				if lane != 0 && calls == 0 {
					mu.Lock()
					arrived++
					if arrived == 2 {
						close(start)
					}
					mu.Unlock()
					select {
					case <-start:
					case <-time.After(2 * time.Second):
						t.Error("workers not concurrent")
					}
				}
				calls++
				path := "/ok"
				if id == "1000" {
					path = "/bad"
				}
				if id == "1018" && failures == 2 {
					path = "/html"
				}
				return &model.Playback{EpisodeID: id, Streams: []model.Stream{{URL: server.URL + path + "?secret=SECRET", Codec: "hevc", Protected: true, Encryption: "SECRET", BackupURL: "SECRET"}}, KeyMaterial: "SECRET"}, sdk.ErrDRMProtected
			})
		}
		report := r.Run(context.Background(), ids)
		data, _ := json.Marshal(report)
		if strings.Contains(string(data), "SECRET") || strings.Contains(string(data), server.URL) {
			t.Fatal("report not redacted")
		}
		if report.Success != 20-failures || report.UpstreamPassed != (failures == 1) || report.Groups[0].Failures["cdn"] != 1 || report.Groups[0].Samples[0].API != "ok" {
			t.Fatal(report)
		}
		for i, s := range report.Groups[1].Samples {
			if s.Lane != i/5+1 || s.Index != i+11 {
				t.Fatal(s)
			}
		}
	}
}

func TestFailuresAndRedaction(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{{sdk.ErrSignerUnavailable, "signer"}, {context.DeadlineExceeded, "timeout"}, {sdk.ErrAnonymousLimited, "empty"}, {sdk.ErrAuthenticationRequired, "access"}, {errors.New("SECRET"), "api"}} {
		r, _ := New(Config{SignerURL: "https://example.org"})
		r.clients[0] = fake(func(context.Context, string) (*model.Playback, error) { return nil, fmt.Errorf("SECRET: %w", tc.err) })
		result := r.Run(context.Background(), []string{"1234"})
		b, _ := json.Marshal(result)
		if strings.Contains(string(b), "SECRET") || result.Signer != "external" || result.UpstreamPassed || result.Groups[0].Failures[tc.want] != 1 {
			t.Fatal(result)
		}
	}
	for _, cfg := range []Config{{APIProxy: "file:///SECRET"}, {MediaProxy: "http://SECRET@"}, {SignerURL: "https://user:SECRET@example.org"}} {
		if _, err := New(cfg); err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Error("bad configuration not safely rejected")
		}
	}
}

func TestSignerUsesSeparateTransport(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/feature-hash" {
			http.Error(w, "unavailable", 503)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "test", Value: "value"})
		fmt.Fprint(w, "ok")
	}))
	defer s.Close()
	direct, _ := client("")
	api, _ := client("http://127.0.0.1:1")
	tr := transport{api, direct, s.URL}
	resp, err := tr.Do(context.Background(), &sdk.Request{Method: "POST", URL: s.URL + "/feature-hash"})
	if err != nil || resp.StatusCode != 503 {
		t.Fatal(err)
	}
	tr.api = direct
	resp, err = tr.Do(context.Background(), &sdk.Request{Method: "GET", URL: s.URL})
	if err != nil || resp.Cookies["test"] != "value" || resp.Headers["Set-Cookie"] != "" {
		t.Fatal(err)
	}
}

func TestSelectEpisodes(t *testing.T) {
	rows := []model.Episode{{ID: "1234", Playable: false}, {ID: "1000", Playable: true}}
	for i := 1000; i < 1020; i++ {
		rows = append(rows, model.Episode{ID: fmt.Sprint(i), Playable: true})
	}
	ids, err := selectEpisodes(rows)
	if err != nil || len(ids) != 20 || ids[0] != "1000" || ids[19] != "1019" {
		t.Fatal(ids, err)
	}
	if _, err := selectEpisodes(rows[:21]); err == nil {
		t.Fatal("counted duplicates or disabled entries")
	}
}

func TestCodecMetadata(t *testing.T) {
	for tag, want := range map[string]string{"frmahvc1": "hevc", "frmaavc1": "h264", "frmavvc1": "vvc", "unrelated": "unknown"} {
		if got := mp4Codec([]byte(tag)); got != want {
			t.Fatalf("%s: %s", tag, got)
		}
	}
	if describe(model.Stream{Codec: "ByteVC1"}).SDKCodec != "bytevc1" || describe(model.Stream{Codec: "SECRET"}).SDKCodec != "" {
		t.Fatal("unexpected codec passthrough")
	}
}
