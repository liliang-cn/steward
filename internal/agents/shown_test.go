package agents

import (
	"strings"
	"testing"
)

func TestUnshown(t *testing.T) {
	a := strings.Repeat("The link is down on both nodes; check the switch first. ", 5) + "Then connect again."
	reworded := strings.Replace(a, "Then connect", "After that connect", 1)
	for _, c := range []struct {
		streamed, final string
		want            bool
	}{
		{a, a, false}, {"Let me check.\n" + a, a + "\n", false}, {"Let me check.", a, true},
		{a + a, a, true}, {"Let me check." + a + "\n\n" + a, a, true}, {"", a, true}, {a, "", false},
		{reworded + a, a, true}, {"yes, yes", "yes", false},
		{a, "Then connect again.", false}, // the end of a full answer is not all of it
	} {
		if got := Unshown(c.streamed, c.final); got != c.want {
			t.Errorf("Unshown(%q, %q) = %v", c.streamed, c.final, got)
		}
	}
}
