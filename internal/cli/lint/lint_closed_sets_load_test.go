package lint

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// Every package load is a `go list` of its own, so the lane loads the declared
// sets' packages together: one load per name cost control-plane, with 66 sets in
// 20 packages, most of a minute of every lint.
func TestClosedSetsLintLoadsTheDeclaredPackagesOnce(t *testing.T) {
	testkit.Slow(t, "execs go")
	if runtime.GOOS == "windows" {
		t.Skip("counts go calls with a shell script")
	}
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module example.com/app\n\ngo 1.22\n", 0o644)
	write("billing/sets.go", "package billing\n\nvar AllTiers = []string{\"free\", \"pro\"}\n\nvar AllStates = []string{\"open\"}\n", 0o644)
	write("jobs/sets.go", "package jobs\n\nvar AllKinds = []string{\"build\"}\n", 0o644)
	var sql strings.Builder
	for _, c := range []struct{ column, values, set string }{
		{"tier", "'free', 'pro'", "billing.AllTiers"},
		{"state", "'open'", "billing.AllStates"},
		{"kind", "'test'", "jobs.AllKinds"},
	} {
		fmt.Fprintf(&sql, "CREATE TABLE %[1]ss (%[1]s text, CONSTRAINT %[1]ss_%[1]s CHECK (%[1]s IN (%[2]s)));\nCOMMENT ON CONSTRAINT %[1]ss_%[1]s ON %[1]ss IS 'forge:closed-set example.com/app/%[3]s';\n", c.column, c.values, c.set)
	}
	write("db/migrations/0001_sets.up.sql", sql.String(), 0o644)

	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	calls := filepath.Join(dir, "go-calls")
	write("bin/go", fmt.Sprintf("#!/bin/sh\necho \"$*\" >>'%s'\nexec '%s' \"$@\"\n", calls, goBin), 0o755)
	t.Setenv("PATH", filepath.Join(dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfg := &config.ProjectConfig{}
	cfg.Database.MigrationsDir = filepath.Join(dir, "db", "migrations")
	fs, err := collectClosedSetsJSON(dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || !strings.Contains(fs[0].Message, "'build'") {
		t.Fatalf("want the one drifted set, got %+v", fs)
	}
	logged, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	// The load itself; the other `go list` calls are the loader's probes.
	if n := strings.Count(string(logged), "list -e -json"); n != 1 {
		t.Fatalf("%d package loads, want 1:\n%s", n, logged)
	}
}
