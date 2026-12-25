// Package systems keeps what is known about the systems the users look after: how
// each is set up, what people said about it, and a daily check of its state. What a
// system is, and how to read one, is the product's business (Options.Fetch).
package systems

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Options configures a Store.
type Options struct {
	// Label and Singular are what the page calls the systems: "Clusters", "cluster".
	Label, Singular string
	// Dir keeps one file per system, readable by its owner only: a file holds the
	// system's access token. Required.
	Dir string
	// Fetch reads a system's state through get, which can only read. Nil: systems
	// hold notes only.
	Fetch func(ctx context.Context, get Get) (*Snapshot, error)
	// Hint says on the page what address and token to give.
	Hint string
	// CheckHour is the local hour of the daily check (default 6).
	CheckHour int
}

// Snapshot is a system's state at one time.
type Snapshot struct {
	Taken    time.Time `json:"taken"`
	Facts    []Fact    `json:"facts,omitempty"`
	Places   []Place   `json:"places,omitempty"` // where items are: machines, sites
	Items    []Item    `json:"items,omitempty"`  // what is spread over the places
	Tables   []Table   `json:"tables,omitempty"`
	Problems []Problem `json:"problems,omitempty"`
}

type Fact struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Place struct {
	Name  string `json:"name"`
	State string `json:"state"`
	OK    bool   `json:"ok"`
	Facts []Fact `json:"facts,omitempty"`
}

type Item struct {
	Name  string `json:"name"`
	Facts []Fact `json:"facts,omitempty"`
	On    []Copy `json:"on,omitempty"`
}

// Copy is one item in one place.
type Copy struct {
	Place  string `json:"place"`
	State  string `json:"state"`
	OK     bool   `json:"ok"`
	Active bool   `json:"active,omitempty"` // in use there
}

type Table struct {
	Title   string     `json:"title"`
	Columns []string   `json:"columns"`
	Rows    [][]string `json:"rows"`
}

type Problem struct {
	Error bool   `json:"error"` // or else a warning
	Text  string `json:"text"`
}

// Note is something a person said about a system.
type Note struct {
	ID   string    `json:"id"`
	Text string    `json:"text"`
	By   string    `json:"by,omitempty"`
	At   time.Time `json:"at"`
	Chat bool      `json:"chat,omitempty"` // told in a chat, not written on the page
}

// Event is one line of a system's history: a check, or a change by a person.
type Event struct {
	At       time.Time `json:"at"`
	By       string    `json:"by,omitempty"`
	What     string    `json:"what,omitempty"`
	Check    bool      `json:"check,omitempty"`
	Error    string    `json:"error,omitempty"`
	Tries    int       `json:"tries,omitempty"` // failed checks in a row
	Problems int       `json:"problems,omitempty"`
	Changes  []string  `json:"changes,omitempty"`
}

// System is one saved system.
type System struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Address     string    `json:"address,omitempty"`
	Token       string    `json:"token,omitempty"`
	Fingerprint string    `json:"fingerprint,omitempty"` // of a certificate a person accepted
	Notes       []Note    `json:"notes,omitempty"`
	Snapshot    *Snapshot `json:"snapshot,omitempty"` // of the last check that worked
	Events      []Event   `json:"events,omitempty"`   // newest first
}

const (
	maxName   = 60
	maxNote   = 600
	maxNotes  = 200
	maxEvents = 200
	maxCount  = 1000
)

var (
	ErrNotFound = errors.New("it does not exist, or was deleted")
	// ErrInvalid marks an error that is about what the user entered.
	ErrInvalid = errors.New("")
)

type invalid string

func (e invalid) Error() string        { return string(e) }
func (e invalid) Is(target error) bool { return target == ErrInvalid }

// Store holds the systems.
type Store struct {
	o       Options
	now     func() time.Time
	mu      sync.Mutex
	systems map[string]*System
	busy    map[string]bool // being checked
}

