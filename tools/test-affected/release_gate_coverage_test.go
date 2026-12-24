// Copyright (c) 2025 Reliant Labs
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

func TestReleaseGateCollectsSiblingCoverage(t *testing.T) {
	testkit.Slow(t, "runs both release-gate coverage collection paths in bash",
		testkit.Inputs("scripts/release-gate.sh", "scripts/coverage-floor.sh"))
	read := func(name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	script := read("release-gate.sh")
	extract := func(pattern string) string {
		t.Helper()
		m := regexp.MustCompile(pattern).FindStringSubmatch(script)
		if len(m) != 2 {
			t.Fatalf("release-gate.sh no longer matches %s", pattern)
		}
		return m[1]
	}
	helpers := extract(`(?s)\n(cover_profiles\(\) \{[^\n]*\}\n)`) +
		extract(`(?s)\n(run_step\(\) \{\n.*?\n\}\n)`)
	// Execute the actual part-profile assembly block, not a second copy of
	// its discovery command: either caller losing sibling profiles must fail.
	part := extract(`(?s)\n(    rm -f "\$\{pf%\.json\}\.cover\.out"\n.*?\n    return "\$fail")\n  fi`)
	floor := read("coverage-floor.sh")
	for _, main := range []bool{true, false} {
		t.Run(fmt.Sprintf("main-profile=%t", main), func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, body string) {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			write("scripts/coverage-floor.sh", floor)
			write("coverage-floor.txt", "100\n")
			write("L/.keep", "")
			want := 6
			profiles := []struct {
				run, file        string
				statements, hits int
			}{
				{"run-budget-1", "budget.go", 2, 1},
				{"run-rerun-1", "rerun.go", 4, 1},
				{"unrelated", "unrelated.go", 100, 0},
			}
			if main {
				profiles = append(profiles, struct {
					run, file        string
					statements, hits int
				}{"run", "main.go", 1, 1})
				want++
			}
			for _, p := range profiles {
				write(p.run+"/unit/cover.out", fmt.Sprintf("mode: atomic\nexample.com/m/%s:1.1,2.2 %d %d\n", p.file, p.statements, p.hits))
			}
			cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+helpers+
				"\ntest_run=$PWD/run; L=$PWD/L; snap=$PWD; pf=$PWD/part.json; fail=0\n"+
				"run_step coverage\nassemble_profile() {\n"+part+"\n}\nassemble_profile\n"+
				"bash scripts/coverage-floor.sh measure --json part.cover.out >part-coverage.json\n")
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("coverage collection: %v\n%s", err, out)
			}
			for _, name := range []string{"L/coverage.json", "part-coverage.json"} {
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				var got struct{ Covered, Statements int }
				if err := json.Unmarshal(b, &got); err != nil {
					t.Fatal(err)
				}
				if got.Covered != want || got.Statements != want {
					t.Errorf("%s = %s; want exactly %d covered statements from this run and its siblings", name, strings.TrimSpace(string(b)), want)
				}
			}
		})
	}
}
