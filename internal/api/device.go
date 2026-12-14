package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"hgweb/internal/config"
	"hgweb/internal/store"
)

func (s *Server) sign(body string) string {
	mac := hmac.New(sha256.New, s.db.Key)
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}
func (s *Server) identity(r *http.Request, name string) string {
	c, e := r.Cookie(name)
	if e != nil {
		return ""
	}
	p := strings.Split(c.Value, ".")
	if len(p) != 3 || len(p[0]) != 40 {
		return ""
	}
	exp, e := strconv.ParseInt(p[1], 10, 64)
	if e != nil || exp <= time.Now().Unix() || !hmac.Equal([]byte(p[2]), []byte(s.sign(name+"."+p[0]+"."+p[1]))) {
		return ""
	}
	return p[0]
}

type deviceHandler func(http.ResponseWriter, *http.Request, string) error

func (s *Server) deviceRoutes(m *http.ServeMux) {
	name := "__Host-hgweb_device"
	if s.cfg.Dev {
		name = "hgweb_device"
	}
	route := func(pattern string, h deviceHandler) {
		m.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" && r.Method != "HEAD" && (len(r.Header.Values("Origin")) != 1 || config.Origin(r.Header.Get("Origin"), s.cfg.Dev) != s.cfg.Origin) {
				fail(w, 403)
				return
			}
			id := s.identity(r, name)
			if id == "" && h != nil {
				fail(w, 401)
				return
			}
			if h == nil {
				if id == "" {
					exp := time.Now().Add(365 * 24 * time.Hour)
					body := store.ID() + "." + strconv.FormatInt(exp.Unix(), 10)
					http.SetCookie(w, &http.Cookie{Name: name, Value: body + "." + s.sign(name+"."+body), Path: "/", Expires: exp, HttpOnly: true, Secure: !s.cfg.Dev, SameSite: http.SameSiteLaxMode})
				}
				ok(w, object{"created": id == ""})
				return
			}
			if e := h(w, r, id); e != nil {
				s.writeErrors.Add(1)
				fail(w, 503)
			}
		})
	}
	route("POST /api/device", nil)
	route("POST /api/history/session", s.activate)
	route("POST /api/history", s.progress)
	route("POST /api/favorites", s.favorite)
	for path, table := range map[string]string{"history": "watch_history", "favorites": "favorites"} {
		route("GET /api/"+path, s.listLibrary)
		route("DELETE /api/"+path+"/{id}", func(w http.ResponseWriter, r *http.Request, id string) error {
			if _, e := s.db.ExecContext(r.Context(), "DELETE FROM "+table+" WHERE device_id=? AND series_id=?", id, r.PathValue("id")); e != nil {
				return e
			}
			ok(w, object{"deleted": true})
			return nil
		})
	}
}

type record struct {
	SeriesID string  `json:"seriesId"`
	Title    string  `json:"seriesTitle"`
	Cover    string  `json:"coverUrl"`
	Episode  string  `json:"episodeId,omitempty"`
	No       int     `json:"episodeNo,omitempty"`
	Position float64 `json:"positionSec"`
	Duration float64 `json:"durationSec"`
	Session  string  `json:"sessionId,omitempty"`
	Seq      int64   `json:"sequence,omitempty"`
	Latest   int     `json:"latestEpisodeNo,omitempty"`
}

