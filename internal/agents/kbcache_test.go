package agents

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liliang-cn/steward/internal/knowledge"
)

type stubKBQuerier struct {
	mu           sync.Mutex
	gen          atomic.Uint64
	searchCalls  atomic.Int64
	walkCalls    atomic.Int64
	searchFn     func(ctx context.Context, query string, topK int) (*knowledge.GraphResult, error)
	walkFn       func(ctx context.Context, name, relation, direction string) (*knowledge.WalkResult, error)
	lastSearch   string
	lastWalkArgs [3]string
}

func (s *stubKBQuerier) Generation() uint64 { return s.gen.Load() }

func (s *stubKBQuerier) Bump() { s.gen.Add(1) }

func (s *stubKBQuerier) SearchGraph(ctx context.Context, query string, topK int) (*knowledge.GraphResult, error) {
	s.searchCalls.Add(1)
	s.mu.Lock()
	s.lastSearch = query
	fn := s.searchFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, query, topK)
	}
	return &knowledge.GraphResult{
		Hits: []knowledge.Hit{{DocumentID: "docs/drbd.md", Content: "quorum prevents split brain", Score: 0.9}},
	}, nil
}

func (s *stubKBQuerier) Walk(ctx context.Context, name, relation, direction string) (*knowledge.WalkResult, error) {
	s.walkCalls.Add(1)
	s.mu.Lock()
	s.lastWalkArgs = [3]string{name, relation, direction}
	fn := s.walkFn
	s.mu.Unlock()
	if fn != nil {
		return fn(ctx, name, relation, direction)
	}
	return &knowledge.WalkResult{
		From:  name,
		Match: "exact",
		Typed: true,
		Steps: []knowledge.WalkStep{{Name: "tank", Type: "StoragePool", Relation: "tank backs " + name}},
	}, nil
}

func TestKBCacheSearchNormalizationAndHit(t *testing.T) {
	q := &stubKBQuerier{}
	c := newKBCache()
	ctx := context.Background()

	res1, hit1, _, err := c.SearchGraph(ctx, q, "  DRBD   Quorum  ", 4)
	if err != nil || hit1 {
		t.Fatalf("first call: hit=%v err=%v, want miss", hit1, err)
	}
	res2, hit2, _, err := c.SearchGraph(ctx, q, "drbd quorum", 4)
	if err != nil || !hit2 {
		t.Fatalf("normalized repeat call: hit=%v err=%v, want hit", hit2, err)
	}
	if q.searchCalls.Load() != 1 {
		t.Fatalf("search calls = %d, want 1", q.searchCalls.Load())
	}
	if len(res1.Hits) != 1 || len(res2.Hits) != 1 || res2.Hits[0].DocumentID != "docs/drbd.md" {
		t.Fatalf("unexpected cached result: %+v", res2)
	}

	// Mutating returned slice must not poison the cache.
	res2.Hits[0].DocumentID = "mutated"
	res3, hit3, _, err := c.SearchGraph(ctx, q, "drbd quorum", 4)
	if err != nil || !hit3 || res3.Hits[0].DocumentID != "docs/drbd.md" {
		t.Fatalf("cache was mutated through returned slice: hit=%v doc=%q", hit3, res3.Hits[0].DocumentID)
	}

	// Different topK or query misses.
	_, hit4, _, _ := c.SearchGraph(ctx, q, "drbd quorum", 6)
	if hit4 {
		t.Fatal("different topK unexpectedly hit cache")
	}
	if q.searchCalls.Load() != 2 {
		t.Fatalf("search calls = %d, want 2", q.searchCalls.Load())
	}
}

