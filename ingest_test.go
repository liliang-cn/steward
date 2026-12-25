package steward

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// A program that embeds steward builds a base, then builds it again from
// nothing, without the steward command and without asking the model twice.
func TestBuildingABaseThroughTheLibrary(t *testing.T) {
	t.Setenv("STEWARD_LLM_API_KEY", "") // a developer's own would be used where the test gives none
	t.Setenv("STEWARD_EXTRACT_CACHE", "")
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "x", "object": "chat.completion", "choices": []any{map[string]any{
			"index": 0, "finish_reason": "stop", "message": map[string]any{"role": "assistant",
				"content": `{"entities":[{"name":"storage pool","type":"Pool"},{"name":"StoragePool","type":"Pool"},{"name":"write cache","type":"Layer"}]}`},
		}}})
	}))
	defer llm.Close()

	ctx, dir := context.Background(), t.TempDir()
	docs := filepath.Join(dir, "docs")
	if err := os.Mkdir(docs, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docs, "guide.md"), []byte("Evacuate the node before maintenance."), 0o644); err != nil {
		t.Fatal(err)
	}
	pages := map[string]string{
		"":     "Usage: tool [command]\n\nAvailable Commands:\n  move   Move things\n  gone   Has no page\n\nFlags:\n  -h, --help\n",
		"move": "Move things\n\nUsage: tool move [flags]\n\nFlags:\n      --to string   where to\n",
	}
	help := func(_ context.Context, path []string) (string, error) {
		if p, ok := pages[strings.Join(path, " ")]; ok {
			return p, nil
		}
		return "", errors.New("no such page")
	}
	agent := func(base, key string) *Agent {
		t.Helper()
		a, err := New(Config{
			LLMBaseURL: llm.URL, LLMModel: "m", LLMAPIKey: key, LLMReasoningEffort: "none", DisableEmbeddings: true,
			KnowledgeDBPath: filepath.Join(dir, base), SessionDBPath: filepath.Join(dir, base+".s"), DisableExecutionAudit: true,
			Domain: &Domain{Name: "d", EntityTypes: []string{"Pool", "Layer", "Device"}, RelationTypes: []string{"USES"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { a.Close() })
		return a
	}
	for _, base := range []string{"one.db", "two.db"} {
		a := agent(base, "k")
		if st, err := a.Sync(ctx, docs, SyncOptions{Source: "docs"}); err != nil || st.Added != 1 || st.Failed != 0 {
			t.Fatalf("%s: sync %+v, %v", base, st, err)
		}
		cli, err := a.IngestCLI(ctx, "tool", CLIOptions{Help: help})
		if err != nil || cli.Commands < 2 || strings.Join(cli.Failed, " ") != "gone" {
			t.Fatalf("%s: cli %+v, %v", base, cli, err)
		}
		if ok, err := a.RetypeEntity(ctx, "write cache", "Layer", "Device"); err != nil || !ok {
			t.Fatalf("%s: retype %v, %v", base, ok, err)
		}
		rep, _, err := a.ApplyMerges(ctx, []SpellingGroup{{Canonical: "storage pool", Aliases: []string{"StoragePool"}}}, false)
		if err != nil || rep.Merged != 1 {
			t.Fatalf("%s: merges %+v, %v", base, rep, err)
		}
		ranks, err := a.CheckRetrieval(ctx, []RetrievalCase{
			{Question: "maintenance", Expect: []string{"evacuate"}},
			{Question: "tool move", Expect: []string{"--to"}},
			{Question: "maintenance", Expect: []string{"not there"}},
		}, 5)
		if err != nil || ranks[0] == 0 || ranks[1] == 0 || ranks[2] != 0 {
			t.Fatalf("%s: ranks %v, %v", base, ranks, err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("%d model calls for one passage in two bases, want 1", n)
	}

	a := agent("three.db", "")
	if _, err := a.Sync(ctx, docs, SyncOptions{Source: "docs"}); err == nil {
		t.Error("a sync without a key silently left the graph out")
	}
	if st, err := a.Sync(ctx, docs, SyncOptions{Source: "docs", NoGraph: true}); err != nil || st.Added != 1 {
		t.Errorf("text only: %+v, %v", st, err)
	}
}
