package cmdcheck

import (
	"strings"
	"testing"
)

func checker() *Checker {
	t := NewTree("pool", []Command{
		{Subcommands: []string{"node", "error-reports", "console"}, Flags: []Flag{{Names: []string{"-m", "--machine-readable"}}, {Names: []string{"--controllers"}, Value: "LIST"}}},
		{Path: []string{"node"}, Subcommands: []string{"list", "evacuate"}, Aliases: []string{"n"}},
		{Path: []string{"node", "list"}, Aliases: []string{"l"}, Flags: []Flag{{Names: []string{"-n", "--nodes"}, Value: "NODE [NODE ...]"}, {Names: []string{"--show-all"}}}},
		{Path: []string{"node", "evacuate"}, Usage: "pool node evacuate [--avoid NODE [NODE ...]] node_name [note]", Args: []string{"node_name", "note"},
			Flags: []Flag{{Names: []string{"--avoid"}, Value: "NODE [NODE ...]"}, {Names: []string{"--wait"}, Value: "SECONDS"}}},
		{Path: []string{"error-reports"}, Subcommands: []string{"list"}, Aliases: []string{"err"}},
		{Path: []string{"error-reports", "list"}},
	})
	return &Checker{Trees: map[string]*Tree{"pool": t}, Documented: func(p ...string) bool {
		return strings.Join(p, "|") == "pool hidden" || strings.Join(p, "|") == "pool node list|--old"
	}}
}

func TestRealCommandsPass(t *testing.T) {
	for _, s := range []string{
		"pool node list", "pool n l", "sudo -n /usr/bin/pool -m node list --nodes a b", "pool --controllers a,b node list",
		"pool node evacuate alpha --avoid bravo charlie", "pool node evacuate --avoid bravo --wait 5 alpha",
		"pool node evacuate --avoid bravo", // incomplete perhaps, but not provably swallowed
		"pool node <command>", "pool node list --nodes <node>", "pool ... list", "pool node list/evacuate",
		"pool node list | grep 'made up'; echo done", "pool node list --show", "pool node list -na",
		"pool hidden thing", "pool node list --old x", "pool console", "pool help", "pool node evacuate --help",
		"X=1 pool err list 2>/dev/null # pool wrong", "other made up", "pool: error: invalid", "pool",
		"$ pool node list", "# pool keeps a list", "pool node list \"open quote",
	} {
		if p := checker().Check("```bash\n" + s + "\n```"); len(p) != 0 {
			t.Errorf("%q: %v", s, p)
		}
	}
}

func TestMadeUpCommandsAreFound(t *testing.T) {
	for s, want := range map[string]string{
		"pool error reports":                           "has no command `error` (write error-reports as one word)",
		"pool errors":                                  "has no command `errors` (it has: console, error-reports, node)",
		"pool node remove a":                           "`pool node` has no command `remove`",
		"root@a:~# pool node list --colour":            "has no option `--colour`",
		"# pool node remove a":                         "has no command `remove`",
		"pool node list && pool n destroy":             "has no command `destroy`",
		"pool node evacuate \\\n  --avoid bravo alpha": "write node_name before --avoid",
	} {
		p := checker().Check("Run:\n```\n" + s + "\n```\n")
		if len(p) != 1 || !strings.Contains(p[0].String(), want) {
			t.Errorf("%q: %v, want %q", s, p, want)
		}
	}
	if p := checker().Check("Use `pool error reports`, then `pool error reports`. The pool made up its mind."); len(p) != 1 {
		t.Errorf("inline: %v", p)
	}
	if p := (&Checker{}).Check("`pool error reports`"); p != nil {
		t.Errorf("no programs known: %v", p)
	}
}
