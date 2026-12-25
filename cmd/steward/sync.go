package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/liliang-cn/steward/internal/config"
	"github.com/liliang-cn/steward/internal/ingest"
	"github.com/liliang-cn/steward/internal/knowledge"
)

// runSync brings the base in line with a directory of *.md docs.
func runSync(args []string) {
	const usage = "usage: steward sync [--as NAME] [--dry-run] [--no-graph] <dir-with-*.md>"
	var dir, name string
	var dry, noGraph bool
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--dry-run" || a == "-n":
			dry = true
		case a == "--no-graph":
			noGraph = true
		case a == "--as" && i+1 < len(args):
			i++
			name = args[i]
		case strings.HasPrefix(a, "-") || dir != "":
			fail(usage)
		default:
			dir = a
		}
	}
	if dir == "" {
		fail(usage)
	}
	if name == "" {
		// The whole path, because two directories called docs are two sources,
		// and taking them for one would delete the first's documents.
		abs, err := filepath.Abs(dir)
		if err != nil {
			fail("%v", err)
		}
		name = abs
	}
	cfg := config.Load()
	requireEmbeddings(cfg)
	var ex knowledge.DocumentExtractor
	if !noGraph {
		if ex = buildExtractor(cfg, loadDomain(cfg)); ex == nil {
			fail("set STEWARD_LLM_API_KEY to read the graph out of the docs, or pass --no-graph for text only")
		}
	}
	store, err := openKnowledge(cfg)
	if err != nil {
		fail("open knowledge: %v", err)
	}
	defer store.Close()

	prefix := ""
	if dry {
		prefix = "(dry run) "
	}
	st, err := ingest.Sync(context.Background(), store, dir, ingest.SyncOptions{
		Source: name, DryRun: dry, Log: func(line string) { fmt.Println(prefix + line) },
	}, ex)
	if err != nil {
		fail("sync %s: %v", dir, err)
	}
	verb := "synced"
	if dry {
		verb = "would sync"
	}
	fmt.Printf("%s %s: %d added, %d updated, %d removed, %d unchanged\n", verb, cfg.KnowledgeDBPath, st.Added, st.Updated, st.Removed, st.Unchanged)
	if st.Held > 0 {
		fmt.Printf("%d document(s) wait for a review before their graph is written; sync again after it\n", st.Held)
	}
	if st.Failed > 0 {
		store.Close()
		fail("%d document(s) have no up-to-date graph; sync again to finish them", st.Failed)
	}
}

// loadMerges reads the merges `resolve --save` kept.
func loadMerges(path string) ([]knowledge.SpellingGroup, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var groups []knowledge.SpellingGroup
	if err := json.Unmarshal(b, &groups); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return groups, nil
}

// saveMerges adds groups to those already saved. New ones go last: a later
// merge can fold a name that an earlier one folded others into, so they are
// made again in the order they were made.
func saveMerges(path string, saved, groups []knowledge.SpellingGroup) error {
	for _, g := range groups {
		if !slices.ContainsFunc(saved, func(s knowledge.SpellingGroup) bool { return reflect.DeepEqual(s, g) }) {
			saved = append(saved, g)
		}
	}
	b, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}
