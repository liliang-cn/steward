package steward

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestChatAboutASystem(t *testing.T) {
	var mu sync.Mutex
	var mark, last string
	reply := "Fine."
	a := commandAgent(t, func(req string) string {
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(req, mark) {
			last += req + "\n"
		}
		return reply
	})
	box := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `"up"`) }))
	defer box.Close()
	sys, err := OpenSystems(SystemsOptions{Dir: t.TempDir(), Label: "Boxes", Singular: "box", Fetch: func(ctx context.Context, get SystemGet) (*SystemSnapshot, error) {
		var state string
		err := get(ctx, "/", &state)
		return &SystemSnapshot{Places: []SystemPlace{{Name: "alice", State: state, OK: true}}}, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	do := webServer(t, a, WebOptions{Systems: sys, Settings: &WebSettingsOptions{
		Allowed: func(r *http.Request) bool { return r.Header.Get("X-Test-User") == "boss" },
		Save:    func(*http.Request, WebSettings) error { return nil }}})
	add := func(name string) string {
		t.Helper()
		code, body := do("POST", "/api/systems", "ann", "application/json", `{"name":"`+name+`"}`)
		var d struct{ System struct{ ID string } }
		if json.Unmarshal([]byte(body), &d) != nil || code != 200 || d.System.ID == "" {
			t.Fatalf("%d %s", code, body)
		}
		return d.System.ID
	}
	lab, acme := add("Lab"), add("Acme")

	connect := `{"address":"` + box.URL + `"}`
	for _, c := range [][3]string{{"PUT", "/connection", connect}, {"DELETE", "/connection", "{}"}, {"DELETE", "", "{}"}} {
		if code, body := do(c[0], "/api/systems/"+lab+c[1], "ann", "application/json", c[2]); code != http.StatusForbidden {
			t.Errorf("%s %s by ann: %d %s", c[0], c[1], code, body)
		}
	}
	if code, _ := do("POST", "/api/systems", "ann", "text/plain", `{"name":"x"}`); code != http.StatusUnsupportedMediaType {
		t.Errorf("a plain form was taken: %d", code)
	}
	if code, body := do("PUT", "/api/systems/"+lab+"/connection", "boss", "application/json", connect); code != 200 || !strings.Contains(body, "alice") {
		t.Fatalf("%d %s", code, body)
	}

	asked := 0
	ask := func(chat, system, msg string) (int, string) {
		t.Helper()
		mu.Lock()
		asked++
		mark, last = fmt.Sprintf("question-%d-", asked), ""
		msg += " " + mark
		mu.Unlock()
		b, _ := json.Marshal(map[string]string{"session_id": chat, "system": system, "message": msg})
		return do("POST", "/api/chat/stream", "ann", "application/json", string(b))
	}
	if code, _ := ask("one", lab, "is alice well?"); code != 200 || !strings.Contains(last, "saved about the user's box") || strings.Contains(last, "alice") {
		t.Errorf("%d, the model was sent %s", code, last)
	}
	if code, body := ask("one", acme, "and this one?"); code != http.StatusConflict {
		t.Errorf("one chat about two systems: %d %s", code, body)
	}
	if code, body := ask("one", "", "and now?"); code != http.StatusConflict {
		t.Errorf("a chat lost its system: %d %s", code, body)
	}
	if _, body := ask("two", "", "is lab well?"); !strings.Contains(body, `"about"`) || !strings.Contains(body, lab) || !strings.Contains(last, "saved about the user's box") {
		t.Errorf("a named system was not chosen: %s", body)
	}
	if _, body := ask("three", "", "is anything well?"); strings.Contains(body, `"about"`) || strings.Contains(last, "saved about the user's box") {
		t.Errorf("a system was chosen for no reason: %s", body)
	}
	if code, _ := ask("four", "nosuch", "hello"); code != http.StatusNotFound {
		t.Errorf("an unknown system: %d", code)
	}
}
