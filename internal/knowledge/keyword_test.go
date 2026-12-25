package knowledge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func keywordStore(t *testing.T) *Store {
	t.Helper()
	s, err := OpenKeywordOnly(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestKeywordSearchFindsAnyOfTheWords(t *testing.T) {
	ctx, s := context.Background(), keywordStore(t)
	for id, text := range map[string]string{
		"quorum.md":   "When a node loses quorum, the application freezes because I/O is suspended.",
		"evacuate.md": "Before maintenance, evacuate the node to move its replicas elsewhere.",
		"install.md":  "Install the packages and load the kernel module.",
		"zh.md":       "脑裂发生后，需要手动选择保留哪一份数据。",
	} {
		if err := s.IngestSemantic(ctx, id, id, text, nil); err != nil {
			t.Fatal(err)
		}
	}
	for q, want := range map[string]string{
		"evacuate": "evacuate.md",
		"my server lost its quorum and the application is frozen":  "quorum.md",
		"how can I move all data off a machine before maintenance": "evacuate.md",
		"脑裂发生后如何手动恢复数据":                                            "zh.md",
	} {
		hits, err := s.SearchSemantic(ctx, q, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) == 0 || hits[0].DocumentID != want {
			t.Errorf("%q: got %+v, want %s first", q, hits, want)
		}
	}
}

// One source can hold every one of the best rows; the other must still be found.
func TestKeywordSearchReachesProseBehindCode(t *testing.T) {
	ctx, s := context.Background(), keywordStore(t)
	code := map[string]string{}
	for i := 0; i < 300; i++ {
		code[fmt.Sprintf("fn%d", i)] = "quorum quorum quorum"
	}
	if err := s.EmbedBatch(ctx, code, map[string]string{"source": "understand"}); err != nil {
		t.Fatal(err)
	}
	if err := s.IngestSemantic(ctx, "runbook.md", "runbook", "Steps to follow when a cluster of several nodes has lost quorum.", nil); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SearchSemantic(ctx, "quorum", 4)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.DocumentID == "runbook.md" {
			return
		}
	}
	t.Fatalf("runbook not among %d hits", len(hits))
}

func TestTheTwoKindsOfBaseDoNotMix(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"embedding":[1,0,0,0]}]}`))
	}))
	defer srv.Close()

	plain := filepath.Join(t.TempDir(), "plain.db")
	s, err := OpenKeywordOnly(plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.IngestSemantic(ctx, "a", "a", "lost quorum", nil); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(plain, srv.URL, "k", "m", 4); !errors.Is(err, ErrEmbeddingMismatch) {
		t.Errorf("opened a keyword base with an embedder: %v", err)
	}

	embedded := filepath.Join(t.TempDir(), "embedded.db")
	if s, err = Open(embedded, srv.URL, "k", "m", 4); err != nil {
		t.Fatal(err)
	}
	if err := s.IngestSemantic(ctx, "a", "a", "lost quorum", nil); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = OpenKeywordOnly(embedded); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if hits, err := s.SearchSemantic(ctx, "quorum", 1); err != nil || len(hits) != 1 {
		t.Errorf("searching an embedded base by keyword: %d hits, %v", len(hits), err)
	}
	if err := s.IngestSemantic(ctx, "b", "b", "more", nil); !errors.Is(err, ErrEmbeddingMismatch) || !strings.Contains(err.Error(), "4-wide") {
		t.Errorf("wrote to an embedded base without an embedder: %v", err)
	}
}

func TestAnOptionSharedByCommandsIsReturnedOnce(t *testing.T) {
	ctx, s := context.Background(), keywordStore(t)
	texts := map[string]string{"cmd": "Command: tool pool create\n  --handler NAME"}
	for _, c := range []string{"pool create", "pool modify", "group create"} {
		texts[c] = "Option of `tool " + c + "`: --handler NAME"
	}
	texts["other"] = "Option of `tool pool list`: --handler-list"
	if err := s.EmbedBatch(ctx, texts, map[string]string{"source": SourceCLIReference}); err != nil {
		t.Fatal(err)
	}
	hits, err := s.SearchSemantic(ctx, "handler", 5)
	if err != nil {
		t.Fatal(err)
	}
	same := 0
	for _, h := range hits {
		if strings.HasSuffix(h.Content, "`: --handler NAME") {
			same++
		}
	}
	if same != 1 || len(hits) != 3 {
		t.Errorf("%d copies among %d hits: %+v", same, len(hits), hits)
	}
}
