package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync/atomic"

	"hgweb/internal/config"
	"hgweb/internal/hongguo"
	"hgweb/internal/media"
	"hgweb/internal/store"
)

type Server struct {
	media                 *media.Gateway
	source                *hongguo.Source
	pages                 *hongguo.Pages
	cfg                   config.Config
	db                    *store.Store
	requests, writeErrors atomic.Uint64
}
type object = map[string]any

func send(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if status == 429 || status == 202 {
		w.Header().Set("Retry-After", "2")
	}
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}
func ok(w http.ResponseWriter, v any) { send(w, 200, object{"data": v}) }
func fail(w http.ResponseWriter, status int) {
	send(w, status, object{"error": http.StatusText(status)})
}
func read(w http.ResponseWriter, r *http.Request, dst any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || !errors.Is(dec.Decode(&struct{}{}), io.EOF) {
		fail(w, 400)
		return false
	}
	return true
}
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) { send(w, 200, object{"status": "ok"}) })
	s.deviceRoutes(mux)
	s.catalogRoutes(mux)
	if s.media != nil {
		s.mediaRoutes(mux)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	})
}
