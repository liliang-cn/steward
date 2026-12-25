package systems

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// box is a system that serves its state to those with the token.
type box struct {
	srv    *httptest.Server
	state  string
	tokens []string // that arrived
	other  []string // requests that were not GET
}

func newBox(t *testing.T) *box {
	b := &box{state: "good"}
	b.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			b.other = append(b.other, r.Method)
		}
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		b.tokens = append(b.tokens, got)
		switch {
		case r.URL.Path == "/moved/state":
			http.Redirect(w, r, "https://elsewhere.example/state", http.StatusMovedPermanently)
		case got != "secret":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			_ = json.NewEncoder(w).Encode(b.state)
		}
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func open(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := Open(Options{Dir: dir, Label: "Boxes", Singular: "box", Fetch: func(ctx context.Context, get Get) (*Snapshot, error) {
		var state string
		if err := get(ctx, "/state", &state); err != nil {
			return nil, err
		}
		sn := &Snapshot{Facts: []Fact{{"version", "1"}}, Places: []Place{{Name: "alice", State: state, OK: state == "good"}}}
		if state != "good" {
			sn.Problems = []Problem{{Error: true, Text: "alice is " + state}}
		}
		return sn, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestConnect(t *testing.T) {
	ctx, dir, b := context.Background(), t.TempDir(), newBox(t)
	s := open(t, dir)
	id, err := s.Add(" Lab ", "ann")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("lab", "bob"); !errors.Is(err, ErrInvalid) {
		t.Errorf("the same name twice: %v", err)
	}

	var cert *UntrustedCert
	if err := s.Connect(ctx, id, b.srv.URL, "secret", "", "ann"); !errors.As(err, &cert) || cert.Changed || len(b.tokens) > 0 {
		t.Fatalf("unknown certificate: %v, tokens sent: %v", err, b.tokens)
	}
	if err := s.Connect(ctx, id, b.srv.URL, "secret", strings.Repeat("0", 64), "ann"); !errors.As(err, &cert) || !cert.Changed || len(b.tokens) > 0 {
		t.Fatalf("another certificate: %v, tokens sent: %v", err, b.tokens)
	}
	if err := s.Connect(ctx, id, b.srv.URL, "wrong", cert.Fingerprint, "ann"); err == nil || !strings.Contains(err.Error(), "refused the access token") {
		t.Errorf("wrong token: %v", err)
	}
	if err := s.Connect(ctx, id, b.srv.URL+"/moved", "secret", cert.Fingerprint, "ann"); err == nil || !strings.Contains(err.Error(), "https://elsewhere.example") {
		t.Errorf("moved: %v", err)
	}
	for _, bad := range []string{"", "box1:3371", "ftp://x", "https://u:p@x", "http://10.0.0.5:3370"} {
		if err := s.Connect(ctx, id, bad, "secret", "", "ann"); !errors.Is(err, ErrInvalid) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if c, _, _ := s.Get(id); c.Address != "" {
		t.Errorf("a failed connection was saved: %+v", c)
	}
	if err := s.Connect(ctx, id, b.srv.URL+"/", "secret", cert.Fingerprint, "ann"); err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(ctx, id, b.srv.URL, "", "", "ann"); err != nil {
		t.Errorf("the same address without the token: %v", err)
	}
	if err := s.Connect(ctx, id, "https://127.0.0.1:1", "", "", "ann"); !errors.Is(err, ErrInvalid) {
		t.Errorf("the token would go to a new address: %v", err)
	}

	// All of it is there after a restart, and only its owner can read it.
	s = open(t, dir)
	c, hasToken, err := s.Get(id)
	if err != nil || !hasToken || c.Token != "" || c.Name != "Lab" || c.Snapshot == nil || s.List()[0].Token != "" {
		t.Errorf("%+v %v %v", c, hasToken, err)
	}
	if st, _ := os.Stat(filepath.Join(dir, id+".json")); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}
	if len(b.other) > 0 {
		t.Errorf("not only read: %v", b.other)
	}
	if err := s.Delete(id); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestDailyCheck(t *testing.T) {
	ctx, b := context.Background(), newBox(t)
	s := open(t, t.TempDir())
	now := time.Date(2026, 3, 1, 5, 0, 0, 0, time.Local)
	s.now = func() time.Time { return now }
	id, _ := s.Add("Lab", "ann")
	s.checkDue(ctx) // not connected: nothing to do
	var cert *UntrustedCert
	errors.As(s.Connect(ctx, id, b.srv.URL, "secret", "", ""), &cert)
	if err := s.Connect(ctx, id, b.srv.URL, "secret", cert.Fingerprint, ""); err != nil {
		t.Fatal(err)
	}
	checks := func() (n int, last Event) {
		c, _, _ := s.Get(id)
		for _, e := range slices.Backward(c.Events) {
			if e.Check {
				n, last = n+1, e
			}
		}
		return
	}
	at := func(day, hour int) {
		now = time.Date(2026, 3, day, hour, 30, 0, 0, time.Local)
		s.checkDue(ctx)
	}
	at(1, 5)
	if n, _ := checks(); n != 1 {
		t.Errorf("checked before the hour: %d", n)
	}
	b.state = "bad"
	at(1, 6)
	at(1, 7)
	at(2, 5)
	n, last := checks()
	if n != 2 || last.Problems != 1 || !slices.Equal(last.Changes, []string{"alice: good → bad"}) {
		t.Errorf("%d checks, last %+v", n, last)
	}
	b.srv.Close()
	at(2, 6)
	at(2, 6) // not again within the hour
	at(2, 8)
	if n, last = checks(); n != 3 || last.Error == "" || last.Tries != 2 {
		t.Errorf("%d checks, last %+v", n, last)
	}
	if c, _, _ := s.Get(id); c.Snapshot == nil {
		t.Error("a failed check threw away what was known")
	}
}

func TestDescribeAndNamed(t *testing.T) {
	s := open(t, t.TempDir())
	id, _ := s.Add("Acme", "ann")
	text, _, v1, _ := s.Describe(id, "read_box")
	if !strings.Contains(text, "Nothing is saved") || !strings.Contains(text, "not connected") {
		t.Error(text)
	}
	n, err := s.AddNote(id, "node 3 has a  flaky NIC", "ann", true)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := s.AddNote(id, "Node 3 has a flaky NIC", "bob", true); again.ID != n.ID {
		t.Error("the same note was saved twice")
	}
	text, _, v2, _ := s.Describe(id, "read_box")
	if !strings.Contains(text, "flaky NIC") || strings.Contains(text, "Acme") || v1 == v2 {
		t.Errorf("%s %s\n%s", v1, v2, text)
	}
	two, _ := s.Add("Acme Test", "")
	other, _ := s.Add("Lab", "")
	for q, want := range map[string]string{
		"why is acme slow?": id, "acme test is down": two, "in Lab: r0?": other, "what about labels, acmes?": "",
		"acme and lab differ": "", "acme-prod": "",
	} {
		if got := s.Named(q); got != want {
			t.Errorf("%q: got %q", q, got)
		}
	}
}

func TestDiff(t *testing.T) {
	a := &Snapshot{Facts: []Fact{{"version", "1"}}, Places: []Place{{Name: "p1", State: "ok"}, {Name: "p2", State: "ok"}},
		Items: []Item{{Name: "r0", On: []Copy{{Place: "p1", State: "good", Active: true}, {Place: "p2", State: "good"}}}, {Name: "r1"}}}
	b := &Snapshot{Facts: []Fact{{"version", "2"}}, Places: []Place{{Name: "p1", State: "gone away"}, {Name: "p3", State: "ok"}},
		Items: []Item{{Name: "r0", On: []Copy{{Place: "p1", State: "bad"}, {Place: "p2", State: "good", Active: true}}}, {Name: "r2"}}}
	want := []string{"version: 1 → 2", "p1: ok → gone away", "p3: new (ok)", "p2: gone",
		"r0 on p1: good → bad", "r0: now in use on p2", "r2: new", "r1: gone"}
	if got := diff(a, b); !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if got := diff(a, a); len(got) > 0 {
		t.Errorf("no change, but %q", got)
	}
}
