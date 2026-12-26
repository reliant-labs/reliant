package atomicfile

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// captureWarnings returns what is reported during the test, as if nothing had
// been before it.
func captureWarnings(t *testing.T) *bytes.Buffer {
	t.Helper()
	var out bytes.Buffer
	was := warnings
	warnings, unprotectedOnce = &out, sync.Once{}
	t.Cleanup(func() { warnings, unprotectedOnce = was, sync.Once{} })
	return &out
}

// A private file that cannot be limited is written all the same, and the
// first one is reported by its own name.
func TestUnprotectedPrivateFileIsWrittenAndReportedOnce(t *testing.T) {
	out := captureWarnings(t)
	opened := 0
	was := openPrivate
	openPrivate = func(name string, perm fs.FileMode) (*os.File, error, error) {
		opened++
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		return f, errors.New("no access rights here"), err
	}
	t.Cleanup(func() { openPrivate = was })
	dir := t.TempDir()
	for _, name := range []string{"first", "second", "first"} {
		p := filepath.Join(dir, name)
		if err := WriteFile(p, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(p); err != nil || string(got) != name {
			t.Fatalf("%s holds %q, %v", name, got, err)
		}
	}
	if err := WriteFile(filepath.Join(dir, "shared"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if opened != 3 {
		t.Errorf("%d files opened as private, want the three asked for with 0600", opened)
	}
	got := out.String()
	if strings.Count(got, "Warning:") != 1 || !strings.Contains(got, filepath.Join(dir, "first")+" could not be limited to your account (no access rights here)") {
		t.Errorf("reported %q, want one warning that names the first file and the reason", got)
	}
}

func TestWriteFuncErrorLeavesTheTargetAndNoTempFile(t *testing.T) {
	boom := errors.New("the download broke off")
	fill := func(w io.Writer) error {
		_, _ = w.Write([]byte("half"))
		return boom
	}
	dir := t.TempDir()
	old := filepath.Join(dir, "old")
	if err := os.WriteFile(old, []byte("complete"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old, filepath.Join(dir, "new")} {
		if err := WriteFunc(p, 0o600, fill); !errors.Is(err, boom) {
			t.Errorf("WriteFunc(%s) = %v, want the error of fill", filepath.Base(p), err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(old); len(entries) != 1 || string(got) != "complete" {
		t.Errorf("the directory has %v, old holds %q; want the old file alone, as it was", entries, got)
	}
}
