package agents

import (
	"container/list"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/liliang-cn/agent-go/v3/pkg/agent"
	agdomain "github.com/liliang-cn/agent-go/v3/pkg/domain"

	"github.com/liliang-cn/steward/internal/cite"
	"github.com/liliang-cn/steward/internal/config"
	"github.com/liliang-cn/steward/internal/knowledge"
	"github.com/liliang-cn/steward/internal/textcut"
)

// Session-scoped knowledge working memory.
//
// agent-go's persisted session store saves only user and assistant text turns,
// not tool payloads from earlier rounds. When an operator follows up on a
// detail from a chunk or graph edge retrieved in the previous turn, the model
// has no record of what it already saw and re-issues the same searches.
//
// sessionMemory keeps a compact, bounded LRU summary of retrieved documents and
// graph facts per explicit sessionID and injects it via agent.ContextContributor
// as a run-start system message (so persisted user turns are never bloated).
//
// Empty sessionIDs — or contexts that do not carry WithKnowledgeSession — are
// never read or written. Relying on context rather than agent.ContextInput.SessionID
// is intentional: agent-go's startRun falls back to CurrentSessionID() when a
// one-shot run omits WithSessionID, which would otherwise leak working memory
// from a previous chat session into a stateless Ask/Stream("") call.

const (
	sessionMemMaxDocs         = 12
	sessionMemMaxEdges        = 16
	sessionMemMaxChars        = 2400
	sessionMemDocSnippetRunes = 160
	sessionMemMaxEntities     = 4
	sessionMemMaxSessions     = 256
	sessionMemIdleTTL         = 2 * time.Hour
)

type knowledgeSessionKey struct{}

// WithKnowledgeSession binds a caller-declared sessionID to ctx for cross-turn
// knowledge working memory. Passing an empty string explicitly disables session
// working memory for that call.
func WithKnowledgeSession(ctx context.Context, sessionID string) context.Context {
	return context.WithValue(ctx, knowledgeSessionKey{}, strings.TrimSpace(sessionID))
}

// EphemeralSessionID returns a unique one-shot session id for stateless calls
// (Ask, Diagnose, Stream/Chat with empty sessionID). Passing it to agent-go
// prevents startRun from falling back to the previous stateful session's
// history, while WithKnowledgeSession(ctx, "") keeps sessionMemory untouched.
func EphemeralSessionID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "oneshot-" + hex.EncodeToString(b[:])
}

func knowledgeSessionFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	sid, _ := ctx.Value(knowledgeSessionKey{}).(string)
	return strings.TrimSpace(sid)
}

type sessionDocFact struct {
	source   string
	cite     string
	snippet  string
	entities []string
}

type sessionEdgeFact struct {
	key  string
	text string
}

type sessionBucket struct {
	id        string
	gen       uint64
	touchedAt time.Time

	docs    *list.List
	docIdx  map[string]*list.Element
	edges   *list.List
	edgeIdx map[string]*list.Element
}

func newSessionBucket(id string, gen uint64, now time.Time) *sessionBucket {
	return &sessionBucket{
		id:        id,
		gen:       gen,
		touchedAt: now,
		docs:      list.New(),
		docIdx:    make(map[string]*list.Element),
		edges:     list.New(),
		edgeIdx:   make(map[string]*list.Element),
	}
}

func (b *sessionBucket) reset(gen uint64, now time.Time) {
	b.gen = gen
	b.touchedAt = now
	b.docs.Init()
	clear(b.docIdx)
	b.edges.Init()
	clear(b.edgeIdx)
}

func (b *sessionBucket) upsertDoc(f sessionDocFact, maxDocs int) {
	if f.source == "" {
		return
	}
	if el, ok := b.docIdx[f.source]; ok {
		el.Value = f
		b.docs.MoveToFront(el)
		return
	}
	el := b.docs.PushFront(f)
	b.docIdx[f.source] = el
	for b.docs.Len() > maxDocs {
		tail := b.docs.Back()
		if tail == nil {
			break
		}
		old := tail.Value.(sessionDocFact)
		delete(b.docIdx, old.source)
		b.docs.Remove(tail)
	}
}

func (b *sessionBucket) upsertEdge(text string, maxEdges int) {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return
	}
	key := strings.ToLower(text)
	f := sessionEdgeFact{key: key, text: text}
	if el, ok := b.edgeIdx[key]; ok {
		el.Value = f
		b.edges.MoveToFront(el)
		return
	}
	el := b.edges.PushFront(f)
	b.edgeIdx[key] = el
	for b.edges.Len() > maxEdges {
		tail := b.edges.Back()
		if tail == nil {
			break
		}
		old := tail.Value.(sessionEdgeFact)
		delete(b.edgeIdx, old.key)
		b.edges.Remove(tail)
	}
}

type sessionMemory struct {
	mu          sync.Mutex
	genFn       func() uint64
	now         func() time.Time
	maxDocs     int
	maxEdges    int
	maxChars    int
	maxSessions int
	idleTTL     time.Duration

	sessions map[string]*list.Element
	order    *list.List
}

