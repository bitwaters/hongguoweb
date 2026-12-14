package hongguo

import (
	"context"
	"errors"
	"github.com/beilunyang/openhongguo/sdk"
	"github.com/beilunyang/openhongguo/sdk/model"
	"hgweb/internal/config"
	"hgweb/internal/store"
	"log/slog"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

type Writer struct {
	mu              sync.Mutex
	pending         map[string]store.Card
	ids             chan string
	skipped, failed atomic.Uint64
	done            chan struct{}
}

func newWriter(size int) *Writer {
	return &Writer{pending: map[string]store.Card{}, ids: make(chan string, size), done: make(chan struct{})}
}
func (w *Writer) push(card store.Card) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if card.Size() > 32768 {
		w.skipped.Add(1)
		return
	}
	if _, exists := w.pending[card.ID]; !exists {
		select {
		case w.ids <- card.ID:
		default:
			w.skipped.Add(1)
			return
		}
	}
	w.pending[card.ID] = card
}
func (w *Writer) run(db *store.Store) {
	defer close(w.done)
	for id := range w.ids {
		w.mu.Lock()
		c := w.pending[id]
		delete(w.pending, id)
		w.mu.Unlock()
		if db.Put(c) != nil {
			w.failed.Add(1)
		}
	}
}

type Source struct {
	sdk    *sdk.Client
	cache  *Cache
	writer *Writer
}

func New(cfg config.Config, db *store.Store, c *sdk.Client) *Source {
	s := &Source{c, newCache(cfg), newWriter(cfg.Queue)}
	go s.writer.run(db)
	return s
}
func (s *Source) Close() { close(s.writer.ids); <-s.writer.done }
func (s *Source) Log() {
	n, b, p := s.cache.Stats()
	slog.Info("catalog", "entries", n, "bytes", b, "play_bytes", p, "queue", len(s.writer.ids), "skipped", s.writer.skipped.Load(), "db_failures", s.writer.failed.Load())
}

type Page struct {
	Items  []store.Card
	Cursor string
	More   bool
}
type Episode struct {
	ID       string  `json:"episode_id"`
	No       int     `json:"episode_no"`
	Title    string  `json:"title"`
	Duration float64 `json:"duration"`
	Playable bool    `json:"playable"`
}
type Detail struct {
	store.Card
	Episodes []Episode `json:"episodes"`
}

func cover(raw string) string {
	if raw == "" {
		return ""
	}
	return "/api/img?u=" + url.QueryEscape(raw)
}
func summary(v model.SeriesSummary) store.Card {
	return store.Card{ID: v.ID, Title: v.Title, Intro: v.Description, Cover: cover(v.CoverURL), Tags: v.Category, Count: v.EpisodeCount}
}
func (s *Source) Browse(ctx context.Context, tab, q, cursor string) (Page, error) {
	ttl := 15 * time.Minute
	if q != "" {
		ttl = 10 * time.Minute
	}
	key := url.Values{"tab": {tab}, "q": {q}, "cursor": {cursor}}.Encode()
	page, err := cached(ctx, s.cache, key, ttl, false, false, func(ctx context.Context) (Page, error) {
		var p Page
		if q != "" {
			res, e := s.sdk.Search(ctx, q, sdk.SearchOptions{Cursor: cursor, Tab: "剧集"})
			if e != nil {
				return p, e
			}
			for _, v := range res.Items {
				p.Items = append(p.Items, summary(v))
			}
			p.Cursor, p.More = res.Cursor, res.HasMore
		} else {
			res, e := s.sdk.ShortRank(ctx, sdk.ShortRankQuery{Content: tab, Cursor: cursor})
			if e != nil {
				return p, e
			}
			for _, v := range res.Items {
				if v.SeriesID != "" {
					p.Items = append(p.Items, store.Card{ID: v.SeriesID, Title: v.Title, Cover: cover(v.CoverURL), Count: v.EpisodeCount})
				}
			}
			p.Cursor, p.More = res.Cursor, res.HasMore
		}
		if p.More && (p.Cursor == "" || p.Cursor == cursor) {
			return Page{}, ErrStalled
		}
		return p, nil
	})
	if errors.Is(err, sdk.ErrEndOfList) {
		return Page{}, nil
	}
	if err == nil {
		for _, c := range page.Items {
			if c.ID != "" {
				s.writer.push(c)
			}
		}
	}
	return page, err
}
func (s *Source) Detail(ctx context.Context, id string) (Detail, error) {
	d, e := cached(ctx, s.cache, "detail:"+id, 30*time.Minute, false, false, func(ctx context.Context) (Detail, error) {
		list, err := s.sdk.GetSeriesBatch(ctx, []string{id})
		if err != nil {
			return Detail{}, err
		}
		if len(list) == 0 || list[0].Series == nil {
			return Detail{}, sdk.ErrContentUnavailable
		}
		out := Detail{Card: summary(list[0].Series.SeriesSummary), Episodes: []Episode{}}
		for _, v := range list[0].Episodes {
			out.Episodes = append(out.Episodes, Episode{v.ID, v.Number, v.Title, v.Duration.Seconds(), v.Playable})
		}
		return out, nil
	})
	if e == nil {
		s.writer.push(d.Card)
	}
	return d, e
}
func (s *Source) Playback(ctx context.Context, id string, refresh bool) (*model.Playback, error) {
	return cached(ctx, s.cache, "play:"+id, 2*time.Minute, true, refresh, func(ctx context.Context) (*model.Playback, error) {
		pb, e := s.sdk.ResolvePlayback(ctx, id, sdk.PlaybackOptions{})
		if errors.Is(e, sdk.ErrDRMProtected) && pb != nil {
			e = nil
		}
		return pb, e
	})
}
