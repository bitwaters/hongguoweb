package api

import (
	"errors"
	"github.com/beilunyang/openhongguo/sdk"
	"hgweb/internal/hongguo"
	"net/http"
	"regexp"
	"strings"
)

var numeric = regexp.MustCompile("^[0-9]{4,25}$")

func upstreamStatus(e error) int {
	switch {
	case errors.Is(e, hongguo.ErrBusy), errors.Is(e, sdk.ErrRateLimited):
		return 429
	case errors.Is(e, hongguo.ErrLimit):
		return 422
	case errors.Is(e, hongguo.ErrGone):
		return 410
	case errors.Is(e, hongguo.ErrQuery):
		return 400
	case errors.Is(e, sdk.ErrContentUnavailable):
		return 404
	case errors.Is(e, sdk.ErrAuthenticationRequired), errors.Is(e, sdk.ErrChallengeRequired):
		return 403
	case errors.Is(e, sdk.ErrSignerUnavailable), errors.Is(e, hongguo.ErrStalled):
		return 503
	default:
		return 502
	}
}
func (s *Server) catalogRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/series/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !numeric.MatchString(id) {
			fail(w, 400)
			return
		}
		result, e := s.source.Detail(r.Context(), id)
		if e != nil {
			fail(w, upstreamStatus(e))
			return
		}
		ok(w, result)
	})
	for _, path := range []string{"catalog", "search"} {
		m.HandleFunc("GET /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			query := r.URL.Query()
			var tab, q string
			if path == "catalog" {
				tab = strings.ToLower(strings.TrimSpace(query.Get("tab")))
				switch tab {
				case "", "hot":
					tab = "all"
				case "all", "human", "comic_series_rank", "ai_playlet", "series_album":
				default:
					fail(w, 400)
					return
				}
			} else {
				q = strings.TrimSpace(query.Get("q"))
				if q == "" || len(q) > 256 || strings.ContainsRune(q, 0) {
					fail(w, 400)
					return
				}
			}
			data, e := s.pages.Next(r.Context(), tab, q, query.Get("cursor"))
			if e != nil {
				fail(w, upstreamStatus(e))
				return
			}
			ok(w, data)
		})
	}
}
