package knowledge

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/liliang-cn/steward/internal/cmdcheck"
)

// CommandChecker checks commands against every program whose help ingest-cli read
// into this base or one attached to it. A program imported before its subcommands
// were recorded is left out until its help is ingested again.
func (s *Store) CommandChecker(ctx context.Context) (*cmdcheck.Checker, error) {
	c := &cmdcheck.Checker{Trees: map[string]*cmdcheck.Tree{}, Documented: func(parts ...string) bool {
		return s.documented(ctx, parts)
	}}
	for _, b := range append([]*Store{s}, s.shared...) {
		if err := b.commandTrees(ctx, c.Trees); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (s *Store) commandTrees(ctx context.Context, into map[string]*cmdcheck.Tree) error {
	// By the program they were imported for, not by type: a domain that declares a
	// CLI_Command of its own has them stored under its spelling.
	rows, err := s.db.SQL().QueryContext(ctx, `SELECT properties FROM graph_nodes WHERE json_extract(properties, '$.cli') <> ''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type program struct {
		cmds  map[string]*cmdcheck.Command
		ready bool
	}
	programs := map[string]*program{}
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var props map[string]any
		if json.Unmarshal([]byte(raw), &props) != nil {
			continue
		}
		prop := func(k string) string { v, _ := props[k].(string); return v }
		bin, name := prop("cli"), prop("command")
		if bin == "" || name == "" {
			continue
		}
		p := programs[bin]
		if p == nil {
			p = &program{cmds: map[string]*cmdcheck.Command{}}
			programs[bin] = p
		}
		c := p.cmds[name]
		if c == nil {
			c = &cmdcheck.Command{Path: strings.Fields(name)[1:]}
			p.cmds[name] = c
		}
		switch {
		case prop("flag") != "":
			names := splitNames(prop("aliases"))
			for _, v := range []string{prop("short"), prop("long")} {
				if v != "" {
					names = append(names, v)
				}
			}
			c.Flags = append(c.Flags, cmdcheck.Flag{Names: names, Value: prop("value")})
		case prop("argument") != "":
			i, err := strconv.Atoi(prop("position"))
			if err != nil || i > 100 {
				continue // imported before the order was recorded
			}
			for len(c.Args) <= i {
				c.Args = append(c.Args, "")
			}
			c.Args[i] = prop("argument")
		default:
			c.Usage, c.Subcommands, c.Aliases = prop("usage"), splitNames(prop("subcommands")), splitNames(prop("aliases"))
			if len(c.Path) == 0 && len(c.Subcommands) > 0 {
				p.ready = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for bin, p := range programs {
		if !p.ready {
			continue
		}
		cmds := make([]cmdcheck.Command, 0, len(p.cmds))
		for _, c := range p.cmds {
			cmds = append(cmds, *c)
		}
		into[bin] = cmdcheck.NewTree(bin, cmds)
	}
	return nil
}

func splitNames(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// documented reports whether one stored passage holds all of parts as whole words,
// with their case: "LINK status pages" is not the command "link status", and
// neither is "link status-all".
func (s *Store) documented(ctx context.Context, parts []string) bool {
	where := make([]string, len(parts))
	args := make([]any, len(parts))
	words := make([]*regexp.Regexp, len(parts))
	for i, p := range parts {
		where[i], args[i] = "instr(content, ?) > 0", p
		words[i] = regexp.MustCompile(`(?:^|[^\w-])` + regexp.QuoteMeta(p) + `(?:$|[^\w-])`)
	}
	for _, b := range append([]*Store{s}, s.shared...) {
		if b.holds(ctx, "SELECT content FROM embeddings WHERE "+strings.Join(where, " AND "), args, words) {
			return true
		}
	}
	return false
}

func (s *Store) holds(ctx context.Context, query string, args []any, words []*regexp.Regexp) bool {
	rows, err := s.db.SQL().QueryContext(ctx, query, args...)
	if err != nil {
		return false
	}
	defer rows.Close()
next:
	for rows.Next() {
		var content string
		if rows.Scan(&content) != nil {
			return false
		}
		for _, w := range words {
			if !w.MatchString(content) {
				continue next
			}
		}
		return true
	}
	return false
}
