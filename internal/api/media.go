package api

import (
	"hgweb/internal/media"
	"net/http"
)

func (s *Server) mediaRoutes(m *http.ServeMux) {
	m.HandleFunc("POST /api/episodes/{id}/resolve", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !numeric.MatchString(id) {
			fail(w, 400)
			return
		}
		var q media.Request
		if !read(w, r, &q) {
			return
		}
		out, status, e := s.media.Resolve(r.Context(), id, q)
		if e != nil {
			fail(w, upstreamStatus(e))
			return
		}
		if status != 200 {
			fail(w, status)
			return
		}
		ok(w, out)
	})
	m.HandleFunc("POST /api/playback/{id}/prepare", func(w http.ResponseWriter, r *http.Request) {
		status := s.media.Prepare(r.PathValue("id"))
		switch status {
		case 200:
			ok(w, object{"state": "ready"})
		case 202:
			send(w, 202, object{"data": object{"state": "pending"}})
		case 503, 422:
			reason := "processing_failed"
			if status == 422 {
				reason = "unsupported_input"
			}
			send(w, status, object{"state": "failed", "error": http.StatusText(status), "code": reason})
		default:
			fail(w, status)
		}
	})
	for _, path := range []string{"GET /api/stream/{id}", "GET /api/hls/{id}/{file}"} {
		m.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if code := s.media.Read(w, r, r.PathValue("id"), r.PathValue("file")); code != 0 {
				fail(w, code)
			}
		})
	}
	m.HandleFunc("GET /api/img", func(w http.ResponseWriter, r *http.Request) {
		if code := s.media.Image(w, r, r.URL.Query().Get("u")); code != 0 {
			fail(w, code)
		}
	})
}