func TestKBCacheWalkNormalizationAndHit(t *testing.T) {
	q := &stubKBQuerier{}
	c := newKBCache()
	ctx := context.Background()

	_, hit1, _, err := c.Walk(ctx, q, " r0 ", "BACKS", "")
	if err != nil || hit1 {
		t.Fatalf("first walk: hit=%v err=%v, want miss", hit1, err)
	}
	// Empty direction normalizes to WalkBoth ("both").
	_, hit2, _, err := c.Walk(ctx, q, "R0", "backs", knowledge.WalkBoth)
	if err != nil || !hit2 {
		t.Fatalf("normalized walk: hit=%v err=%v, want hit", hit2, err)
	}
	if q.walkCalls.Load() != 1 {
		t.Fatalf("walk calls = %d, want 1", q.walkCalls.Load())
	}

	// Different direction misses.
	_, hit3, _, err := c.Walk(ctx, q, "r0", "backs", knowledge.WalkIn)
	if err != nil || hit3 {
		t.Fatalf("different direction walk: hit=%v err=%v, want miss", hit3, err)
	}
	if q.walkCalls.Load() != 2 {
		t.Fatalf("walk calls = %d, want 2", q.walkCalls.Load())
	}
}

func TestKBCacheErrorsNotCached(t *testing.T) {
	fail := true
	q := &stubKBQuerier{
		searchFn: func(ctx context.Context, query string, topK int) (*knowledge.GraphResult, error) {
			if fail {
				return nil, errors.New("embedder unavailable")
			}
			return &knowledge.GraphResult{Hits: []knowledge.Hit{{DocumentID: "ok.md", Content: "ok"}}}, nil
		},
	}
	c := newKBCache()
	ctx := context.Background()

	if _, _, _, err := c.SearchGraph(ctx, q, "q", 4); err == nil {
		t.Fatal("expected first call error")
	}
	fail = false
	res, hit, _, err := c.SearchGraph(ctx, q, "q", 4)
	if err != nil || hit || len(res.Hits) != 1 {
		t.Fatalf("after recovery: hit=%v err=%v res=%+v", hit, err, res)
	}
	if q.searchCalls.Load() != 2 {
		t.Fatalf("search calls = %d, want 2", q.searchCalls.Load())
	}
}

func TestKBCacheInvalidatesOnGenerationAndMidQueryMutation(t *testing.T) {
	var q *stubKBQuerier
	mutateMidQuery := false
	q = &stubKBQuerier{
		searchFn: func(ctx context.Context, query string, topK int) (*knowledge.GraphResult, error) {
			if mutateMidQuery {
				q.Bump()
				return &knowledge.GraphResult{Hits: []knowledge.Hit{{DocumentID: "stale.md"}}}, nil
			}
			return &knowledge.GraphResult{Hits: []knowledge.Hit{{DocumentID: "fresh.md"}}}, nil
		},
	}
	c := newKBCache()
	ctx := context.Background()

	// Mid-query mutation must prevent caching the stale snapshot.
	mutateMidQuery = true
	_, hit, _, err := c.SearchGraph(ctx, q, "q", 4)
	if err != nil || hit {
		t.Fatalf("mid-query call: hit=%v err=%v", hit, err)
	}
	mutateMidQuery = false
	res, hit, _, err := c.SearchGraph(ctx, q, "q", 4)
	if err != nil || hit || res.Hits[0].DocumentID != "fresh.md" {
		t.Fatalf("post mid-query mutation should miss and return fresh: hit=%v res=%+v err=%v", hit, res, err)
	}

	// Now cached; bump generation must invalidate immediately.
	_, hit, _, _ = c.SearchGraph(ctx, q, "q", 4)
	if !hit {
		t.Fatal("expected cache hit before bump")
	}
	q.Bump()
	_, hit, _, _ = c.SearchGraph(ctx, q, "q", 4)
	if hit {
		t.Fatal("expected cache miss immediately after generation bump")
	}
}

