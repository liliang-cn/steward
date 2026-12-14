package knowledge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	cortexdb "github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

func openEmbeddedStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0,0,0]}]}`))
	}))
	t.Cleanup(srv.Close)

	st, err := Open(filepath.Join(t.TempDir(), "k.db"), srv.URL, "test-key", "fake-emb", 4, opts...)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestStoreGenerationBumpsOnMutations(t *testing.T) {
	ctx := context.Background()
	st := openEmbeddedStore(t,
		WithOntology("test", []string{"DRBDResource", "StoragePool"}, []string{"backs"}),
		WithRelationTypes([]string{"backs"}),
	)

	g0 := st.Generation()

	// IngestSemantic bumps generation.
	if err := st.IngestSemantic(ctx, "docs/drbd.md", "drbd", "DRBD quorum prevents split-brain.", nil); err != nil {
		t.Fatalf("IngestSemantic: %v", err)
	}
	g1 := st.Generation()
	if g1 <= g0 {
		t.Fatalf("IngestSemantic did not bump generation: before=%d after=%d", g0, g1)
	}

	// UpsertEntities + UpsertRelations bump generation.
	if err := st.UpsertEntities(ctx, "docs/drbd.md", []GraphEntity{
		{Name: "DRBDResource", Type: "DRBDResource"},
		{Name: "DRBD resource", Type: "DRBDResource"},
		{Name: "tank", Type: "StoragePool"},
	}); err != nil {
		t.Fatalf("UpsertEntities: %v", err)
	}
	g2 := st.Generation()
	if g2 <= g1 {
		t.Fatalf("UpsertEntities did not bump generation: before=%d after=%d", g1, g2)
	}

	if err := st.UpsertRelations(ctx, "docs/drbd.md", []GraphRelation{
		{From: "tank", To: "DRBDResource", Type: "backs"},
	}); err != nil {
		t.Fatalf("UpsertRelations: %v", err)
	}
	g3 := st.Generation()
	if g3 <= g2 {
		t.Fatalf("UpsertRelations did not bump generation: before=%d after=%d", g2, g3)
	}

	// ResolveSpellings dryRun=true must NOT bump generation.
	if _, err := st.ResolveSpellings(ctx, true); err != nil {
		t.Fatalf("ResolveSpellings(dryRun=true): %v", err)
	}
	if got := st.Generation(); got != g3 {
		t.Fatalf("ResolveSpellings(dryRun=true) bumped generation: want %d got %d", g3, got)
	}

	// ResolveSpellings dryRun=false MUST bump generation.
	if _, err := st.ResolveSpellings(ctx, false); err != nil {
		t.Fatalf("ResolveSpellings(dryRun=false): %v", err)
	}
	g4 := st.Generation()
	if g4 <= g3 {
		t.Fatalf("ResolveSpellings(dryRun=false) did not bump generation: before=%d after=%d", g3, g4)
	}

	// PurgeSource bumps generation when rows are removed.
	if emb, _, err := st.PurgeSource(ctx, "docs/drbd.md", false); err != nil || emb == 0 {
		t.Fatalf("PurgeSource: emb=%d err=%v", emb, err)
	}
	g5 := st.Generation()
	if g5 <= g4 {
		t.Fatalf("PurgeSource did not bump generation: before=%d after=%d", g4, g5)
	}

	// IngestDoc bumps generation.
	if err := st.IngestDoc(ctx, "docs/second.md", "second", "second document"); err != nil {
		t.Fatalf("IngestDoc: %v", err)
	}
	g6 := st.Generation()
	if g6 <= g5 {
		t.Fatalf("IngestDoc did not bump generation: before=%d after=%d", g5, g6)
	}

	// AttachShared bumps generation.
	shared := openStore(t, WithRelationTypes([]string{"backs"}))
	upsert(t, shared, cortexdb.ToolEntityInput{Name: "shared-node", Type: "Node"})
	st.AttachShared(shared)
	g7 := st.Generation()
	if g7 <= g6 {
		t.Fatalf("AttachShared did not bump generation: before=%d after=%d", g6, g7)
	}
}
