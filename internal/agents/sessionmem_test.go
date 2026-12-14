package agents

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/liliang-cn/agent-go/v3/pkg/agent"
	agdomain "github.com/liliang-cn/agent-go/v3/pkg/domain"

	"github.com/liliang-cn/steward/internal/knowledge"
)

func TestSessionMemoryCrossTurnReuseAndIsolation(t *testing.T) {
	var gen atomic.Uint64
	mem := newSessionMemory(gen.Load)

	// Empty sessionID must never record or render anything.
	mem.RecordSearch("", gen.Load(), &knowledge.GraphResult{
		Hits: []knowledge.Hit{{DocumentID: "docs/secret.md", Content: "must not leak"}},
	})
	if text, _, _ := mem.Render(""); text != "" {
		t.Fatalf("empty session rendered %q, want empty", text)
	}

	// Record search + walk for session-A.
	mem.RecordSearch("session-A", gen.Load(), &knowledge.GraphResult{
		Hits: []knowledge.Hit{{
			DocumentID: "docs/drbd-quorum.md",
			Content:    "Set quorum majority to prevent split-brain during network partition.",
			Entities:   []string{"DRBD", "quorum"},
		}},
		Neighbors: []knowledge.Neighbor{{
			ID:        "n1",
			Name:      "drbd-reactor",
			Via:       "manages",
			Direction: knowledge.DirectionIncoming,
		}},
	})
	mem.RecordWalk("session-A", gen.Load(), &knowledge.WalkResult{
		From:  "r0",
		Match: "exact",
		Steps: []knowledge.WalkStep{{Name: "tank", Type: "StoragePool", Relation: "tank backs r0"}},
	})

	textA, docsA, edgesA := mem.Render("session-A")
	if docsA != 1 || edgesA != 2 {
		t.Fatalf("session-A counts = (%d, %d), want (1, 2)\n%s", docsA, edgesA, textA)
	}
	for _, want := range []string{"[drbd-quorum]", "docs/drbd-quorum.md", "tank backs r0", `"drbd-reactor" manages a retrieved chunk`} {
		if !strings.Contains(textA, want) {
			t.Errorf("session-A render missing %q:\n%s", want, textA)
		}
	}

	// Different session and empty session see nothing.
	if textB, _, _ := mem.Render("session-B"); textB != "" {
		t.Fatalf("session-B leaked session-A memory: %q", textB)
	}
	if textEmpty, _, _ := mem.Render(""); textEmpty != "" {
		t.Fatalf("empty session leaked memory: %q", textEmpty)
	}
}

func TestSessionMemoryLRUAndBudgetCaps(t *testing.T) {
	var gen atomic.Uint64
	mem := newSessionMemoryWithOptions(gen.Load, 2, 2, 2400, 2, time.Hour, time.Now)

	for _, doc := range []string{"doc1.md", "doc2.md"} {
		mem.RecordSearch("s1", gen.Load(), &knowledge.GraphResult{
			Hits: []knowledge.Hit{{DocumentID: doc, Content: "content of " + doc}},
		})
	}
	// Refresh doc1.md so doc2.md becomes LRU, then insert doc3.md -> evicts doc2.md.
	mem.RecordSearch("s1", gen.Load(), &knowledge.GraphResult{
		Hits: []knowledge.Hit{{DocumentID: "doc1.md", Content: "refreshed content"}},
	})
	mem.RecordSearch("s1", gen.Load(), &knowledge.GraphResult{
		Hits: []knowledge.Hit{{DocumentID: "doc3.md", Content: "content of doc3"}},
	})

	text, docs, _ := mem.Render("s1")
	if docs != 2 {
		t.Fatalf("docs = %d, want 2:\n%s", docs, text)
	}
	if strings.Contains(text, "doc2.md") {
		t.Errorf("expected doc2.md to be evicted by LRU:\n%s", text)
	}
	if !strings.Contains(text, "doc1.md") || !strings.Contains(text, "doc3.md") {
		t.Errorf("expected doc1.md and doc3.md to survive:\n%s", text)
	}

	// Enforce strict character budget.
	tight := newSessionMemoryWithOptions(gen.Load, 10, 10, 320, 4, time.Hour, time.Now)
	for i := range 6 {
		tight.RecordSearch("s1", gen.Load(), &knowledge.GraphResult{
			Hits: []knowledge.Hit{{
				DocumentID: fmt.Sprintf("docs/long-%d.md", i),
				Content:    strings.Repeat("word ", 60),
			}},
		})
	}
	rendered, _, _ := tight.Render("s1")
	if len([]rune(rendered)) > 320 {
		t.Fatalf("rendered length = %d runes, exceeded cap 320", len([]rune(rendered)))
	}
}

