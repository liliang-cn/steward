package agents

import (
	"container/list"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/liliang-cn/steward/internal/knowledge"
)

// Knowledge-base query caching.
//
// Unlike MCP cluster-state tools (whose 15s toolCache only spans one turn's
// reasoning loop), the knowledge base changes only when documents are ingested,
// purged, merged, or when a shared read-only base is attached. Caching
// knowledge_search and graph_walk results keyed by normalized arguments and
// invalidated on Store.Generation() avoids repeated embedder and CortexDB
// round-trips across multi-turn troubleshooting while staying fresh immediately
// after any KB mutation.

const (
	kbCacheTTL        = 30 * time.Minute
	kbCacheMaxEntries = 256
)

// kbQuerier is the subset of *knowledge.Store used by kbCache, allowing unit
// tests to substitute a counting fake without spinning up CortexDB or an
// embedder.
type kbQuerier interface {
	SearchGraph(ctx context.Context, query string, topK int) (*knowledge.GraphResult, error)
	Walk(ctx context.Context, name, relation, direction string) (*knowledge.WalkResult, error)
	Generation() uint64
}

type kbCacheItem struct {
	key    string
	search *knowledge.GraphResult
	walk   *knowledge.WalkResult
	at     time.Time
}

// kbCache caches merged knowledge_search and graph_walk results across turns.
// Every lookup validates Store.Generation() and TTL, and evicts least-recently
// used entries once maxEntries is reached. Errors are never cached.
type kbCache struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	gen     uint64
	entries map[string]*list.Element
	order   *list.List
}

func newKBCache() *kbCache {
	return newKBCacheWithOptions(kbCacheTTL, kbCacheMaxEntries, time.Now)
}

func newKBCacheWithOptions(ttl time.Duration, maxEntries int, now func() time.Time) *kbCache {
	if ttl <= 0 {
		ttl = kbCacheTTL
	}
	if maxEntries <= 0 {
		maxEntries = kbCacheMaxEntries
	}
	if now == nil {
		now = time.Now
	}
	return &kbCache{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        now,
		entries:    make(map[string]*list.Element),
		order:      list.New(),
	}
}

// SearchGraph returns a cached GraphResult when the normalized (query, topK)
// matches the store's current generation and TTL; otherwise it queries q and
// stores the successful result unless the store mutated mid-query.
func (c *kbCache) SearchGraph(ctx context.Context, q kbQuerier, query string, topK int) (*knowledge.GraphResult, bool, uint64, error) {
	key := kbSearchKey(query, topK)
	genBefore := q.Generation()

	if item, ok := c.get(key, genBefore); ok {
		return cloneGraphResult(item.search), true, genBefore, nil
	}

	res, err := q.SearchGraph(ctx, query, topK)
	if err != nil {
		return nil, false, genBefore, err
	}

	genAfter := q.Generation()
	if genAfter == genBefore {
		c.put(key, genAfter, &kbCacheItem{
			key:    key,
			search: cloneGraphResult(res),
			at:     c.now(),
		})
	}
	return cloneGraphResult(res), false, genAfter, nil
}

// Walk returns a cached WalkResult when the normalized (entity, relation,
// direction) matches the store's current generation and TTL; otherwise it
// queries q and caches the successful result unless the store mutated mid-walk.
func (c *kbCache) Walk(ctx context.Context, q kbQuerier, entity, relation, direction string) (*knowledge.WalkResult, bool, uint64, error) {
	key := kbWalkKey(entity, relation, direction)
	genBefore := q.Generation()

	if item, ok := c.get(key, genBefore); ok {
		return cloneWalkResult(item.walk), true, genBefore, nil
	}

	res, err := q.Walk(ctx, entity, relation, direction)
	if err != nil {
		return nil, false, genBefore, err
	}

	genAfter := q.Generation()
	if genAfter == genBefore {
		c.put(key, genAfter, &kbCacheItem{
			key:  key,
			walk: cloneWalkResult(res),
			at:   c.now(),
		})
	}
	return cloneWalkResult(res), false, genAfter, nil
}

func (c *kbCache) get(key string, gen uint64) (*kbCacheItem, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if gen != c.gen {
		c.clearLocked(gen)
		return nil, false
	}
	el, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	item := el.Value.(*kbCacheItem)
	if c.now().Sub(item.at) >= c.ttl {
		c.removeElementLocked(el)
		return nil, false
	}
	c.order.MoveToFront(el)
	return item, true
}

func (c *kbCache) put(key string, gen uint64, item *kbCacheItem) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if gen != c.gen {
		c.clearLocked(gen)
	}
	if el, ok := c.entries[key]; ok {
		el.Value = item
		c.order.MoveToFront(el)
		return
	}
	el := c.order.PushFront(item)
	c.entries[key] = el
	for c.order.Len() > c.maxEntries {
		c.removeElementLocked(c.order.Back())
	}
}

func (c *kbCache) clearLocked(nextGen uint64) {
	c.gen = nextGen
	clear(c.entries)
	c.order.Init()
}

func (c *kbCache) removeElementLocked(el *list.Element) {
	if el == nil {
		return
	}
	item := el.Value.(*kbCacheItem)
	delete(c.entries, item.key)
	c.order.Remove(el)
}

func normalizeKBText(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func kbSearchKey(query string, topK int) string {
	return fmt.Sprintf("s\x00%d\x00%s", topK, normalizeKBText(query))
}

func kbWalkKey(entity, relation, direction string) string {
	dir := strings.ToLower(strings.TrimSpace(direction))
	if dir == "" {
		dir = knowledge.WalkBoth
	}
	return fmt.Sprintf("w\x00%s\x00%s\x00%s",
		normalizeKBText(entity),
		strings.ToLower(strings.TrimSpace(relation)),
		dir,
	)
}

func cloneGraphResult(in *knowledge.GraphResult) *knowledge.GraphResult {
	if in == nil {
		return nil
	}
	out := &knowledge.GraphResult{}
	if len(in.Hits) > 0 {
		out.Hits = make([]knowledge.Hit, len(in.Hits))
		for i, h := range in.Hits {
			hCopy := h
			if len(h.Entities) > 0 {
				hCopy.Entities = append([]string(nil), h.Entities...)
			}
			out.Hits[i] = hCopy
		}
	}
	if len(in.Neighbors) > 0 {
		out.Neighbors = make([]knowledge.Neighbor, len(in.Neighbors))
		copy(out.Neighbors, in.Neighbors)
	}
	return out
}

func cloneWalkResult(in *knowledge.WalkResult) *knowledge.WalkResult {
	if in == nil {
		return nil
	}
	out := *in
	if len(in.Steps) > 0 {
		out.Steps = make([]knowledge.WalkStep, len(in.Steps))
		copy(out.Steps, in.Steps)
	}
	return &out
}
