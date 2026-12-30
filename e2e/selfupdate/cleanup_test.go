// Copyright (c) 2026 Reliant Labs
//go:build linux

package selfupdate

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// directoryMaker is the first argument that makes this test binary play a
// probe's helper whose daemon is gone.
const directoryMaker = "make-directories"

// makeDirectories makes the directories of a probe's overlay under dir, the way
// the helper and the kernel do, again and again until it is killed.
func makeDirectories(dir string) {
	work := filepath.Join(dir, "x", "w", "work")
	for {
		_ = os.MkdirAll(work, 0o700)
		_ = os.Chmod(work, 0)
	}
}

// The cleanup ends a probe's helper that outlived its daemon before it clears
// the directories, or the helper makes them again and the test's own directory
// cannot be removed.
func TestCleanupEndsAHelperThatStillMakesDirectories(t *testing.T) {
	root := t.TempDir()
	d := &daemon{t: t, root: root, home: filepath.Join(root, "home"), exe: filepath.Join(root, "bin", "reliant")}
	probe := filepath.Join(root, "tmp", "reliant-credsandbox-probe-1")
	if err := os.MkdirAll(filepath.Dir(d.exe), 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := copyExecutable(self, d.exe); err != nil {
		t.Fatal(err)
	}
	helper := exec.Command(d.exe, directoryMaker, probe)
	helper.Env = []string{"PATH=/usr/bin:/bin"} // no HOME, as the probe starts its helper
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = helper.Wait(); close(exited) }()
	t.Cleanup(func() { _ = helper.Process.Kill(); <-exited })
	testkit.Eventually(t, "the helper makes directories", func() bool {
		fi, err := os.Stat(filepath.Join(probe, "x", "w", "work"))
		return err == nil && fi.Mode().Perm() == 0
	})

	d.cleanup()

	if err := os.RemoveAll(filepath.Join(root, "tmp")); err != nil {
		t.Fatal(err)
	}
}
