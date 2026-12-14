package hongguo

import (
	"context"
	"encoding/json"
	"fmt"
	"hgweb/internal/config"
	"hgweb/internal/store"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mock func(string) (Page, error)

func (m mock) Browse(_ context.Context, _, _, cur string) (Page, error) { return m(cur) }
func items(start, n int) []store.Card {
	out := []store.Card{}
	for i := start; i < start+n; i++ {
		out = append(out, store.Card{ID: fmt.Sprint(i), Title: "春风吹又生"})
	}
	return out
}
func TestPages(t *testing.T) {
	db, e := store.Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	for _, v := range items(0, 30) {
		if e = db.Put(v); e != nil {
			t.Fatal(e)
		}
	}
	p := NewPages(config.Config{Sessions: 128, SessionKB: 128}, db, mock(func(cur string) (Page, error) {
		if cur == "" {
			return Page{items(20, 22), "one", true}, nil
		}
		return Page{items(40, 15), "", false}, nil
	}))
	next := ""
	seen := map[string]bool{}
	for round := 0; round < 4; round++ {
		page, e := p.Next(t.Context(), "", "春风", next)
		if e != nil {
			t.Fatal(e)
		}
		if round == 0 {
			db.Put(store.Card{ID: "new", Title: "春风"})
		} else {
			retry, e := p.Next(t.Context(), "", "春风", next)
			if e != nil || string(page) != string(retry) {
				t.Fatal("replay")
			}
			if _, e = p.Next(t.Context(), "", "其他", next); e != ErrQuery {
				t.Fatal(e)
			}
		}
		var res struct {
			Items []store.Card
			Next  *string `json:"nextCursor"`
		}
		if e = json.Unmarshal(page, &res); e != nil {
			t.Fatal(e)
		}
		for _, c := range res.Items {
			if seen[c.ID] || c.ID == "new" {
				t.Fatal(c)
			}
			seen[c.ID] = true
		}
		if res.Next == nil {
			break
		}
		next = *res.Next
	}
	if len(seen) != 55 {
		t.Fatal(len(seen))
	}
	for _, s := range p.sessions {
		s.expires = time.Now().Add(-time.Second)
	}
	if _, e = p.Next(t.Context(), "", "春风", next); e != ErrGone {
		t.Fatal(e)
	}
}
func TestLimits(t *testing.T) {
	cfg := config.Config{Sessions: 128, SessionKB: 128, MemoryMB: 64, PlayMB: 16, Entries: 2048, API: 8}
	p := NewPages(cfg, nil, mock(func(cur string) (Page, error) {
		if cur == "B" {
			return Page{items(0, 1000), "", false}, nil
		}
		if cur == "A" {
			return Page{items(20, 20), "B", true}, nil
		}
		return Page{items(0, 20), "A", true}, nil
	}))
	var page struct {
		Next string `json:"nextCursor"`
	}
	for i := 0; i < 128; i++ {
		b, e := p.Next(t.Context(), "all", "", "")
		if e != nil {
			t.Fatal(e)
		}
		json.Unmarshal(b, &page)
	}
	if _, e := p.Next(t.Context(), "all", "", ""); e != ErrBusy {
		t.Fatal(e)
	}
	prev := page.Next
	b, e := p.Next(t.Context(), "all", "", prev)
	if e != nil {
		t.Fatal(e)
	}
	json.Unmarshal(b, &page)
	if _, e = p.Next(t.Context(), "all", "", page.Next); e != ErrLimit {
		t.Fatal(e)
	}
	if replay, e := p.Next(t.Context(), "all", "", prev); e != nil || string(replay) != string(b) {
		t.Fatal(e)
	}
	w := newWriter(256)
	for _, card := range items(0, 257) {
		w.push(card)
	}
	w.push(store.Card{ID: "0", Title: "changed"})
	if len(w.ids) != 256 || w.skipped.Load() != 1 || w.pending["0"].Title != "changed" {
		t.Fatal("writer queue")
	}
	c := newCache(cfg)
	for i := 0; i < 2100; i++ {
		c.put(fmt.Sprint(i), []byte("x"), time.Minute, false)
	}
	if len(c.entries) != 2048 || c.get("0") != nil {
		t.Fatal("LRU")
	}
	chunk := make([]byte, 1<<20)
	for i := 0; i < 100; i++ {
		c.put(fmt.Sprint(i), chunk, time.Minute, i >= 70)
	}
	if c.bytes > 64<<20 || c.playBytes > 16<<20 || c.playBytes == 0 {
		t.Fatal("capacity")
	}
}
func TestConcurrency(t *testing.T) {
	c := newCache(config.Config{MemoryMB: 64, PlayMB: 16, Entries: 2048, API: 8})
	var count atomic.Int32
	barrier := make(chan bool)
	var wg sync.WaitGroup
	entered := make(chan int, 16)
	work := func(ctx context.Context) (int, error) { count.Add(1); entered <- 1; <-barrier; return 5, nil }
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, e := cached(t.Context(), c, fmt.Sprint(i%8), time.Minute, false, false, work)
			if n != 5 || e != nil {
				t.Error(n, e)
			}
		}()
	}
	for i := 0; i < 8; i++ {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("stalled")
		}
	}
	if _, e := cached(t.Context(), c, "extra", time.Minute, false, false, work); e != ErrBusy {
		t.Fatal(e)
	}
	close(barrier)
	wg.Wait()
	if count.Load() != 8 {
		t.Fatal(count.Load())
	}
}

