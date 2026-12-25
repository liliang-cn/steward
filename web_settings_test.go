package steward

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// aiService answers every question if the key is right, and records the keys sent.
func aiService(t *testing.T, key string) (string, *[]string) {
	t.Helper()
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		keys = append(keys, got)
		w.Header().Set("Content-Type", "application/json")
		if got != key {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"bad key ` + got + `"}}`))
			return
		}
		w.Write([]byte(`{"id":"1","object":"chat.completion","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"OK"}}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, &keys
}

func TestWebSettings(t *testing.T) {
	a := commandAgent(t, func(string) string { return "OK" })
	old := a.LLM()
	var saved []WebSettings
	var saveErr error
	do := webServer(t, a, WebOptions{Settings: &WebSettingsOptions{
		Title:   "Saved name",
		Allowed: func(r *http.Request) bool { return r.Header.Get("X-Test-User") == "boss" },
		Save:    func(_ *http.Request, c WebSettings) error { saved = append(saved, c); return saveErr },
	}})
	put := func(title, base, model, key string) (int, string) {
		t.Helper()
		return do("PUT", "/api/settings", "boss", "application/json",
			`{"title":"`+title+`","baseUrl":"`+base+`","model":"`+model+`","apiKey":"`+key+`"}`)
	}

	for _, m := range []string{"GET", "PUT"} {
		if code, body := do(m, "/api/settings", "ann", "application/json", `{"title":"x"}`); code != http.StatusForbidden || strings.Contains(body, "http") {
			t.Errorf("%s by a user who may not: %d %s", m, code, body)
		}
	}
	if _, body := do("GET", "/api/healthz", "ann", "", ""); !strings.Contains(body, `"title":"Saved name"`) || !strings.Contains(body, `"settings": false`) {
		t.Errorf("health for ann: %s", body)
	}
	if _, body := do("GET", "/api/healthz", "boss", "", ""); !strings.Contains(body, `"settings": true`) {
		t.Errorf("health for boss: %s", body)
	}
	if code, _ := do("PUT", "/api/settings", "boss", "text/plain", `{"title":"x","baseUrl":"http://x","model":"m"}`); code != http.StatusUnsupportedMediaType {
		t.Errorf("a plain form was taken: %d", code)
	}

	// The title alone: the AI service is not asked, and only the title is saved.
	if code, body := put("Neuer Näme", old.BaseURL, old.Model, ""); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if len(saved) != 1 || saved[0] != (WebSettings{Title: "Neuer Näme"}) {
		t.Fatalf("saved %+v", saved)
	}
	if _, body := do("GET", "/api/healthz", "ann", "", ""); !strings.Contains(body, "Neuer Näme") {
		t.Errorf("health: %s", body)
	}

	const key = "sk-new-secret"
	url, keys := aiService(t, key)
	for _, bad := range [][4]string{
		{"", url, "m", key}, {strings.Repeat("x", 61), url, "m", key}, {"T", url, "", key}, {"T", "ftp://x", "m", key},
		{"T", "", "m", key}, {"T", "https://u:p@x/v1", "m", key}, {"T", url, "m", "two words"},
		{"T", url, "m", ""}, // the old key would go to a new address
	} {
		if code, body := put(bad[0], bad[1], bad[2], bad[3]); code != http.StatusBadRequest {
			t.Errorf("%q: %d %s", bad, code, body)
		}
	}
	if len(*keys) != 0 {
		t.Errorf("refused settings still reached the service: %v", *keys)
	}
	if code, body := put("T", url, "m", "sk-wrong"); code != http.StatusBadGateway || strings.Contains(body, "sk-wrong") || !strings.Contains(body, "Check the API key") {
		t.Errorf("a wrong key: %d %s", code, body)
	}
	saveErr = errors.New("disk full")
	if code, body := put("T", url, "m", key); code != http.StatusInternalServerError || strings.Contains(body, "disk") {
		t.Errorf("a failed save: %d %s", code, body)
	}
	if a.LLM() != old || a.llmKey() == key {
		t.Errorf("a refused change is in force: %+v", a.LLM())
	}
	saveErr, saved = nil, nil

	code, body := put("T", url+"/", "m", key)
	if code != 200 || strings.Contains(body, key) || !strings.Contains(body, `"hasKey":true`) {
		t.Fatalf("%d %s", code, body)
	}
	if len(saved) != 1 || saved[0] != (WebSettings{Title: "T", BaseURL: url, Model: "m", APIKey: key}) {
		t.Errorf("saved %+v", saved)
	}
	if a.LLM() != (LLMSettings{BaseURL: url, Model: "m"}) || a.llmKey() != key {
		t.Errorf("in force: %+v", a.LLM())
	}
	// Same address: the key may stay.
	if code, body := put("T", url, "m2", ""); code != 200 || saved[1] != (WebSettings{Model: "m2"}) || a.llmKey() != key {
		t.Errorf("%d %s %+v", code, body, saved)
	}
}

// A handler may start without a key and get one from the settings.
func TestWebSettingsTurnTheAIOn(t *testing.T) {
	a := commandAgent(t, func(string) string { return "OK" })
	a.llmAPIKey = ""
	do := webServer(t, a, WebOptions{Settings: &WebSettingsOptions{
		Allowed: func(*http.Request) bool { return true }, Save: func(*http.Request, WebSettings) error { return nil }}})
	if code, _ := do("POST", "/api/ask", "ann", "application/json", `{"question":"x"}`); code != http.StatusServiceUnavailable {
		t.Errorf("without a key: %d", code)
	}
	url, _ := aiService(t, "k")
	if code, body := do("PUT", "/api/settings", "ann", "application/json", `{"title":"T","baseUrl":"`+url+`","model":"m","apiKey":"k"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if _, body := do("GET", "/api/healthz", "ann", "", ""); !strings.Contains(body, `"llm": true`) {
		t.Errorf("health: %s", body)
	}
}

func TestNoSettingsUnlessAsked(t *testing.T) {
	do := webServer(t, commandAgent(t, func(string) string { return "OK" }), WebOptions{})
	if code, _ := do("GET", "/api/settings", "ann", "", ""); code != http.StatusNotFound {
		t.Errorf("got %d", code)
	}
}
