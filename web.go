package steward

import (
	"net/http"

	"github.com/liliang-cn/steward/internal/agents"
	"github.com/liliang-cn/steward/internal/httpapi"
	"github.com/liliang-cn/steward/web"
)

// WebOptions configures WebHandler.
type WebOptions struct {
	// User names who sent a request, from the caller's own login. With it, each
	// user's chats are their own and a request without a name gets 401. Without
	// it, anyone who can reach the handler can use it.
	User func(*http.Request) string
	// SignOutURL, when set, puts a sign-out button on the page that posts there.
	SignOutURL string
	// MaxUploadBytes caps an uploaded log (default 1 GiB).
	MaxUploadBytes int64
	// RatePerMinute caps questions per user, or per client IP without User
	// (default 30).
	RatePerMinute int
	// Settings, when set, adds a view to change the title and the AI service.
	Settings *WebSettingsOptions
	// Systems, when set, adds a view of the users' systems, and lets a chat be about
	// one. Everybody sees all of them; those Settings allows connect and delete them.
	Systems *Systems
}

// WebHandler is steward's web page at / with its API under /api. It has no login
// of its own: put it behind one, and set User. Unlike `steward serve`, it does not
// read logs from paths on this machine, serve the recorded runs, or recall other
// people's conversations.
//
// It answers one question at a time, like the rest of Agent, and others wait. Do
// not call Ask, Chat or Stream on the same Agent while it serves.
func (a *Agent) WebHandler(o WebOptions) http.Handler {
	if o.MaxUploadBytes <= 0 {
		o.MaxUploadBytes = 1 << 30
	}
	if o.RatePerMinute <= 0 {
		o.RatePerMinute = 30
	}
	h := httpapi.Options{
		HasLLM: a.hasLLMKey, // without a key: search only
		Static: web.UI(), RatePerMin: o.RatePerMinute, MaxUpload: o.MaxUploadBytes, User: o.User, SignOut: o.SignOutURL,
	}
	if o.Settings != nil {
		s := newWebSettings(a, *o.Settings)
		h.Settings, h.MayConfigure, h.Title = s, s.allowed, s.name
	}
	if o.Systems != nil {
		agents.RegisterSystemTools(a.svc, o.Systems.Singular())
		h.Systems = o.Systems
	}
	return httpapi.New(a.svc, a.store, a.dom, h).Routes()
}
