// Package ingest walks a project's source/doc repository and feeds it into the
// knowledge base. Docs are ingested as prose; source files are mined for the
// log/error string literals operators actually see (printk, dev_err, LOG.error,
// thrown exceptions) so a real-world error line can be traced back to its source.
package ingest

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/liliang-cn/steward/internal/domain"
	"github.com/liliang-cn/steward/internal/knowledge"
)

// Stats summarizes an ingest run.
type Stats struct {
	DocFiles     int
	CodeFiles    int
	ErrorStrings int
	Skipped      int
}

var docExts = map[string]bool{".md": true, ".adoc": true, ".asciidoc": true, ".rst": true, ".txt": true}

// codeExts are the sources worth mining for the message literals an operator
// actually sees in a log. The list was C and Java only, which silently excluded
// every Go project — including domains whose own error_patterns name Go
// constructs (zap, logger, fmt.Errorf). A pattern that can never reach a file
// is a pattern that does nothing.
var codeExts = map[string]bool{
	".c": true, ".h": true, ".cpp": true, ".cc": true, ".java": true,
	".go": true, ".rs": true, ".py": true, ".ts": true, ".js": true,
}

// skipDirs are directories that hold no operator-facing knowledge. ".claude"
// earns its place the hard way: its worktrees/ can hold whole duplicate copies
// of the repository — one audited ingest was 72% worktree copies by file count
// — and every duplicate chunk is a duplicate retrieval candidate.
var skipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "build": true,
	"target": true, ".github": true, ".claude": true, ".understand-anything": true,
}

// skipFile drops files whose contents are not knowledge: generated code
// restates the .proto that generated it, thousands of lines at a time, and a
// test's fmt.Errorf is an assertion message no operator will ever see in a log.
func skipFile(name string) bool {
	return strings.HasSuffix(name, ".pb.go") ||
		strings.HasSuffix(name, ".pb.gw.go") ||
		strings.HasSuffix(name, "_test.go") ||
		strings.HasSuffix(name, ".min.js")
}

const maxFileBytes = 512 * 1024 // skip very large files

// Repo ingests a local repository directory into the store, using the domain's
// error-string patterns for code and (when ex != nil) the LLM ontology extractor.
func Repo(ctx context.Context, store *knowledge.Store, root, repoName string, dom *domain.Domain, ex knowledge.DocumentExtractor) (Stats, error) {
	st, _, err := repo(ctx, store, root, repoName, dom, ex)
	return st, err
}

// Refresh is Repo for a directory already in the base: it also removes the
// documents that are no longer in it, and returns how many. They go last, and
// each other document is replaced in place, so a model or an embedder that is
// down leaves what was there instead of a hole.
func Refresh(ctx context.Context, store *knowledge.Store, root, repoName string, dom *domain.Domain, ex knowledge.DocumentExtractor) (Stats, int, error) {
	st, ids, err := repo(ctx, store, root, repoName, dom, ex)
	if err != nil {
		return st, 0, err
	}
	// Far likelier a wrong path than a source with nothing left in it.
	if len(ids) == 0 {
		return st, 0, fmt.Errorf("nothing to ingest in %s; to remove a source use purge", root)
	}
	inv, err := store.Inventory(ctx)
	if err != nil {
		return st, 0, err
	}
	removed := 0
	for _, src := range inv.Sources {
		if ids[src.DocumentID] || !strings.HasPrefix(src.DocumentID, repoName+"/") {
			continue
		}
		if _, _, err := store.PurgeSource(ctx, src.DocumentID, false); err != nil {
			return st, removed, fmt.Errorf("remove %s: %w", src.DocumentID, err)
		}
		removed++
	}
	return st, removed, nil
}

// repo is Repo, and the ids of the documents it ingested.
func repo(ctx context.Context, store *knowledge.Store, root, repoName string, dom *domain.Domain, ex knowledge.DocumentExtractor) (Stats, map[string]bool, error) {
	var st Stats
	ids := map[string]bool{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // skip unreadable entries
		}
		if d.IsDir() {
			if skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if skipFile(d.Name()) {
			st.Skipped++
			return nil
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		isDoc, isCode := docExts[ext], codeExts[ext]
		if !isDoc && !isCode {
			st.Skipped++
			return nil
		}
		info, _ := d.Info()
		if info != nil && info.Size() > maxFileBytes {
			st.Skipped++
			return nil
		}
		b, readErr := os.ReadFile(p)
		if readErr != nil || strings.TrimSpace(string(b)) == "" {
			st.Skipped++
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		id := repoName + "/" + filepath.ToSlash(rel)

		if isDoc {
			if e := store.IngestSemantic(ctx, id, repoName+": "+rel, string(b), ex); e != nil {
				return fmt.Errorf("ingest doc %s: %w", rel, e)
			}
			ids[id] = true
			st.DocFiles++
			return nil
		}

		// Source file → mine each declared group separately. One document per
		// group, not one per file: a question about types should retrieve types
		// rather than compete for the same chunk with a list of log strings.
		st.CodeFiles++
		spans := funcSpans(rel, string(b))
		for _, g := range dom.SourceGroups() {
			vals := extractMatches(string(b), g.Compiled, g.MinLength, spans)
			if len(vals) == 0 {
				continue
			}
			content := fmt.Sprintf("%s %s (%s):\n\n- %s",
				g.Summary, rel, repoName, strings.Join(vals, "\n- "))
			docID := id + "#" + g.Name
			title := fmt.Sprintf("%s: %s (%s)", repoName, rel, g.Name)
			if e := store.IngestSemantic(ctx, docID, title, content, ex); e != nil {
				return fmt.Errorf("ingest %s of %s: %w", g.Name, rel, e)
			}
			ids[docID] = true
			st.ErrorStrings += len(vals)
		}
		return nil
	})
	return st, ids, err
}

// extractMatches returns the de-duplicated group-1 captures in src, dropping
// anything shorter than minLen. With spans, each capture is followed by the
// function it is in, "message (in Type.Method)", and a message printed from
// two functions is listed once for each; see enclosing.go.
func extractMatches(src string, patterns []*regexp.Regexp, minLen int, spans []funcSpan) []string {
	if minLen <= 0 {
		minLen = 3
	}
	seen := map[string]bool{}
	for _, re := range patterns {
		for _, m := range re.FindAllStringSubmatchIndex(src, -1) {
			if len(m) < 4 || m[2] < 0 {
				continue
			}
			msg := strings.TrimSpace(src[m[2]:m[3]])
			if len(msg) < minLen {
				continue
			}
			if fn := funcAt(spans, m[0]); fn != "" {
				msg += " (in " + fn + ")"
			}
			seen[msg] = true
		}
	}
	out := make([]string, 0, len(seen))
	for m := range seen {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}