func newSessionMemory(genFn func() uint64) *sessionMemory {
	return newSessionMemoryWithOptions(genFn, sessionMemMaxDocs, sessionMemMaxEdges, sessionMemMaxChars, sessionMemMaxSessions, sessionMemIdleTTL, time.Now)
}

func newSessionMemoryWithOptions(
	genFn func() uint64,
	maxDocs, maxEdges, maxChars, maxSessions int,
	idleTTL time.Duration,
	now func() time.Time,
) *sessionMemory {
	if maxDocs <= 0 {
		maxDocs = sessionMemMaxDocs
	}
	if maxEdges <= 0 {
		maxEdges = sessionMemMaxEdges
	}
	if maxChars <= 0 {
		maxChars = sessionMemMaxChars
	}
	if maxSessions <= 0 {
		maxSessions = sessionMemMaxSessions
	}
	if idleTTL <= 0 {
		idleTTL = sessionMemIdleTTL
	}
	if now == nil {
		now = time.Now
	}
	return &sessionMemory{
		genFn:       genFn,
		now:         now,
		maxDocs:     maxDocs,
		maxEdges:    maxEdges,
		maxChars:    maxChars,
		maxSessions: maxSessions,
		idleTTL:     idleTTL,
		sessions:    make(map[string]*list.Element),
		order:       list.New(),
	}
}

func (m *sessionMemory) currentGen() uint64 {
	if m == nil || m.genFn == nil {
		return 0
	}
	return m.genFn()
}