func TestDiscardedCandidatesReleaseBudget(t *testing.T) {
	rows := items(0, 20)
	for i := range rows {
		rows[i].Intro = strings.Repeat("x", 1600)
	}
	p := NewPages(config.Config{Sessions: 1, SessionKB: 128}, nil, mock(func(cur string) (Page, error) {
		switch cur {
		case "":
			return Page{rows, "one", true}, nil
		case "one":
			return Page{rows, "two", true}, nil
		}
		out := append([]store.Card(nil), rows...)
		for i := range out {
			out[i].ID = "next" + out[i].ID
		}
		return Page{out, "", false}, nil
	}))
	var page struct {
		Next  string `json:"nextCursor"`
		Items []store.Card
	}
	first, err := p.Next(t.Context(), "all", "", "")
	if err != nil || json.Unmarshal(first, &page) != nil || page.Next == "" {
		t.Fatal("first page", err)
	}
	second, err := p.Next(t.Context(), "all", "", page.Next)
	if err != nil || json.Unmarshal(second, &page) != nil || len(page.Items) != 20 || page.Items[0].ID != "next0" {
		t.Fatal("second page", err)
	}
}

func TestWriterRetryAndCacheExpiry(t *testing.T) {
	db, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := newWriter(1)
	w.push(store.Card{ID: "a", Title: "first"})
	w.push(store.Card{ID: "a", Title: "latest"})
	w.push(store.Card{ID: "b", Title: "later"})
	go w.run(db)
	deadline := time.Now().Add(2 * time.Second)
	for len(w.ids) > 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	w.push(store.Card{ID: "b", Title: "later"})
	close(w.ids)
	<-w.done
	if w.skipped.Load() != 1 || w.failed.Load() != 0 {
		t.Fatal("write queue counters")
	}
	for id, title := range map[string]string{"a": "latest", "b": "later"} {
		card, e := db.Card(t.Context(), id)
		if e != nil || card.Title != title {
			t.Fatal("missing update", id, e)
		}
	}
	c := newCache(config.Config{Entries: 2, MemoryMB: 1, PlayMB: 1})
	c.put("x", []byte("stale"), -time.Second, true)
	if c.get("x") != nil || c.playBytes != 0 || c.bytes != 0 {
		t.Fatal("expired metadata retained")
	}
}