// Open reads the systems saved in o.Dir.
func Open(o Options) (*Store, error) {
	if o.Dir == "" {
		return nil, errors.New("systems: no directory")
	}
	if o.Label == "" {
		o.Label, o.Singular = "Systems", "system"
	}
	if o.CheckHour <= 0 || o.CheckHour > 23 {
		o.CheckHour = 6
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{o: o, now: time.Now, systems: map[string]*System{}, busy: map[string]bool{}}
	files, err := filepath.Glob(filepath.Join(o.Dir, "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		var sys System
		if err := json.Unmarshal(b, &sys); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if sys.ID+".json" != filepath.Base(f) {
			return nil, fmt.Errorf("%s holds the system %q", f, sys.ID)
		}
		s.systems[sys.ID] = &sys
	}
	return s, nil
}

func (s *Store) Label() string    { return s.o.Label }
func (s *Store) Singular() string { return s.o.Singular }
func (s *Store) Hint() string     { return s.o.Hint }
func (s *Store) Connects() bool   { return s.o.Fetch != nil }

// List returns copies of all systems by name, without their tokens.
func (s *Store) List() []System {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]System, 0, len(s.systems))
	for _, sys := range s.systems {
		c := *sys
		c.Token = ""
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b System) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out
}

// Get returns a copy of a system without its token, and whether it has one.
func (s *Store) Get(id string) (sys System, hasToken bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.systems[id]
	if p == nil {
		return System{}, false, ErrNotFound
	}
	sys = *p
	sys.Token = ""
	return sys, p.Token != "", nil
}

// change edits a copy of a system, saves it and only then puts it in force.
func (s *Store) change(id string, edit func(*System) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.systems[id]
	if p == nil {
		return ErrNotFound
	}
	c := *p
	c.Notes, c.Events = slices.Clone(p.Notes), slices.Clone(p.Events)
	if err := edit(&c); err != nil {
		return err
	}
	if len(c.Events) > maxEvents {
		c.Events = c.Events[:maxEvents]
	}
	if err := s.save(&c); err != nil {
		return err
	}
	s.systems[id] = &c
	return nil
}

func (s *Store) save(sys *System) error {
	b, err := json.MarshalIndent(sys, "", " ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.o.Dir, ".new-*") // readable by its owner only
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.o.Dir, sys.ID+".json"))
}

func (c *System) log(e Event) { c.Events = slices.Insert(c.Events, 0, e) }

func (s *Store) checkName(id, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxName || strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid(fmt.Sprintf("a name has 1 to %d characters", maxName))
	}
	for _, o := range s.systems {
		if o.ID != id && strings.EqualFold(o.Name, name) {
			return "", invalid(fmt.Sprintf("there already is a %s named %s", s.o.Singular, o.Name))
		}
	}
	return name, nil
}

// Add saves a new system.
func (s *Store) Add(name, by string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name, err := s.checkName("", name)
	if err != nil {
		return "", err
	}
	if len(s.systems) >= maxCount {
		return "", invalid("there are too many; delete some first")
	}
	sys := &System{ID: strings.ToLower(rand.Text()), Name: name}
	sys.log(Event{At: s.now(), By: by, What: "added it"})
	if err := s.save(sys); err != nil {
		return "", err
	}
	s.systems[sys.ID] = sys
	return sys.ID, nil
}

// Rename gives a system another name.
func (s *Store) Rename(id, name, by string) error {
	return s.change(id, func(c *System) error {
		name, err := s.checkName(id, name)
		if err != nil || name == c.Name {
			return err
		}
		c.log(Event{At: s.now(), By: by, What: "renamed it from " + c.Name})
		c.Name = name
		return nil
	})
}

// Delete removes a system and everything known about it.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.systems[id] == nil {
		return ErrNotFound
	}
	if err := os.Remove(filepath.Join(s.o.Dir, id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(s.systems, id)
	return nil
}

// AddNote saves a note. A note that is there already is returned as it is.
func (s *Store) AddNote(id, text, by string, chat bool) (Note, error) {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" || utf8.RuneCountInString(text) > maxNote {
		return Note{}, invalid(fmt.Sprintf("a note has 1 to %d characters", maxNote))
	}
	n := Note{ID: strings.ToLower(rand.Text()), Text: text, By: by, At: s.now(), Chat: chat}
	err := s.change(id, func(c *System) error {
		for _, o := range c.Notes {
			if strings.EqualFold(o.Text, text) {
				n = o
				return nil
			}
		}
		if len(c.Notes) >= maxNotes {
			return invalid("there are too many notes; delete old ones first")
		}
		c.Notes = append(c.Notes, n)
		return nil
	})
	return n, err
}

// DeleteNote removes a note.
func (s *Store) DeleteNote(id, note string) error {
	return s.change(id, func(c *System) error {
		i := slices.IndexFunc(c.Notes, func(n Note) bool { return n.ID == note })
		if i < 0 {
			return ErrNotFound
		}
		c.Notes = slices.Delete(c.Notes, i, i+1)
		return nil
	})
}
