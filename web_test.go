package steward

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func webServer(t *testing.T, a *Agent, o WebOptions) func(method, path, user, contentType, body string) (int, string) {
	t.Helper()
	o.User = func(r *http.Request) string { return r.Header.Get("X-Test-User") }
	srv := httptest.NewServer(a.WebHandler(o))
	t.Cleanup(srv.Close)
	return func(method, path, user, contentType, body string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		req.Header.Set("X-Test-User", user)
		req.Header.Set("Content-Type", contentType)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, strings.ReplaceAll(string(b), `": "`, `":"`)
	}
}

func TestWebHandlerKeepsUsersApart(t *testing.T) {
	const secret = "customer-zebra"
	a := commandAgent(t, func(req string) string {
		if strings.Contains(req, secret) {
			return "I remember."
		}
		return "Never heard of it."
	})
	do := webServer(t, a, WebOptions{SignOutURL: "/out"})
	chat := func(user, msg string) string {
		code, body := do("POST", "/api/chat", user, "application/json", `{"session_id":"same","message":"`+msg+`"}`)
		if code != 200 || !strings.Contains(body, `"session_id":"same"`) {
			t.Fatalf("%d %s", code, body)
		}
		return body
	}
	chat("ann", "my case is "+secret)
	if got := chat("ann", "what is my case?"); !strings.Contains(got, "I remember") {
		t.Errorf("ann lost their own chat: %s", got)
	}
	if got := chat("bob", "what is my case?"); strings.Contains(got, "I remember") {
		t.Errorf("bob got ann's chat: %s", got)
	}
	if _, got := do("GET", "/api/healthz", "ann", "", ""); !strings.Contains(got, `"user":"ann"`) || !strings.Contains(got, `"sign_out":"/out"`) {
		t.Errorf("health: %s", got)
	}
}

func TestWebHandlerIsClosed(t *testing.T) {
	a := commandAgent(t, func(string) string { return "ok" })
	do := webServer(t, a, WebOptions{MaxUploadBytes: 1 << 20})
	for _, p := range []string{"/", "/api/healthz", "/api/search"} {
		if code, _ := do("GET", p, "", "", ""); code != http.StatusUnauthorized {
			t.Errorf("%s without a user: %d", p, code)
		}
	}
	if code, body := do("GET", "/widget.js", "", "", ""); code != 200 || !strings.Contains(body, "iframe") {
		t.Errorf("the widget: %d %s", code, body)
	}
	if code, body := do("POST", "/api/analyze-log", "ann", "application/json", `{"path":"/etc/hosts"}`); code != http.StatusBadRequest {
		t.Errorf("a path on the server was read: %d %s", code, body)
	}
	if code, _ := do("GET", "/api/runs", "ann", "", ""); code != http.StatusNotFound {
		t.Errorf("runs: %d", code)
	}
	upload := func(size int) (int, string) {
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		f, _ := w.CreateFormFile("log", "a.log")
		_, _ = f.Write(bytes.Repeat([]byte("ERROR: x\n"), size/9))
		w.Close()
		return do("POST", "/api/analyze-log", "ann", w.FormDataContentType(), b.String())
	}
	if code, body := upload(9000); code != 200 || !strings.Contains(body, `"findings"`) {
		t.Errorf("upload: %d %s", code, body)
	}
	if code, body := upload(2 << 20); code != http.StatusRequestEntityTooLarge {
		t.Errorf("large upload: %d %s", code, body)
	}
}