func TestKBCacheTTLAndLRUEviction(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	c := newKBCacheWithOptions(10*time.Minute, 2, func() time.Time { return now })
	q := &stubKBQuerier{}
	ctx := context.Background()

	_, _, _, _ = c.SearchGraph(ctx, q, "a", 4)
	_, _, _, _ = c.SearchGraph(ctx, q, "b", 4)
	// Touch "a" so "b" becomes LRU.
	_, hitA, _, _ := c.SearchGraph(ctx, q, "a", 4)
	if !hitA {
		t.Fatal("expected hit for a")
	}
	// Insert "c" -> evicts "b".
	_, _, _, _ = c.SearchGraph(ctx, q, "c", 4)
	_, hitB, _, _ := c.SearchGraph(ctx, q, "b", 4)
	if hitB {
		t.Fatal("expected b to be evicted by LRU")
	}

	// Advance past TTL -> "c" expires.
	now = now.Add(11 * time.Minute)
	_, hitC, _, _ := c.SearchGraph(ctx, q, "c", 4)
	if hitC {
		t.Fatal("expected c to expire past TTL")
	}
}

func TestKBCacheDebugLogReportsHitAndMiss(t *testing.T) {
	t.Setenv("STEWARD_DEBUG", "1")
	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)

	q := &stubKBQuerier{}
	c := newKBCache()
	searchH := knowledgeSearchHandler(q, c, nil)
	walkH := graphWalkHandler(q, c, nil)

	ctx := context.Background()
	_, _ = searchH(ctx, map[string]interface{}{"query": "drbd quorum"})
	_, _ = searchH(ctx, map[string]interface{}{"query": "DRBD  quorum"})
	_, _ = walkH(ctx, map[string]interface{}{"entity": "r0", "relation": "backs"})
	_, _ = walkH(ctx, map[string]interface{}{"entity": "r0", "relation": "backs", "direction": "both"})

	logged := buf.String()
	for _, want := range []string{
		"knowledge_search cache=miss",
		"knowledge_search cache=hit",
		"graph_walk cache=miss",
		"graph_walk cache=hit",
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("debug log missing %q:\n%s", want, logged)
		}
	}
}

type countingStore struct {
	*knowledge.Store
	searchCalls atomic.Int64
	walkCalls   atomic.Int64
}

func (c *countingStore) SearchGraph(ctx context.Context, query string, topK int) (*knowledge.GraphResult, error) {
	c.searchCalls.Add(1)
	return c.Store.SearchGraph(ctx, query, topK)
}

func (c *countingStore) Walk(ctx context.Context, name, relation, direction string) (*knowledge.WalkResult, error) {
	c.walkCalls.Add(1)
	return c.Store.Walk(ctx, name, relation, direction)
}

