package hongguo

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
	"hgweb/internal/config"
)

var ErrBusy = errors.New("upstream busy")
var ErrLimit = errors.New("session limit")
var ErrStalled = errors.New("stalled upstream")

type entry struct {
	key   string
	body  []byte
	until time.Time
	play  bool
	size  int
}
type Cache struct {
	mu               sync.Mutex
	cfg              config.Config
	entries          map[string]*list.Element
	recent           list.List
	bytes, playBytes int
	flight           singleflight.Group
	slots            chan struct{}
}

func newCache(cfg config.Config) *Cache {
	return &Cache{cfg: cfg, entries: make(map[string]*list.Element), slots: make(chan struct{}, cfg.API)}
}
func (c *Cache) remove(el *list.Element) {
	v := c.recent.Remove(el).(entry)
	delete(c.entries, v.key)
	c.bytes -= v.size
	if v.play {
		c.playBytes -= v.size
	}
}
func (c *Cache) get(key string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	el := c.entries[key]
	if el == nil {
		return nil
	}
	v := el.Value.(entry)
	if time.Now().After(v.until) {
		c.remove(el)
		return nil
	}
	c.recent.MoveToFront(el)
	return v.body
}
func (c *Cache) put(key string, body []byte, ttl time.Duration, play bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	size := len(key) + cap(body) + 256
	maxBytes, sub := c.cfg.MemoryMB<<20, c.cfg.PlayMB<<20
	if old := c.entries[key]; old != nil {
		c.remove(old)
	}
	if size > maxBytes || play && size > sub {
		return
	}
	for _, el := range c.entries {
		if now.After(el.Value.(entry).until) {
			c.remove(el)
		}
	}
	if play {
		for el := c.recent.Back(); c.playBytes+size > sub; {
			prev := el.Prev()
			if el.Value.(entry).play {
				c.remove(el)
			}
			el = prev
		}
		c.playBytes += size
	}
	for len(c.entries) >= c.cfg.Entries || c.bytes+size > maxBytes {
		c.remove(c.recent.Back())
	}
	c.entries[key] = c.recent.PushFront(entry{key, body, now.Add(ttl), play, size})
	c.bytes += size
}
func (c *Cache) Stats() (int, int, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.bytes, c.playBytes
}
func cached[T any](ctx context.Context, c *Cache, key string, ttl time.Duration, play, refresh bool, fetch func(context.Context) (T, error)) (T, error) {
	var result T
	if !refresh {
		if b := c.get(key); b != nil {
			err := json.Unmarshal(b, &result)
			return result, err
		}
	}
	pending := c.flight.DoChan(key, func() (any, error) {
		if !refresh {
			if b := c.get(key); b != nil {
				return b, nil
			}
		}
		select {
		case c.slots <- struct{}{}:
			defer func() { <-c.slots }()
		default:
			return nil, ErrBusy
		}
		// One cancelled viewer must not cancel a request shared by others.
		timed, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		start := time.Now()
		value, err := fetch(timed)
		slog.Info("upstream", "success", err == nil, "elapsed_ms", time.Since(start).Milliseconds())
		if err != nil {
			return nil, err
		}
		b, err := json.Marshal(value)
		if err == nil {
			c.put(key, b, ttl, play)
		}
		return b, err
	})
	select {
	case <-ctx.Done():
		return result, ctx.Err()
	case res := <-pending:
		if res.Err != nil {
			return result, res.Err
		}
		err := json.Unmarshal(res.Val.([]byte), &result)
		return result, err
	}
}
