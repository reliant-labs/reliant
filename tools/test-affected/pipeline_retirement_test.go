package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var retiredPipelineFiles = []string{
	".github/workflows/merge-queue.yml",
	".github/workflows/merge-queue-slo.yml",
	".github/workflows/test-upload-merge-queue.yml",
	".github/workflows/visual-recapture.yml",
	"scripts/vitest-shard.sh",
	"scripts/test-artifact-check.sh",
	".github/scripts/visual-recapture-apply.sh",
}

// Check the whole active wiring, including scripts called indirectly by tasks
// or composite actions. Documentation and tests may describe the retired path.
func pipelineRetirementError(files map[string]string) error {
	for _, retired := range retiredPipelineFiles {
		if _, exists := files[retired]; exists {
			return fmt.Errorf("retired pipeline file remains: %s", retired)
		}
	}
	for path, body := range files {
		for _, retired := range retiredPipelineFiles {
			if strings.Contains(body, filepath.Base(retired)) {
				return fmt.Errorf("%s references retired %s", path, retired)
			}
		}
		for _, bypass := range []string{"--skip-vitest", "skip_vitest"} {
			if strings.Contains(body, bypass) {
				return fmt.Errorf("%s retains vitest bypass %s", path, bypass)
			}
		}
	}
	gate := files["scripts/merge-gate.sh"]
	// Exactly one write, not a default followed by a conditional override.
	writes := regexp.MustCompile(`\btest_lanes\s*\+?=`).FindAllString(gate, -1)
	if len(writes) != 1 || !strings.Contains(gate, "\ntest_lanes=go,web,mobile,electron\n") {
		return fmt.Errorf("merge gate must select go,web,mobile,electron unconditionally")
	}
	if !strings.Contains(gate, `go run ./tools/test-affected run -plan "$run_plan" -base "$base" -lanes "$test_lanes"`) {
		return fmt.Errorf("merge gate does not run its selected test lanes")
	}
	return nil
}

func TestPipelineRetirement(t *testing.T) {
	files := map[string]string{}
	for _, root := range []string{".github", "scripts"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, root), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || (filepath.Ext(path) != ".sh" && filepath.Ext(path) != ".yml" && filepath.Ext(path) != ".yaml") {
				return nil
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = string(body)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	files["Taskfile.yml"] = string(readRepo(t, "Taskfile.yml"))
	if err := pipelineRetirementError(files); err != nil {
		t.Fatal(err)
	}

	// Mutate the real inputs, not a separate canned good fixture: each stale
	// workflow, helper call and skip branch must make this same check fail.
	for _, retired := range retiredPipelineFiles {
		t.Run(retired, func(t *testing.T) {
			files[retired] = "name: restored\n"
			if err := pipelineRetirementError(files); err == nil {
				t.Error("accepted a restored retired file")
			}
			delete(files, retired)
			original := files["Taskfile.yml"]
			files["Taskfile.yml"] += "\n  stale: " + retired + "\n"
			if err := pipelineRetirementError(files); err == nil {
				t.Error("accepted stale task wiring")
			}
			files["Taskfile.yml"] = original
		})
	}
	for _, mutation := range []string{
		"\nif [ \"$skip_vitest\" = 1 ]; then test_lanes=go,electron; fi\n",
		"\ntest_lanes=go,electron\n",
		"\n# --skip-vitest\n",
	} {
		original := files["scripts/merge-gate.sh"]
		files["scripts/merge-gate.sh"] += mutation
		if err := pipelineRetirementError(files); err == nil {
			t.Errorf("accepted vitest bypass %q", mutation)
		}
		files["scripts/merge-gate.sh"] = original
	}
}