func (s *Server) activate(w http.ResponseWriter, r *http.Request, id string) error {
	var v struct{ SeriesID, EpisodeID, PreviousSessionID string }
	if !read(w, r, &v) {
		return nil
	}
	if v.SeriesID == "" || v.EpisodeID == "" {
		fail(w, 400)
		return nil
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var current string
	e = tx.QueryRow("SELECT active_session_id FROM watch_history WHERE device_id=? AND series_id=?", id, v.SeriesID).Scan(&current)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if current != v.PreviousSessionID {
		var actual any
		if current != "" {
			actual = current
		}
		send(w, 409, object{"error": "session conflict", "currentSessionId": actual})
		return nil
	}
	next := store.ID()
	_, e = tx.Exec(`INSERT INTO watch_history(device_id,series_id,active_session_id,active_episode_id) VALUES(?,?,?,?)
 ON CONFLICT(device_id,series_id) DO UPDATE SET active_session_id=excluded.active_session_id,active_episode_id=excluded.active_episode_id,last_progress_seq=0`, id, v.SeriesID, next, v.EpisodeID)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	ok(w, object{"sessionId": next})
	return nil
}

func (s *Server) progress(w http.ResponseWriter, r *http.Request, id string) error {
	var v record
	if !read(w, r, &v) {
		return nil
	}
	if v.SeriesID == "" || v.Episode == "" || v.Session == "" || v.Seq < 1 || v.Position < 0 || v.Duration < 0 || v.No < 0 {
		fail(w, 400)
		return nil
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var seq int64
	e = tx.QueryRow("SELECT last_progress_seq FROM watch_history WHERE device_id=? AND series_id=? AND active_episode_id=? AND active_session_id=?", id, v.SeriesID, v.Episode, v.Session).Scan(&seq)
	if errors.Is(e, sql.ErrNoRows) {
		fail(w, 409)
		return nil
	}
	if e != nil {
		return e
	}
	if seq >= v.Seq {
		ok(w, object{"applied": false})
		return nil
	}
	_, e = tx.Exec(`UPDATE watch_history SET series_title=?,cover_url=?,episode_id=?,episode_no=?,position_sec=?,duration_sec=?,updated_at=?,last_progress_seq=? WHERE device_id=? AND series_id=?`, v.Title, v.Cover, v.Episode, v.No, v.Position, v.Duration, time.Now().UnixMilli(), v.Seq, id, v.SeriesID)
	if e != nil {
		return e
	}
	if e = tx.Commit(); e != nil {
		return e
	}
	ok(w, object{"applied": true})
	return nil
}
func (s *Server) favorite(w http.ResponseWriter, r *http.Request, id string) error {
	var v record
	if !read(w, r, &v) {
		return nil
	}
	if v.SeriesID == "" || v.Latest < 0 {
		fail(w, 400)
		return nil
	}
	_, e := s.db.ExecContext(r.Context(), `INSERT INTO favorites(device_id,series_id,series_title,cover_url,latest_episode_no,created_at) VALUES(?,?,?,?,?,?)
 ON CONFLICT(device_id,series_id) DO UPDATE SET series_title=excluded.series_title,cover_url=excluded.cover_url,latest_episode_no=excluded.latest_episode_no`, id, v.SeriesID, v.Title, v.Cover, v.Latest, time.Now().UnixMilli())
	if e != nil {
		return e
	}
	ok(w, object{"saved": true})
	return nil
}
func (s *Server) listLibrary(w http.ResponseWriter, r *http.Request, id string) error {
	history := r.URL.Path == "/api/history"
	query := "SELECT series_id,series_title,cover_url,latest_episode_no FROM favorites WHERE device_id=? ORDER BY created_at DESC,series_id"
	args := []any{id}
	if history {
		limit := 100
		if raw := r.URL.Query().Get("limit"); raw != "" {
			n, e := strconv.Atoi(raw)
			if e != nil || n <= 0 || n > 500 {
				fail(w, 400)
				return nil
			}
			limit = n
		}
		query = "SELECT series_id,series_title,cover_url,episode_id,episode_no,position_sec,duration_sec FROM watch_history WHERE device_id=? AND updated_at IS NOT NULL ORDER BY updated_at DESC,series_id LIMIT ?"
		args = append(args, limit)
	}
	rows, e := s.db.QueryContext(r.Context(), query, args...)
	if e != nil {
		return e
	}
	defer rows.Close()
	list := []record{}
	for rows.Next() {
		var v record
		dest := []any{&v.SeriesID, &v.Title, &v.Cover}
		if history {
			dest = append(dest, &v.Episode, &v.No, &v.Position, &v.Duration)
		} else {
			dest = append(dest, &v.Latest)
		}
		if e = rows.Scan(dest...); e != nil {
			return e
		}
		list = append(list, v)
	}
	if e = rows.Err(); e != nil {
		return e
	}
	rows.Close()
	ok(w, list)
	return nil
}
