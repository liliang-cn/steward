package knowledge

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"

	"github.com/liliang-cn/cortexdb/v2/pkg/core"
	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
)

// A store can work without an embedder: text is found by its words instead of
// its meaning. Nothing is sent anywhere, and commands, states and error strings
// are found as well as before; a question phrased in other words than the
// document, or in another language, may not be.

// placeholderDim is the width of the vector stored beside each text when there
// is no embedder. The row needs one, nothing reads it, and no real model is this
// narrow, so it also marks the base as built without embeddings.
const placeholderDim = 1

// ErrEmbeddingMismatch is a base opened or written in the other mode than the
// one it was built in.
var ErrEmbeddingMismatch = errors.New("knowledge base and embedding setting do not match")

// OpenKeywordOnly is Open without an embedder. It can search a base that was
// built with one, but not add to it.
func OpenKeywordOnly(dbPath string, opts ...Option) (*Store, error) {
	return open(dbPath, nil, opts...)
}

// storedDim is the width of the vectors in the base, 0 when it holds none.
//
// cortexdb encodes a vector as an int32 length followed by that many float32s,
// so the first four bytes ARE the dimension.
func (s *Store) storedDim(ctx context.Context) int {
	var head []byte
	if err := s.db.SQL().QueryRowContext(ctx,
		`SELECT SUBSTR(vector, 1, 4) FROM embeddings LIMIT 1`).Scan(&head); err != nil || len(head) != 4 {
		return 0
	}
	return int(binary.LittleEndian.Uint32(head))
}

// insertTexts stores texts by id, embedded when there is an embedder.
func (s *Store) insertTexts(ctx context.Context, texts, meta map[string]string) error {
	if !s.keywordOnly {
		return s.db.InsertTextBatch(ctx, texts, meta)
	}
	if dim := s.storedDim(ctx); dim > placeholderDim {
		return fmt.Errorf("%w: this base holds %d-wide embeddings, and text added without them would never be "+
			"found by a search that uses them; turn embeddings on, or build a new base", ErrEmbeddingMismatch, dim)
	}
	var vectors [][]float32
	for _, t := range texts {
		if t != "" {
			vectors = append(vectors, []float32{1})
		}
	}
	if len(vectors) == 0 {
		return nil
	}
	return s.db.InsertTextBatchWithVectors(ctx, texts, vectors, meta)
}

// keywordFetchMax bounds how far keywordSearch widens to fill TopK.
const keywordFetchMax = 2000

// searchText is the recall every search goes through: vector and keyword fused,
// or, without an embedder, any of the question's words.
func (s *Store) searchText(ctx context.Context, query string, opts cortexdb.TextSearchOptions) ([]core.ScoredEmbedding, error) {
	if !s.keywordOnly {
		return s.db.HybridSearchTextWithOptions(ctx, query, opts)
	}
	want, accept := opts.TopK, opts.Authorize
	if want <= 0 {
		want = 10
	}
	opts.Authorize, opts.Reranker = nil, nil // rank is already by the question's words
	// Naming keywords is what makes cortexdb match any of the words. Without
	// them a row must hold every one, and a sentence finds nothing.
	opts.Keywords = strings.Fields(query)
	// Widened until enough rows pass, for the reason recallBySource gives: one
	// source can hold every one of the best rows.
	for fetch, last := want*4, -1; ; fetch *= 4 {
		opts.TopK = min(fetch, keywordFetchMax)
		rows, err := s.db.SearchTextOnly(ctx, query, opts)
		if err != nil {
			return nil, err
		}
		kept := make([]core.ScoredEmbedding, 0, want)
		for _, r := range rows {
			if accept == nil || accept(r) {
				if kept = append(kept, r); len(kept) == want {
					return kept, nil
				}
			}
		}
		if len(rows) <= last || len(rows) < opts.TopK || fetch >= keywordFetchMax {
			return kept, nil
		}
		last = len(rows)
	}
}
