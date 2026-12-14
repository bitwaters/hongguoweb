package hongguo

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"hgweb/internal/config"
	"hgweb/internal/store"
	"strings"
	"sync"
	"time"
)

var ErrGone = errors.New("expired cursor")
var ErrQuery = errors.New("cursor query mismatch")

type Browser interface {
	Browse(context.Context, string, string, string) (Page, error)
}
type Pages struct {
	mu       sync.Mutex
	sessions map[string]*session
	cfg      config.Config
	db       *store.Store
	src      Browser
}
type position struct {
	localIndex int
	online     []store.Card
	cursor     string
	done       bool
}
type session struct {
	mu           sync.Mutex
	expires      time.Time
	tab, q, next string
	pos          position
	local        []string
	replay       map[string]json.RawMessage
	seen         map[string]bool
	retained     int
}

func NewPages(cfg config.Config, db *store.Store, src Browser) *Pages {
	return &Pages{sessions: map[string]*session{}, cfg: cfg, db: db, src: src}
}
func (p *Pages) cleanup(now time.Time) {
	for id, s := range p.sessions {
		if !s.expires.After(now) {
			delete(p.sessions, id)
		}
	}
}
func (p *Pages) Sweep() { p.mu.Lock(); defer p.mu.Unlock(); p.cleanup(time.Now()) }
func (p *Pages) Next(ctx context.Context, tab, q, token string) (json.RawMessage, error) {
	p.mu.Lock()
	now := time.Now()
	p.cleanup(now)
	id, _, _ := strings.Cut(token, ".")
	s := p.sessions[id]
	first := token == ""
	if first {
		if len(p.sessions) >= p.cfg.Sessions {
			p.mu.Unlock()
			return nil, ErrBusy
		}
		id = store.ID()
		s = &session{tab: tab, q: q, expires: now.Add(10 * time.Minute), seen: map[string]bool{}, replay: map[string]json.RawMessage{}, retained: 512 + len(tab) + len(q)}
		p.sessions[id] = s
	}
	p.mu.Unlock()
	if s == nil {
		return nil, ErrGone
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tab != tab || s.q != q {
		return nil, ErrQuery
	}
	if b, ok := s.replay[token]; ok {
		return b, nil
	}
	if !first && s.next != token {
		return nil, ErrGone
	}
	budget := p.cfg.SessionKB << 10
	if first {
		defer func() {
			if s.next == "" {
				p.mu.Lock()
				delete(p.sessions, id)
				p.mu.Unlock()
			}
		}()
		if q != "" {
			e := p.db.Search(ctx, q, func(key string) error {
				s.retained += len(key) + 40
				if s.retained > budget {
					return ErrLimit
				}
				s.local = append(s.local, key)
				return nil
			})
			if e != nil {
				return nil, e
			}
		}
	}
	// Stage one page without mutating the committed position. A failed fetch
	// must not advance either source or consume any IDs.
	pos := s.pos
	used := s.retained + len(pos.cursor) + 512
	for _, c := range pos.online {
		used += c.Size()
	}
	batch := []store.Card{}
	added := map[string]bool{}
	accept := func(c store.Card) error {
		if c.ID == "" || s.seen[c.ID] || added[c.ID] {
			return nil
		}
		used += c.Size() + len(c.ID) + 96
		if used > budget {
			return ErrLimit
		}
		added[c.ID] = true
		batch = append(batch, c)
		return nil
	}
	local := func(n int) error {
		for len(batch) < n && pos.localIndex < len(s.local) {
			key := s.local[pos.localIndex]
			pos.localIndex++
			if s.seen[key] || added[key] {
				continue
			}
			c, e := p.db.Card(ctx, key)
			if errors.Is(e, sql.ErrNoRows) {
				continue
			}
			if e != nil {
				return e
			}
			if e = accept(c); e != nil {
				return e
			}
		}
		return nil
	}
	if err := local(5); err != nil {
		return nil, err
	}
	// The previous cursor state stays live until commit. Charge only the
	// current upstream page in addition to that snapshot and the staged batch.
	staged := 0
	for requests := 0; len(batch) < 20; {
		if len(pos.online) == 0 {
			if pos.done || requests >= 2 {
				break
			}
			page, e := p.src.Browse(ctx, tab, q, pos.cursor)
			if e != nil {
				return nil, e
			}
			requests++
			if page.More && (page.Cursor == "" || page.Cursor == pos.cursor) {
				return nil, ErrStalled
			}
			used -= staged
			staged = len(page.Cursor)
			used += staged
			for _, c := range page.Items {
				staged += c.Size()
				used += c.Size()
				if used > budget {
					return nil, ErrLimit
				}
			}
			pos.cursor, pos.done, pos.online = page.Cursor, !page.More, page.Items
			continue
		}
		c := pos.online[0]
		pos.online = pos.online[1:]
		if err := accept(c); err != nil {
			return nil, err
		}
	}
	if pos.done {
		if err := local(20); err != nil {
			return nil, err
		}
	}
	for pos.localIndex < len(s.local) && (s.seen[s.local[pos.localIndex]] || added[s.local[pos.localIndex]]) {
		pos.localIndex++
	}
	for len(pos.online) > 0 && (s.seen[pos.online[0].ID] || added[pos.online[0].ID]) {
		pos.online = pos.online[1:]
	}
	var next any
	if !pos.done || len(pos.online) > 0 || pos.localIndex < len(s.local) {
		next = id + "." + store.ID()
	}
	b, e := json.Marshal(map[string]any{"items": batch, "nextCursor": next})
	if e != nil {
		return nil, e
	}
	if used+cap(b)+len(token) > budget {
		return nil, ErrLimit
	}
	pos.online = append([]store.Card(nil), pos.online...)
	s.pos = pos
	s.next, _ = next.(string)
	for key := range added {
		s.seen[key] = true
		s.retained += len(key) + 96
	}
	if !first {
		s.replay[token] = b
		s.retained += cap(b) + len(token) + 96
	}
	return b, nil
}
