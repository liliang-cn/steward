package knowledge

import (
	"context"
	"fmt"
	"strings"
)

// RetrievalCase is a question and text that a passage answering it must
// contain: any one of Expect, ignoring case.
type RetrievalCase struct {
	Question string   `json:"question"`
	Expect   []string `json:"expect,omitempty"`
}

// CheckRetrieval searches for each question and returns the 1-based rank of
// the first of the topK passages holding an expected text, 0 for none. It
// calls no language model.
func (s *Store) CheckRetrieval(ctx context.Context, cases []RetrievalCase, topK int) ([]int, error) {
	ranks := make([]int, len(cases))
	for i, c := range cases {
		gr, err := s.SearchGraph(ctx, c.Question, topK)
		if err != nil {
			return nil, fmt.Errorf("search %q: %w", c.Question, err)
		}
		ranks[i] = expectRank(gr.Hits, c.Expect)
	}
	return ranks, nil
}

// expectRank is the 1-based position of the first hit holding any of expect, or 0.
func expectRank(hits []Hit, expect []string) int {
	for i, h := range hits {
		text := strings.ToLower(h.Content)
		for _, e := range expect {
			if e != "" && strings.Contains(text, strings.ToLower(e)) {
				return i + 1
			}
		}
	}
	return 0
}
