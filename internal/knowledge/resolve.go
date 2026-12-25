package knowledge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/liliang-cn/cortexdb/v2/pkg/cortexdb"
	"github.com/liliang-cn/cortexdb/v2/pkg/graphflow"
)

// Closing a split concept, which reporting one cannot do.
//
// Entity ids keep separators, so "DRBDResource" and "DRBD resource" are two
// nodes for one thing and each document's edges attach to whichever spelling it
// used. A walk pools the spellings so answers stop depending on how the caller
// typed the name, but the graph still holds two entities: expansion counts them
// separately, the neighbour quota gives each its own slot, and the split
// survives every re-query. Merging is what actually ends it.
//
// The merge is cortexdb's — it groups by the same case-and-separator key a
// pooled walk uses, repoints edges onto the survivor, and records the losing
// spelling as an alias so a caller who knew that name still resolves. What it
// cannot know is which nodes are ours: it reads a node's content as the name,
// and the code graph in the same store leaves every symbol's bare name there,
// so seven packages' main.go share one key. Passing the domain's declared types
// is what keeps the merge to the vocabulary that has spellings at all.

// SpellingGroup is one concept and the spellings folded into it.
type SpellingGroup struct {
	Canonical string   `json:"canonical"`
	Aliases   []string `json:"aliases"`
}

// SpellingReport is what a resolution did, or would do.
type SpellingReport struct {
	// Merged counts the nodes removed, not the concepts affected: three
	// spellings of one name is one group and two merges.
	Merged int             `json:"merged"`
	Groups []SpellingGroup `json:"groups"`
	DryRun bool            `json:"dry_run,omitempty"`
}

// ResolveSpellings merges entities that are one concept spelled several ways.
//
// dryRun reports the merges without making them, which is the right default for
// an operator: deleting a node is not reversible, and the list is short enough
// to read.
func (s *Store) ResolveSpellings(ctx context.Context, dryRun bool) (*SpellingReport, error) {
	if len(s.entityTypes) == 0 {
		// With no declared vocabulary every entity node is the code graph's,
		// where a shared name means two files rather than two spellings.
		return &SpellingReport{DryRun: dryRun}, nil
	}
	rep, err := graphflow.ResolveEntities(ctx, s.db, graphflow.ResolveOptions{
		DryRun:    dryRun,
		NodeTypes: s.entityTypes,
	})
	if err != nil {
		return nil, fmt.Errorf("resolve spellings: %w", err)
	}
	if !dryRun {
		s.BumpGeneration()
	}
	out := &SpellingReport{Merged: rep.EntitiesMerged, DryRun: dryRun}
	for _, g := range rep.Groups {
		out.Groups = append(out.Groups, SpellingGroup{Canonical: g.Canonical, Aliases: g.Aliases})
	}
	return out, nil
}

// ApplyMerges makes merges a person approved on an earlier build of the base,
// and returns what it did and the groups it left alone, with the reason.
//
// Spellings that are not in this base are passed over. If the canonical one is
// missing, the first that is there takes its place. Entities whose types differ
// are not merged: one name for two things is what a type tells apart.
func (s *Store) ApplyMerges(ctx context.Context, groups []SpellingGroup, dryRun bool) (*SpellingReport, []string, error) {
	out := &SpellingReport{DryRun: dryRun}
	var skipped []string
	for _, g := range groups {
		var names []string
		seen := map[string]bool{}
		nodeType, mixed := "", ""
		for _, name := range append([]string{g.Canonical}, g.Aliases...) {
			id := cortexdb.EntityNodeID(name)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			var typ string
			err := s.db.SQL().QueryRowContext(ctx, `SELECT COALESCE(node_type,'') FROM graph_nodes WHERE id = ?`, id).Scan(&typ)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, nil, fmt.Errorf("look up %q: %w", name, err)
			}
			if len(names) == 0 {
				nodeType = typ
			} else if typ != nodeType {
				mixed = fmt.Sprintf("%s is a %s and %s is a %s", names[0], nodeType, name, typ)
			}
			names = append(names, name)
		}
		if mixed != "" {
			skipped = append(skipped, mixed)
			continue
		}
		if len(names) < 2 {
			continue
		}
		if !dryRun {
			if _, err := s.tb.MergeEntities(ctx, cortexdb.ToolMergeEntitiesRequest{Canonical: names[0], Aliases: names[1:]}); err != nil {
				return nil, nil, fmt.Errorf("merge into %q: %w", names[0], err)
			}
		}
		out.Merged += len(names) - 1
		out.Groups = append(out.Groups, SpellingGroup{Canonical: names[0], Aliases: names[1:]})
	}
	if !dryRun && out.Merged > 0 {
		s.BumpGeneration()
	}
	return out, skipped, nil
}

// RetypeEntity changes the type of the entity called name from one to another,
// and reports whether there was one.
func (s *Store) RetypeEntity(ctx context.Context, name, from, to string) (bool, error) {
	res, err := s.db.SQL().ExecContext(ctx,
		`UPDATE graph_nodes SET node_type = ? WHERE content = ? AND node_type = ?`, to, name, from)
	if err != nil {
		return false, fmt.Errorf("retype %q: %w", name, err)
	}
	n, err := res.RowsAffected()
	if n > 0 {
		s.BumpGeneration()
	}
	return n > 0, err
}
