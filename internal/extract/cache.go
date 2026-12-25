package extract

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite" // the driver cortexdb already links
)

// Cache remembers what the model said about a chunk, in a file of its own.
//
// It is kept apart from the knowledge base so that building a base from
// nothing does not ask again about text that has not changed. The key covers
// everything the answer depends on (see Extractor.key), so an entry never goes
// stale: a changed vocabulary or model is another key. It holds the entities
// and relations, not the text they came from.
//
// A cache that cannot be used is said once and then done without: it saves
// money and time, and neither is worth failing an ingest for.
type Cache struct {
	path string
	open sync.Once
	db   *sql.DB
	warn sync.Once
}

// NewCache names the cache's file. Nothing is created before the first use.
func NewCache(path string) *Cache { return &Cache{path: path} }

func (c *Cache) handle() *sql.DB {
	c.open.Do(func() {
		abs, err := filepath.Abs(c.path)
		if err != nil {
			c.failed(err)
			return
		}
		u := url.URL{Scheme: "file", Path: abs, RawQuery: "_pragma=busy_timeout(10000)"}
		db, err := sql.Open("sqlite", u.String())
		if err != nil {
			c.failed(err)
			return
		}
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS extractions (key TEXT PRIMARY KEY, triples TEXT NOT NULL)`); err != nil {
			_ = db.Close()
			c.failed(err)
			return
		}
		c.db = db
	})
	return c.db
}

func (c *Cache) failed(err error) {
	c.warn.Do(func() {
		log.Printf("[steward] extraction cache %s: %v; every chunk will be sent to the model", c.path, err)
	})
}

func (c *Cache) get(ctx context.Context, key string) (*Triples, bool) {
	db := c.handle()
	if db == nil {
		return nil, false
	}
	var raw string
	if err := db.QueryRowContext(ctx, `SELECT triples FROM extractions WHERE key = ?`, key).Scan(&raw); err != nil {
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			c.failed(err)
		}
		return nil, false
	}
	var t Triples
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		c.failed(fmt.Errorf("entry %s: %w", key, err))
		return nil, false
	}
	return &t, true
}

func (c *Cache) put(ctx context.Context, key string, t *Triples) {
	db := c.handle()
	if db == nil {
		return
	}
	raw, err := json.Marshal(t)
	if err == nil {
		_, err = db.ExecContext(ctx, `INSERT OR REPLACE INTO extractions (key, triples) VALUES (?, ?)`, key, string(raw))
	}
	if err != nil && ctx.Err() == nil {
		c.failed(err)
	}
}

// Close closes the file, if it was opened.
func (c *Cache) Close() error {
	c.open.Do(func() {})
	if c.db == nil {
		return nil
	}
	return c.db.Close()
}
