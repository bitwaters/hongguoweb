package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/beilunyang/openhongguo/sdk/model"
	"hgweb/internal/media"
)

type protectedSource struct{}

func (protectedSource) Playback(_ context.Context, id string, _ bool) (*model.Playback, error) {
	return &model.Playback{EpisodeID: id, Protected: true, Streams: []model.Stream{{URL: "https://media.test/input", Codec: "hevc"}}}, nil
}

func TestPrepareAPI(t *testing.T) {
	s := testServer(t)
	s.cfg.Plans = 1
	s.cfg.Data = t.TempDir()
	s.cfg.Cache = t.TempDir()
	t.Setenv("MEDIA_PROFILE_DIR", "")
	g, err := media.New(s.cfg, protectedSource{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	s.media = g
	h := s.Handler()
	call := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"capabilities":{"nativeHls":true}}`)))
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("cacheable")
		}
		if (w.Code == 202 || w.Code == 429) && w.Header().Get("Retry-After") == "" {
			t.Fatal("missing retry delay")
		}
		return w
	}
	const resolve = "/api/episodes/1000/resolve"
	var plan struct{ Data media.Result }
	response := call(resolve)
	if response.Code != 200 || json.Unmarshal(response.Body.Bytes(), &plan) != nil || plan.Data.Prepare == nil {
		t.Fatal("missing plan")
	}
	if call(resolve).Code != 429 {
		t.Fatal("capacity")
	}
	if call("/api/playback/expired/prepare").Code != 410 {
		t.Fatal("gone")
	}
	path := *plan.Data.Prepare
	if call(path).Code != 202 {
		t.Fatal("pending")
	}
	deadline := time.Now().Add(time.Second)
	for {
		w := call(path)
		if w.Code == 422 {
			if !strings.Contains(w.Body.String(), `"state":"failed"`) || !strings.Contains(w.Body.String(), `"code":"unsupported_input"`) || w.Body.String() != call(path).Body.String() {
				t.Fatal("failed state")
			}
			break
		}
		if w.Code != 202 || time.Now().After(deadline) {
			t.Fatal(w.Code)
		}
		time.Sleep(time.Millisecond)
	}
}
