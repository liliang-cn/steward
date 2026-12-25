package steward

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/liliang-cn/steward/internal/agents"
)

// WebSettings is what the web page's settings view can change.
type WebSettings struct {
	Title   string `json:"title"`   // the product's name on the page
	BaseURL string `json:"baseUrl"` // OpenAI-compatible AI service
	Model   string `json:"model"`
	APIKey  string `json:"apiKey"` // goes in only: the page never gets it back
}

// WebSettingsOptions adds a settings view to WebHandler. The AI service is shared
// by all users, and whoever sets its address receives everybody's questions, so
// only those Allowed names may see or change it.
type WebSettingsOptions struct {
	// Title is the saved title; empty means the domain's.
	Title string
	// Allowed says who may see and change the settings. Required.
	Allowed func(*http.Request) bool
	// Save keeps a change for the next start. Required. Empty fields did not
	// change. A new APIKey always comes with the BaseURL it belongs to. An error
	// leaves the running settings as they were, and is logged, not shown.
	Save func(r *http.Request, changed WebSettings) error
}

const (
	settingsTryTimeout = 30 * time.Second
	maxTitle           = 60 // characters
)

type webSettings struct {
	a *Agent
	o WebSettingsOptions

	saving sync.Mutex // one change at a time
	mu     sync.Mutex
	title  string
}

func newWebSettings(a *Agent, o WebSettingsOptions) *webSettings {
	s := &webSettings{a: a, o: o, title: o.Title}
	if s.title == "" {
		s.title = a.dom.Title
	}
	return s
}

func (s *webSettings) name() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.title
}

func (s *webSettings) allowed(r *http.Request) bool { return s.o.Allowed != nil && s.o.Allowed(r) }

func (s *webSettings) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.allowed(r) {
		settingsError(w, http.StatusForbidden, "you may not change the settings")
		return
	}
	switch r.Method {
	case http.MethodGet:
		s.show(w)
	case http.MethodPut:
		// Another site's page cannot send JSON without asking first.
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
			settingsError(w, http.StatusUnsupportedMediaType, "send JSON")
			return
		}
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<10))
		var in WebSettings
		if err != nil || json.Unmarshal(b, &in) != nil {
			settingsError(w, http.StatusBadRequest, "the settings could not be read")
			return
		}
		if code, err := s.change(r, in); err != nil {
			settingsError(w, code, err.Error())
			return
		}
		s.show(w)
	default:
		settingsError(w, http.StatusMethodNotAllowed, "use GET or PUT")
	}
}

func (s *webSettings) show(w http.ResponseWriter) {
	cur := s.a.LLM()
	settingsJSON(w, http.StatusOK, map[string]any{
		"title": s.name(), "baseUrl": cur.BaseURL, "model": cur.Model, "hasKey": s.a.hasLLMKey(),
	})
}

// change checks in, saves what differs from the settings in force, and applies it.
func (s *webSettings) change(r *http.Request, in WebSettings) (int, error) {
	s.saving.Lock()
	defer s.saving.Unlock()

	in.Title, in.Model, in.APIKey = strings.TrimSpace(in.Title), strings.TrimSpace(in.Model), strings.TrimSpace(in.APIKey)
	cur := s.a.LLM()
	switch {
	case in.Title == "":
		return http.StatusBadRequest, errors.New("the name is empty")
	case utf8.RuneCountInString(in.Title) > maxTitle:
		return http.StatusBadRequest, fmt.Errorf("the name is longer than %d characters", maxTitle)
	case strings.ContainsFunc(in.Title, unicode.IsControl):
		return http.StatusBadRequest, errors.New("the name contains characters that cannot be shown")
	case in.Model == "":
		return http.StatusBadRequest, errors.New("the model is empty")
	case strings.ContainsFunc(in.APIKey, func(c rune) bool { return c <= ' ' || c > '~' }):
		return http.StatusBadRequest, errors.New("the API key contains a space or another character that no key has")
	}
	base, err := serviceURL(in.BaseURL)
	if err != nil {
		return http.StatusBadRequest, err
	}

	var changed WebSettings
	if in.Title != s.name() {
		changed.Title = in.Title
	}
	if in.Model != cur.Model {
		changed.Model = in.Model
	}
	moved := base != strings.TrimRight(cur.BaseURL, "/")
	if moved && in.APIKey == "" {
		// The key in force must not go to an address it was not given for.
		return http.StatusBadRequest, errors.New("a new address needs its API key")
	}
	if in.APIKey != "" {
		changed.BaseURL, changed.APIKey = base, in.APIKey
	}
	if changed == (WebSettings{}) {
		return 0, nil
	}
	ai := changed.Model != "" || changed.APIKey != ""
	if ai && (in.APIKey != "" || s.a.hasLLMKey()) {
		if err := s.a.tryLLM(r.Context(), LLMSettings{BaseURL: base, Model: in.Model}, in.APIKey); err != nil {
			return http.StatusBadGateway, fmt.Errorf("nothing was saved: %w", err)
		}
	}
	if err := s.o.Save(r, changed); err != nil {
		log.Printf("save settings: %v", err)
		return http.StatusInternalServerError, errors.New("the settings could not be saved; the server's log says why")
	}
	if ai {
		if _, err := s.a.SetLLM(LLMSettings{BaseURL: changed.BaseURL, Model: changed.Model}, changed.APIKey); err != nil {
			return http.StatusInternalServerError, err
		}
	}
	s.mu.Lock()
	s.title = in.Title
	s.mu.Unlock()
	return 0, nil
}

// serviceURL checks an AI service's address and returns it without a final slash.
func serviceURL(v string) (string, error) {
	v = strings.TrimRight(strings.TrimSpace(v), "/")
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" {
		return "", errors.New("the address must look like https://api.example.com/v1")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("the address must not contain a password, ? or #")
	}
	return v, nil
}

// tryLLM asks the service for one short answer. An empty apiKey is the one in force.
func (a *Agent) tryLLM(ctx context.Context, s LLMSettings, apiKey string) error {
	if apiKey == "" {
		apiKey = a.llmKey()
	}
	p, err := agents.NewLLMProvider(agents.LLMDesc{BaseURL: s.BaseURL, Model: s.Model, ReasoningEffort: a.llm.Desc().ReasoningEffort}, apiKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, settingsTryTimeout)
	defer cancel()
	if _, err := p.Generate(ctx, "Answer with the word OK.", nil); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("the AI service did not answer within %v", settingsTryTimeout)
		}
		text := err.Error()
		if i := strings.LastIndex(text, "API error: "); i >= 0 {
			text = text[i+len("API error: "):]
			switch {
			case strings.HasPrefix(text, "401"), strings.HasPrefix(text, "403"):
				text += ". Check the API key."
			case strings.HasPrefix(text, "400"), strings.HasPrefix(text, "404"):
				text += ". Check the model and the address."
			}
		}
		msg := []rune(strings.ReplaceAll(text, apiKey, "[key]")) // some services repeat it
		if len(msg) > 400 {
			msg = append(msg[:400], '…')
		}
		return fmt.Errorf("the AI service answered with an error: %s", string(msg))
	}
	return nil
}

func settingsJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func settingsError(w http.ResponseWriter, code int, msg string) {
	settingsJSON(w, code, map[string]any{"ok": false, "error": msg})
}
