package knowledge

import (
	"context"
	"errors"
	"strings"
	"testing"

	agdomain "github.com/liliang-cn/agent-go/v3/pkg/domain"

	"github.com/liliang-cn/steward/internal/domain"
	"github.com/liliang-cn/steward/internal/extract"
)

type scriptedLLM struct{ agdomain.Generator }

func (scriptedLLM) Generate(_ context.Context, prompt string, _ *agdomain.GenerationOptions) (string, error) {
	switch {
	case strings.HasSuffix(prompt, "down"):
		return "", errors.New("connection refused")
	case strings.HasSuffix(prompt, "odd"):
		return "sorry", nil
	}
	return `{"entities":[{"name":"r0","type":"Resource"}]}`, nil
}

// A call that failed is worth making again, so the graph is incomplete. A
// reply that makes no sense is not, so the rest of the graph is final.
func TestPerChunkTellsFailedCallsFromOddReplies(t *testing.T) {
	ex := PerChunk(extract.New(scriptedLLM{}, &domain.Domain{}))
	for _, c := range []struct {
		texts             []string
		incomplete, noted bool
		err               bool
	}{
		{texts: []string{"ok", "ok"}},
		{texts: []string{"ok", "odd"}, noted: true},
		{texts: []string{"ok", "down"}, incomplete: true},
		{texts: []string{"down", "odd"}, err: true},
	} {
		var chunks []Chunk
		for _, s := range c.texts {
			chunks = append(chunks, Chunk{ID: s, Text: s})
		}
		dg, err := ex.ExtractDocument(context.Background(), "d", chunks)
		if (err != nil) != c.err {
			t.Fatalf("%v: err = %v", c.texts, err)
		}
		if err == nil && ((dg.Incomplete != "") != c.incomplete || (len(dg.Notes) > 0) != c.noted) {
			t.Errorf("%v: incomplete %q, notes %v", c.texts, dg.Incomplete, dg.Notes)
		}
	}
}