func TestSessionMemoryInvalidatesOnGenerationAndTTL(t *testing.T) {
	var gen atomic.Uint64
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	mem := newSessionMemoryWithOptions(gen.Load, 8, 8, 2400, 8, 30*time.Minute, func() time.Time { return now })

	mem.RecordSearch("s1", gen.Load(), &knowledge.GraphResult{
		Hits: []knowledge.Hit{{DocumentID: "docs/old.md", Content: "old fact"}},
	})
	if text, _, _ := mem.Render("s1"); text == "" {
		t.Fatal("expected working memory before bump")
	}

	// KB mutation invalidates working memory immediately.
	gen.Add(1)
	if text, _, _ := mem.Render("s1"); text != "" {
		t.Fatalf("expected working memory cleared after KB generation bump, got: %q", text)
	}

	// Fresh write under new generation expires past idleTTL.
	mem.RecordSearch("s1", gen.Load(), &knowledge.GraphResult{
		Hits: []knowledge.Hit{{DocumentID: "docs/new.md", Content: "new fact"}},
	})
	now = now.Add(31 * time.Minute)
	if text, _, _ := mem.Render("s1"); text != "" {
		t.Fatalf("expected working memory expired past idleTTL, got: %q", text)
	}
}

// recordingScriptLLM scripts tool calls on turn 1 and records every system/user
// message delivered by agent-go across turns so we can assert exact working-memory
// injection and stateless isolation.
type recordingScriptLLM struct {
	mu           sync.Mutex
	turn         int
	seenMessages [][]agdomain.Message
}

func (l *recordingScriptLLM) Generate(context.Context, string, *agdomain.GenerationOptions) (string, error) {
	return "ok", nil
}
func (l *recordingScriptLLM) Stream(context.Context, string, *agdomain.GenerationOptions, func(string)) error {
	return nil
}
func (l *recordingScriptLLM) GenerateStructured(context.Context, string, interface{}, *agdomain.GenerationOptions) (*agdomain.StructuredResult, error) {
	return &agdomain.StructuredResult{}, nil
}
func (l *recordingScriptLLM) RecognizeIntent(context.Context, string) (*agdomain.IntentResult, error) {
	return &agdomain.IntentResult{}, nil
}
func (l *recordingScriptLLM) StreamWithTools(ctx context.Context, msgs []agdomain.Message, tools []agdomain.ToolDefinition, opts *agdomain.GenerationOptions, cb agdomain.ToolCallCallback) error {
	res, err := l.GenerateWithTools(ctx, msgs, tools, opts)
	if err != nil {
		return err
	}
	if cb != nil {
		return cb(res)
	}
	return nil
}
func (l *recordingScriptLLM) GenerateWithTools(_ context.Context, msgs []agdomain.Message, _ []agdomain.ToolDefinition, _ *agdomain.GenerationOptions) (*agdomain.GenerationResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	copied := append([]agdomain.Message(nil), msgs...)
	l.seenMessages = append(l.seenMessages, copied)
	l.turn++

	// Call 1 (round 1, step 1): invoke knowledge_search and graph_walk.
	if l.turn == 1 {
		return &agdomain.GenerationResult{
			ToolCalls: []agdomain.ToolCall{
				{
					ID:   "call-search-1",
					Type: "function",
					Function: agdomain.FunctionCall{
						Name:      "knowledge_search",
						Arguments: map[string]interface{}{"query": "drbd split brain"},
					},
				},
				{
					ID:   "call-walk-1",
					Type: "function",
					Function: agdomain.FunctionCall{
						Name:      "graph_walk",
						Arguments: map[string]interface{}{"entity": "r0", "relation": "backs", "direction": "in"},
					},
				},
			},
		}, nil
	}
	return &agdomain.GenerationResult{Content: fmt.Sprintf("answer-%d", l.turn)}, nil
}

