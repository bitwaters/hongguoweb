// Package store owns the single-instance SQLite database and its device identity.
package store

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

type Store struct {
	*sql.DB
	Key []byte
}

func ID() string {
	var buf [20]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func newKey(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	key := make([]byte, 32)
	rand.Read(key)
	if _, err = f.Write(key); err != nil {
		return nil, err
	}
	return key, f.Sync()
}

const settings = "&_pragma=trusted_schema(OFF)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate"

func existing(dsn, keyPath string) ([]byte, error) {
	st, err := os.Lstat(keyPath)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() != 32 || st.Mode().Perm()&0077 != 0 {
		return nil, errors.New("invalid key size, type or permissions")
	}
	key, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn+"ro"+settings)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var stored []byte
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version != 1 {
		return nil, fmt.Errorf("unsupported schema %d", version)
	}
	if err = db.QueryRow("SELECT device_key_sha256 FROM app_meta WHERE singleton=1").Scan(&stored); err != nil {
		return nil, err
	}
	digest := sha256.Sum256(key)
	if !bytes.Equal(stored, digest[:]) {
		return nil, errors.New("device key mismatch")
	}
	return key, nil
}

func Open(dir string) (*Store, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, "device.key")
	path := filepath.Join(dir, "hgweb.db")
	u := url.URL{Scheme: "file", Path: path}
	dsn := u.String() + "?mode="
	fresh := len(entries) == 0
	var key []byte
	if fresh {
		key, err = newKey(keyPath)
	} else {
		st, e := os.Lstat(path)
		if e != nil {
			return nil, e
		}
		if !st.Mode().IsRegular() || st.Size() == 0 {
			return nil, fmt.Errorf("invalid database %s", path)
		}
		key, err = existing(dsn, keyPath)
	}
	if err != nil {
		return nil, fmt.Errorf("check %s and %s, restore matching backup: %w", path, keyPath, err)
	}
	mode := "rw"
	if fresh {
		mode = "rwc"
	}
	db, err := sql.Open("sqlite", dsn+mode+settings)
	if err != nil {
		return nil, err
	}
	// One connection serializes writers, and snapshots release it before network I/O.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err = initialize(db, key, fresh); err != nil {
		db.Close()
		return nil, fmt.Errorf("initialize %s: %w", path, err)
	}
	return &Store{db, key}, nil
}

func initialize(db *sql.DB, key []byte, fresh bool) error {
	var mode, version, source string
	if err := db.QueryRow("SELECT sqlite_version(), sqlite_source_id()").Scan(&version, &source); err != nil {
		return err
	}
	slog.Info("sqlite", "version", version, "source", source)
	if err := db.QueryRow("PRAGMA journal_mode=WAL").Scan(&mode); err != nil {
		return err
	}
	if mode != "wal" {
		return errors.New("WAL unavailable")
	}
	for k, want := range map[string]int{"trusted_schema": 0, "busy_timeout": 5000, "synchronous": 1} {
		var v int
		if err := db.QueryRow("PRAGMA " + k).Scan(&v); err != nil {
			return err
		}
		if v != want {
			return fmt.Errorf("unexpected pragma %s=%d", k, v)
		}
	}
	if fresh {
		digest := sha256.Sum256(key)
		if _, err := db.Exec(schema, sql.Named("device_key_sha256", digest[:])); err != nil {
			return fmt.Errorf("migration: %w", err)
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	id := ID()
	if _, err = tx.Exec("INSERT INTO series_cache(series_id,title) VALUES(?,?)", id, id); err != nil {
		return fmt.Errorf("probe write: %w", err)
	}
	var count int
	err = tx.QueryRow("SELECT count(*) FROM series_fts f JOIN series_cache c ON c.id=f.rowid WHERE series_fts MATCH ? AND c.series_id=?", id, id).Scan(&count)
	if err != nil {
		return fmt.Errorf("probe match: %w", err)
	}
	if count != 1 {
		return errors.New("FTS trigger probe failed")
	}
	if err = tx.Rollback(); err != nil {
		return err
	}
	if err = db.QueryRow("SELECT (SELECT count(*) FROM series_cache WHERE series_id=?)+(SELECT count(*) FROM series_fts WHERE series_fts MATCH ?)", id, id).Scan(&count); err != nil {
		return err
	}
	if count != 0 {
		return errors.New("probe rollback failed")
	}
	return nil
}
