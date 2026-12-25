package loganalyze

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestScrubRemovesSecrets(t *testing.T) {
	extra := []*regexp.Regexp{regexp.MustCompile(`\bcluster-secret\s+([^\s";]+)`)}
	for _, line := range []string{
		`login failed password=S3cr3tValue user=bob`,
		`{"api_key": "S3cr3tValue", "x": 1} error`,
		`net { cluster-secret "S3cr3tValue"; }`,
		`net { cluster-secret S3cr3tValue; }`,
		`failed: mysql --password S3cr3tValue -h db`,
		`cannot reach postgres://app:S3cr3tValue@db/app`,
		`401 Authorization: Bearer S3cr3tValue`,
		`rejected bearer S3cr3tValueS3cr3tValue`,
		`MASTER_PASSPHRASE='S3cr3tValue with spaces' failed`,
	} {
		got := scrub(line, extra)
		if strings.Contains(got, "S3cr3t") || !strings.Contains(got, redacted) {
			t.Errorf("%q -> %q", line, got)
		}
	}
	for _, line := range []string{
		"TokenExpiredException: signature is too old",
		"Authentication of peer failed, trying again.",
		"the passphrase was not entered",
	} {
		if got := scrub(line, extra); got != line {
			t.Errorf("message damaged: %q -> %q", line, got)
		}
	}
}

func TestSecretsNeverEnterAReport(t *testing.T) {
	p := write(t, "app.log", []byte("ERROR: auth failed password=S3cr3tValue\n  at retry password=S3cr3tValue\n"))
	// The domain pattern keeps only what follows the key.
	rep, err := Analyze(p, []*regexp.Regexp{regexp.MustCompile(`password=(\S+)`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range rep.Groups {
		all := g.Signature + g.Sample.Message + strings.Join(g.Sample.Context, "") + g.Sample.raw
		if strings.Contains(strings.ToLower(all), "s3cr3t") {
			t.Errorf("secret kept: %+v", g)
		}
	}
	if len(rep.Groups) == 0 {
		t.Fatal("no findings")
	}
}

func TestForModelHidesNamesAndRestoresThem(t *testing.T) {
	log := strings.Join([]string{
		"Dec 22 10:00:00 alice kernel: connect to 10.1.2.3:7000 failed",
		"Dec 22 10:00:01 alice kernel: link to fd00::12 failed, mac aa:bb:cc:dd:ee:ff",
		"ERROR java.net.ConnectException at std::foo on db1.example.com for ops@example.com",
		"ERROR alice-vg on alice, module 9.2.11, time 10:05:33, localhost 127.0.0.1, backup@home.target",
	}, "\n")
	rep, err := Analyze(write(t, "syslog", []byte(log)), nil)
	if err != nil {
		t.Fatal(err)
	}
	brief, al := rep.ForModel(10, nil)
	for _, real := range []string{"alice", "10.1.2.3", "fd00::12", "aa:bb:cc", "example.com"} {
		if strings.Contains(brief, real) {
			t.Errorf("%q reached the model:\n%s", real, brief)
		}
	}
	for _, kept := range []string{"java.net.ConnectException", "std::foo", "9.2.11", "10:05:33", "127.0.0.1", ":7000", "backup@home.target"} {
		if !strings.Contains(brief, kept) {
			t.Errorf("%q was lost:\n%s", kept, brief)
		}
	}
	back := al.Restore(brief)
	for _, real := range []string{"alice", "10.1.2.3:7000", "fd00::12", "db1.example.com", "ops@example.com"} {
		if !strings.Contains(back, real) {
			t.Errorf("%q not restored", real)
		}
	}
	if got := al.Restore("anon-host-99"); got != "anon-host-99" {
		t.Errorf("unknown placeholder changed to %q", got)
	}
}

func TestCompressedLogsInsideABundleAreRead(t *testing.T) {
	bundle := t.TempDir()
	put := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(bundle, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	good := compressed(t, "gz", []byte(logLine))
	put("kern.log.1.gz", good)
	put("messages.xz", compressed(t, "xz", []byte("ERROR: second problem\n")))
	put("broken.log.gz", good[:len(good)-12])
	put("nested.tar.gz", compressed(t, "gz", tarOf(t, "x", logLine)))
	put("core.gz", compressed(t, "gz", []byte("ERROR\x00\x01")))
	rep, err := Analyze(bundle, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.FilesScanned != 2 || rep.FilesSkipped != 3 || len(rep.Groups) != 2 {
		t.Fatalf("scanned %d, skipped %d, %d problems; want 2, 3, 2", rep.FilesScanned, rep.FilesSkipped, len(rep.Groups))
	}
}
