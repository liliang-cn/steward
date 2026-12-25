package loganalyze

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

const logLine = "ERROR: replication link failed\n"

func tarOf(t *testing.T, name, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	if err := w.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, body); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func compressed(t *testing.T, kind string, data []byte) []byte {
	t.Helper()
	var b bytes.Buffer
	var w io.WriteCloser
	switch kind {
	case "gz":
		w = gzip.NewWriter(&b)
	case "xz":
		x, err := xz.NewWriter(&b)
		if err != nil {
			t.Fatal(err)
		}
		w = x
	default:
		return data
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func write(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestArchivesAreUnpacked(t *testing.T) {
	tarball := tarOf(t, "sos/messages", logLine)
	for name, data := range map[string][]byte{
		"a.tar":         tarball,
		"a.tar.gz":      compressed(t, "gz", tarball),
		"a.tgz":         compressed(t, "gz", tarball),
		"a.tar.xz":      compressed(t, "xz", tarball),
		"A.TAR.XZ":      compressed(t, "xz", tarball),
		"a.txz":         compressed(t, "xz", tarball),
		"messages.1.gz": compressed(t, "gz", []byte(logLine)),
		"messages.1.xz": compressed(t, "xz", []byte(logLine)),
	} {
		t.Run(name, func(t *testing.T) {
			root, cleanup, err := Resolve(write(t, name, data))
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			rep, err := Analyze(root, nil)
			if err != nil {
				t.Fatal(err)
			}
			if rep.FilesScanned != 1 || rep.Findings != 1 {
				t.Fatalf("scanned %d files with %d findings, want 1 and 1", rep.FilesScanned, rep.Findings)
			}
		})
	}
}

func TestBrokenOrUnsafeXZIsAnError(t *testing.T) {
	good := compressed(t, "xz", tarOf(t, "messages", logLine))
	for name, data := range map[string][]byte{
		"not xz":    []byte("plain text"),
		"truncated": good[:len(good)/2],
		"traversal": compressed(t, "xz", tarOf(t, "../escape", logLine)),
	} {
		_, cleanup, err := Resolve(write(t, "a.tar.xz", data))
		cleanup()
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestNothingReadableIsNotReportedAsClean(t *testing.T) {
	rep, err := Analyze(write(t, "sos.7z", []byte("7z\x00\x00")), nil)
	if err != nil {
		t.Fatal(err)
	}
	if out := rep.Render(5); strings.Contains(out, "No errors") || !strings.Contains(out, "Nothing was checked") {
		t.Fatalf("unread input reported as clean:\n%s", out)
	}
}
