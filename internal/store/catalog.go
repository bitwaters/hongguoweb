package store

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

type Card struct {
	ID    string `json:"series_id"`
	Title string `json:"title"`
	Cover string `json:"cover_url"`
	Intro string `json:"intro,omitempty"`
	Tags  string `json:"tags,omitempty"`
	Count int    `json:"episode_count"`
}

func (c Card) Size() int {
	return 160 + len(c.ID) + len(c.Title) + len(c.Cover) + len(c.Intro) + len(c.Tags)
}
func (s *Store) Put(c Card) error {
	_, err := s.Exec(`INSERT INTO series_cache(series_id,title,cover_url,intro,tags,episode_count,updated_at) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(series_id) DO UPDATE SET title=excluded.title,cover_url=coalesce(nullif(excluded.cover_url,''),cover_url),
 intro=coalesce(nullif(excluded.intro,''),intro),tags=coalesce(nullif(excluded.tags,''),tags),
 episode_count=max(excluded.episode_count,coalesce(episode_count,0)),updated_at=excluded.updated_at`, c.ID, c.Title, c.Cover, c.Intro, c.Tags, c.Count, time.Now().UnixMilli())
	return err
}
func (s *Store) Search(ctx context.Context, q string, visit func(string) error) error {
	query := `SELECT c.series_id FROM series_cache c JOIN series_fts ON series_fts.rowid=c.id WHERE series_fts MATCH ?`
	args := []any{`"` + strings.ReplaceAll(q, `"`, `""`) + `"`}
	if utf8.RuneCountInString(q) < 3 {
		query = `SELECT series_id FROM series_cache c WHERE title LIKE ? ESCAPE '!' OR intro LIKE ? ESCAPE '!' OR tags LIKE ? ESCAPE '!'`
		short := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(q) + "%"
		args = []any{short, short, short}
	}
	rows, e := s.QueryContext(ctx, query+" ORDER BY updated_at DESC,c.series_id ASC", args...)
	if e != nil {
		return e
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if e = rows.Scan(&id); e != nil {
			return e
		}
		if e = visit(id); e != nil {
			return e
		}
	}
	return rows.Err()
}
func (s *Store) Card(ctx context.Context, id string) (c Card, err error) {
	err = s.QueryRowContext(ctx, "SELECT series_id,title,coalesce(cover_url,''),coalesce(intro,''),coalesce(tags,''),coalesce(episode_count,0) FROM series_cache WHERE series_id=?", id).Scan(&c.ID, &c.Title, &c.Cover, &c.Intro, &c.Tags, &c.Count)
	return
}
