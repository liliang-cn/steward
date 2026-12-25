package loganalyze

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRestorerAcrossPieces(t *testing.T) {
	a := newAliases()
	a.learn([]string{"host=alice"}, []*regexp.Regexp{regexp.MustCompile(`host=(\w+)`)})
	text := a.Hide("alice at 10.1.2.3 is an anonymous an-on anon- box, alice")
	if strings.Contains(text, "alice") || strings.Contains(text, "10.1") {
		t.Fatalf("not hidden: %s", text)
	}
	want := a.Restore(text)
	for size := 1; size < len(text); size++ {
		r, got := a.Restorer(), ""
		for i := 0; i < len(text); i += size {
			got += r.Add(text[i:min(i+size, len(text))])
		}
		if got += r.Flush(); got != want {
			t.Fatalf("pieces of %d: %q, want %q", size, got, want)
		}
	}
}

func TestForChat(t *testing.T) {
	hosts := []*regexp.Regexp{regexp.MustCompile(`on (\w+) \{`)}
	secrets := []*regexp.Regexp{regexp.MustCompile(`shared-secret "([^"]+)"`)}
	chat := func(a *Aliases, name, content string) string {
		p := filepath.Join(t.TempDir(), "upload")
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := Analyze(p, nil, secrets...)
		if err != nil {
			t.Fatal(err)
		}
		return rep.ForChat(a, name, p, hosts, secrets)
	}
	a := NewChatAliases()
	got := chat(a, "r0.res", "on alice {\n address 10.0.0.1:7000;\n}\nshared-secret \"hunter22\";\n"+
		"-----BEGIN RSA PRIVATE KEY-----\nMIIBdeadbeef\n-----END RSA PRIVATE KEY-----\nafter\n")
	for _, secret := range []string{"alice", "10.0.0.1", "hunter22", "MIIB"} {
		if strings.Contains(got, secret) {
			t.Errorf("%s was shown: %s", secret, got)
		}
	}
	if !strings.Contains(got, ":7000") || !strings.Contains(got, "after") {
		t.Errorf("the content is missing: %s", got)
	}
	// The same host keeps its placeholder in a later file, and in a question.
	alias := a.Hide("alice")
	if got := chat(a, "b.log", "on bob {\nalice is gone\n"); !strings.Contains(got, alias+" is gone") || strings.Contains(got, "bob") {
		t.Errorf("second file: %s", got)
	}
	// A long log becomes a digest.
	long := chat(a, "big.log", strings.Repeat("all is well\n", 10_000)+"ERROR: disk on fire\n")
	if len(long) > 5_000 || !strings.Contains(long, "disk on fire") {
		t.Errorf("digest: %d bytes %.300s", len(long), long)
	}
	if NewChatAliases().Hide("10.0.0.1") == a.Hide("10.0.0.1") {
		t.Error("two chats share a placeholder")
	}
}
