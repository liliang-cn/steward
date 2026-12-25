package loganalyze

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSeverity(t *testing.T) {
	for line, want := range map[string]string{
		// The program's own level beats a word in the text.
		`2026-12-22 19:19:24.072 [http-0] WARN  App/Main/ Path '/alert-zopUvznc.js' not found on server.`: "WARN",
		`Dec 22 19:19:24 n1 app[5]: 2026-12-22 19:19:24.072 [http-0] INFO App - retry after failed login`: "WARN",
		`2026-12-22 10:00:00 ERROR App - could not write state`:                                           "ERROR",
		`t=2026-12-22 level=warn msg="request failed"`:                                                    "WARN",
		`{"level":"error","msg":"request timed out"}`:                                                     "ERROR",
		`2026/12/22 10:00:00 [crit] 12#0: open() failed`:                                                  "FATAL",
		`Dec 22 10:00:00 n1 sched[2]:  error: fencing is not configured`:                                  "ERROR",
		`CRITICAL: raid degraded`:                                                                         "FATAL",
		// No level: the text decides.
		`Dec 22 10:00:00 n1 systemd[1]: web.service: Failed with result 'exit-code'.`: "ERROR",
		`GET /alert-zopUvznc.js 200`:                    "",
		`this is a critical section of the manual`:      "ERROR",
		`java.lang.IllegalStateException: not in scope`: "ERROR",
		// A crash is fatal at any level.
		`Dec 22 10:00:00 n1 kernel: blk_update_request: critical medium error, dev sda, sector 5`: "FATAL",
		`Dec 22 10:00:00 n1 kernel: Out of memory: Killed process 7 (app)`:                        "FATAL",
		`2026-12-22 INFO worker panic: runtime error`:                                             "FATAL",
		// A stack frame belongs to the exception above it.
		`Dec 22 10:00:00 n1 app[5]: #011at org.x.Errors$1.mapException(Errors.java:248)`: "",
		"\tat org.x.HttpServerFilter.onHttpHeaderError(HttpServerFilter.java:725)":       "",
	} {
		if got, _, _ := classify(line, nil); got != want {
			t.Errorf("got %q, want %q: %s", got, want, line)
		}
	}
}

func TestOneProblemOnManyHostsIsOneGroupWithItsTrace(t *testing.T) {
	dir := t.TempDir()
	for i, host := range []string{"alpha", "beta", "gamma"} {
		head := fmt.Sprintf("Dec 22 10:00:0%d %s app[%d]: ", i, host, 100+i)
		log := head + "java.lang.IllegalStateException: not in scope\n" +
			head + "#011at org.x.Errors.process(Errors.java:292)\n" +
			head + "Caused by: java.io.IOException: closed\n"
		if err := os.WriteFile(filepath.Join(dir, host+".log"), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rep, err := Analyze(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	g := rep.Groups[0]
	if g.Count != 3 || len(g.Files) != 3 || len(g.Sample.Context) != 2 {
		t.Fatalf("count=%d files=%d context=%d, want 3, 3, 2", g.Count, len(g.Files), len(g.Sample.Context))
	}
}

func TestAProductFaultOutranksGenericNoise(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		b.WriteString("Dec 22 10:00:00 n1 app[1]: java.lang.IllegalStateException: not in scope\n")
		b.WriteString("Dec 22 10:00:00 n1 app[1]: #011at org.x.Errors.process(Errors.java:292)\n")
	}
	b.WriteString("Dec 22 10:00:01 n1 kernel: store r0: replicas diverged\n")
	rep, err := Analyze(write(t, "syslog", []byte(b.String())), []*regexp.Regexp{regexp.MustCompile(`(store \S+: replicas diverged)`)})
	if err != nil {
		t.Fatal(err)
	}
	if got := rep.Groups[0].Sample.Message; got != "store r0: replicas diverged" {
		t.Fatalf("top problem is %q", got)
	}
}
