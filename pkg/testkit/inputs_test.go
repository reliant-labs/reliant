package testkit

import (
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/goexec"
)

// writeTree creates files (slash paths relative to root) with their content.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVisitInputsOpensWhatTheGlobMatches(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":                      "module example.com/x\n",
		"deploy/kcl/dev/main.k":       "",
		"deploy/kcl/prod/main.k":      "",
		"deploy/kcl/lib/notes.txt":    "",
		"deploy/README.md":            "",
		"db/migrations/0001_a.up.sql": "",
		"db/migrations/0001_a.down.k": "",
		".git/HEAD":                   "",
		"api/v1/a.proto":              "",
		"b.proto":                     "",
	})
	cases := []struct {
		glob string
		want []string
	}{
		// A file: opened.
		{"go.mod", []string{"go.mod"}},
		// A missing file: stat'ed, nothing opened, not an error.
		{"forge.yaml", nil},
		// A segment pattern: its directory listed, the matches opened.
		{"db/migrations/*.sql", []string{"db/migrations", "db/migrations/0001_a.up.sql"}},
		// A trailing `**`: every directory listed, every file opened.
		{"deploy/**", []string{
			"deploy", "deploy/README.md", "deploy/kcl", "deploy/kcl/dev", "deploy/kcl/dev/main.k",
			"deploy/kcl/lib", "deploy/kcl/lib/notes.txt", "deploy/kcl/prod", "deploy/kcl/prod/main.k",
		}},
		// `**` in the middle matches zero or more segments.
		{"deploy/**/main.k", []string{
			"deploy", "deploy/kcl", "deploy/kcl/dev", "deploy/kcl/dev/main.k", "deploy/kcl/lib",
			"deploy/kcl/prod", "deploy/kcl/prod/main.k",
		}},
		// A leading `**` never walks into .git.
		{"**/*.proto", []string{"", "api", "api/v1", "api/v1/a.proto", "b.proto", "db", "db/migrations", "deploy", "deploy/kcl", "deploy/kcl/dev", "deploy/kcl/lib", "deploy/kcl/prod"}},
		// A directory named outright: its listing.
		{"deploy/kcl/", []string{"deploy/kcl"}},
	}
	for _, tc := range cases {
		var got []string
		if err := visitInputs(root, tc.glob, func(rel string) { got = append(got, rel) }); err != nil {
			t.Fatalf("visitInputs(%q): %v", tc.glob, err)
		}
		slices.Sort(got)
		got = slices.Compact(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("visitInputs(%q) opened %q, want %q", tc.glob, got, tc.want)
		}
	}
}

func TestDeclareInputsValidatesItsGlobs(t *testing.T) {
	t.Parallel()
	rec := &recordingTB{TB: t}
	DeclareInputs(rec, "../outside/**")
	if !strings.Contains(rec.fatal, "testkit.DeclareInputs") {
		t.Fatalf("a glob escaping the module was accepted: fatal=%q", rec.fatal)
	}
}

func TestUncachedRejectsAnEmptyReason(t *testing.T) {
	t.Parallel()
	rec := &recordingTB{TB: t}
	Uncached(rec, " ")
	if !strings.Contains(rec.fatal, "why is empty") {
		t.Fatalf("an empty reason was accepted: fatal=%q", rec.fatal)
	}
}

