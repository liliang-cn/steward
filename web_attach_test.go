package steward

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type file struct {
	name string
	body []byte
}

func TestChatAttachments(t *testing.T) {
	alias := regexp.MustCompile(`anon-host-\d{5}`)
	// What the model was sent for the latest question. The agent also makes calls of
	// its own around a question, so requests are told apart by a mark in it.
	var mu sync.Mutex
	var mark, last string
	asked, reports := 0, 0
	a := commandAgent(t, func(req string) string {
		mu.Lock()
		if strings.Contains(req, mark) {
			last += req + "\n"
		}
		mu.Unlock()
		return "Look at " + alias.FindString(req) + " now."
	})
	a.dom.HostPatterns = []*regexp.Regexp{regexp.MustCompile(`host=(\w+)`)}
	do := webServer(t, a, WebOptions{MaxUploadBytes: 4 << 20})
	ask := func(user, msg string, files ...file) (int, string) {
		t.Helper()
		mu.Lock()
		asked++
		mark, last = fmt.Sprintf("question-%d-", asked), ""
		if msg != "" {
			msg += " " + mark
		}
		mu.Unlock()
		var b bytes.Buffer
		w := multipart.NewWriter(&b)
		_ = w.WriteField("message", msg)
		_ = w.WriteField("session_id", "one")
		for _, f := range files {
			p, _ := w.CreateFormFile("file", f.name)
			_, _ = p.Write(f.body)
		}
		w.Close()
		code, body := do("POST", "/api/chat/stream", user, w.FormDataContentType(), b.String())
		if code != 200 {
			return code, body
		}
		reports = 0
		text := ""
		for _, line := range strings.Split(body, "\n") {
			var f struct{ T, D string }
			if json.Unmarshal([]byte(line), &f) != nil {
				continue
			}
			switch f.T {
			case "report":
				reports++
			case "text":
				text += f.D
			case "reset":
				text = ""
			case "error":
				t.Errorf("error: %s", f.D)
			}
		}
		return code, text
	}
	var pic bytes.Buffer
	_ = png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 40, 40)))

	code, text := ask("ann", "why did alice fail?", file{"a.log", []byte("ERROR: host=alice is down\n")})
	if code != 200 || reports != 1 || !strings.HasPrefix(text, "Look at alice now.") {
		t.Errorf("%d %q", code, text)
	}
	if strings.Contains(last, "alice") || !strings.Contains(last, "is down") {
		t.Errorf("the model was sent %s", last)
	}
	if _, text = ask("ann", "and what about alice?"); !strings.HasPrefix(text, "Look at alice now.") || strings.Contains(last, "alice") {
		t.Errorf("follow-up: %q", text)
	}
	if ask("bob", "hello"); strings.Contains(last, "is down") {
		t.Error("bob's question carries ann's file")
	}

	if code, _ = ask("ann", "what is this?", file{"shot.log", pic.Bytes()}); code != 200 || !strings.Contains(last, "data:image/png;base64,") {
		t.Errorf("picture: %d", code)
	}
	if ask("ann", "what else is in it?"); !strings.Contains(last, "data:image/png;base64,") {
		t.Error("the picture is gone in the next question")
	}
	if ask("bob", "hello"); strings.Contains(last, "data:image") {
		t.Error("bob's question carries ann's picture")
	}

	txt := file{"a.txt", []byte("x")}
	if code, _ := ask("ann", "", txt); code != 200 || reports != 0 {
		t.Errorf("a file without a question: %d", code)
	}
	for name, c := range map[string]struct {
		files []file
		code  int
	}{
		"binary":   {[]file{{"a.log", []byte{'a', 0, 1, 2, 0, 5}}}, http.StatusUnsupportedMediaType},
		"pdf":      {[]file{{"a.txt", []byte("%PDF-1.7 x")}}, http.StatusUnsupportedMediaType},
		"empty":    {[]file{{"a.log", nil}}, http.StatusBadRequest},
		"too many": {[]file{txt, txt, txt, txt, txt}, http.StatusBadRequest},
		"too big":  {[]file{{"a.log", bytes.Repeat([]byte("x\n"), 3<<20)}}, http.StatusRequestEntityTooLarge},
		"nothing":  {nil, http.StatusBadRequest},
	} {
		if code, body := ask("ann", "", c.files...); code != c.code {
			t.Errorf("%s: %d %s, want %d", name, code, body, c.code)
		}
	}
}
