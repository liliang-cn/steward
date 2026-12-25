package loganalyze

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func setLimits(t *testing.T, l limits) {
	old := unpackLimits
	unpackLimits = l
	t.Cleanup(func() { unpackLimits = old })
}

type entry struct {
	name string
	size int64
	r    io.Reader
}

func text(name, s string) entry { return entry{name, int64(len(s)), strings.NewReader(s)} }

func writeArchive(t *testing.T, name string, entries ...entry) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if strings.HasSuffix(name, ".zip") {
		w := zip.NewWriter(f)
		for _, e := range entries {
			m, _ := w.Create(e.name)
			if _, err := io.CopyN(m, e.r, e.size); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return path
	}
	gz := gzip.NewWriter(f)
	if !strings.HasSuffix(name, ".tar.gz") {
		if _, err := io.CopyN(gz, entries[0].r, entries[0].size); err != nil {
			t.Fatal(err)
		}
		gz.Close()
		return path
	}
	w := tar.NewWriter(gz)
	for _, e := range entries {
		if err := w.WriteHeader(&tar.Header{Name: e.name, Size: e.size, Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := io.CopyN(w, e.r, e.size); err != nil {
			t.Fatal(err)
		}
	}
	w.Close()
	gz.Close()
	return path
}

func TestALargeFileInABundleIsSkippedNotStored(t *testing.T) {
	setLimits(t, limits{written: 1000, read: 1 << 30, files: 10})
	for _, name := range []string{"b.tar.gz", "b.zip"} {
		path := writeArchive(t, name, entry{"core.log", maxFileBytes + 5, zeros{}},
			entry{"state.db", 5000, zeros{}}, text("app.log", "ERROR: the disk failed\n"))
		root, cleanup, err := Resolve(path)
		if err != nil {
			// core.log is over what may be written, but it is not a log to write.
			t.Fatalf("%s: %v", name, err)
		}
		rep, err := Analyze(root, nil)
		if err != nil || rep.FilesTotal != 3 || rep.FilesSkipped != 2 || rep.Findings != 1 {
			t.Errorf("%s: %+v, %v", name, rep, err)
		}
		if st, err := os.Stat(filepath.Join(root, "state.db")); err != nil || st.Size() != 0 {
			t.Errorf("%s: the database was stored", name)
		}
		cleanup()
	}
}

func TestAnArchiveBombIsRefused(t *testing.T) {
	tmp := t.TempDir()
	logs := make([]entry, 20)
	for i := range logs {
		logs[i] = text("d/"+strconv.Itoa(i)+".log", strings.Repeat("ERROR x\n", 100))
	}
	for name, c := range map[string]struct {
		l       limits
		file    string
		entries []entry
	}{
		"many bytes of logs":  {limits{written: 5000, read: 1 << 30, files: 100}, "b.tar.gz", logs},
		"many bytes to read":  {limits{written: 1 << 30, read: 1 << 20, files: 100}, "b.tar.gz", []entry{{"x.db", 8 << 20, zeros{}}}},
		"many bytes in a zip": {limits{written: 1 << 30, read: 1 << 20, files: 100}, "b.zip", []entry{{"x.log", 8 << 20, zeros{}}}},
		"one compressed file": {limits{written: 1 << 30, read: 1 << 20, files: 100}, "x.log.gz", []entry{{"", 8 << 20, zeros{}}}},
		"many files":          {limits{written: 1 << 30, read: 1 << 30, files: 5}, "b.tar.gz", logs},
	} {
		path := writeArchive(t, c.file, c.entries...)
		for i := range logs { // read once already
			logs[i].r = strings.NewReader(strings.Repeat("ERROR x\n", 100))
		}
		setLimits(t, c.l)
		t.Setenv("TMPDIR", tmp)
		if _, _, err := Resolve(path); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v", name, err)
		}
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("%s: left %d behind", name, len(left))
		}
	}
}

func TestAnalyzeStopsWithItsContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.log")
	if err := os.WriteFile(path, []byte("ERROR: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if rep, err := AnalyzeContext(ctx, path, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("%+v, %v", rep, err)
	}
}
