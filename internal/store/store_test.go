package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStartup(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Exec("INSERT INTO series_cache(series_id,title) VALUES('001','春风吹又生')"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err = s.QueryRow("SELECT count(*) FROM series_cache").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if _, err = s.Exec("DROP TRIGGER series_cache_fts_insert"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err = Open(dir); err == nil {
		t.Fatal("missing trigger accepted")
	}
}
func TestPair(t *testing.T) {
	for _, mode := range []string{"absent", "damaged", "mismatch", "orphan"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			s, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			k := filepath.Join(dir, "device.key")
			switch mode {
			case "absent":
				err = os.Remove(k)
			case "damaged":
				err = os.WriteFile(k, []byte("x"), 0600)
			case "mismatch":
				err = os.WriteFile(k, make([]byte, 32), 0600)
			case "orphan":
				err = os.Remove(filepath.Join(dir, "hgweb.db"))
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = Open(dir); err == nil {
				t.Fatal("unsafe initialization")
			}
			if mode == "absent" {
				if _, e := os.Stat(k); !os.IsNotExist(e) {
					t.Fatal("key replaced")
				}
			}
		})
	}
}

func TestLiterals(t *testing.T) {
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	for _, word := range []string{"%", "_", "!", "花-开", "五十里", "春天", `花"开`, "NOT"} {
		if e = s.Put(Card{ID: "1", Title: "剧" + word}); e != nil {
			t.Fatal(e)
		}
		if e = s.Put(Card{ID: "2", Title: "空白测试"}); e != nil {
			t.Fatal(e)
		}
		found := ""
		find := func() {
			found = ""
			if e = s.Search(t.Context(), word, func(id string) error { found += id; return nil }); e != nil {
				t.Fatal(e)
			}
		}
		find()
		if found != "1" {
			t.Fatalf("%s found %s", word, found)
		}
		if e = s.Put(Card{ID: "1", Title: "新名字"}); e != nil {
			t.Fatal(e)
		}
		find()
		if found != "" {
			t.Fatal("stale", word)
		}
	}
	if _, err := s.Exec("DELETE FROM series_cache"); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.QueryRow("SELECT count(*) FROM series_fts").Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
}
