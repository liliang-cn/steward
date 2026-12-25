// Package httpapi exposes the agent over HTTP: a thin JSON layer over the same
// agent.Service + knowledge.Store the CLI uses. It is product-agnostic — the
// active domain is whatever was loaded into the service.
package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/liliang-cn/agent-go/v3/pkg/agent"

	"github.com/liliang-cn/steward/internal/agents"
	"github.com/liliang-cn/steward/internal/cite"
	"github.com/liliang-cn/steward/internal/domain"
	"github.com/liliang-cn/steward/internal/knowledge"
	"github.com/liliang-cn/steward/internal/loganalyze"
	"github.com/liliang-cn/steward/internal/systems"
	"github.com/liliang-cn/steward/internal/textcut"
)

// Server holds the shared agent + knowledge store behind the HTTP handlers.
// svc may be nil (no LLM key): the LLM-backed endpoints then return 503 while the
// search endpoints keep working.
type Server struct {
	svc        *agent.Service
	store      *knowledge.Store
	dom        *domain.Domain
	convMemory bool // cross-session conversation memory on /chat
	opts       Options
	limiter    *ipLimiter    // rate limit on LLM endpoints
	analyzing  chan struct{} // slots for log analysis
	chats      attached      // what was attached to recent chats
	mu         sync.Mutex    // serializes LLM agent runs (one ReAct loop at a time)
}

// Options is what a Server allows and to whom. The zero value is the closed one.
type Options struct {
	// ConvMemory recalls past turns of any conversation, by anyone, on /chat.
	ConvMemory bool
	// Static is the built web UI served at / (the API lives under /api).
	Static fs.FS
	// RatePerMin caps LLM requests per user, or per client IP without User. 0 = no cap.
	RatePerMin int
	// MaxUpload caps an uploaded log in bytes. 0 = no cap.
	MaxUpload int64
	// ServerPaths lets /analyze-log read a path on this machine.
	ServerPaths bool
	// Runs serves the recorded runs, which hold everybody's questions.
	Runs bool
	// User names who sent a request. With it, a chat belongs to its user, and a
	// request without a name is refused.
	User func(*http.Request) string
	// SignOut is where the web UI posts to sign out.
	SignOut string
	// HasLLM says whether an AI service is set up right now; nil means that it is
	// whenever the server has a service.
	HasLLM func() bool
	// Title is the name on the page right now; nil means the domain's.
	Title func() string
	// Settings serves /settings, for those MayConfigure names.
	Settings     http.Handler
	MayConfigure func(*http.Request) bool
	// Systems serves /systems and lets a chat be about one of them.
	Systems *systems.Store
}

// New builds a Server. Pass svc=nil for a search-only (no-LLM) deployment.
func New(svc *agent.Service, store *knowledge.Store, dom *domain.Domain, o Options) *Server {
	return &Server{svc: svc, store: store, dom: dom, convMemory: o.ConvMemory, opts: o, limiter: newIPLimiter(o.RatePerMin), analyzing: make(chan struct{}, 2)}
}

func (s *Server) hasLLM() bool {
	return s.svc != nil && (s.opts.HasLLM == nil || s.opts.HasLLM())
}

func (s *Server) user(r *http.Request) string {
	if s.opts.User == nil {
		return ""
	}
	return s.opts.User(r)
}

// session is the id a chat is kept under. The client picks sid, so with users it
// is tied to the one asking: knowing another user's id does not open their chat.
func (s *Server) session(r *http.Request, sid string) string {
	if s.opts.User == nil {
		return sid
	}
	h := sha256.Sum256([]byte(s.user(r) + "\x00" + sid))
	return "user-" + hex.EncodeToString(h[:16])
}

// ── per-IP rate limiter (sliding 60s window) ──

type ipLimiter struct {
	mu     sync.Mutex
	perMin int
	hits   map[string][]int64
}

func newIPLimiter(perMin int) *ipLimiter {
	return &ipLimiter{perMin: perMin, hits: make(map[string][]int64)}
}

