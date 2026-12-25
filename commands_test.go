package steward

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/liliang-cn/steward/internal/cligraph"
)

// commandAgent knows one program, "pool", whose only command is "pool list".
func commandAgent(t *testing.T, reply func(string) string) *Agent {
	t.Helper()
	url, _ := fakeProviderFunc(t, reply)
	dir := t.TempDir()
	a, err := New(Config{
		LLMBaseURL: url, LLMAPIKey: "k", LLMModel: "fake", DisableEmbeddings: true,
		KnowledgeDBPath: filepath.Join(dir, "k.db"), SessionDBPath: filepath.Join(dir, "s.db"), ExecutionDBPath: filepath.Join(dir, "e.db"),
		// A type of the domain's own that steward's cli_command is filed under.
		Domain: &Domain{Name: "test", Persona: "You help.", EntityTypes: []string{"CLI_Command"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	plan := cligraph.Build("pool", []cligraph.Command{
		cligraph.Parse(cligraph.Page{Help: "usage: pool [-h] {list} ...\n\ncommands:\n   - list (l)\n"}),
		cligraph.Parse(cligraph.Page{Path: []string{"list"}, Help: "usage: pool list [-h] [--all]\n\noptions:\n  --all  Everything\n"}),
	})
	if _, err := cligraph.Import(context.Background(), a.store, plan); err != nil {
		t.Fatal(err)
	}
	return a
}

const (
	madeUp = "Run `pool show everything` on the node."
	fixed  = "Run `pool l --all` on the node."
)

func TestAMadeUpCommandIsSentBack(t *testing.T) {
	a := commandAgent(t, func(req string) string {
		if strings.Contains(req, "commands that will not run") {
			return fixed
		}
		return madeUp
	})
	answer, err := a.Ask(context.Background(), "what is there?")
	if err != nil || answer != fixed {
		t.Errorf("answer %q, err %v", answer, err)
	}

	shown, resets := "", 0
	answer, _, err = a.Stream(context.Background(), "", "what is there?", func(e Event) {
		switch e.Kind {
		case EventReset:
			shown = ""
			resets++
		case EventText:
			shown += e.Text
		case EventError:
			t.Errorf("error event: %s", e.Text)
		}
	})
	if err != nil || answer != fixed || shown != fixed || resets == 0 {
		t.Errorf("stream: answer %q, shown %q, resets %d, err %v", answer, shown, resets, err)
	}
}

func TestAMadeUpCommandThatStaysIsMarked(t *testing.T) {
	a := commandAgent(t, func(string) string { return madeUp })
	answer, err := a.Ask(context.Background(), "what is there?")
	if err != nil || !strings.HasPrefix(answer, madeUp) || !strings.Contains(answer, "Warning") || !strings.Contains(answer, "`pool` has no command `show`") {
		t.Errorf("answer %q, err %v", answer, err)
	}
}
