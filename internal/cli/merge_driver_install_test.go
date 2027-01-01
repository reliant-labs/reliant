package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// runMergeDriverCmd runs `forge merge-driver <sub>` in dir.
func runMergeDriverCmd(t *testing.T, dir, sub string) (string, error) {
	t.Helper()
	t.Chdir(dir)
	cmd := newMergeDriverCmd()
	var out strings.Builder
	cmd.SetArgs([]string{sub})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

// plainForgeStub is a standalone forge: it merges, and has no `forge` command.
const plainForgeStub = "#!/bin/sh\n[ \"$1\" = merge-generated ] || { echo \"unknown command \\\"$1\\\"\" >&2; exit 1; }\nexec git merge-file --marker-size=\"$5\" \"$3\" \"$2\" \"$4\"\n"

// A merge queue's pool checkout sets FORGE_NO_MERGE_DRIVER so its gates never
// rewrite git config, which left it merging with whatever forge the shared
// config named. `merge-driver install` is the explicit step: it wires this
// forge in despite the opt-out, and `check` fails once that forge is gone.
func TestMergeDriverInstall_WiresAnOptedOutCheckoutAndCheckFailsWhenTheForgeIsGone(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real git repositories; runs in task test")
	}
	repo := pinTestRepo(t)
	setPinCheck(t, false)
	svc := filepath.Join(repo, "svc")
	exe := filepath.Join(t.TempDir(), "forge")
	// exe lives under the real temp dir; point TMPDIR elsewhere so the
	// wiring does not refuse it as an ephemeral binary.
	t.Setenv("TMPDIR", t.TempDir())
	writeTreeFileT(t, exe, plainForgeStub)
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	prevExe, prevID := mergeDriverExecutable, mergeDriverIdentity
	t.Cleanup(func() { mergeDriverExecutable, mergeDriverIdentity = prevExe, prevID })
	mergeDriverExecutable = func() (string, error) { return exe, nil }
	mergeDriverIdentity = func() string { return "7410e351b23b" }
	t.Setenv(mergeDriverOptOutEnv, "1")

	if out, err := runMergeDriverCmd(t, svc, "check"); err == nil {
		t.Fatalf("check passed in a checkout with no driver:\n%s", out)
	}
	out, err := runMergeDriverCmd(t, svc, "install")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if got := gitConfig(t, repo, "merge.forge-generated.driver"); !strings.Contains(got, exe) {
		t.Errorf("install under %s=1 did not wire this forge: %q", mergeDriverOptOutEnv, got)
	}
	if out, err := runMergeDriverCmd(t, svc, "check"); err != nil {
		t.Fatalf("check after install: %v\n%s", err, out)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(exe, 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := runMergeDriverCmd(t, svc, "check"); err == nil {
			t.Fatalf("check must reject a driver without execute permission:\n%s", out)
		}
		if out, err := runMergeDriverCmd(t, svc, "install"); err == nil {
			t.Fatalf("install must not retain a non-executable driver as ready:\n%s", out)
		}
		if err := os.Chmod(exe, 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := runMergeDriverCmd(t, svc, "install"); err != nil {
			t.Fatalf("install after restoring executable: %v\n%s", err, out)
		}
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	out, err = runMergeDriverCmd(t, svc, "check")
	if err == nil || !strings.Contains(out, "gone") {
		t.Fatalf("check must fail, naming the gone forge: %v\n%s", err, out)
	}
}

// `reliant forge merge-driver install` starts the pinned forge, a standalone
// binary, under the name `reliant forge`. That name went into the driver
// command as its route: `'…/forge' forge merge-generated` failed every merge
// ("unknown command"), and install and check both called it OK.
func TestMergeDriverInstall_AStandaloneForgeStartedByAHostIsRunWithoutARoute(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real git repositories; runs in task test")
	}
	repo := pinTestRepo(t)
	setPinCheck(t, false)
	svc := filepath.Join(repo, "svc")
	exe := filepath.Join(t.TempDir(), "forge")
	t.Setenv("TMPDIR", t.TempDir())
	writeTreeFileT(t, exe, plainForgeStub)
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	prevExe, prevID, prevArg0 := mergeDriverExecutable, mergeDriverIdentity, os.Args[0]
	t.Cleanup(func() { mergeDriverExecutable, mergeDriverIdentity, os.Args[0] = prevExe, prevID, prevArg0 })
	mergeDriverExecutable = func() (string, error) { return exe, nil }
	mergeDriverIdentity = func() string { return "7410e351b23b" }
	os.Args[0] = "reliant forge"

	const key, registered = "merge.forge-generated.driver", pinnedDriverSection + ".7410e351b23b.command"
	if out, err := runMergeDriverCmd(t, svc, "install"); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	good := gitConfig(t, repo, key)
	if !strings.Contains(good, shellQuote(exe)+" merge-generated ") || !strings.Contains(good, "`reliant forge merge-driver install`") {
		t.Fatalf("the driver must run the plain forge without a route, and name the command to type: %q", good)
	}

	// The command older forges wrote, in both places they wrote it.
	broken := strings.Replace(good, "exec "+shellQuote(exe)+" merge-generated", "exec "+shellQuote(exe)+" forge merge-generated", 1)
	if broken == good {
		t.Fatal("the fixture is not the broken command")
	}
	gitT(t, repo, "config", key, broken)
	gitT(t, repo, "config", registered, broken)
	if out, err := runMergeDriverCmd(t, svc, "check"); err == nil {
		t.Fatalf("check passed a driver that fails every merge:\n%s", out)
	}
	if out, err := runMergeDriverCmd(t, svc, "install"); err != nil {
		t.Fatalf("install over the broken command: %v\n%s", err, out)
	}
	if got := gitConfig(t, repo, key); got != good {
		t.Errorf("install kept the broken driver: %q", got)
	}
	if got := gitConfig(t, repo, registered); got != good {
		t.Errorf("install kept the broken registration: %q", got)
	}
}

// A driver that looks right and merges nothing is no driver.
func TestMergeDriverCheck_RunsTheDriver(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real git repositories; runs in task test")
	}
	repo := pinTestRepo(t)
	setPinCheck(t, false)
	svc := filepath.Join(repo, "svc")
	exe := filepath.Join(t.TempDir(), "forge")
	gitT(t, repo, "config", "merge.forge-generated.driver", driverCommandLine(exe, "forge"))
	writeTreeFileT(t, filepath.Join(repo, ".git", "info", "attributes"), "*_gen.go merge=forge-generated\n")
	for _, tc := range []struct{ name, body, want string }{
		{"merges", plainForgeStub, ""},
		{"fails", "#!/bin/sh\necho boom >&2\nexit 1\n", "boom"},
		{"exits 0 and merges nothing", "#!/bin/sh\n", "it exited 0 and left"},
	} {
		writeTreeFileT(t, exe, tc.body)
		if err := os.Chmod(exe, 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := runMergeDriverCmd(t, svc, "check")
		if (err == nil) != (tc.want == "") || !strings.Contains(out, tc.want) {
			t.Errorf("a driver that %s: err %v, want %q in:\n%s", tc.name, err, tc.want, out)
		}
	}
}
