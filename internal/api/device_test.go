package api

import (
	"encoding/json"
	"fmt"
	"hgweb/internal/config"
	"hgweb/internal/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("PUBLIC_ORIGIN", "https://watch.test")
	t.Setenv("DEV_INSECURE_COOKIE", "false")
	cfg, e := config.Load()
	if e != nil {
		t.Fatal(e)
	}
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	return &Server{db: db, cfg: cfg}
}
func TestLibrary(t *testing.T) {
	app := testServer(t)
	h := app.Handler()
	origin := "https://watch.test:443"
	var cookie *http.Cookie
	call := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(body))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		req.Header.Set("Origin", origin)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %d %s", path, w.Code, w.Body)
		}
		return w
	}
	call("GET", "history", "", 401)
	for _, bad := range []string{"", "null", "https://watch.test:8443", "https://evil.com"} {
		origin = bad
		call("POST", "device", "", 403)
	}
	origin = "https://watch.test:443"
	init := func() *http.Cookie { return call("POST", "device", "", 200).Result().Cookies()[0] }
	a := init()
	b := init()
	if !a.Secure || !a.HttpOnly || a.SameSite != http.SameSiteLaxMode || a.Domain != "" || a.Name != "__Host-hgweb_device" {
		t.Fatal("cookie")
	}
	cookie = &http.Cookie{Name: a.Name, Value: a.Value + "x"}
	call("GET", "history", "", 401)
	cookie = a
	if !strings.Contains(call("POST", "device", "", 200).Body.String(), "false") {
		t.Fatal("identity not reused")
	}
	activate := func(ep, prev string, status int) string {
		w := call("POST", "history/session", fmt.Sprintf(`{"seriesId":"1","episodeId":"%s","previousSessionId":"%s"}`, ep, prev), status)
		var data struct{ Data struct{ SessionID string } }
		json.Unmarshal(w.Body.Bytes(), &data)
		return data.Data.SessionID
	}
	progress := func(ep, sid string, seq, pos, status int) string {
		return call("POST", "history", fmt.Sprintf(`{"seriesId":"1","episodeId":"%s","sessionId":"%s","sequence":%d,"positionSec":%d}`, ep, sid, seq, pos), status).Body.String()
	}
	empty := func(path string) {
		t.Helper()
		if !strings.Contains(call("GET", path, "", 200).Body.String(), "[]") {
			t.Fatal(path)
		}
	}
	one := activate("A", "", 200)
	empty("history")
	progress("A", one, 1, 92, 200)
	if !strings.Contains(progress("A", one, 1, 1, 200), "false") {
		t.Fatal("duplicate accepted")
	}
	progress("A", one, 2, 30, 200)
	two := activate("B", one, 200)
	activate("A", one, 409)
	progress("A", one, 3, 60, 409)
	if !strings.Contains(call("GET", "history", "", 200).Body.String(), `"positionSec":30`) {
		t.Fatal("lost saved position")
	}
	progress("B", two, 1, 7, 200)
	call("POST", "favorites", `{"seriesId":"1"}`, 200)
	cookie = b
	empty("history")
	empty("favorites")
	cookie = a
	call("DELETE", "history/1", "", 200)
	progress("B", two, 2, 10, 409)
	empty("history")
	call("DELETE", "favorites/1", "", 200)
	empty("favorites")
}
func TestDev(t *testing.T) {
	t.Setenv("PUBLIC_ORIGIN", "http://192.168.0.1:1234")
	t.Setenv("DEV_INSECURE_COOKIE", "true")
	cfg, e := config.Load()
	if e != nil {
		t.Fatal(e)
	}
	app := testServer(t)
	app.cfg = cfg
	req := httptest.NewRequest("POST", "/api/device", nil)
	req.Header.Set("Origin", cfg.Origin)
	w := httptest.NewRecorder()
	app.Handler().ServeHTTP(w, req)
	c := w.Result().Cookies()[0]
	if c.Secure || c.Name != "hgweb_device" || !c.HttpOnly {
		t.Fatal("bad dev cookie")
	}
	if config.Origin("http://example.com", true) != "" || config.Origin(cfg.Origin, false) != "" {
		t.Fatal("invalid dev origin accepted")
	}
}
