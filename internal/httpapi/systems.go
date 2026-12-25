package httpapi

import (
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"sync"
	"time"

	"github.com/liliang-cn/steward/internal/agents"
	"github.com/liliang-cn/steward/internal/loganalyze"
	"github.com/liliang-cn/steward/internal/systems"
)

func (s *Server) systemRoutes(api *http.ServeMux) {
	handle := func(pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
		api.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			// Another site's page cannot send JSON without asking first.
			if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); r.Method != http.MethodGet && t != "application/json" {
				writeErr(w, http.StatusUnsupportedMediaType, "send JSON")
				return
			}
			if err := h(w, r); err != nil {
				systemError(w, err)
			}
		})
	}
	admin := func(h func(w http.ResponseWriter, r *http.Request) error) func(w http.ResponseWriter, r *http.Request) error {
		return func(w http.ResponseWriter, r *http.Request) error {
			if !s.mayConfigure(r) {
				writeErr(w, http.StatusForbidden, "only an admin may do this")
				return nil
			}
			return h(w, r)
		}
	}
	sys := s.opts.Systems
	handle("GET /systems", s.listSystems)
	handle("POST /systems", func(w http.ResponseWriter, r *http.Request) error {
		var in struct{ Name string }
		if !readJSON(w, r, &in) {
			return nil
		}
		id, err := sys.Add(in.Name, s.user(r))
		if err != nil {
			return err
		}
		return s.showSystem(w, r, id)
	})
	handle("GET /systems/{id}", func(w http.ResponseWriter, r *http.Request) error { return s.showSystem(w, r, r.PathValue("id")) })
	handle("PUT /systems/{id}", func(w http.ResponseWriter, r *http.Request) error {
		var in struct{ Name string }
		if !readJSON(w, r, &in) {
			return nil
		}
		if err := sys.Rename(r.PathValue("id"), in.Name, s.user(r)); err != nil {
			return err
		}
		return s.showSystem(w, r, r.PathValue("id"))
	})
	handle("DELETE /systems/{id}", admin(func(w http.ResponseWriter, r *http.Request) error {
		if err := sys.Delete(r.PathValue("id")); err != nil {
			return err
		}
		log.Printf("%s deleted the %s %s", s.user(r), sys.Singular(), r.PathValue("id"))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return nil
	}))
	// Admins only: this makes the server open connections, and hands it a token.
	handle("PUT /systems/{id}/connection", admin(func(w http.ResponseWriter, r *http.Request) error {
		var in struct{ Address, Token, Accept string }
		if !readJSON(w, r, &in) {
			return nil
		}
		if err := sys.Connect(r.Context(), r.PathValue("id"), in.Address, in.Token, in.Accept, s.user(r)); err != nil {
			return err
		}
		return s.showSystem(w, r, r.PathValue("id"))
	}))
	handle("DELETE /systems/{id}/connection", admin(func(w http.ResponseWriter, r *http.Request) error {
		if err := sys.Disconnect(r.PathValue("id"), s.user(r)); err != nil {
			return err
		}
		return s.showSystem(w, r, r.PathValue("id"))
	}))
	handle("POST /systems/{id}/check", func(w http.ResponseWriter, r *http.Request) error {
		if err := sys.Check(r.Context(), r.PathValue("id")); err != nil {
			return err
		}
		return s.showSystem(w, r, r.PathValue("id"))
	})
	handle("POST /systems/{id}/notes", func(w http.ResponseWriter, r *http.Request) error {
		var in struct{ Text string }
		if !readJSON(w, r, &in) {
			return nil
		}
		if _, err := sys.AddNote(r.PathValue("id"), in.Text, s.user(r), false); err != nil {
			return err
		}
		return s.showSystem(w, r, r.PathValue("id"))
	})
	handle("DELETE /systems/{id}/notes/{note}", func(w http.ResponseWriter, r *http.Request) error {
		if err := sys.DeleteNote(r.PathValue("id"), r.PathValue("note")); err != nil {
			return err
		}
		return s.showSystem(w, r, r.PathValue("id"))
	})
}