// RecordSearch stores compact document hits and one-hop graph relations from a
// knowledge_search result into sessionID's working memory. Empty sessionIDs,
// empty results, and stale generations are ignored.
func (m *sessionMemory) RecordSearch(sessionID string, gen uint64, gr *knowledge.GraphResult) {
	sessionID = strings.TrimSpace(sessionID)
	if m == nil || sessionID == "" || gr == nil || len(gr.Hits) == 0 {
		return
	}
	if cur := m.currentGen(); cur != gen {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	b := m.touchLocked(sessionID, gen, now)
	// Insert in reverse score order so the top-ranked hit stays closest to Front.
	for i := len(gr.Hits) - 1; i >= 0; i-- {
		h := gr.Hits[i]
		src := strings.TrimSpace(h.DocumentID)
		if src == "" {
			continue
		}
		snippet := compactSnippet(h.Content, sessionMemDocSnippetRunes)
		ents := dedupeLimited(h.Entities, sessionMemMaxEntities)
		b.upsertDoc(sessionDocFact{
			source:   src,
			cite:     cite.Label(src),
			snippet:  snippet,
			entities: ents,
		}, m.maxDocs)
	}
	for _, n := range gr.Neighbors {
		rel := formatNeighborFact(n)
		if rel != "" {
			b.upsertEdge(rel, m.maxEdges)
		}
	}
	m.evictIdleLocked(now)
}

// RecordWalk stores compact graph edges discovered by graph_walk into
// sessionID's working memory. Empty sessionIDs, empty steps, and stale
// generations are ignored.
func (m *sessionMemory) RecordWalk(sessionID string, gen uint64, res *knowledge.WalkResult) {
	sessionID = strings.TrimSpace(sessionID)
	if m == nil || sessionID == "" || res == nil || len(res.Steps) == 0 {
		return
	}
	if cur := m.currentGen(); cur != gen {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	b := m.touchLocked(sessionID, gen, now)
	for i := len(res.Steps) - 1; i >= 0; i-- {
		st := res.Steps[i]
		text := strings.TrimSpace(st.Relation)
		if text == "" && res.From != "" && st.Name != "" {
			text = fmt.Sprintf("%s -> %s (%s)", res.From, st.Name, st.Type)
		}
		if text != "" {
			b.upsertEdge(text, m.maxEdges)
		}
	}
	m.evictIdleLocked(now)
}

// Render builds a bounded, deterministic context block for sessionID. Returns
// empty when sessionID is empty, has no entries, expired, or its entries belong
// to an outdated KB generation.
func (m *sessionMemory) Render(sessionID string) (text string, docs, edges int) {
	sessionID = strings.TrimSpace(sessionID)
	if m == nil || sessionID == "" {
		return "", 0, 0
	}
	curGen := m.currentGen()

	m.mu.Lock()
	defer m.mu.Unlock()

	el, ok := m.sessions[sessionID]
	if !ok {
		return "", 0, 0
	}
	now := m.now()
	b := el.Value.(*sessionBucket)
	if now.Sub(b.touchedAt) >= m.idleTTL || b.gen != curGen {
		m.removeSessionLocked(el)
		return "", 0, 0
	}
	if b.docs.Len() == 0 && b.edges.Len() == 0 {
		return "", 0, 0
	}
	b.touchedAt = now
	m.order.MoveToFront(el)

	const header = "Prior knowledge retrieved earlier in this session (already verified from the knowledge base; reuse these [cite] labels and full sources when answering follow-ups, and only re-query knowledge_search or graph_walk when you need missing details or a new topic):\n"

	var out strings.Builder
	out.WriteString(header)
	used := len([]rune(header))

	appendLine := func(line string) bool {
		n := len([]rune(line))
		if used+n > m.maxChars {
			return false
		}
		out.WriteString(line)
		used += n
		return true
	}

	if b.docs.Len() > 0 {
		var docLines []string
		for e := b.docs.Front(); e != nil; e = e.Next() {
			f := e.Value.(sessionDocFact)
			var line strings.Builder
			fmt.Fprintf(&line, "- [%s] %s", f.cite, f.source)
			if f.snippet != "" {
				fmt.Fprintf(&line, ": %s", f.snippet)
			}
			if len(f.entities) > 0 {
				fmt.Fprintf(&line, " (entities: %s)", strings.Join(f.entities, ", "))
			}
			line.WriteByte('\n')
			docLines = append(docLines, line.String())
		}
		if len(docLines) > 0 && appendLine("Documents:\n") {
			for _, l := range docLines {
				if !appendLine(l) {
					break
				}
				docs++
			}
		}
	}

	if b.edges.Len() > 0 {
		var edgeLines []string
		for e := b.edges.Front(); e != nil; e = e.Next() {
			f := e.Value.(sessionEdgeFact)
			edgeLines = append(edgeLines, "- "+f.text+"\n")
		}
		if len(edgeLines) > 0 && appendLine("Graph facts:\n") {
			for _, l := range edgeLines {
				if !appendLine(l) {
					break
				}
				edges++
			}
		}
	}

	if docs == 0 && edges == 0 {
		return "", 0, 0
	}
	return strings.TrimRight(out.String(), "\n"), docs, edges
}

func (m *sessionMemory) touchLocked(sessionID string, gen uint64, now time.Time) *sessionBucket {
	if el, ok := m.sessions[sessionID]; ok {
		b := el.Value.(*sessionBucket)
		if b.gen != gen || now.Sub(b.touchedAt) >= m.idleTTL {
			b.reset(gen, now)
		} else {
			b.touchedAt = now
		}
		m.order.MoveToFront(el)
		return b
	}
	b := newSessionBucket(sessionID, gen, now)
	el := m.order.PushFront(b)
	m.sessions[sessionID] = el
	for m.order.Len() > m.maxSessions {
		m.removeSessionLocked(m.order.Back())
	}
	return b
}

func (m *sessionMemory) evictIdleLocked(now time.Time) {
	for tail := m.order.Back(); tail != nil; {
		prev := tail.Prev()
		b := tail.Value.(*sessionBucket)
		if now.Sub(b.touchedAt) >= m.idleTTL {
			m.removeSessionLocked(tail)
		} else {
			break
		}
		tail = prev
	}
}

func (m *sessionMemory) removeSessionLocked(el *list.Element) {
	if el == nil {
		return
	}
	b := el.Value.(*sessionBucket)
	delete(m.sessions, b.id)
	m.order.Remove(el)
}

func compactSnippet(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	return textcut.Ellipsis(s, maxRunes)
}

func dedupeLimited(in []string, limit int) []string {
	if len(in) == 0 || limit <= 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, min(len(in), limit))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		k := strings.ToLower(s)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, s)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func formatNeighborFact(n knowledge.Neighbor) string {
	name := strings.TrimSpace(n.Name)
	if name == "" {
		name = strings.TrimSpace(n.ID)
	}
	if name == "" || strings.TrimSpace(n.Via) == "" {
		return ""
	}
	if n.Direction == knowledge.DirectionIncoming {
		return fmt.Sprintf("%q %s a retrieved chunk", name, n.Via)
	}
	return fmt.Sprintf("a retrieved chunk %s %q", n.Via, name)
}

func debugLoggingEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(config.Getenv("STEWARD_DEBUG"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// sessionKnowledgeExtension plugs sessionMemory into agent-go's run-start
// context assembly without polluting persisted user history.
type sessionKnowledgeExtension struct {
	mem *sessionMemory
}

func (e *sessionKnowledgeExtension) Name() string { return "steward_session_knowledge" }

func (e *sessionKnowledgeExtension) ContributeContext(ctx context.Context, _ agent.ContextInput) ([]agdomain.Message, error) {
	sid := knowledgeSessionFromContext(ctx)
	if sid == "" {
		return nil, nil
	}
	text, docs, edges := e.mem.Render(sid)
	if text == "" {
		return nil, nil
	}
	if debugLoggingEnabled() {
		log.Printf("[steward]   ↺ session_memory inject: session=%q docs=%d edges=%d chars=%d gen=%d",
			sid, docs, edges, len([]rune(text)), e.mem.currentGen())
	}
	return []agdomain.Message{{Role: "system", Content: text}}, nil
}