// End-to-end cache invalidation against a real knowledge.Store + attached
// shared read-only base across IngestSemantic, PurgeSource, and ResolveSpellings.
func TestKBCacheWithRealStoreAndSharedBase(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0,0,0]}]}`))
	}))
	defer srv.Close()

	opts := []knowledge.Option{
		knowledge.WithOntology("storage", []string{"DRBDResource", "StoragePool"}, []string{"backs"}),
		knowledge.WithRelationTypes([]string{"backs"}),
	}
	shared, err := knowledge.Open(filepath.Join(t.TempDir(), "shared.db"), srv.URL, "k", "emb", 4, opts...)
	if err != nil {
		t.Fatalf("open shared: %v", err)
	}
	defer shared.Close()

	ctx := context.Background()
	if err := shared.IngestSemantic(ctx, "shared/manual.md", "manual", "shared DRBD manual on quorum recovery", nil); err != nil {
		t.Fatalf("shared ingest: %v", err)
	}
	if err := shared.UpsertEntities(ctx, "shared/manual.md", []knowledge.GraphEntity{
		{Name: "r0", Type: "DRBDResource"},
		{Name: "tank", Type: "StoragePool"},
	}); err != nil {
		t.Fatalf("shared entities: %v", err)
	}
	if err := shared.UpsertRelations(ctx, "shared/manual.md", []knowledge.GraphRelation{
		{From: "tank", To: "r0", Type: "backs"},
	}); err != nil {
		t.Fatalf("shared relations: %v", err)
	}

	local, err := knowledge.Open(filepath.Join(t.TempDir(), "local.db"), srv.URL, "k", "emb", 4, opts...)
	if err != nil {
		t.Fatalf("open local: %v", err)
	}
	defer local.Close()
	local.AttachShared(shared)

	spy := &countingStore{Store: local}
	cache := newKBCache()

	// 1. Query merged (local + shared) results -> miss then hit.
	r1, hit, _, err := cache.SearchGraph(ctx, spy, "DRBD quorum recovery", 4)
	if err != nil || hit || len(r1.Hits) == 0 {
		t.Fatalf("first merged search: hit=%v hits=%d err=%v", hit, len(r1.Hits), err)
	}
	_, hit, _, err = cache.SearchGraph(ctx, spy, "drbd  quorum  recovery", 4)
	if err != nil || !hit || spy.searchCalls.Load() != 1 {
		t.Fatalf("second merged search: hit=%v calls=%d err=%v", hit, spy.searchCalls.Load(), err)
	}

	// Walk resolves from shared base -> cached on repeat.
	w1, hit, _, err := cache.Walk(ctx, spy, "r0", "backs", knowledge.WalkIn)
	if err != nil || hit || len(w1.Steps) != 1 || w1.Steps[0].Name != "tank" {
		t.Fatalf("first merged walk: hit=%v steps=%+v err=%v", hit, w1.Steps, err)
	}
	_, hit, _, err = cache.Walk(ctx, spy, "r0", "backs", knowledge.WalkIn)
	if err != nil || !hit || spy.walkCalls.Load() != 1 {
		t.Fatalf("second merged walk: hit=%v calls=%d err=%v", hit, spy.walkCalls.Load(), err)
	}

	// 2. Local IngestSemantic invalidates cache immediately and merged search sees the new doc.
	if err := local.IngestSemantic(ctx, "local/note.md", "note", "local incident note on quorum recovery", nil); err != nil {
		t.Fatalf("local ingest: %v", err)
	}
	r2, hit, _, err := cache.SearchGraph(ctx, spy, "drbd quorum recovery", 4)
	if err != nil || hit {
		t.Fatalf("after IngestSemantic: hit=%v err=%v, want miss", hit, err)
	}
	foundLocal := false
	for _, h := range r2.Hits {
		if h.DocumentID == "local/note.md" {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Fatalf("expected merged search after local ingest to include local/note.md, got %+v", r2.Hits)
	}

	// 3. ResolveSpellings dryRun=true keeps cache warm; dryRun=false invalidates.
	if _, err := local.ResolveSpellings(ctx, true); err != nil {
		t.Fatalf("ResolveSpellings(dryRun=true): %v", err)
	}
	_, hit, _, _ = cache.SearchGraph(ctx, spy, "drbd quorum recovery", 4)
	if !hit {
		t.Fatal("dryRun ResolveSpellings should not invalidate cache")
	}
	if _, err := local.ResolveSpellings(ctx, false); err != nil {
		t.Fatalf("ResolveSpellings(dryRun=false): %v", err)
	}
	_, hit, _, _ = cache.SearchGraph(ctx, spy, "drbd quorum recovery", 4)
	if hit {
		t.Fatal("non-dryRun ResolveSpellings must invalidate cache")
	}

	// 4. PurgeSource invalidates immediately and purged doc disappears.
	if _, _, err := local.PurgeSource(ctx, "local/note.md", false); err != nil {
		t.Fatalf("PurgeSource: %v", err)
	}
	r3, hit, _, err := cache.SearchGraph(ctx, spy, "drbd quorum recovery", 4)
	if err != nil || hit {
		t.Fatalf("after PurgeSource: hit=%v err=%v, want miss", hit, err)
	}
	for _, h := range r3.Hits {
		if h.DocumentID == "local/note.md" {
			t.Fatalf("purged document still returned: %+v", r3.Hits)
		}
	}
}

func TestKBCacheConcurrentRace(t *testing.T) {
	q := &stubKBQuerier{}
	c := newKBCache()
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := range 50 {
				if j%15 == 0 {
					q.Bump()
				}
				_, _, _, _ = c.SearchGraph(ctx, q, "query", 4)
				_, _, _, _ = c.Walk(ctx, q, "r0", "backs", knowledge.WalkBoth)
			}
		}(i)
	}
	wg.Wait()
}