func (l *ipLimiter) allow(ip string) bool {
	if l.perMin <= 0 {
		return true
	}
	now := time.Now().Unix()
	cutoff := now - 60
	l.mu.Lock()
	defer l.mu.Unlock()
	kept := l.hits[ip][:0]
	for _, t := range l.hits[ip] {
		if t > cutoff {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.perMin {
		l.hits[ip] = kept
		return false
	}
	l.hits[ip] = append(kept, now)
	return true
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// limited wraps an LLM-endpoint handler with the rate limit.
func (s *Server) limited(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		who := s.user(r)
		if s.opts.User == nil {
			who = clientIP(r)
		}
		if !s.limiter.allow(who) {
			writeErr(w, http.StatusTooManyRequests, "rate limit exceeded — slow down")
			return
		}
		next(w, r)
	}
}

// Routes mounts the JSON API under /api and the embedded web UI at /.
func (s *Server) Routes() http.Handler {
	api := http.NewServeMux()
	api.HandleFunc("/healthz", s.handleHealth)
	api.HandleFunc("/ask", s.limited(s.handleAsk))
	api.HandleFunc("/ask/stream", s.limited(s.handleAskStream))   // SSE token stream
	api.HandleFunc("/diagnose", s.limited(s.handleAsk))           // same loop, troubleshooting framing
	api.HandleFunc("/chat", s.limited(s.handleChat))              // multi-turn (session history kept)
	api.HandleFunc("/chat/stream", s.limited(s.handleChatStream)) // multi-turn, raw text stream (Vercel AI SDK)
	api.HandleFunc("/search", s.handleSearch)
	api.HandleFunc("/search-graph", s.handleSearchGraph)
	api.HandleFunc("/graph/all", s.handleGraphAll)       // entire graph
	api.HandleFunc("/graph", s.handleGraph)              // subgraph seeded by ?q=
	api.HandleFunc("/graph/expand", s.handleGraphExpand) // one-hop expand ?id=
	api.HandleFunc("/analyze-log", s.limited(s.handleAnalyzeLog))
	if s.opts.Settings != nil {
		api.Handle("/settings", s.opts.Settings)
	}
	if s.opts.Systems != nil {
		s.systemRoutes(api)
	}
	if s.opts.Runs {
		api.HandleFunc("/runs", s.handleRuns)
		api.HandleFunc("/runs/stats", s.handleRunsStats)
		api.HandleFunc("/runs/detail", s.handleRunDetail)
	}

	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", api))
	if s.opts.Static != nil {
		mux.Handle("/", spaHandler(s.opts.Static))
	}
	if s.opts.User == nil {
		return logRequests(mux)
	}
	return logRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Other pages load the widget before anyone signs in; it holds nothing.
		if s.user(r) == "" && r.URL.Path != "/widget.js" {
			writeErr(w, http.StatusUnauthorized, "sign in first")
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

// spaHandler serves static files from fsys, falling back to index.html so the
// single-page app loads at any path.
func spaHandler(fsys fs.FS) http.Handler {
	fileServer := http.FileServer(http.FS(fsys))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(fsys, p); err != nil {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			http.ServeFileFS(w, r2, fsys, "index.html")
			return
		}
		fileServer.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	var sys map[string]string
	if o := s.opts.Systems; o != nil {
		sys = map[string]string{"label": o.Label(), "singular": o.Singular()}
	}
	title := s.dom.Title
	if s.opts.Title != nil {
		title = s.opts.Title()
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "ok",
		"domain": s.dom.Name,
		"title":  title,
		"probes": len(s.dom.Probes),
		"llm":    s.hasLLM(),
		"user":   s.user(r),

		"sign_out": s.opts.SignOut,
		"settings": s.opts.Settings != nil && s.mayConfigure(r),
		"systems":  sys,
	})
}

type askRequest struct {
	Question string `json:"question"`
}

func (s *Server) handleAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	if !s.hasLLM() {
		writeErr(w, http.StatusServiceUnavailable, "no LLM configured: set STEWARD_LLM_API_KEY")
		return
	}
	var req askRequest
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Question) == "" {
		writeErr(w, http.StatusBadRequest, "question is required")
		return
	}
	s.mu.Lock()
	res, err := s.svc.Run(agents.WithKnowledgeSession(r.Context(), ""), req.Question,
		agent.WithSessionID(agents.EphemeralSessionID()))
	s.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "ask failed: "+err.Error())
		return
	}
	answer := res.Text()
	answer += agents.CommandNote(r.Context(), s.store, answer)
	writeJSON(w, http.StatusOK, map[string]interface{}{"answer": answer})
}

