package steward

import (
	"context"
	"errors"

	"github.com/liliang-cn/steward/internal/ingest"
	"github.com/liliang-cn/steward/internal/knowledge"
)

// Building and updating a knowledge base. The steward command does the same
// through the same code.

type (
	// SyncStats counts what a Sync did. Failed documents have their text in
	// the base and not an up-to-date graph; another Sync finishes them.
	SyncStats = ingest.SyncStats
	// CLIOptions and CLIStats are IngestCLI's.
	CLIOptions = ingest.CLIOptions
	CLIStats   = ingest.CLIStats
	// APIOptions and APIStats are IngestAPI's.
	APIOptions = ingest.APIOptions
	APIStats   = ingest.APIStats
	// RetrievalCase is a question and text its answer must contain.
	RetrievalCase = knowledge.RetrievalCase
)

// SyncOptions says which source a directory is.
type SyncOptions struct {
	// Source names the directory in the base. Only its documents are ever
	// removed. Required, because a path that varies would be another source.
	Source string
	DryRun bool
	// NoGraph puts in the text only, and removes the graph of what it changes.
	NoGraph bool
	// Log is given one line for each document that changes. It may be nil.
	Log func(line string)
}

// Sync ingests the *.md files of dir that are new, changed, or would now be
// read differently, and removes the documents whose files are gone. Its cost is
// what changed: what the model said about a passage before is remembered beside
// the knowledge base, for a new base too.
func (a *Agent) Sync(ctx context.Context, dir string, o SyncOptions) (SyncStats, error) {
	if o.Source == "" {
		return SyncStats{}, errors.New("sync: name the source")
	}
	ex := a.extract
	if o.NoGraph {
		ex = nil
	} else if ex == nil {
		return SyncStats{}, errors.New("sync: no LLM key to read the graph with; set one, or set NoGraph for text only")
	}
	return ingest.Sync(ctx, a.store, dir, ingest.SyncOptions{Source: o.Source, DryRun: o.DryRun, Log: o.Log}, ex)
}

// IngestCLI puts a command line's --help into the base as a reference and a
// graph, replacing what was there for it. Commands in answers are then checked
// against it. CLIOptions.Help reads saved help instead of running bin.
func (a *Agent) IngestCLI(ctx context.Context, bin string, o CLIOptions) (CLIStats, error) {
	return ingest.CLI(ctx, a.store, bin, o)
}

// IngestAPI puts an OpenAPI 3 or Swagger 2 file into the base as a graph of its
// operations and schemas, replacing what was there for it.
func (a *Agent) IngestAPI(ctx context.Context, file string, o APIOptions) (APIStats, error) {
	return ingest.API(ctx, a.store, file, o)
}

// ApplyMerges makes merges approved on an earlier base, from the groups
// ResolveSpellings returned then. It also returns the groups it left alone
// because their entities have different types, with the reason.
func (a *Agent) ApplyMerges(ctx context.Context, groups []SpellingGroup, dryRun bool) (*SpellingReport, []string, error) {
	return a.store.ApplyMerges(ctx, groups, dryRun)
}

// RetypeEntity corrects the type of the entity called name, if it is from, and
// reports whether it was. Two things with nearly one name are kept apart by
// their types alone; see ResolveSpellings.
func (a *Agent) RetypeEntity(ctx context.Context, name, from, to string) (bool, error) {
	return a.store.RetypeEntity(ctx, name, from, to)
}

// CheckRetrieval searches for each question and returns the 1-based rank of the
// first of the topK passages holding an expected text, 0 for none. It calls no
// language model.
func (a *Agent) CheckRetrieval(ctx context.Context, cases []RetrievalCase, topK int) ([]int, error) {
	return a.store.CheckRetrieval(ctx, cases, topK)
}
