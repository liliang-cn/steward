package ingest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"

	"github.com/liliang-cn/steward/internal/domain"
	"github.com/liliang-cn/steward/internal/knowledge"
)

// wordExtractor makes an entity of every capitalised word.
type wordExtractor struct {
	how   string
	asked []string
	down  bool
	part  bool
}

func (w *wordExtractor) Fingerprint() string { return w.how }

func (w *wordExtractor) ExtractDocument(_ context.Context, docID string, chunks []knowledge.Chunk) (*knowledge.DocumentGraph, error) {
	w.asked = append(w.asked, docID)
	if w.down {
		return nil, errors.New("model is down")
	}
	dg := &knowledge.DocumentGraph{}
	if w.part {
		dg.Incomplete = "1 of 2 chunks failed"
		return dg, nil
	}
	for _, c := range chunks {
		for _, word := range strings.Fields(c.Text) {
			if word[0] >= 'A' && word[0] <= 'Z' {
				dg.Entities = append(dg.Entities, cortexdb.ToolEntityInput{Name: word, Type: "Thing", ChunkIDs: []string{c.ID}})
			}
		}
	}
	return dg, nil
}

type syncFixture struct {
	t     *testing.T
	store *knowledge.Store
	dir   string
	ex    *wordExtractor
}

func newSync(t *testing.T) *syncFixture {
	t.Helper()
	s, err := knowledge.OpenKeywordOnly(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return &syncFixture{t: t, store: s, dir: t.TempDir(), ex: &wordExtractor{how: "v1"}}
}

func (f *syncFixture) write(name, text string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(text), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// sync runs one and checks its counts and which documents were extracted.
func (f *syncFixture) sync(want SyncStats, asked ...string) {
	f.t.Helper()
	f.ex.asked = nil
	got, err := Sync(context.Background(), f.store, f.dir, SyncOptions{Source: "docs"}, f.ex)
	if err != nil {
		f.t.Fatal(err)
	}
	if got != want {
		f.t.Errorf("sync = %+v, want %+v", got, want)
	}
	if strings.Join(f.ex.asked, " ") != strings.Join(asked, " ") {
		f.t.Errorf("extracted %v, want %v", f.ex.asked, asked)
	}
}

func (f *syncFixture) found(word string) bool {
	f.t.Helper()
	hits, err := f.store.SearchSemantic(context.Background(), word, 5)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, h := range hits {
		if strings.Contains(h.Content, word) {
			return true
		}
	}
	return false
}

func (f *syncFixture) nodes() int {
	f.t.Helper()
	inv, err := f.store.Inventory(context.Background())
	if err != nil {
		f.t.Fatal(err)
	}
	return inv.Nodes
}

func TestSyncDoesOnlyWhatChanged(t *testing.T) {
	f := newSync(t)
	f.write("a.md", "Quorum text")
	f.write("b.md", "Evacuate text")
	f.write("empty.md", " \n")
	f.sync(SyncStats{Added: 2}, "a", "b")
	f.sync(SyncStats{Unchanged: 2})

	f.write("b.md", "Resize text")
	f.sync(SyncStats{Updated: 1, Unchanged: 1}, "b")
	if f.found("Evacuate") || !f.found("Resize") {
		t.Error("the old text is still found, or the new is not")
	}

	// A note nobody synced is not this source's to remove.
	if err := f.store.IngestSemantic(context.Background(), "note", "note", "Incident text", nil); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, "a.md")); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncStats{Removed: 1, Unchanged: 1})
	if f.found("Quorum") || !f.found("Incident") {
		t.Error("the deleted document is still found, or the note is gone")
	}

	f.ex.how = "v2" // another vocabulary or model
	f.sync(SyncStats{Updated: 1}, "b")

	// What another command did to a document is not mistaken for in sync.
	if _, _, err := f.store.PurgeSource(context.Background(), "b", false); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncStats{Added: 1}, "b")
	if err := f.store.IngestSemantic(context.Background(), "b", "b", "Other text", nil); err != nil {
		t.Fatal(err)
	}
	f.sync(SyncStats{Updated: 1}, "b")
}

