//go:build !windows

// scripts/action-refs.sh is bash over a Unix host's tools, so the file builds
// for every OS but Windows rather than skipping there at run time.

package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/forge/pkg/toolpins"
)

// The workflows that sign a release image install cosign from a commit of the
// installer and at forge's own cosign pin: the installer's default is a v3,
// which no longer writes the signature tag older verifiers look for.
func TestReleaseCosignIsForgesPin(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	fullSHA := regexp.MustCompile(`^sigstore/cosign-installer@[0-9a-f]{40}$`)
	found := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf struct {
			Jobs map[string]struct {
				Steps []struct {
					Uses string            `yaml:"uses"`
					With map[string]string `yaml:"with"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(raw, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, job := range wf.Jobs {
			for _, step := range job.Steps {
				if !strings.HasPrefix(step.Uses, "sigstore/cosign-installer@") {
					continue
				}
				found++
				if !fullSHA.MatchString(step.Uses) {
					t.Errorf("%s: %s is not pinned to a full commit", filepath.Base(f), step.Uses)
				}
				if got := step.With["cosign-release"]; got != toolpins.CosignVersion {
					t.Errorf("%s: cosign-release = %q, want toolpins.CosignVersion %s", filepath.Base(f), got, toolpins.CosignVersion)
				}
			}
		}
	}
	if found != 3 {
		t.Errorf("found %d cosign-installer steps, want the 3 component image workflows'", found)
	}
}

// actions/checkout turns a non-cone sparse checkout on in the repository's
// config and off only in the worktree's, which it then stops reading: a later
// full checkout in the same directory gets the sparse files alone. The three
// image workflows failed that way at v1.62.1 ("go.mod does not exist").
func TestNoCheckoutFollowsANonConeSparseOne(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "..", ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	checkouts := 0
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		n, bad, err := checkoutsAfterNonConeSparse(raw)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		checkouts += n
		for _, b := range bad {
			t.Errorf("%s: %s", filepath.Base(f), b)
		}
	}
	if checkouts == 0 {
		t.Error("no checkout step found: this test reads nothing")
	}

	const sparse = "jobs:\n  a:\n    steps:\n      - uses: actions/checkout@v7\n        with:\n          sparse-checkout: x.sh\n"
	const nonCone = sparse + "          sparse-checkout-cone-mode: false\n"
	for _, tc := range []struct {
		name, workflow string
		want           int
	}{
		{"full after non-cone", nonCone + "      - uses: actions/checkout@v7\n", 1},
		{"full after cone", sparse + "      - uses: actions/checkout@v7\n", 0},
		{"another directory", nonCone + "      - uses: actions/checkout@v7\n        with:\n          path: other\n", 0},
		{"another job", nonCone + "  b:\n    steps:\n      - uses: actions/checkout@v7\n", 0},
		{"alone", nonCone, 0},
	} {
		_, bad, err := checkoutsAfterNonConeSparse([]byte(tc.workflow))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if len(bad) != tc.want {
			t.Errorf("%s: found %q, want %d", tc.name, bad, tc.want)
		}
	}
}

// checkoutsAfterNonConeSparse counts a workflow's checkout steps and names
// each that follows a non-cone sparse one in the same job and directory.
func checkoutsAfterNonConeSparse(raw []byte) (n int, bad []string, err error) {
	var wf struct {
		Jobs map[string]struct {
			Steps []struct {
				Uses string            `yaml:"uses"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		return 0, nil, err
	}
	for name, job := range wf.Jobs {
		sparse := map[string]bool{}
		for _, step := range job.Steps {
			if !strings.HasPrefix(step.Uses, "actions/checkout@") {
				continue
			}
			n++
			dir := filepath.Clean(step.With["path"])
			if sparse[dir] {
				bad = append(bad, "job "+name+": a checkout into "+dir+" follows a non-cone sparse one and stays sparse; check the whole tree out first, or use another path")
			}
			if step.With["sparse-checkout"] != "" && step.With["sparse-checkout-cone-mode"] == "false" {
				sparse[dir] = true
			}
		}
	}
	return n, bad, nil
}

// A ref upstream does not have fails the run and is named; one that could not
// be asked about fails it too, and is not called missing.
func TestActionRefsNamesTheMissingRef(t *testing.T) {
	testkit.Slow(t, "execs bash", testkit.Inputs("scripts/action-refs.sh"))
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	script, err := filepath.Abs(filepath.Join("..", "..", "scripts", "action-refs.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	writeExec(t, filepath.Join(bin, "gh"), `#!/usr/bin/env bash
case "$2" in
  repos/good/action/commits/v1 | repos/good/mono/commits/0123456789012345678901234567890123456789) ;;
  repos/good/action/commits/v9) echo "gh: No commit found for SHA: v9 (HTTP 422)" >&2; exit 1 ;;
  repos/gone/action/commits/v1) echo "gh: Not Found (HTTP 404)" >&2; exit 1 ;;
  *) echo "gh: Server Error (HTTP 502)" >&2; exit 1 ;;
esac
`)
	const good = "jobs:\n  a:\n    steps:\n      - uses: good/action@v1\n      - name: x\n        uses: good/mono/sub@0123456789012345678901234567890123456789 # v2.0.0\n      - uses: ./.github/actions/local\n      # - uses: gone/action@v1\n"
	for _, tc := range []struct {
		name, workflow string
		wantErr        bool
		want           []string
	}{
		{"all exist", good, false, []string{"ok good/action@v1", "ok good/mono/sub@0123456789012345678901234567890123456789"}},
		{"no such tag", good + "      - uses: good/action@v9\n", true, []string{"good/action@v9 does not exist upstream"}},
		{"no such repository", good + "      - uses: \"gone/action@v1\"\n", true, []string{"gone/action@v1 does not exist upstream"}},
		{"unreadable", good + "      - uses: down/action@v1\n", true, []string{"down/action@v1 could not be looked up", "HTTP 502"}},
		{"no ref", good + "      - uses: good/action\n", true, []string{"good/action names no ref"}},
		{"nothing to look up", "jobs: {}\n", true, []string{"no action reference found"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "w.yml"), []byte(tc.workflow), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("bash", script, dir)
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if (err != nil) != tc.wantErr {
				t.Errorf("err = %v, want an error: %v\n%s", err, tc.wantErr, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(string(out), want) {
					t.Errorf("the output lacks %q:\n%s", want, out)
				}
			}
			if strings.Contains(string(out), "local") || (tc.name == "all exist" && strings.Contains(string(out), "gone")) {
				t.Errorf("looked up a local or commented reference:\n%s", out)
			}
		})
	}
}
