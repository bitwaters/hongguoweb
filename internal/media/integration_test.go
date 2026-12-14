package media

import (
	"fmt"
	"github.com/beilunyang/openhongguo/sdk/model"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFFmpeg(t *testing.T) {
	if os.Getenv("HGWEB_MEDIA_TEST") != "1" {
		t.Skip("use docker compose run --rm verify")
	}
	for _, level := range []int{2, 3} {
		t.Run(fmt.Sprintf("L%d", level), func(t *testing.T) {
			file := "protected.mp4"
			if level == 3 {
				file = "portrait.mp4"
			}
			g := gateway(t, &http.Client{Transport: round(func(r *http.Request) (*http.Response, error) {
				f, e := os.Open(file)
				if e != nil {
					return nil, e
				}
				return &http.Response{StatusCode: 200, Body: f, ContentLength: -1}, nil
			})})
			g.src = sourceFunc(func(id string) *model.Playback {
				return &model.Playback{EpisodeID: id, Streams: []model.Stream{{URL: "https://media.test/" + id, Codec: "hevc", Height: 1920, Protected: level == 2}}}
			})
			if level == 2 {
				key, err := os.ReadFile("good.hex")
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(g.profileDir, "1000.hex"), key, 0600); err != nil {
					t.Fatal(err)
				}
				profileFile(t, g, "1000", "mp4", "aac")
			}
			q := caps()
			q.ForceTranscode = level == 3
			token := resolve(t, g, "1000", q, level)
			path := ""
			if level == 3 {
				path = "index.m3u8"
			}
			if status := g.Read(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), token, path); status != 409 {
				t.Fatal(status)
			}
			start := time.Now()
			for {
				code := g.Prepare(token)
				if code == 200 {
					break
				}
				if code != 202 || time.Since(start) > 120*time.Second {
					t.Fatalf("unexpected prepare status %d", code)
				}
				time.Sleep(25 * time.Millisecond)
			}
			cold := time.Since(start)
			read := func(name string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				if status := g.Read(w, httptest.NewRequest("GET", "/", nil), token, name); status != 0 || w.Code != 200 || w.Body.Len() == 0 {
					t.Fatal(status, w.Code)
				}
				return w
			}
			w := read(path)
			if level == 3 {
				if !strings.Contains(w.Body.String(), "seg_00000.ts") || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatal("bad playlist")
				}
				read("seg_00000.ts")
			} else {
				req := httptest.NewRequest("GET", "/", nil)
				req.Header.Set("Range", "bytes=0-15")
				ranged := httptest.NewRecorder()
				if g.Read(ranged, req, token, "") != 0 || ranged.Code != 206 || ranged.Body.Len() != 16 {
					t.Fatal("range")
				}
			}
			g.wg.Wait()
			if level == 3 && !strings.Contains(read(path).Body.String(), "#EXT-X-ENDLIST") {
				t.Fatal("unfinished")
			}
			again := resolve(t, g, "1000", q, level)
			hit := time.Now()
			if g.Prepare(again) != 200 {
				t.Fatal("miss")
			}
			hot := time.Since(hit)
			if g.plans[token].job.asset != g.plans[again].job.asset {
				t.Fatal("cache not shared")
			}
			t.Logf("prepare level=%d cold=%s hot=%s full=%s", level, cold, hot, time.Since(start))
			if level == 2 {
				profileFile(t, g, "1001", "mp4", "aac")
				if err := os.WriteFile(filepath.Join(g.profileDir, "1001.hex"), []byte(strings.Repeat("0", 32)), 0600); err != nil {
					t.Fatal(err)
				}
				bad := resolve(t, g, "1001", q, 2)
				if g.Prepare(bad) != 202 {
					t.Fatal("rejection test not started")
				}
				g.wg.Wait()
				if g.Prepare(bad) != 422 || g.Prepare(bad) != 422 {
					t.Fatal("incorrect key accepted")
				}
			}
		})
	}
}