type chatRequest struct {
	SessionID string `json:"session_id"`
	Message   string `json:"message"`
}

// handleChat is multi-turn: each call runs under a session_id whose conversation
// history agent-go loads and persists (in its own session store at STEWARD_DB_PATH),
// so follow-up turns remember earlier ones. A new session_id is minted when the
// client omits it and returned for reuse.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	if !s.hasLLM() {
		writeErr(w, http.StatusServiceUnavailable, "no LLM configured: set STEWARD_LLM_API_KEY")
		return
	}
	var req chatRequest
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Message) == "" {
		writeErr(w, http.StatusBadRequest, "message is required")
		return
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = newSessionID()
	}
	own := s.session(r, sid)

	// Cross-session recall: pull semantically relevant turns from any past
	// conversation and prepend them as optional context (best-effort).
	message := req.Message
	recalled := 0
	if s.convMemory {
		if turns, rerr := s.store.RecallTurns(r.Context(), req.Message, 4); rerr == nil && len(turns) > 0 {
			var b strings.Builder
			b.WriteString("Context recalled from earlier conversations (use if relevant, otherwise ignore):\n")
			for _, t := range turns {
				b.WriteString(fmt.Sprintf("- [%s] %s\n", t.Role, truncate(t.Content, 240)))
			}
			b.WriteString("\nCurrent message:\n")
			b.WriteString(req.Message)
			message = b.String()
			recalled = len(turns)
		}
	}

	s.mu.Lock()
	res, err := s.svc.Run(agents.WithKnowledgeSession(r.Context(), own), message, agent.WithSessionID(own))
	s.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusBadGateway, "chat failed: "+err.Error())
		return
	}
	answer := res.Text()
	answer += agents.CommandNote(r.Context(), s.store, answer)

	// Persist this turn into the shared conversation memory (best-effort).
	if s.convMemory {
		_ = s.store.SaveTurn(r.Context(), own, "user", req.Message)
		_ = s.store.SaveTurn(r.Context(), own, "assistant", answer)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"session_id": sid,
		"answer":     answer,
		"recalled":   recalled,
	})
}

// truncate shortens s to at most n runes for compact recall context.
func truncate(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	return textcut.Ellipsis(s, n)
}

// augmentWithRecall prepends cross-session recalled context to a message (when
// enabled) and returns the augmented message plus the recall count.
func (s *Server) augmentWithRecall(ctx context.Context, msg string) (string, int) {
	if !s.convMemory {
		return msg, 0
	}
	turns, err := s.store.RecallTurns(ctx, msg, 4)
	if err != nil || len(turns) == 0 {
		return msg, 0
	}
	var b strings.Builder
	b.WriteString("Context recalled from earlier conversations (use if relevant, otherwise ignore):\n")
	for _, t := range turns {
		b.WriteString(fmt.Sprintf("- [%s] %s\n", t.Role, truncate(t.Content, 240)))
	}
	b.WriteString("\nCurrent message:\n")
	b.WriteString(msg)
	return b.String(), len(turns)
}

// aiMessage matches the Vercel AI SDK useChat POST body ({messages:[{role,content}]}).
type aiChatBody struct {
	Messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
	Message   string `json:"message"`
	SessionID string `json:"session_id"`
	System    string `json:"system"` // id of the one the chat is about
}