func (s *Server) mayConfigure(r *http.Request) bool {
	return s.opts.MayConfigure != nil && s.opts.MayConfigure(r)
}

func systemError(w http.ResponseWriter, err error) {
	var cert *systems.UntrustedCert
	switch {
	case errors.As(err, &cert):
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "error": cert.Error(),
			"certificate": map[string]any{"fingerprint": cert.Fingerprint, "subject": cert.Subject, "until": cert.Until}})
	case errors.Is(err, systems.ErrNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, systems.ErrInvalid), errors.Is(err, systems.ErrBusy):
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeErr(w, http.StatusBadGateway, err.Error())
	}
}

type systemSummary struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Connected bool       `json:"connected"`
	Problems  int        `json:"problems"`
	Errors    int        `json:"errors"`
	Error     string     `json:"error,omitempty"`   // of the last check
	Checked   *time.Time `json:"checked,omitempty"` // the last check, whether it worked or not
	Known     bool       `json:"known"`             // there is something to tell the model
	Places    int        `json:"places"`
	Items     int        `json:"items"`
}

func summary(c systems.System) systemSummary {
	out := systemSummary{ID: c.ID, Name: c.Name, Connected: c.Address != "", Known: c.Snapshot != nil || len(c.Notes) > 0}
	if c.Snapshot != nil {
		out.Places, out.Items, out.Problems = len(c.Snapshot.Places), len(c.Snapshot.Items), len(c.Snapshot.Problems)
		for _, p := range c.Snapshot.Problems {
			if p.Error {
				out.Errors++
			}
		}
	}
	for _, e := range c.Events {
		if e.Check {
			out.Checked, out.Error = &e.At, e.Error
			break
		}
	}
	return out
}

func (s *Server) listSystems(w http.ResponseWriter, r *http.Request) error {
	list := []systemSummary{}
	for _, c := range s.opts.Systems.List() {
		list = append(list, summary(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{"systems": list})
	return nil
}

func (s *Server) showSystem(w http.ResponseWriter, r *http.Request, id string) error {
	c, hasToken, err := s.opts.Systems.Get(id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary(c), "system": c, "has_token": hasToken,
		"may_connect": s.mayConfigure(r) && s.opts.Systems.Connects(), "may_delete": s.mayConfigure(r), "hint": s.opts.Systems.Hint()})
	return nil
}

// savedNotes collects what save_note saved during a run, for the page.
type savedNotes struct {
	mu    sync.Mutex
	notes []systems.Note
}

func (n *savedNotes) take() []systems.Note {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.notes
	n.notes = nil
	return out
}

// withSystem lets the model read system and save notes on it. The model sees
// placeholders; the notes get the real names.
func (s *Server) withSystem(ctx context.Context, system, user string, names *loganalyze.Aliases) (context.Context, *savedNotes) {
	saved := &savedNotes{}
	if system == "" {
		return ctx, saved
	}
	return agents.WithSystem(ctx, agents.SystemAccess{
		Save: func(text string) error {
			n, err := s.opts.Systems.AddNote(system, loganalyze.Scrub(names.Restore(text), s.dom.SecretPatterns), user, true)
			if err != nil {
				return err
			}
			saved.mu.Lock()
			saved.notes = append(saved.notes, n)
			saved.mu.Unlock()
			return nil
		},
		Read: func(ctx context.Context) (string, error) {
			if err := s.opts.Systems.Check(ctx, system); err != nil && !errors.Is(err, systems.ErrBusy) {
				return "", err
			}
			text, _, err := s.describeSystem(system, names)
			return text, err
		},
	}), saved
}

// describeSystem is what is known about a system, ready for the model.
func (s *Server) describeSystem(system string, names *loganalyze.Aliases) (text, version string, err error) {
	text, places, version, err := s.opts.Systems.Describe(system, agents.ReadToolName(s.opts.Systems.Singular()))
	if err != nil {
		return "", "", err
	}
	names.AddNames(places)
	text = names.Hide(loganalyze.Scrub(text, s.dom.SecretPatterns))
	if len(places) > 0 {
		text += "\n" + loganalyze.AliasNote
	}
	return text, version, nil
}
