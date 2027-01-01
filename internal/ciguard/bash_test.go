package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The CI scripts under test run on Linux and use bash 4 (mapfile, declare -A).
// macOS ships bash 3.2, so TestMain puts Homebrew's bash first on PATH there
// when it is installed, and requireBash4 skips the tests that need it when not.

func TestMain(m *testing.M) {
	// macOS's temp directory is reached through a symlink, which the scripts
	// resolve; resolve it here too, so paths compare equal.
	if tmp, err := filepath.EvalSymlinks(os.TempDir()); err == nil && tmp != os.TempDir() {
		_ = os.Setenv("TMPDIR", tmp)
	}
	os.Exit(runWithModernBash(m))
}

func runWithModernBash(m *testing.M) int {
	if runtime.GOOS != "darwin" || bashIsModern("bash") {
		return m.Run()
	}
	for _, bash := range []string{"/opt/homebrew/bin/bash", "/usr/local/bin/bash"} {
		if !bashIsModern(bash) {
			continue
		}
		// bash alone, not its directory: nothing else on PATH changes.
		dir, err := os.MkdirTemp("", "ciguard-bash")
		if err != nil {
			break
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if os.Symlink(bash, filepath.Join(dir, "bash")) == nil {
			_ = os.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
		break
	}
	return m.Run()
}

func bashIsModern(bash string) bool {
	return exec.Command(bash, "-c", "((BASH_VERSINFO[0] >= 4))").Run() == nil
}

// requireBash4 skips a test of a bash 4 script on a Mac with only bash 3.2.
// Anywhere else an old or missing bash fails the test, so CI cannot lose it.
func requireBash4(t *testing.T) {
	t.Helper()
	if bashIsModern("bash") {
		return
	}
	if runtime.GOOS == "darwin" {
		t.Skip("the script needs bash 4 and macOS ships 3.2: brew install bash")
	}
	t.Fatal("the script needs bash 4 or later on PATH")
}

// linkHostTools links each tool the host has into dir, for a fixture whose
// PATH is dir and the system directories: macOS keeps some of them elsewhere
// (flock in Homebrew's bin, sha256sum in /sbin).
func linkHostTools(t *testing.T, dir string, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		path, err := exec.LookPath(tool)
		if err != nil || strings.HasPrefix(path, "/usr/bin/") || strings.HasPrefix(path, "/bin/") {
			continue
		}
		if err := os.Symlink(path, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
}
