// Package cmdcheck finds commands in an answer that the program's own help does
// not have: a subcommand or option the model made up, or an option that takes
// several values written where it swallows the names after it.
//
// It only knows programs whose help was ingested, and it reports only what it is
// sure of. A line it cannot read is left alone: a false alarm on a correct command
// teaches people to ignore the real ones.
package cmdcheck

import (
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// Flag is one option of a command.
type Flag struct {
	Names []string // every spelling
	Value string   // placeholder, empty for a switch
}

func (f Flag) many() bool { return strings.Contains(f.Value, "...") }

// Command is one command of a program.
type Command struct {
	Path        []string // below the program; empty for the program itself
	Usage       string
	Subcommands []string // as the help lists them
	Aliases     []string // other names of this command
	Flags       []Flag
	Args        []string // positional arguments, in order
}

// Tree is one program.
type Tree struct {
	bin   string
	nodes map[string]*Command
}

// NewTree builds the tree of a program from its commands.
func NewTree(bin string, cmds []Command) *Tree {
	t := &Tree{bin: bin, nodes: make(map[string]*Command, len(cmds))}
	for i := range cmds {
		t.nodes[strings.Join(cmds[i].Path, " ")] = &cmds[i]
	}
	return t
}

// Checker checks text against a set of programs.
type Checker struct {
	Trees map[string]*Tree
	// Documented reports whether one passage of the documents holds all of these
	// strings. A command the help leaves out but a manual spells out exists.
	Documented func(parts ...string) bool
}

// Problem is one command that will not run as written.
type Problem struct {
	Command string // as written
	Reason  string
	Hint    string // what the help has instead
}

func (p Problem) String() string {
	s := "`" + p.Command + "`: " + p.Reason
	if p.Hint != "" {
		s += " (" + p.Hint + ")"
	}
	return s
}

var (
	fenceRe  = regexp.MustCompile("(?s)```[^\\n`]*\\n(.*?)```")
	inlineRe = regexp.MustCompile("`([^`\\n]+)`")
	promptRe = regexp.MustCompile(`^(?:[\w.@:~/-]*[$#>]|\$)\s+`)
	assignRe = regexp.MustCompile(`^[A-Za-z_]\w*=`)
)

// Check returns the problems in the code blocks and inline code of text, each
// command once.
func (c *Checker) Check(text string) []Problem {
	if c == nil || len(c.Trees) == 0 {
		return nil
	}
	var out []Problem
	seen := map[string]bool{}
	add := func(line string) {
		for _, p := range c.checkLine(line) {
			if !seen[p.Command] {
				seen[p.Command] = true
				out = append(out, p)
			}
		}
	}
	for _, m := range fenceRe.FindAllStringSubmatch(text, -1) {
		block := strings.ReplaceAll(m[1], "\\\n", " ")
		for _, line := range strings.Split(block, "\n") {
			add(line)
		}
	}
	for _, m := range inlineRe.FindAllStringSubmatch(fenceRe.ReplaceAllString(text, ""), -1) {
		add(m[1])
	}
	return out
}

func (c *Checker) checkLine(line string) []Problem {
	line = strings.TrimSpace(line)
	prompt := promptRe.FindString(line)
	line = line[len(prompt):]
	var out []Problem
	for _, words := range split(line) {
		words = dropPrefix(words)
		if len(words) < 2 {
			continue
		}
		t := c.Trees[path.Base(words[0])]
		if t == nil {
			continue
		}
		p := c.checkCommand(t, words)
		// "# pool keeps this" is a comment as often as "# pool node list"
		// is a root prompt.
		if p != nil && !(strings.HasPrefix(prompt, "#") && t.child("", words[1]) == nil) {
			out = append(out, *p)
		}
	}
	return out
}

func (c *Checker) checkCommand(t *Tree, words []string) *Problem {
	written := strings.Join(words, " ")
	at := "" // path so far
	cmd := t.nodes[at]
	if cmd == nil {
		return nil
	}
	documented := func(parts ...string) bool { return c.Documented != nil && c.Documented(parts...) }
	name := func() string { return strings.TrimSpace(t.bin + " " + at) }

	positional := 0
	var greedy string // the option that took the rest of the line
	greedyValues := 0
	for i := 1; i < len(words); i++ {
		w := words[i]
		if placeholder(w) || w == "--" {
			return nil // not a complete command line
		}
		if len(w) > 1 && w[0] == '-' {
			flag, value, hasValue := strings.Cut(w, "=")
			f, known := t.flag(at, flag)
			if !known {
				if strings.Contains(cmd.Usage, flag) || documented(name(), flag) {
					return nil // real, but how it takes its value is unknown
				}
				return &Problem{Command: written, Reason: fmt.Sprintf("`%s` has no option `%s`", name(), flag),
					Hint: "its options: " + list(t.flagNames(at))}
			}
			_ = value
			greedy, greedyValues = "", 0
			if f.Value == "" || hasValue || strings.HasPrefix(f.Value, "[=") {
				continue
			}
			for i+1 < len(words) && !strings.HasPrefix(words[i+1], "-") {
				if placeholder(words[i+1]) && strings.HasPrefix(words[i+1], "[") {
					return nil
				}
				i++
				if !f.many() {
					break
				}
				greedy = flag
				greedyValues++
			}
			continue
		}
		if len(cmd.Subcommands) > 0 && len(cmd.Args) == 0 {
			next := t.child(at, w)
			if next == nil {
				if i+1 < len(words) {
					// "error reports" for error-reports: a manual with the same slip
					// in it does not make it a command.
					if s := joined(cmd.Subcommands, w+"-"+words[i+1]); s != "" {
						return &Problem{Command: written, Reason: fmt.Sprintf("`%s` has no command `%s`", name(), w),
							Hint: "write " + s + " as one word"}
					}
				}
				if strings.ContainsAny(w, "/|,") || t.listed(cmd, w) || documented(name()+" "+w) {
					return nil
				}
				return &Problem{Command: written, Reason: fmt.Sprintf("`%s` has no command `%s`", name(), w),
					Hint: "it has: " + list(cmd.Subcommands)}
			}
			cmd, at = next, strings.Join(next.Path, " ")
			continue
		}
		positional++
	}
	if need := cmd.required(); greedy != "" && greedyValues > 1 && positional < len(need) {
		return &Problem{Command: written,
			Reason: fmt.Sprintf("`%s` takes several values, so it also takes the words meant as %s", greedy, strings.Join(need[positional:], ", ")),
			Hint:   "write " + strings.Join(cmd.upTo(need[len(need)-1]), " ") + " before " + greedy}
	}
	return nil
}

// child is the command w names below the command at path at.
func (t *Tree) child(at, w string) *Command {
	if n := t.nodes[strings.TrimSpace(at+" "+w)]; n != nil {
		return n
	}
	depth := len(strings.Fields(at)) + 1
	for _, n := range t.nodes {
		if len(n.Path) == depth && strings.Join(n.Path[:depth-1], " ") == at {
			for _, a := range n.Aliases {
				if a == w {
					return n
				}
			}
		}
	}
	return nil
}

// joined is the subcommand that is w, give or take a plural s.
func joined(subs []string, w string) string {
	for _, s := range subs {
		if strings.TrimSuffix(s, "s") == strings.TrimSuffix(w, "s") {
			return s
		}
	}
	return ""
}

func (t *Tree) listed(c *Command, w string) bool {
	if w == "help" || w == "completion" {
		return true
	}
	for _, s := range c.Subcommands {
		if s == w {
			return true
		}
	}
	return false
}

// flag finds an option of the command at path at, or of one above it. A unique
// beginning of a long option counts, as getopt and argparse accept it.
func (t *Tree) flag(at, name string) (Flag, bool) {
	switch name {
	case "-h", "--help", "--version", "-V":
		return Flag{}, true
	}
	fields := strings.Fields(at)
	for n := len(fields); n >= 0; n-- {
		c := t.nodes[strings.Join(fields[:n], " ")]
		if c == nil {
			continue
		}
		var begins []Flag
		for _, f := range c.Flags {
			for _, s := range f.Names {
				if s == name {
					return f, true
				}
				if len(name) > 3 && strings.HasPrefix(name, "--") && strings.HasPrefix(s, name) {
					begins = append(begins, f)
				}
			}
		}
		if len(begins) == 1 {
			return begins[0], true
		}
		if len(name) > 2 && name[1] != '-' { // -n5, or several switches in one
			for _, f := range c.Flags {
				for _, s := range f.Names {
					if s == name[:2] {
						return Flag{}, true
					}
				}
			}
		}
	}
	return Flag{}, false
}

func (t *Tree) flagNames(at string) []string {
	var out []string
	if c := t.nodes[at]; c != nil {
		for _, f := range c.Flags {
			if len(f.Names) > 0 {
				out = append(out, f.Names[len(f.Names)-1])
			}
		}
	}
	return out
}

// required is the positional arguments the usage line does not put in brackets.
func (c *Command) required() []string {
	var out []string
	for _, a := range c.Args {
		if !strings.Contains(c.Usage, "["+a+"]") && !strings.Contains(c.Usage, "["+a+" ") {
			out = append(out, a)
		}
	}
	return out
}

// upTo is the arguments up to and including the one called last.
func (c *Command) upTo(last string) []string {
	for i, a := range c.Args {
		if a == last {
			return c.Args[:i+1]
		}
	}
	return c.Args
}

func list(names []string) string {
	names = append([]string(nil), names...)
	sort.Strings(names)
	const most = 40
	if len(names) > most {
		return strings.Join(names[:most], ", ") + ", …"
	}
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

func placeholder(w string) bool {
	return strings.ContainsAny(w[:1], "<[{$(…*") || strings.Contains(w, "...") || strings.Contains(w, "…")
}

// dropPrefix removes what may stand before a command: sudo, assignments, time.
func dropPrefix(words []string) []string {
	for len(words) > 0 {
		switch w := words[0]; {
		case w == "sudo":
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				words = words[1:]
			}
		case w == "time" || w == "nohup" || w == "exec" || assignRe.MatchString(w):
			words = words[1:]
		default:
			return words
		}
	}
	return nil
}

// split cuts a shell line into its commands and those into words. A line with an
// open quote gives nothing.
func split(line string) [][]string {
	var out [][]string
	var words []string
	var b strings.Builder
	var quote rune
	inWord := false
	endWord := func() {
		if inWord {
			words = append(words, b.String())
			b.Reset()
			inWord = false
		}
	}
	endCommand := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			endWord()
		case r == '#' && !inWord:
			endCommand()
			return out
		case (r == '|' || r == ';' || r == '&') && !strings.ContainsAny(b.String(), "{<["):
			endCommand()
		case r == '>' && !strings.Contains(b.String(), "<"):
			// a redirection ends what we can read of this command
			endCommand()
			return out
		default:
			b.WriteRune(r)
			inWord = true
		}
	}
	if quote != 0 {
		return nil
	}
	endCommand()
	return out
}