// TestDeclaredInputsKeyGoTestCache is the contract, end to end: a temp module
// whose tests use this package's own source (copied in, so the module needs
// nothing from the network) runs `go test` the way a cacheable lane does,
// with no -count=1. A test whose declared input changed re-runs; an
// unchanged one replays `(cached)`; an Uncached test re-runs under a new
// FORGE_TEST_NONCE and replays under the same one.
func TestDeclaredInputsKeyGoTestCache(t *testing.T) {
	Slow(t, "runs `go test` on a temp module five times",
		Inputs("pkg/testkit/inputs.go", "pkg/testkit/slow.go", "pkg/testkit/lane_default.go"))
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain on PATH")
	}
	mod := t.TempDir()
	files := map[string]string{
		"go.mod": "module example.com/cachetest\n\ngo 1.22\n",
		// The fast test: its child process would read data/*.txt.
		"declared/declared_test.go": "package declared\n\nimport (\n\t\"testing\"\n\n\ttk \"example.com/cachetest/tk\"\n)\n\n" +
			"func TestDeclared(t *testing.T) { tk.DeclareInputs(t, \"data/*.txt\") }\n",
		// The slow test, in the full tier: Inputs opens what it declares.
		"slow/slow_test.go": "package slow\n\nimport (\n\t\"testing\"\n\n\ttk \"example.com/cachetest/tk\"\n)\n\n" +
			"func TestSlow(t *testing.T) { tk.Slow(t, \"renders\", tk.Inputs(\"data/**\")) }\n",
		"uncached/uncached_test.go": "package uncached\n\nimport (\n\t\"testing\"\n\n\ttk \"example.com/cachetest/tk\"\n)\n\n" +
			"func TestUncached(t *testing.T) { tk.Uncached(t, \"asks a running service\") }\n",
		"data/input.txt": "one\n",
	}
	for _, name := range []string{"inputs.go", "slow.go", "lane_default.go"} {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files["tk/"+name] = string(src)
	}
	writeTree(t, mod, files)
	// Go does not cache a result that read a file modified in the last two
	// seconds; back-date the inputs so the first run is cacheable.
	backdate := func(rel string, age time.Duration) {
		t.Helper()
		when := time.Now().Add(-age)
		if err := os.Chtimes(filepath.Join(mod, filepath.FromSlash(rel)), when, when); err != nil {
			t.Fatal(err)
		}
	}
	backdate("data/input.txt", time.Hour)
	backdate("data", time.Hour)

	pkgs := []string{"declared", "slow", "uncached"}
	line := regexp.MustCompile(`(?m)^ok\s+example\.com/cachetest/(\S+)\s+(\(cached\))?`)
	goTest := func(nonce string) map[string]bool {
		t.Helper()
		cmd := exec.Command("go", "test", "./declared", "./slow", "./uncached")
		cmd.Dir = mod
		cmd.Env = goexec.WithTrimpath(append(withoutEnv(os.Environ(), NonceEnv, "GOFLAGS", "GOWORK"),
			NonceEnv+"="+nonce, "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("go test: %v\n%s", err, out)
		}
		cached := map[string]bool{}
		for _, m := range line.FindAllStringSubmatch(string(out), -1) {
			cached[m[1]] = m[2] != ""
		}
		for _, p := range pkgs {
			if _, ok := cached[p]; !ok {
				t.Fatalf("go test printed no ok line for %s:\n%s", p, out)
			}
		}
		return cached
	}
	expect := func(step string, got map[string]bool, reran ...string) {
		t.Helper()
		for _, p := range pkgs {
			if wantRerun := slices.Contains(reran, p); got[p] == wantRerun {
				t.Errorf("%s: %s cached=%v, want cached=%v", step, p, got[p], !wantRerun)
			}
		}
	}

	// The nonces are this run's own: the module builds under -trimpath, so
	// its cache key does not name the temp dir, and a fixed nonce would
	// replay an earlier run of this test from a shared GOCACHE.
	nonceA, nonceB := rand.Text(), rand.Text()
	goTest(nonceA) // seeds the cache
	expect("unchanged", goTest(nonceA))

	writeTree(t, mod, map[string]string{"data/input.txt": "two, longer\n"})
	backdate("data/input.txt", 30*time.Minute)
	expect("an input changed", goTest(nonceA), "declared", "slow")

	expect("a new nonce", goTest(nonceB), "uncached")

	writeTree(t, mod, map[string]string{"data/added.txt": "three\n"})
	backdate("data/added.txt", time.Hour)
	backdate("data", 20*time.Minute)
	expect("a file added beside the inputs", goTest(nonceB), "declared", "slow")
}

// withoutEnv is env without the named variables.
func withoutEnv(env []string, names ...string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(names, name)
	})
}
