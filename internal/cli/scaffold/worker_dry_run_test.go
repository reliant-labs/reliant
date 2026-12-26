package scaffold

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
)

// treeSnapshot is every file under root with its bytes, to prove a dry run
// changed nothing.
func treeSnapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		out[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertSameTree(t *testing.T, before, after map[string]string) {
	t.Helper()
	for rel, b := range before {
		if a, ok := after[rel]; !ok {
			t.Errorf("dry run removed %s", rel)
		} else if a != b {
			t.Errorf("dry run changed %s", rel)
		}
	}
	for rel := range after {
		if _, ok := before[rel]; !ok {
			t.Errorf("dry run wrote %s", rel)
		}
	}
}

func TestScaffoldWorkerHasADryRunFlag(t *testing.T) {
	cmd := newWorkerCmd(testFactory())
	flag := cmd.Flags().Lookup(cmdutil.DryRunFlag)
	if flag == nil || flag.DefValue != "false" {
		t.Fatalf("`forge scaffold worker` needs a --dry-run flag defaulting to false, got %+v", flag)
	}
	if !strings.Contains(cmd.Long, "--dry-run") {
		t.Errorf("--help does not document --dry-run:\n%s", cmd.Long)
	}
}

// A pre-graph project: the plan names the worker's files, the owned
// subcommand and its binding, and the exact main.go edit — and writes none of
// them.
func TestRunWorker_DryRunPrintsThePlanAndWritesNothing(t *testing.T) {
	dir := serviceProject(t)
	seedCmdTree(t, dir, "testproj", wiringMain)
	before := treeSnapshot(t, dir)

	out, err := captureStdout(t, func() error { return runWorker(testFactory(), "email-sender", "", "", false, true) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Would add worker 'email-sender':",
		"write  internal/workers/email_sender/worker.go (owned)",
		"write  internal/workers/email_sender/worker_test.go (owned)",
		"run    `forge generate` (bootstrap-only step preset)",
		"write  cmd/testproj/cmd/workers/email-sender.go (owned subcommand)",
		"write  cmd/testproj/cmd/workers/email-sender_accessor_gen.go (generated accessor binding)",
		"edit   cmd/testproj/main.go: append workers.NewEmailSenderCmd to cmd.Execute(...) (and its import)",
		"deploy/kcl/workloads.k: a 'email-sender' workload appended",
		"--dry-run: nothing was written.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"Adding worker", "go.mod", "scaffold-only mode complete"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("plan says %q, which a dry run of a plain worker must not:\n%s", unwanted, out)
		}
	}
	assertSameTree(t, before, treeSnapshot(t, dir))
}

// The plan reads main.go the way the real run edits it: already wired is
// kept, an unrecognisable main.go is reported, and an existing subcommand is
// left untouched.
func TestRunWorker_DryRunReadsMainGoAndTheSubcommandAsTheRunWould(t *testing.T) {
	t.Run("already wired", func(t *testing.T) {
		dir := serviceProject(t)
		seedCmdTree(t, dir, "testproj", strings.Replace(wiringMain, "cmd.Execute()", "cmd.Execute(workers.NewReaperCmd)", 1))
		writeFixtureFile(t, dir, "cmd/testproj/cmd/workers/reaper.go", "package workers\n")
		out, err := captureStdout(t, func() error { return runWorker(testFactory(), "reaper", "", "", true, true) })
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"keep   cmd/testproj/cmd/workers/reaper.go (already exists: left untouched)",
			"keep   cmd/testproj/main.go (workers.NewReaperCmd already wired)",
			"skip   `forge generate` (--no-generate)",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("plan lacks %q:\n%s", want, out)
			}
		}
	})
	t.Run("main.go forge cannot append to", func(t *testing.T) {
		dir := serviceProject(t)
		seedCmdTree(t, dir, "testproj", "package main\n\nfunc main() {}\n")
		out, err := captureStdout(t, func() error { return runWorker(testFactory(), "reaper", "", "", true, true) })
		if err != nil {
			t.Fatal(err)
		}
		if want := "cmd/testproj/main.go: no cmd.Execute(...) call forge can append to"; !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	})
}

func TestRunWorker_DryRunOfACronWorkerNamesTheGoModEdit(t *testing.T) {
	dir := serviceProject(t)
	before := treeSnapshot(t, dir)
	out, err := captureStdout(t, func() error { return runWorker(testFactory(), "nightly", "cron", "0 3 * * *", false, true) })
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`Would add cron worker (schedule "0 3 * * *") 'nightly':`,
		"edit   go.mod: go get github.com/robfig/cron/v3@v3.0.1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
	assertSameTree(t, before, treeSnapshot(t, dir))
}

// A project composed with the graph has no per-worker subcommand: the plan
// says so instead of naming a main.go edit the run would not make.
func TestRunWorker_DryRunOnAGraphProject(t *testing.T) {
	dir := withTempProject(t, minimalServiceForgeYAML)
	markServiceProject(t, dir)
	writeFixtureFile(t, dir, "go.mod", "module example.com/testproj\n\ngo 1.22\n")
	before := treeSnapshot(t, dir)
	out, err := captureStdout(t, func() error { return runWorker(testFactory(), "reaper", "", "", false, true) })
	if err != nil {
		t.Fatal(err)
	}
	if want := "the worker joins the composition graph on `forge generate`"; !strings.Contains(out, want) {
		t.Errorf("plan lacks %q:\n%s", want, out)
	}
	if strings.Contains(out, "main.go: append") || strings.Contains(out, "owned subcommand") {
		t.Errorf("a graph project's plan names a subcommand or main.go edit:\n%s", out)
	}
	assertSameTree(t, before, treeSnapshot(t, dir))
}

// A dry run makes every check the real run makes: a taken name fails it.
func TestRunWorker_DryRunRefusesATakenName(t *testing.T) {
	dir := serviceProject(t)
	seedCmdTree(t, dir, "testproj", wiringMain)
	if _, err := captureStdout(t, func() error { return runWorker(testFactory(), "reaper", "", "", true, false) }); err != nil {
		t.Fatal(err)
	}
	err := runWorker(testFactory(), "reaper", "", "", true, true)
	if err == nil || !strings.Contains(err.Error(), `"reaper" already exists in the project as a worker`) {
		t.Fatalf("err = %v", err)
	}
}