// handleChatStream is /chat for the Vercel AI SDK: it accepts the SDK's
// {messages,...} body (or {message}), runs the agent under session_id, and writes
// the answer as a raw text stream (AI SDK streamProtocol:'text'). Cross-session
// recall + persistence apply. session_id echoes back via the X-Session-Id header.
func (s *Server) handleChatStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	if !s.hasLLM() {
		writeErr(w, http.StatusServiceUnavailable, "no LLM configured: set STEWARD_LLM_API_KEY")
		return
	}
	var body aiChatBody
	var files []upload
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		var code int
		var err error
		files, code, err = s.readAttachments(w, r)
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		if err != nil {
			writeErr(w, code, err.Error())
			return
		}
		body.Message, body.SessionID = r.FormValue("message"), r.FormValue("session_id")
		body.System = r.FormValue("system")
		if strings.TrimSpace(body.Message) == "" && len(files) > 0 {
			body.Message = "What is the most likely cause of the problems in the attachment? Give the evidence, and safe recovery steps in order."
		}
	} else if !readJSON(w, r, &body) {
		return
	}
	userMsg := strings.TrimSpace(body.Message)
	if userMsg == "" {
		for i := len(body.Messages) - 1; i >= 0; i-- {
			if body.Messages[i].Role == "user" {
				userMsg = strings.TrimSpace(body.Messages[i].Content)
				break
			}
		}
	}
	if userMsg == "" {
		writeErr(w, http.StatusBadRequest, "no user message")
		return
	}
	sid := strings.TrimSpace(body.SessionID)
	if sid == "" {
		sid = newSessionID()
	}
	own := s.session(r, sid)
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	named := false // the question itself says which system it is about
	if s.opts.Systems == nil {
		body.System = ""
	} else if c := s.chats.get(own); body.System == "" && (c == nil || c.system == "") {
		body.System = s.opts.Systems.Named(userMsg)
		named = body.System != ""
	}
	at, code, err := s.attach(r.Context(), own, userMsg, body.System, files)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	message, recalled := s.augmentWithRecall(r.Context(), at.message)
	// NDJSON event stream: one JSON object per line. Frame types:
	//   {"t":"tool","name":..,"args":{..}}   agent invoked a tool
	//   {"t":"tool_result","name":..}         that tool returned
	//   {"t":"text","d":".."}                 answer delta
	//   {"t":"error","d":".."} / {"t":"done"}
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("X-Session-Id", sid)
	w.Header().Set("X-Recalled", fmt.Sprintf("%d", recalled))
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	enc := json.NewEncoder(w) // Encode writes a trailing newline → NDJSON
	frame := func(v any) { _ = enc.Encode(v); flusher.Flush() }

	// Real streaming via RunStream: forward tool calls/results live, then token
	// deltas when the model speaks the answer; when it returns the answer via
	// task_complete (no token events), the final EventTypeComplete is flushed in
	// chunks so the client still sees a progressive reveal.
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, saved := s.withSystem(agents.WithKnowledgeSession(r.Context(), own), body.System, s.user(r), at.names)
	events, err := s.svc.RunStreamWithOptions(ctx, message, agent.WithSessionID(own), agent.WithInputParts(at.images...))
	if err != nil {
		frame(map[string]any{"t": "error", "d": err.Error()})
		frame(map[string]any{"t": "done"})
		return
	}
	var streamed bool
	var full, final string
	var sources []string
	seenSrc := map[string]bool{}
	names := at.names.Restorer() // the answer speaks of placeholders
	show := func(d string) {
		if d != "" {
			streamed = true
			full += d
			frame(map[string]any{"t": "text", "d": d})
		}
	}
	for _, rep := range at.reports {
		frame(map[string]any{"t": "report", "report": rep})
	}
	if named {
		frame(map[string]any{"t": "about", "id": body.System})
	}
	showSaved := func() {
		for _, n := range saved.take() {
			frame(map[string]any{"t": "saved", "id": n.ID, "d": n.Text})
		}
	}
	for ev := range events {
		showSaved()
		switch ev.Type {
		case agent.EventTypePartial:
			show(names.Add(ev.Content))
		case agent.EventTypeToolCall:
			// task_complete is the internal answer-delivery sentinel (its args carry
			// the whole answer); don't surface it as a tool.
			if ev.ToolName == "task_complete" || ev.ToolName == agents.SaveNoteToolName {
				continue
			}
			frame(map[string]any{"t": "tool", "name": ev.ToolName, "args": restoreArgs(at.names, ev.ToolArgs)})
		case agent.EventTypeToolResult:
			if ev.ToolName == "task_complete" || ev.ToolName == agents.SaveNoteToolName {
				continue
			}
			if ev.ToolName == "knowledge_search" {
				cite.CollectSources(ev.ToolResult, seenSrc, &sources)
			}
			frame(map[string]any{"t": "tool_result", "name": ev.ToolName})
		case agent.EventTypeComplete:
			final = at.names.Restore(ev.Content)
		case agent.EventTypeTombstone:
			// The draft on screen was turned down and is being written again.
			if ev.DebugType == agent.TombstoneRetry {
				names.Flush()
			}
			if ev.DebugType == agent.TombstoneRetry && streamed {
				streamed, full = false, ""
				frame(map[string]any{"t": "reset"})
			}
		case agent.EventTypeError:
			if ev.DebugType == "lint_retry" { // the answer is being corrected, not failing
				continue
			}
			// Swallow internal, non-fatal infra hiccups (e.g. history compaction)
			// so they don't pollute the answer.
			if strings.Contains(ev.Content, "compaction") {
				continue
			}
			frame(map[string]any{"t": "error", "d": ev.Content})
		}
	}
	showSaved()
	show(names.Flush())
	// The authoritative answer is the EventTypeComplete payload. When the model
	// streamed only a preamble ("Let me check…") as partials and then delivered the
	// real answer via task_complete, `final` holds it and the streamed text doesn't
	// contain it — clear the preamble and emit the real answer. When the answer was
	// itself streamed, `full` already contains `final`, so we leave it alone.
	if agents.Unshown(full, final) {
		if streamed {
			frame(map[string]any{"t": "reset"}) // drop the preamble shown so far
		}
		full = final
		for _, ch := range chunkText(final, 18) {
			frame(map[string]any{"t": "text", "d": ch})
		}
	}
	// Deterministic citation footer: the model is unreliable at inline citing, so
	// always list the sources knowledge_search actually retrieved this turn (unless
	// the model already produced a Sources section).
	if foot := cite.Footer(full, sources); foot != "" {
		for _, ch := range chunkText(foot, 24) {
			frame(map[string]any{"t": "text", "d": ch})
		}
		full += foot
	}
	if note := agents.CommandNote(r.Context(), s.store, full); note != "" {
		for _, ch := range chunkText(note, 24) {
			frame(map[string]any{"t": "text", "d": ch})
		}
		full += note
	}
	frame(map[string]any{"t": "done"})
	if s.convMemory && full != "" {
		_ = s.store.SaveTurn(context.Background(), own, "user", userMsg)
		_ = s.store.SaveTurn(context.Background(), own, "assistant", full)
	}
}

