package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liliang-cn/steward/internal/knowledge"
)

func TestEvalRetrieval(t *testing.T) {
	ctx := context.Background()
	s, err := knowledge.OpenKeywordOnly(filepath.Join(t.TempDir(), "k.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.IngestSemantic(ctx, "a.md", "a", "Before maintenance, run Evacuate on the node.", nil); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rate, err := evalRetrieval(ctx, &out, s, []evalCase{
		{Question: "what to do before maintenance", Expect: []string{"nothing", "evacuate"}},
		{Question: "how do I resize a volume", Expect: []string{"resize"}},
		{Question: "not checked"},
	}, 3)
	if err != nil || rate != 0.5 {
		t.Fatalf("rate %v, err %v\n%s", rate, err, &out)
	}
	if !strings.Contains(out.String(), "MISSED      how do I resize") {
		t.Errorf("the miss is not named:\n%s", &out)
	}
	if _, err := evalRetrieval(ctx, &out, s, []evalCase{{Question: "q"}}, 3); err == nil {
		t.Error("a dataset with nothing to check passed")
	}
}
