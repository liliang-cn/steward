package steward

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// fakeProvider is an OpenAI-compatible endpoint that records what it is sent
// and answers every chat with reply.
func fakeProvider(t *testing.T, reply string) (url string, sent func() string) {
	return fakeProviderFunc(t, func(string) string { return reply })
}

// fakeProviderFunc is fakeProvider with a reply that depends on the request.
func fakeProviderFunc(t *testing.T, reply func(request string) string) (url string, sent func() string) {
	t.Helper()
	var mu sync.Mutex
	var log strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		log.Write(body)
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/embeddings") {
			var req struct{ Input any }
			_ = json.Unmarshal(body, &req)
			n := 1
			if in, ok := req.Input.([]any); ok {
				n = len(in)
			}
			data := make([]map[string]any, n)
			for i := range data {
				data[i] = map[string]any{"index": i, "object": "embedding", "embedding": []float64{1, 0, 0, 0}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
			return
		}
		var req struct{ Stream bool }
		_ = json.Unmarshal(body, &req)
		msg := map[string]any{"role": "assistant", "content": reply(string(body))}
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "1", "object": "chat.completion", "model": "fake",
				"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": "stop"}}})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk, _ := json.Marshal(map[string]any{"id": "1", "object": "chat.completion.chunk", "model": "fake",
			"choices": []any{map[string]any{"index": 0, "delta": msg, "finish_reason": "stop"}}})
		_, _ = io.WriteString(w, "data: "+string(chunk)+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() string { mu.Lock(); defer mu.Unlock(); return log.String() }
}

func TestDiagnoseLogHidesTheCustomerFromTheModel(t *testing.T) {
	url, sent := fakeProvider(t, "The link from anon-host-1 to anon-ip-1 is down.")
	dir := t.TempDir()
	a, err := New(Config{
		LLMBaseURL: url, LLMAPIKey: "k", LLMModel: "fake", EmbBaseURL: url, EmbAPIKey: "k", EmbModel: "fake", EmbDim: 4,
		KnowledgeDBPath: filepath.Join(dir, "k.db"), SessionDBPath: filepath.Join(dir, "s.db"), ExecutionDBPath: filepath.Join(dir, "e.db"),
		Domain: &Domain{Name: "test", Persona: "You help.", HostPatterns: []*regexp.Regexp{regexp.MustCompile(`peer=(\S+)`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	file := filepath.Join(dir, "app.log")
	if err := os.WriteFile(file, []byte("ERROR: link peer=storage-nyc addr=10.9.8.7 failed password=S3cr3tValue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := a.AnalyzeLog(file)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := a.DiagnoseLog(context.Background(), rep)
	if err != nil {
		t.Fatal(err)
	}

	got := sent()
	if !strings.Contains(got, "anon-host-1") {
		t.Fatalf("the digest never reached the model: %q", got)
	}
	for _, private := range []string{"storage-nyc", "10.9.8.7", "S3cr3tValue"} {
		if strings.Contains(got, private) {
			t.Errorf("%q was sent to the provider", private)
		}
	}
	if !strings.Contains(answer, "from storage-nyc to 10.9.8.7") {
		t.Errorf("names not restored: %q", answer)
	}

	if _, err := a.DiagnoseLog(context.Background(), &LogReport{}); !errors.Is(err, ErrNoFindings) {
		t.Errorf("empty report: got %v, want ErrNoFindings", err)
	}
}
