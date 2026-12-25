package extract

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	agdomain "github.com/liliang-cn/agent-go/v3/pkg/domain"

	"github.com/liliang-cn/steward/internal/domain"
)

type countingLLM struct {
	agdomain.Generator
	calls int
	reply string
	err   error
}

func (c *countingLLM) Generate(context.Context, string, *agdomain.GenerationOptions) (string, error) {
	c.calls++
	return c.reply, c.err
}

func TestTheSameQuestionIsAskedOnce(t *testing.T) {
	ctx, path := context.Background(), filepath.Join(t.TempDir(), "a ?#dir", "c.db")
	if err := os.Mkdir(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	llm := &countingLLM{reply: `{"entities":[{"name":"r0","type":"Resource"}]}`}
	ask := func(model string, types []string, text string) {
		t.Helper()
		c := NewCache(path) // a new run each time
		defer c.Close()
		got, err := New(llm, &domain.Domain{Name: "d", EntityTypes: types}).WithModel(model).WithCache(c).Extract(ctx, text)
		if err != nil || len(got.Entities) != 1 || got.Entities[0].Name != "r0" {
			t.Fatalf("got %+v, %v", got, err)
		}
	}
	for i, q := range []struct {
		model, typ, text string
		calls            int
	}{
		{"m1", "Resource", "one", 1},
		{"m1", "Resource", "one", 1},
		{"m1", "Resource", "two", 2},
		{"m2", "Resource", "one", 3},
		{"m1", "Volume", "one", 4},
		{"m1", "Resource", "one", 4},
	} {
		ask(q.model, []string{q.typ}, q.text)
		if llm.calls != q.calls {
			t.Errorf("question %d: %d calls, want %d", i, llm.calls, q.calls)
		}
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the cache is not where it was put: %v", err)
	}
}

func TestFailuresAreNotRemembered(t *testing.T) {
	c := NewCache(filepath.Join(t.TempDir(), "c.db"))
	defer c.Close()
	llm := &countingLLM{reply: "I cannot do that"}
	ex := New(llm, &domain.Domain{}).WithCache(c)
	if _, err := ex.Extract(context.Background(), "x"); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("err = %v, want ErrUnreadable", err)
	}
	llm.err = errors.New("down")
	if _, err := ex.Extract(context.Background(), "x"); err == nil || errors.Is(err, ErrUnreadable) {
		t.Fatalf("err = %v, want the model's own", err)
	}
	llm.err, llm.reply = nil, `{}`
	if _, err := ex.Extract(context.Background(), "x"); err != nil || llm.calls != 4 { // two for the unreadable reply
		t.Fatalf("err %v after %d calls", err, llm.calls)
	}
}

// A reply cut off by the limit is asked for again with room to finish.
func TestACutOffReplyIsAskedForAgain(t *testing.T) {
	llm := &shortLLM{}
	got, err := New(llm, &domain.Domain{}).Extract(context.Background(), "x")
	if err != nil || len(got.Entities) != 1 || llm.calls != 2 {
		t.Fatalf("got %+v, %v after %d calls", got, err, llm.calls)
	}
}

type shortLLM struct {
	agdomain.Generator
	calls int
}

func (s *shortLLM) Generate(_ context.Context, _ string, o *agdomain.GenerationOptions) (string, error) {
	s.calls++
	if o.MaxTokens <= maxReplyTokens {
		return `{"entities":[{"name":"r0","ty`, nil
	}
	return `{"entities":[{"name":"r0","type":"Resource"}]}`, nil
}

func TestABrokenCacheOnlyCostsCalls(t *testing.T) {
	llm := &countingLLM{reply: `{}`}
	ex := New(llm, &domain.Domain{}).WithCache(NewCache(filepath.Join(t.TempDir(), "missing", "c.db")))
	if _, err := ex.Extract(context.Background(), "x"); err != nil {
		t.Fatal(err)
	}
}
