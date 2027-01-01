package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// A project whose Taskfile is prettier-clean stays prettier-clean through
// `forge fix tests-capture`: the codemod's lines are the rendered template's,
// and a scaffolded project's pre-commit hook runs prettier over Taskfile.yml.
// Ranger (no frontend, so the CLI template's lines) committed the codemod's
// `sh: '{{.FORGE}} test begin'` and `- '{{.FORGE}} test report …'`, and its
// upgrade PR failed that hook. Each old fixture is first formatted by the
// pinned prettier, as a project that runs the hook has it.
func TestTestsCapture_KeepsAPrettierCleanTaskfileClean(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: runs the pinned prettier (downloads it on first use); TestTaskfiles_NoSingleQuotesPrettierRewrites guards the templates")
	}
	npx := requireNpxForPrettier(t)
	prettier := func(args ...string) ([]byte, error) {
		cmd := exec.Command(npx, append([]string{"-y", "prettier@" + templates.PrettierVersion, "--no-config"}, args...)...)
		return cmd.CombinedOutput()
	}
	for _, fixture := range []string{"service", "cli", "library"} {
		t.Run(fixture, func(t *testing.T) {
			dir := t.TempDir()
			taskfile := filepath.Join(dir, "Taskfile.yml")
			writeTestFile(t, filepath.Join(dir, "forge.yaml"), "name: demo\nforge_version: v1.12.0\n")
			writeTestFile(t, taskfile, testsCaptureFixture(t, fixture))
			if out, err := prettier("--write", taskfile); err != nil {
				t.Fatalf("prettier --write the fixture: %v\n%s", err, out)
			}
			if rep := runTestsCaptureFix(t, dir, true); !rep.Changed() {
				t.Fatalf("the prettier-formatted %s fixture was not rewritten: %+v", fixture, rep)
			}
			if out, err := prettier("--check", taskfile); err != nil {
				formatted, _ := prettier(taskfile)
				got, _ := os.ReadFile(taskfile)
				t.Fatalf("prettier %s would rewrite the codemod's output (%v):\n%s%s",
					templates.PrettierVersion, err, out, firstLineDiffs(string(got), string(formatted)))
			}
		})
	}
}