func messagesContain(msgs []agdomain.Message, role, substr string) bool {
	for _, m := range msgs {
		if (role == "" || m.Role == role) && strings.Contains(m.Content, substr) {
			return true
		}
	}
	return false
}

// End-to-end test over real agent.Service + ContextContributor:
//   - Turn 1 (session-A) calls knowledge_search + graph_walk and populates working memory.
//   - Turn 2 (session-A) receives prior facts in system context without bloating user messages.
//   - Turn 3 (empty sessionID immediately after session-A) does NOT inherit session-A's working memory.
//   - Turn 4 (session-B) does NOT see session-A's working memory.
//   - Turn 5 (after KB generation bump) clears session-A's stale working memory.
func TestSessionMemoryEndToEndWithAgentService(t *testing.T) {
	q := &stubKBQuerier{}
	cache := newKBCache()
	mem := newSessionMemory(q.Generation)
	llm := &recordingScriptLLM{}

	svc, err := agent.New("steward").
		WithSystemPrompt("You are a storage ops assistant.").
		WithLLM(llm).
		WithConstraintExtraction(false).
		WithDBPath(filepath.Join(t.TempDir(), "agent.db")).
		WithExtensions(&sessionKnowledgeExtension{mem: mem}).
		Build()
	if err != nil {
		t.Fatalf("build agent service: %v", err)
	}
	defer svc.Close()

	svc.AddToolWithMetadata("knowledge_search", "search kb",
		map[string]interface{}{"type": "object", "properties": map[string]interface{}{"query": map[string]interface{}{"type": "string"}}},
		knowledgeSearchHandler(q, cache, mem),
		agent.ToolMetadata{ReadOnly: true, ConcurrencySafe: true})
	svc.AddToolWithMetadata("graph_walk", "walk graph",
		map[string]interface{}{"type": "object", "properties": map[string]interface{}{"entity": map[string]interface{}{"type": "string"}, "relation": map[string]interface{}{"type": "string"}, "direction": map[string]interface{}{"type": "string"}}},
		graphWalkHandler(q, cache, mem),
		agent.ToolMetadata{ReadOnly: true, ConcurrencySafe: true})

	// Turn 1: session-A populates knowledge working memory via tool calls.
	ctxA := WithKnowledgeSession(context.Background(), "session-A")
	if _, err := svc.Run(ctxA, "why did drbd split brain happen?", agent.WithSessionID("session-A"), agent.WithMaxTurns(4)); err != nil {
		t.Fatalf("turn 1: %v", err)
	}

	// Turn 2: follow-up in session-A must see prior docs + graph facts as system context.
	idxBeforeTurn2 := len(llm.seenMessages)
	if _, err := svc.Run(ctxA, "tell me more about that doc", agent.WithSessionID("session-A"), agent.WithMaxTurns(4)); err != nil {
		t.Fatalf("turn 2: %v", err)
	}
	turn2Msgs := llm.seenMessages[idxBeforeTurn2]
	if !messagesContain(turn2Msgs, "system", "docs/drbd.md") || !messagesContain(turn2Msgs, "system", "tank backs r0") {
		t.Fatalf("turn 2 did not inject session-A working memory into system context: %+v", turn2Msgs)
	}
	if messagesContain(turn2Msgs, "user", "Prior knowledge retrieved earlier") {
		t.Fatalf("working memory must not pollute persisted user messages: %+v", turn2Msgs)
	}

	// Turn 3a: even if a bare svc.Ask omits WithSessionID (so agent-go falls back
	// to CurrentSessionID()), WithKnowledgeSession(ctx, "") still prevents the
	// extension from injecting session-A's working memory into system context.
	idxBeforeTurn3a := len(llm.seenMessages)
	ctxEmpty := WithKnowledgeSession(context.Background(), "")
	if _, err := svc.Ask(ctxEmpty, "bare stateless question"); err != nil {
		t.Fatalf("turn 3a (bare stateless): %v", err)
	}
	turn3aMsgs := llm.seenMessages[idxBeforeTurn3a]
	if messagesContain(turn3aMsgs, "system", "Prior knowledge retrieved earlier") {
		t.Fatalf("bare empty-session call injected session-A working memory: %+v", turn3aMsgs)
	}

	// Turn 3b: full stateless call (how steward.Ask / Stream(ctx, "", ...) runs)
	// uses EphemeralSessionID + empty knowledge session: zero leakage in any message.
	idxBeforeTurn3b := len(llm.seenMessages)
	if _, err := svc.Run(ctxEmpty, "stateless question", agent.WithSessionID(EphemeralSessionID()), agent.WithMaxTurns(4)); err != nil {
		t.Fatalf("turn 3b (ephemeral stateless): %v", err)
	}
	turn3bMsgs := llm.seenMessages[idxBeforeTurn3b]
	if messagesContain(turn3bMsgs, "", "docs/drbd.md") || messagesContain(turn3bMsgs, "", "tank backs r0") {
		t.Fatalf("stateless empty-session call leaked session-A context: %+v", turn3bMsgs)
	}

	// Turn 4: separate session-B must not see session-A.
	idxBeforeTurn4 := len(llm.seenMessages)
	ctxB := WithKnowledgeSession(context.Background(), "session-B")
	if _, err := svc.Run(ctxB, "question in session B", agent.WithSessionID("session-B"), agent.WithMaxTurns(4)); err != nil {
		t.Fatalf("turn 4 (session-B): %v", err)
	}
	turn4Msgs := llm.seenMessages[idxBeforeTurn4]
	if messagesContain(turn4Msgs, "", "docs/drbd.md") || messagesContain(turn4Msgs, "", "tank backs r0") {
		t.Fatalf("session-B leaked session-A working memory: %+v", turn4Msgs)
	}

	// Turn 5: after KB generation bump, session-A's old working memory is invalidated.
	q.Bump()
	idxBeforeTurn5 := len(llm.seenMessages)
	if _, err := svc.Run(ctxA, "follow-up after KB update", agent.WithSessionID("session-A"), agent.WithMaxTurns(4)); err != nil {
		t.Fatalf("turn 5 (post-bump): %v", err)
	}
	turn5Msgs := llm.seenMessages[idxBeforeTurn5]
	if messagesContain(turn5Msgs, "system", "Prior knowledge retrieved earlier") {
		t.Fatalf("stale working memory survived KB generation bump: %+v", turn5Msgs)
	}
}

func TestSessionMemoryConcurrentRace(t *testing.T) {
	var gen atomic.Uint64
	mem := newSessionMemory(gen.Load)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sid := fmt.Sprintf("sess-%d", id%3)
			for j := range 60 {
				if j%20 == 0 {
					gen.Add(1)
				}
				g := gen.Load()
				mem.RecordSearch(sid, g, &knowledge.GraphResult{
					Hits: []knowledge.Hit{{DocumentID: fmt.Sprintf("doc-%d.md", j%5), Content: "fact"}},
				})
				mem.RecordWalk(sid, g, &knowledge.WalkResult{
					From:  "r0",
					Steps: []knowledge.WalkStep{{Name: "tank", Relation: fmt.Sprintf("tank backs r%d", j%4)}},
				})
				_, _, _ = mem.Render(sid)
				_, _, _ = mem.Render("")
			}
		}(i)
	}
	wg.Wait()
}
