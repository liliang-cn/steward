package ingest

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/liliang-cn/steward/internal/apigraph"
	"github.com/liliang-cn/steward/internal/cligraph"
	"github.com/liliang-cn/steward/internal/knowledge"
)

// CLIOptions says how to read a command line's help and what to link it to.
type CLIOptions struct {
	// Args come before the subcommands on every call.
	Args []string
	// Help returns one command's help, by its path below the binary: for a
	// program that is not installed here, whose help was saved. Nil runs the
	// binary with --help.
	Help func(ctx context.Context, path []string) (string, error)
	// Repo is an imported code graph whose functions the commands are linked
	// to; CodePath is where that code is when it is not named for the binary.
	Repo, CodePath string
}

// CLIStats is what reading a command line did.
type CLIStats struct {
	DocumentID                    string
	PurgedChunks, PurgedNodes     int
	Commands, Flags, Args, Linked int
	Unlinked                      []string // commands no function was found for
	Failed                        []string // subcommands that gave no help
}

// CLI puts a command line's help into the base, as a reference and as a graph
// (command, flag, argument, subcommand), replacing what an earlier run put in.
// It asks no model anything.
func CLI(ctx context.Context, store *knowledge.Store, bin string, o CLIOptions) (CLIStats, error) {
	name := filepath.Base(bin)
	st := CLIStats{DocumentID: name + "-help"}
	help := o.Help
	if help == nil {
		help = func(ctx context.Context, path []string) (string, error) {
			return runHelp(ctx, bin, append(append([]string(nil), o.Args...), path...))
		}
	}
	pages, doc, walked, err := helpPages(ctx, name, help)
	if err != nil {
		return st, fmt.Errorf("walk %s --help: %w", bin, err)
	}
	st.Failed = walked.Failed

	// Purge first: re-running after a CLI change must replace the reference,
	// not leave the old flags alongside the new ones for retrieval to pick from.
	if st.PurgedChunks, st.PurgedNodes, err = store.PurgeSource(ctx, st.DocumentID, false); err != nil {
		return st, fmt.Errorf("purge previous %s: %w", st.DocumentID, err)
	}
	// IngestSemantic rather than IngestDoc: the latter delegates chunking to
	// cortexdb, which merges several help pages into one ~2800-character chunk.
	// A chunk holding four commands dilutes each one's terms to a quarter of the
	// text, and the reference then loses every ranking to the code graph's short,
	// dense node summaries — measured on a live store, "创建 NFS 网关的命令行参数"
	// stopped retrieving it at all. One command per chunk is the shape that
	// answers a question about one command.
	//
	// No extractor: a help page is syntax, and entities pulled out of flag lists
	// are not worth an LLM call apiece.
	if err := store.IngestSemantic(ctx, st.DocumentID, name+" command reference", doc, nil); err != nil {
		return st, fmt.Errorf("ingest %s: %w", st.DocumentID, err)
	}

	// The same pages as a graph, filed under the same document so the purge
	// above replaces both.
	cmds := make([]cligraph.Command, 0, len(pages))
	for _, p := range pages {
		cmds = append(cmds, cligraph.Parse(cligraph.Page{Path: p.Path, Help: p.Help}))
	}
	plan := cligraph.Build(name, cmds)
	plan.CodePath = o.CodePath
	if o.Repo != "" {
		fns, err := store.CodeFunctions(ctx, o.Repo)
		if err != nil {
			return st, fmt.Errorf("read code graph %s: %w", o.Repo, err)
		}
		syms := make([]cligraph.CodeSymbol, 0, len(fns))
		for _, f := range fns {
			syms = append(syms, cligraph.CodeSymbol{ID: f.ID, Name: f.Name, FilePath: f.FilePath, Summary: f.Summary, Calls: f.Calls, CallIDs: f.CallIDs})
		}
		st.Unlinked = plan.Link(syms)
	}
	g, err := cligraph.Import(ctx, store, plan)
	if err != nil {
		return st, fmt.Errorf("import %s command graph: %w", name, err)
	}
	st.Commands, st.Flags, st.Args, st.Linked = g.Commands, g.Flags, g.Args, g.Links
	return st, nil
}

// APIOptions says what an API's operations are linked to.
type APIOptions struct {
	Name string // of the API; empty takes the file's
	// Repo is an imported code graph whose server functions the operations are
	// linked to; CodePath is where to look, comma-separated, narrowest first.
	Repo, CodePath string
	// CLI is a command line already in the base, whose commands are linked to
	// the operations spelled with the same words.
	CLI string
}

// APIStats is what reading an API did.
type APIStats struct {
	Name                      string
	PurgedChunks, PurgedNodes int
	Operations, Schemas       int
	LinkedToCode, Commands    int
	Unlinked                  []string // operations no function was found for
	NoCommands                bool     // CLI was named and is not in the base
}

// API puts an OpenAPI 3 or Swagger 2 file into the base as a graph of
// operations and schemas, replacing what an earlier run put in. It asks no
// model anything.
func API(ctx context.Context, store *knowledge.Store, file string, o APIOptions) (APIStats, error) {
	name := o.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		name = strings.TrimSuffix(name, ".swagger")
	}
	st := APIStats{Name: name}
	spec, err := apigraph.Load(file)
	if err != nil {
		return st, fmt.Errorf("read %s: %w", file, err)
	}
	docID := apigraph.DocID(name)
	if st.PurgedChunks, st.PurgedNodes, err = store.PurgeSource(ctx, docID, false); err != nil {
		return st, fmt.Errorf("purge previous %s: %w", docID, err)
	}

	plan := apigraph.Build(name, spec)
	if o.Repo != "" {
		fns, err := store.CodeFunctions(ctx, o.Repo)
		if err != nil {
			return st, fmt.Errorf("read code graph %s: %w", o.Repo, err)
		}
		syms := make([]apigraph.CodeSymbol, 0, len(fns))
		for _, f := range fns {
			syms = append(syms, apigraph.CodeSymbol{ID: f.ID, Name: f.Name, FilePath: f.FilePath, Summary: f.Summary, Calls: f.Calls, CallIDs: f.CallIDs})
		}
		var paths []string
		for _, p := range strings.Split(o.CodePath, ",") {
			if p = strings.TrimSpace(p); p != "" {
				paths = append(paths, p)
			}
		}
		st.Unlinked = plan.LinkCode(syms, paths...)
	}
	if o.CLI != "" {
		cmds, err := store.CLICommands(ctx, o.CLI)
		if err != nil {
			return st, fmt.Errorf("read %s command graph: %w", o.CLI, err)
		}
		st.NoCommands = len(cmds) == 0
		in := make([]apigraph.Command, 0, len(cmds))
		for _, c := range cmds {
			in = append(in, apigraph.Command{ID: c.ID, Name: c.Name, Path: strings.Fields(strings.TrimPrefix(c.Name, o.CLI))})
		}
		plan.LinkCommands(in)
	}
	g, err := apigraph.Import(ctx, store, plan)
	if err != nil {
		return st, fmt.Errorf("import %s: %w", name, err)
	}
	st.Operations, st.Schemas, st.LinkedToCode, st.Commands = g.Operations, g.Schemas, g.Implemented, g.Commands
	return st, nil
}
