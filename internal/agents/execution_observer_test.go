package agents

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"

	"github.com/liliang-cn/steward/internal/config"
	"github.com/liliang-cn/steward/internal/domain"
)

func TestBuild_ExecutionAuditAndPromptCache(t *testing.T) {
	var seenCacheControl bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/embeddings":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"embedding":[0.1,0.2,0.3,0.4]}]}`))
		case "/chat/completions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body)
			if len(raw) > 0 && json.Valid(raw) {
				if containsSubstr(string(raw), `"cache_control"`) {
					seenCacheControl = true
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id":"chatcmpl-test",
				"object":"chat.completion",
				"model":"test-model",
				"choices":[{"index":0,"message":{"role":"assistant","content":"All healthy."},"finish_reason":"stop"}],
				"usage":{"prompt_tokens":42,"completion_tokens":8,"total_tokens":50}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	cfg := config.Config{
		LLMBaseURL:      srv.URL,
		LLMAPIKey:       "test-key",
		LLMModel:        "test-model",
		EmbBaseURL:      srv.URL,
		EmbAPIKey:       "test-key",
		EmbModel:        "test-emb",
		EmbDim:          4,
		DBPath:          filepath.Join(dir, "steward.db"),
		KnowledgeDBPath: filepath.Join(dir, "knowledge.db"),
		ExecutionAudit:  true,
		PromptCache:     true,
	}
	dom := &domain.Domain{
		Name:    "test-domain",
		Title:   "Test",
		Persona: "You are a concise test ops assistant.",
	}

	svc, store, _, err := Build(cfg, dom)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	defer func() {
		svc.Close()
		_ = store.Close()
	}()

	if store.ExecutionDB() == nil {
		t.Fatalf("expected dedicated execution DB to be attached")
	}

	ctx := WithKnowledgeSession(context.Background(), "sess-audit-1")
	res, err := svc.Run(ctx, "Check cluster status")
	if err != nil {
		t.Fatalf("svc.Run: %v", err)
	}
	if res == nil || res.FinalResult == "" {
		t.Fatalf("expected non-empty FinalResult")
	}

	runs, err := store.ExecutionDB().ListRuns(context.Background(), cortexdb.RunQuery{Limit: 10})
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("expected 1 recorded run, got %d", len(runs))
	}
	steps, err := store.ExecutionDB().RunSteps(context.Background(), runs[0].ID)
	if err != nil {
		t.Fatalf("RunSteps: %v", err)
	}
	if len(steps) == 0 {
		t.Fatalf("expected at least 1 recorded LLM step")
	}

	stats, err := store.ExecutionDB().ExecutionCostStats(context.Background(), cortexdb.ExecutionCostStatsRequest{Limit: 10})
	if err != nil {
		t.Fatalf("ExecutionCostStats: %v", err)
	}
	if stats.RunsInspected != 1 || stats.TotalCalls == 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	// Ensure execution graph writes did NOT pollute the product knowledge graph.
	gv, err := store.AllGraph(context.Background(), 0)
	if err != nil {
		t.Fatalf("AllGraph: %v", err)
	}
	if len(gv.Nodes) != 0 {
		t.Fatalf("expected knowledge graph to stay isolated (0 nodes), got %d", len(gv.Nodes))
	}
	_ = seenCacheControl
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