// chunkText splits s into ~n-rune pieces (rune boundaries) for incremental flush.
func chunkText(s string, n int) []string {
	r := []rune(s)
	var out []string
	for i := 0; i < len(r); i += n {
		end := i + n
		if end > len(r) {
			end = len(r)
		}
		out = append(out, string(r[i:end]))
	}
	return out
}

// handleAskStream streams the answer token-by-token over Server-Sent Events.
// Each token is one `data:` event; a final `event: done` closes the stream.
// Accepts the question via POST body {"question"} or ?q= for easy EventSource use.
func (s *Server) handleAskStream(w http.ResponseWriter, r *http.Request) {
	if !s.hasLLM() {
		writeErr(w, http.StatusServiceUnavailable, "no LLM configured: set STEWARD_LLM_API_KEY")
		return
	}
	question := r.URL.Query().Get("q")
	if question == "" && r.Method == http.MethodPost {
		var req askRequest
		if readJSON(w, r, &req) {
			question = req.Question
		} else {
			return
		}
	}
	if strings.TrimSpace(question) == "" {
		writeErr(w, http.StatusBadRequest, "question is required (POST {\"question\"} or ?q=)")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)

	sendData := func(text string) {
		for _, line := range strings.Split(text, "\n") {
			fmt.Fprintf(w, "data: %s\n", line)
		}
		fmt.Fprint(w, "\n")
		flusher.Flush()
	}

	// One ReAct loop at a time; the stream holds the lock for its duration.
	s.mu.Lock()
	defer s.mu.Unlock()
	events, err := s.svc.RunStreamWithOptions(agents.WithKnowledgeSession(r.Context(), ""), question,
		agent.WithSessionID(agents.EphemeralSessionID()))
	if err != nil {
		fmt.Fprintf(w, "event: error\ndata: %s\n\n", err.Error())
		flusher.Flush()
		return
	}
	// Forward token deltas as they arrive. If the provider doesn't stream partials,
	// fall back to the final completion content so the answer is never lost.
	var streamed bool
	var final string
	var shown strings.Builder
	for ev := range events {
		switch ev.Type {
		case agent.EventTypePartial:
			if ev.Content != "" {
				streamed = true
				shown.WriteString(ev.Content)
				sendData(ev.Content)
			}
		case agent.EventTypeTombstone:
			// The draft on screen was turned down and is being written again.
			if ev.DebugType == agent.TombstoneRetry && streamed {
				streamed = false
				shown.Reset()
				fmt.Fprint(w, "event: reset\ndata: \n\n")
				flusher.Flush()
			}
		case agent.EventTypeComplete:
			final = ev.Content
		case agent.EventTypeError:
			if ev.DebugType == "lint_retry" { // the answer is being corrected, not failing
				continue
			}
			fmt.Fprintf(w, "event: error\ndata: %s\n\n", ev.Content)
			flusher.Flush()
		}
	}
	if agents.Unshown(shown.String(), final) {
		if streamed {
			fmt.Fprint(w, "event: reset\ndata: \n\n")
		}
		shown.Reset()
		shown.WriteString(final)
		sendData(final)
	}
	if note := agents.CommandNote(r.Context(), s.store, shown.String()); note != "" {
		sendData(note)
	}
	fmt.Fprint(w, "event: done\ndata: \n\n")
	flusher.Flush()
}

