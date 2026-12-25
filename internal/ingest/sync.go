package ingest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/liliang-cn/steward/internal/knowledge"
)

// SyncOptions says which source a directory is.
type SyncOptions struct {
	Source string // names the directory in the base; only its documents are removed
	DryRun bool
	Log    func(line string) // one line for each document that changes; may be nil
}

// SyncStats counts documents. Failed and Held ones are also in Added or Updated.
type SyncStats struct {
	Added, Updated, Removed, Unchanged int
	Failed                             int // the text is in, the graph is not up to date
	Held                               int // the graph waits for a review
}

// Sync ingests the *.md files of dir that are new or changed since the last
// sync, and removes the documents whose files are gone. A document is changed
// when its text is, or when it would now be read differently: another
// vocabulary, prompt or model. Its id is the file's name without .md, as it is
// for `steward ingest`.
//
// Only documents a sync of the same source put in are ever removed.
func Sync(ctx context.Context, store *knowledge.Store, dir string, opts SyncOptions, ex knowledge.DocumentExtractor) (SyncStats, error) {
	var st SyncStats
	say := func(format string, a ...any) {
		if opts.Log != nil {
			opts.Log(fmt.Sprintf(format, a...))
		}
	}
	files, err := filepath.Glob(filepath.Join(globEscape(dir), "*.md"))
	if err != nil {
		return st, err
	}
	how := "text only"
	if ex != nil {
		f, ok := ex.(interface{ Fingerprint() string })
		if !ok {
			return st, fmt.Errorf("extractor %T does not say when it changes", ex)
		}
		how = f.Fingerprint()
	}

	// Everything is read before anything is written, so a file that cannot be
	// read stops the sync rather than looking like a deleted one.
	texts := map[string]string{}
	var ids []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return st, err
		}
		if strings.TrimSpace(string(b)) == "" {
			continue // an emptied file has nothing to keep in the base
		}
		id := strings.TrimSuffix(filepath.Base(f), ".md")
		texts[id] = string(b)
		ids = append(ids, id)
	}
	// Far likelier a wrong path than a wish to empty the base.
	if len(ids) == 0 {
		return st, fmt.Errorf("no *.md files with text in it; to remove a source's documents use purge")
	}
	records, err := store.SourceRecords(ctx)
	if err != nil {
		return st, err
	}
	for _, id := range ids {
		if r, ok := records[id]; ok && r.Source != opts.Source {
			return st, fmt.Errorf("document %q is already synced from %s; rename one of the files, or pass --as %q if it is the same directory", id, r.Source, r.Source)
		}
	}

	for _, id := range ids {
		digest := digestOf(how, texts[id])
		old, known := records[id]
		if known && old.Digest == digest {
			st.Unchanged++
			continue
		}
		verb := "added"
		if known {
			verb = "updated"
			st.Updated++
		} else {
			st.Added++
		}
		if opts.DryRun {
			say("%s %s", verb, id)
			continue
		}
		// Recorded unfinished first, so that a document whose ingest is cut
		// short still belongs to this source and is done again.
		if err := store.RecordSource(ctx, id, knowledge.SourceRecord{Source: opts.Source}); err != nil {
			return st, err
		}
		res, err := store.Ingest(ctx, id, id, texts[id], ex)
		if err != nil {
			return st, fmt.Errorf("%s: %w", id, err)
		}
		switch {
		case res.Done():
			if err := store.RecordSource(ctx, id, knowledge.SourceRecord{Source: opts.Source, Digest: digest}); err != nil {
				return st, err
			}
			say("%s %s", verb, id)
		case res.Graph == knowledge.GraphHeld:
			st.Held++
			say("%s %s, graph held: %s", verb, id, res.Reason)
		default:
			st.Failed++
			say("%s %s, GRAPH FAILED: %s", verb, id, res.Reason)
		}
	}

	var gone []string
	for id, r := range records {
		if _, here := texts[id]; !here && r.Source == opts.Source {
			gone = append(gone, id)
		}
	}
	sort.Strings(gone)
	for _, id := range gone {
		if !opts.DryRun {
			if _, _, err := store.PurgeSource(ctx, id, false); err != nil {
				return st, fmt.Errorf("remove %s: %w", id, err)
			}
		}
		st.Removed++
		say("removed %s", id)
	}
	return st, nil
}

func digestOf(how, text string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d:%s%s", len(how), how, text)
	return hex.EncodeToString(h.Sum(nil))
}

// globEscape keeps a directory's own name from being read as a pattern.
func globEscape(dir string) string {
	return strings.NewReplacer(`\`, `\\`, `*`, `\*`, `?`, `\?`, `[`, `\[`).Replace(dir)
}
