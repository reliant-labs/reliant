package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// forge reports 3bc83300 and 6f9dd7dd: in reliant (forge.yaml sets no
// git.merge_driver; an earlier forge wired its clone), every `generate` after
// a pin bump registered the new pin's forge-merge-driver.<identity>.command,
// rewrote the command and the info/attributes block, and said so "for every
// worktree of this repository" — 309 of them, from agents told never to
// change git config. A clone whose driver works gets no write at all: the
// pinned forge goes where a driver of another pin finds it without a
// registration, and what `forge merge-driver install` would still change is
// said once. A driver that cannot run is still repaired: that is what such a
// clone relied on writing commands for.
func TestEnsureGeneratedMergeDriver_ImplicitWiringWritesOnlyToRepairABrokenDriver(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real git repositories; runs in task test")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	for _, e := range []string{"FORGE_NO_MERGE_DRIVER", "FORGE_NO_GIT_HOOKS", "FORGE_NO_HOOKS", delegatedDriverEnv} {
		t.Setenv(e, "")
	}
	// The binaries live under the test's temp dir; move TMPDIR so they are
	// not refused as ephemeral.
	t.Setenv("TMPDIR", t.TempDir())
	prevExe, prevID, prevVer, prevCache, prevNotice, prevInstall := mergeDriverExecutable, mergeDriverIdentity, mergeDriverVersion, mergeDriverCacheDir, mergeDriverNoticeDir, installForge
	t.Cleanup(func() {
		mergeDriverExecutable, mergeDriverIdentity, mergeDriverVersion, mergeDriverCacheDir, mergeDriverNoticeDir, installForge = prevExe, prevID, prevVer, prevCache, prevNotice, prevInstall
	})
	cache, notices := t.TempDir(), t.TempDir()
	mergeDriverCacheDir = func() (string, error) { return cache, nil }
	mergeDriverNoticeDir = func() (string, error) { return notices, nil }
	installForge = func(context.Context, io.Writer, string, string) error { return errors.New("no network in tests") }
	const pin = "v1.40.0"
	mergeDriverVersion = func() string { return pin }
	mergeDriverIdentity = func() string { return forgeIdentity(pin) }
	setPinCheck(t, false) // this forge is the project's pin

	executable := func(t *testing.T, path string) string {
		t.Helper()
		writeTreeFileT(t, path, "#!/bin/sh\n")
		if err := os.Chmod(path, 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	// The pinned forge that runs `generate` this time.
	pinned := executable(t, filepath.Join(t.TempDir(), "pinned", "forge"))
	mergeDriverExecutable = func() (string, error) { return pinned, nil }

	// A clone an earlier forge wired: its command names that forge (still on
	// disk), in an older shape, and its info/attributes block predates
	// file kinds this forge routes.
	wiredClone := func(t *testing.T, command string) string {
		t.Helper()
		repo := t.TempDir()
		gitT(t, repo, "init", "-q", "-b", "main")
		writeTreeFileT(t, filepath.Join(repo, "forge.yaml"), "name: svc\nmodule_path: example.com/svc\n")
		gitT(t, repo, "config", "merge.forge-generated.driver", command)
		attrs := strings.TrimSpace(gitT(t, repo, "rev-parse", "--path-format=absolute", "--git-path", "info/attributes"))
		writeTreeFileT(t, attrs, "*.bin binary\n"+mergeAttributesBegin+"\n*_gen.go merge=forge-generated\n"+mergeAttributesEnd+"\n")
		return repo
	}
	snapshot := func(t *testing.T, repo string) string {
		t.Helper()
		common := strings.TrimSpace(gitT(t, repo, "rev-parse", "--path-format=absolute", "--git-common-dir"))
		config, _ := os.ReadFile(filepath.Join(common, "config"))
		attrs, _ := os.ReadFile(filepath.Join(common, "info", "attributes"))
		return string(config) + "\x00" + string(attrs)
	}

	earlier := executable(t, filepath.Join(t.TempDir(), "earlier", "forge"))
	q := shellQuote(earlier)
	olderShape := driverGuardPrefix + q + " ] && exec " + q + " merge-generated %O %A %B %L %P; " +
		"git merge-file --marker-size=%L -L ours -L base -L theirs %A %O %B; exit 1"
	if !driverCommandUsable(olderShape) || driverCommandCurrent(olderShape) {
		t.Fatalf("precondition: %q must be usable, in an older shape", olderShape)
	}

	repo := wiredClone(t, olderShape)
	before := snapshot(t, repo)
	var first strings.Builder
	ensureGeneratedMergeDriverTo(&first, repo)
	if after := snapshot(t, repo); after != before {
		t.Errorf("a writing command changed the shared git config of a clone whose driver works:\n--- before\n%s\n--- after\n%s", before, after)
	}
	if strings.Contains(first.String(), "Changed, for every worktree") {
		t.Errorf("the run announced a change to shared git config:\n%s", first.String())
	}
	// What install would still change is said, once per checkout and forge.
	for _, want := range []string{"left its git config alone", "merge-driver install", "does not all route yet", "into this forge's shape", "merge_driver: auto"} {
		if !strings.Contains(first.String(), want) {
			t.Errorf("the notice does not say %q:\n%s", want, first.String())
		}
	}
	var second strings.Builder
	ensureGeneratedMergeDriverTo(&second, repo)
	if second.Len() != 0 {
		t.Errorf("the notice is said once per checkout and forge version, said again:\n%s", second.String())
	}

	// The hand-off still finds the pinned forge with no per-pin key: a
	// driver of another pin installs nothing, the copy is already there.
	if got := gitConfig(t, repo, pinnedDriverSection+"."+forgeIdentity(pin)+".command"); got != "" {
		t.Errorf("the pin registered itself in the shared config: %q", got)
	}
	bin, err := installedForge(context.Background(), io.Discard, pin)
	if err != nil {
		t.Fatalf("a driver of another pin cannot reach the pinned forge without a registration: %v", err)
	}
	if !isExecutableFile(bin) {
		t.Errorf("the pinned forge's copy %s is not executable", bin)
	}

	// A clone whose driver is current and routes everything hears nothing.
	current := wiredClone(t, driverCommandLine(earlier, "forge"))
	if _, ok := writeMergeAttributes(current); !ok {
		t.Fatal("precondition: routes written")
	}
	before = snapshot(t, current)
	var quiet strings.Builder
	ensureGeneratedMergeDriverTo(&quiet, current)
	if quiet.Len() != 0 {
		t.Errorf("a clone with nothing to change was told something:\n%s", quiet.String())
	}
	if after := snapshot(t, current); after != before {
		t.Errorf("a current clone's shared git config changed:\n--- before\n%s\n--- after\n%s", before, after)
	}

	// A driver that cannot run — the forge it names is gone — is repaired,
	// and the repair is announced.
	broken := wiredClone(t, olderShape)
	if err := os.Remove(earlier); err != nil {
		t.Fatal(err)
	}
	var repaired strings.Builder
	ensureGeneratedMergeDriverTo(&repaired, broken)
	if got := gitConfig(t, broken, "merge.forge-generated.driver"); !strings.HasPrefix(got, "[ -x ") || !driverCommandUsable(got) {
		t.Errorf("a driver naming a gone forge was not repaired: %q", got)
	}
	if !strings.Contains(repaired.String(), "Changed, for every worktree") {
		t.Errorf("the repair must be announced:\n%s", repaired.String())
	}
}