type searchRequest struct {
	Query string `json:"query"`
	TopK  int    `json:"top_k"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	var req searchRequest
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeErr(w, http.StatusBadRequest, "query is required")
		return
	}
	if req.TopK <= 0 {
		req.TopK = 6
	}
	hits, err := s.store.SearchSemantic(r.Context(), req.Query, req.TopK)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "search failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"hits": hits})
}

func (s *Server) handleSearchGraph(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	var req searchRequest
	if !readJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeErr(w, http.StatusBadRequest, "query is required")
		return
	}
	if req.TopK <= 0 {
		req.TopK = 6
	}
	gr, err := s.store.SearchGraph(r.Context(), req.Query, req.TopK)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "search-graph failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"hits":              gr.Hits,
		"related_via_graph": gr.Neighbors,
	})
}

func (s *Server) handleGraphAll(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit")) // the best-connected ones; 0 = all
	gv, err := s.store.AllGraph(r.Context(), limit)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "graph failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

func (s *Server) handleGraph(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeErr(w, http.StatusBadRequest, "q is required")
		return
	}
	gv, err := s.store.QueryGraph(r.Context(), q, 6)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "graph failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

func (s *Server) handleGraphExpand(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, "id is required")
		return
	}
	gv, err := s.store.ExpandNode(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "expand failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gv)
}

// handleAnalyzeLog triages a log. It accepts either a multipart upload (field
// "log" — a file/dir-archive .tar.gz/.tar.xz/.zip/.gz/.xz or a plain log) or a JSON body
// {"path": "<server-side path>"}. With ?diagnose=true and an LLM configured, it
// also returns a grounded AI root-cause.
// analyzeTimeout bounds reading one upload; the AI diagnosis comes after it.
const analyzeTimeout = 5 * time.Minute

// analyze reads a log or an archive of logs. root is what it was unpacked to, until
// cleanup is called. An error comes with the HTTP status for it.
func (s *Server) analyze(ctx context.Context, path string) (rep *loganalyze.Report, root string, cleanup func(), code int, err error) {
	// Each may take gigabytes of disk and memory for a while.
	select {
	case s.analyzing <- struct{}{}:
		defer func() { <-s.analyzing }()
	case <-ctx.Done():
		return nil, "", nil, http.StatusRequestTimeout, ctx.Err()
	}
	root, cleanup, err = loganalyze.Resolve(path)
	if errors.Is(err, loganalyze.ErrTooLarge) {
		return nil, "", nil, http.StatusRequestEntityTooLarge, err
	}
	if err != nil {
		return nil, "", nil, http.StatusBadRequest, fmt.Errorf("resolve: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, analyzeTimeout)
	defer cancel()
	rep, err = loganalyze.AnalyzeContext(ctx, root, s.dom.ErrorPatterns, s.dom.SecretPatterns...)
	if errors.Is(err, context.DeadlineExceeded) {
		cleanup()
		return nil, "", nil, http.StatusRequestEntityTooLarge, errors.New("reading the logs takes too long; take only the ones that matter")
	}
	if err != nil {
		cleanup()
		return nil, "", nil, http.StatusBadGateway, fmt.Errorf("analyze: %w", err)
	}
	return rep, root, cleanup, http.StatusOK, nil
}

func (s *Server) handleAnalyzeLog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "use POST")
		return
	}
	if s.opts.MaxUpload > 0 {
		r.Body = http.MaxBytesReader(w, r.Body, s.opts.MaxUpload)
	}
	path, cleanup, err := s.resolveLogInput(r)
	if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("the upload is larger than %d MiB", tooBig.Limit>>20))
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	defer cleanup()

	rep, _, rcleanup, code, err := s.analyze(r.Context(), path)
	if err != nil {
		writeErr(w, code, err.Error())
		return
	}
	rcleanup()
	resp := map[string]interface{}{
		"files_scanned": rep.FilesScanned,
		"files_total":   rep.FilesTotal,
		"findings":      rep.Findings,
		"groups":        rep.Groups,
	}

	if r.URL.Query().Get("diagnose") == "true" && s.hasLLM() && len(rep.Groups) > 0 {
		s.mu.Lock()
		answer, derr := rep.Diagnose(r.Context(), s.dom.HostPatterns, func(ctx context.Context, prompt string) (string, error) {
			res, err := s.svc.Run(agents.WithKnowledgeSession(ctx, ""), prompt,
				agent.WithSessionID(agents.EphemeralSessionID()))
			if err != nil {
				return "", err
			}
			answer := res.Text()
			return answer + agents.CommandNote(ctx, s.store, answer), nil
		})
		s.mu.Unlock()
		if derr != nil {
			resp["diagnosis_error"] = derr.Error()
		} else {
			resp["diagnosis"] = answer
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// resolveLogInput returns a filesystem path to analyze plus a cleanup func. It
// handles a multipart "log" upload (written to a temp file keeping its extension
// so archive detection works) or a JSON {"path"} body.
func (s *Server) resolveLogInput(r *http.Request) (string, func(), error) {
	noop := func() {}
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil { // the rest goes to disk
			return "", noop, fmt.Errorf("parse upload: %w", err)
		}
		file, hdr, err := r.FormFile("log")
		if err != nil {
			return "", noop, fmt.Errorf("missing 'log' file field: %w", err)
		}
		defer r.MultipartForm.RemoveAll()
		defer file.Close()
		tmp, err := os.CreateTemp("", "oss-upload-*"+ext(hdr.Filename))
		if err != nil {
			return "", noop, err
		}
		if _, err := io.Copy(tmp, file); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return "", noop, err
		}
		tmp.Close()
		return tmp.Name(), func() { os.Remove(tmp.Name()) }, nil
	}

	if !s.opts.ServerPaths {
		return "", noop, fmt.Errorf("upload the log as a multipart 'log' file")
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return "", noop, fmt.Errorf("send a multipart 'log' file or JSON {\"path\":...}: %w", err)
	}
	if strings.TrimSpace(body.Path) == "" {
		return "", noop, fmt.Errorf("path is required (or upload a 'log' file)")
	}
	return body.Path, noop, nil
}

// ext returns the archive-relevant extension of a filename (handles .tar.gz and .tar.xz).
func ext(name string) string {
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".tar.gz") {
		return ".tar.gz"
	}
	if strings.HasSuffix(lower, ".tar.xz") {
		return ".tar.xz"
	}
	return filepath.Ext(name)
}

// ── helpers ──

func readJSON(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]interface{}{"ok": false, "error": msg})
}

// newSessionID mints a random conversation id when the client doesn't supply one.
func newSessionID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "sess"
	}
	return "sess-" + hex.EncodeToString(b[:])
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(os.Stderr, "[http] %s %s\n", r.Method, r.URL.Path)
		next.ServeHTTP(w, r)
	})
}