func TestAShorterDocumentLeavesNothingBehind(t *testing.T) {
	f := newSync(t)
	filler := strings.Repeat("filler text here\n", 100)
	f.write("a.md", "Quorum\n"+filler+"Evacuate\n"+filler+"Lastword\n")
	f.sync(SyncStats{Added: 1}, "a")
	if !f.found("Lastword") {
		t.Fatal("the end of the document is not found")
	}
	f.write("a.md", "Quorum only")
	f.sync(SyncStats{Updated: 1}, "a")
	if f.found("Lastword") || f.found("Evacuate") {
		t.Error("text the document no longer has is still found")
	}
}

func TestAFailedGraphIsDoneAgain(t *testing.T) {
	f := newSync(t)
	f.write("a.md", "Quorum Node text")
	f.sync(SyncStats{Added: 1}, "a")
	before := f.nodes()

	f.write("a.md", "Quorum Node Pool text")
	f.ex.down = true
	f.sync(SyncStats{Updated: 1, Failed: 1}, "a")
	f.ex.down, f.ex.part = false, true
	f.sync(SyncStats{Updated: 1, Failed: 1}, "a")
	if got := f.nodes(); got != before {
		t.Errorf("a failed extraction changed the graph: %d nodes, had %d", got, before)
	}
	f.ex.part = false
	f.sync(SyncStats{Updated: 1}, "a")
	if got := f.nodes(); got <= before {
		t.Errorf("the graph was not brought up to date: %d nodes, had %d", got, before)
	}
	f.sync(SyncStats{Unchanged: 1})
}

func TestSyncRefusesWhatWouldLoseDocuments(t *testing.T) {
	ctx, f := context.Background(), newSync(t)
	f.write("a.md", "Quorum text")
	f.sync(SyncStats{Added: 1}, "a")

	if _, err := Sync(ctx, f.store, t.TempDir(), SyncOptions{Source: "docs"}, f.ex); err == nil {
		t.Error("an empty directory was taken for deleting everything")
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "a.md"), []byte("Other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Sync(ctx, f.store, other, SyncOptions{Source: "other"}, f.ex); err == nil || !strings.Contains(err.Error(), "docs") {
		t.Errorf("another source took over a document: %v", err)
	}
	f.write("b.md", "New")
	if err := os.Remove(filepath.Join(f.dir, "a.md")); err != nil {
		t.Fatal(err)
	}
	st, err := Sync(ctx, f.store, f.dir, SyncOptions{Source: "docs", DryRun: true}, f.ex)
	if err != nil || st != (SyncStats{Added: 1, Removed: 1}) {
		t.Errorf("dry run = %+v, %v", st, err)
	}
	if !f.found("Quorum") {
		t.Error("a dry run removed a document")
	}
}

func TestRefreshKeepsTheGraphWhenTheModelIsDown(t *testing.T) {
	ctx, f, dom := context.Background(), newSync(t), &domain.Domain{}
	f.write("a.md", "Quorum text")
	f.write("b.md", "Evacuate text")
	if _, err := Repo(ctx, f.store, f.dir, "docs", dom, f.ex); err != nil {
		t.Fatal(err)
	}
	if err := f.store.IngestSemantic(ctx, "docs2/c.md", "c", "Incident text", nil); err != nil {
		t.Fatal(err)
	}
	before := f.nodes()
	f.ex.down = true
	if _, removed, err := Refresh(ctx, f.store, f.dir, "docs", dom, f.ex); err != nil || removed != 0 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if got := f.nodes(); got != before {
		t.Errorf("%d nodes, had %d", got, before)
	}
	f.ex.down = false
	if err := os.Remove(filepath.Join(f.dir, "a.md")); err != nil {
		t.Fatal(err)
	}
	if _, removed, err := Refresh(ctx, f.store, f.dir, "docs", dom, f.ex); err != nil || removed != 1 {
		t.Fatalf("removed %d, %v", removed, err)
	}
	if f.found("Quorum") || !f.found("Evacuate") || !f.found("Incident") {
		t.Error("wrong documents left")
	}
	if _, _, err := Refresh(ctx, f.store, filepath.Join(f.dir, "missing"), "docs", dom, f.ex); err == nil || !f.found("Evacuate") {
		t.Errorf("a missing directory emptied the source: %v", err)
	}
}
