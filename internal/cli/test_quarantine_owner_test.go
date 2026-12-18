package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeQuarantineFixture(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// capture's quarantine list: every Go entry, an entry without a package line
// placed by its path, and nothing when switched off, for a --results lane or
// without ci/quarantine/go/.
func TestCaptureQuarantineList(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeQuarantineFixture(t, root, map[string]string{
		"go.mod":                                 "module example.com/m\n\ngo 1.24\n",
		"ci/quarantine/go/internal/a/TestA.yaml": "lang: go\npackage: example.com/m/internal/a\ntest: TestA\nowner: ana@example.com\n",
		"ci/quarantine/go/internal/b/TestB.yaml": "lang: go\ntest: TestB\n",
	})
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == "FORGE_TEST_QUARANTINE" {
				return v
			}
			return ""
		}
	}
	var stderr bytes.Buffer
	if q := captureQuarantine(&stderr, root, "on", false, env("")); q.Len() != 2 {
		t.Fatalf("quarantine = %d entries, want 2 (stderr %q)", q.Len(), stderr.String())
	}
	for name, q := range map[string]int{
		"--quarantine off":          captureQuarantine(&stderr, root, "off", false, env("")).Len(),
		"FORGE_TEST_QUARANTINE=off": captureQuarantine(&stderr, root, "on", false, env("off")).Len(),
		"--results lane":            captureQuarantine(&stderr, root, "on", true, env("")).Len(),
		"no ci/quarantine/go":       captureQuarantine(&stderr, t.TempDir(), "on", false, env("")).Len(),
	} {
		if q != 0 {
			t.Errorf("%s: %d entries, want none", name, q)
		}
	}
	stderr.Reset()
	if q := captureQuarantine(&stderr, root, "maybe", false, env("")); q.Len() != 0 || !strings.Contains(stderr.String(), "is not on or off") {
		t.Errorf("a bad --quarantine forgave with %d entries; stderr %q", q.Len(), stderr.String())
	}
}

// list --json carries each entry's owner; one written before entries named
// an owner lists without one.
func TestQuarantineListShowsOwner(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeQuarantineFixture(t, root, map[string]string{
		"ci/quarantine/go/a/TestA.yaml": "lang: go\npackage: example.com/m/a\ntest: TestA\nowner: ana@example.com\n",
		"ci/quarantine/go/b/TestB.yaml": "lang: go\npackage: example.com/m/b\ntest: TestB\n",
	})
	var out bytes.Buffer
	if err := runQuarantineList(&out, root, time.Now(), false, true); err != nil {
		t.Fatal(err)
	}
	var doc quarantineListDoc
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if len(doc.Entries) != 2 || doc.Entries[0].Owner != "ana@example.com" || doc.Entries[1].Owner != "" {
		t.Fatalf("entries = %+v", doc.Entries)
	}
	out.Reset()
	if err := runQuarantineList(&out, root, time.Now(), false, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "OWNER") || !strings.Contains(out.String(), "ana@example.com") {
		t.Errorf("table:\n%s", out.String())
	}
}
