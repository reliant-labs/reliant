package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Forge reports dd6cf383 and e2d09484: a forge built into a chat's scratch
// directory (or a temporary worktree-verification build) recorded its own
// path in the clone's shared .git/config, where every worktree's driver reads
// it, and the path was gone with the scratch directory. A build of a local
// tree never names itself in the driver: the pinned one names a durable copy,
// any other names nothing, and a +dirty build names nothing at all.

// scratchForge writes an executable the way `go build -o <scratch>/forge`
// does — outside the temp directory, so it is not refused as ephemeral — and
// makes it the binary the driver wiring sees, a local build at version with
// a durable-copy cache of the test's own. It returns the binary and the cache.
func scratchForge(t *testing.T, version string, local bool) (exe, cache string) {
	t.Helper()
	exe = filepath.Join(t.TempDir(), "scratch", "forge")
	writeTreeFileT(t, exe, "#!/bin/sh\n# a scratch build\n")
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	// t.TempDir() is under the temp directory, which ephemeralExecutable
	// refuses outright; move the temp directory elsewhere so the binary
	// reads as a scratch path, as it does on a real machine. Windows reads
	// TMP/TEMP rather than TMPDIR.
	movedTemp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, movedTemp)
	}
	if got := os.TempDir(); got != movedTemp {
		t.Fatalf("os.TempDir() = %q, want %q", got, movedTemp)
	}
	cache = t.TempDir()
	prevExe, prevID, prevVer, prevCache, prevLocal := mergeDriverExecutable, mergeDriverIdentity, mergeDriverVersion, mergeDriverCacheDir, mergeDriverLocalBuild
	t.Cleanup(func() {
		mergeDriverExecutable, mergeDriverIdentity, mergeDriverVersion, mergeDriverCacheDir, mergeDriverLocalBuild = prevExe, prevID, prevVer, prevCache, prevLocal
	})
	mergeDriverExecutable = func() (string, error) { return exe, nil }
	mergeDriverIdentity = func() string { return forgeIdentity(version) }
	mergeDriverVersion = func() string { return version }
	mergeDriverCacheDir = func() (string, error) { return cache, nil }
	mergeDriverLocalBuild = func() bool { return local }
	return exe, cache
}

const scratchVersion = "v1.13.2-0.20261128120000-a87eae2c981d"

func TestMergeDriverCommand_NeverNamesALocalBuildsOwnPath(t *testing.T) {
	t.Run("not the pin: names nothing", func(t *testing.T) {
		_, cache := scratchForge(t, scratchVersion, true)
		if command, ok := mergeDriverCommand(false); ok {
			t.Errorf("a local build that is not the pin became a driver: %q", command)
		}
		if entries, _ := os.ReadDir(cache); len(entries) != 0 {
			t.Errorf("a local build that is not the pin copied itself: %v", entries)
		}
	})
	t.Run("the pin: names a durable copy", func(t *testing.T) {
		exe, cache := scratchForge(t, scratchVersion, true)
		command, ok := mergeDriverCommand(true)
		durable := filepath.Join(cache, "a87eae2c981d", "forge")
		if !ok || !strings.HasPrefix(command, "[ -x '"+durable+"' ] ") {
			t.Fatalf("command %q (ok %v), want the durable copy %s", command, ok, durable)
		}
		if strings.Contains(command, exe) {
			t.Errorf("the command names the scratch build %s: %q", exe, command)
		}
		if body, err := os.ReadFile(durable); err != nil || string(body) != "#!/bin/sh\n# a scratch build\n" {
			t.Errorf("durable copy = %q, %v", body, err)
		}
	})
	t.Run("a modified working tree: names nothing, even as the pin", func(t *testing.T) {
		_, cache := scratchForge(t, scratchVersion+"+dirty", true)
		if command, ok := mergeDriverCommand(true); ok {
			t.Errorf("a +dirty build became a driver: %q", command)
		}
		if entries, _ := os.ReadDir(cache); len(entries) != 0 {
			t.Errorf("a +dirty build filed a copy of itself under its commit's identity: %v", entries)
		}
	})
	t.Run("a dirty go run build: names nothing", func(t *testing.T) {
		_, cache := fakeGoRunForge(t, "a87eae2c981d")
		prev := mergeDriverVersion
		t.Cleanup(func() { mergeDriverVersion = prev })
		mergeDriverVersion = func() string { return scratchVersion + "+dirty" }
		if command, ok := mergeDriverCommand(true); ok {
			t.Errorf("a +dirty go run build became a driver: %q", command)
		}
		if entries, _ := os.ReadDir(cache); len(entries) != 0 {
			t.Errorf("a +dirty go run build copied itself: %v", entries)
		}
	})
	t.Run("a module build at a stable path names itself, as before", func(t *testing.T) {
		exe, cache := scratchForge(t, scratchVersion, false)
		// The driver resolves executable paths, including Windows 8.3 temp
		// directory names (RUNNER~1), before recording them in git config.
		exe, err := filepath.EvalSymlinks(exe)
		if err != nil {
			t.Fatal(err)
		}
		command, ok := mergeDriverCommand(true)
		if !ok || !strings.HasPrefix(command, "[ -x '"+exe+"' ] ") {
			t.Errorf("command %q (ok %v), want %s", command, ok, exe)
		}
		if entries, _ := os.ReadDir(cache); len(entries) != 0 {
			t.Errorf("a module build copied itself: %v", entries)
		}
	})
}

// --allow-version-skew runs this forge for the command; it does not make this
// forge the project's. A merge honours it, the wiring does not.
func TestMergeDriverSkew_OverrideAppliesToMergesOnly(t *testing.T) {
	setPinCheck(t, true)
	t.Setenv(allowVersionSkewEnv, "1")
	if _, _, skewed := mergeDriverSkew("."); skewed {
		t.Error("under the override a merge is still handed to the pin")
	}
	if _, _, skewed := mergeDriverPinCheck("."); !skewed {
		t.Error("the override hid the skew from the driver wiring")
	}
}

// The report's run: a clean local build that is not the pin, run with
// FORGE_ALLOW_VERSION_SKEW=1 in a clone forge already wires, wrote
// forge-merge-driver.<its commit>.command naming its scratch path into the
// shared config. It now writes neither that nor the driver command.
func TestWireGeneratedMergeDriver_ScratchBuildUnderOverrideRecordsNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("builds real git repositories; runs in task test")
	}
	repo := pinTestRepo(t)
	exe, cache := scratchForge(t, scratchVersion, true)
	setPinCheck(t, true)
	t.Setenv(allowVersionSkewEnv, "1")

	var notice strings.Builder
	wireGeneratedMergeDriver(&notice, filepath.Join(repo, "svc"), true)

	if got := gitConfig(t, repo, pinnedDriverSection+".a87eae2c981d.command"); got != "" {
		t.Errorf("the scratch build registered itself: %q", got)
	}
	if got := gitConfig(t, repo, "merge.forge-generated.driver"); got != "" {
		t.Errorf("the scratch build became the driver: %q", got)
	}
	all, _ := exec.Command("git", "-C", repo, "config", "--list").Output()
	if strings.Contains(string(all), exe) || strings.Contains(notice.String(), exe) {
		t.Errorf("the scratch path %s reached git config:\n%s\n%s", exe, all, notice.String())
	}
	if entries, _ := os.ReadDir(cache); len(entries) != 0 {
		t.Errorf("a forge that is not the pin copied itself: %v", entries)
	}
}
