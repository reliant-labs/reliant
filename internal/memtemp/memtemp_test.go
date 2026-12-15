// Copyright (c) 2025 Reliant Labs
package memtemp

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

// deadPID is above Linux's pid_max ceiling (2^22), so no process has it.
const deadPID = 2147483646

// On a machine with a usable tmpfs the directory is in it, and an fsync there
// is immediate. Elsewhere it is an ordinary temp dir: the test still works.
func TestDirIsInMemoryWhereTheMachineHasTmpfs(t *testing.T) {
	dir := Dir(t)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		t.Fatalf("Dir returned %q, not a directory: %v", dir, err)
	}
	if !usable(root) {
		t.Skipf("%s is not a usable tmpfs here; Dir fell back to %s", root, dir)
	}
	if filepath.Dir(dir) != root {
		t.Fatalf("Dir = %q, want a directory in %s", dir, root)
	}
	// 50 fsyncs on the shared disk took up to 40s under load; on tmpfs they
	// are microseconds. Ask the filesystem what it is rather than timing it.
	if !usable(dir) {
		t.Errorf("%s is not on a tmpfs: not in memory", dir)
	}
}

// Dir's directory is gone once its test is.
func TestDirIsRemovedWithItsTest(t *testing.T) {
	var dir string
	t.Run("user", func(t *testing.T) { dir = Dir(t) })
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("%s outlived its test (stat: %v)", dir, err)
	}
}

// Reap removes what a dead test process left and nothing else: not a live
// process's directory, not one whose name is not Dir's, not a file, and not a
// fresh one from another pid namespace (whose pids read as dead from here) or
// one named before Dir recorded the namespace.
func TestReapRemovesOnlyDeadProcessesDirectories(t *testing.T) {
	if alive(deadPID) {
		t.Skip("this platform cannot tell a dead pid from a live one; Dir never reaps here")
	}
	base := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(base, name)
		if err := os.MkdirAll(filepath.Join(p, "sub"), 0o700); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale := func(p string) string {
		old := time.Now().Add(-staleAfter - time.Hour)
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
		return p
	}
	here := prefix + "ns" + pidNamespace() + "-"
	other := prefix + "ns" + pidNamespace() + "1-"
	dead := mk(here + strconv.Itoa(deadPID) + "-abc")
	live := mk(here + strconv.Itoa(os.Getpid()) + "-abc")
	otherNS := mk(other + strconv.Itoa(deadPID) + "-abc")
	staleOtherNS := stale(mk(other + strconv.Itoa(deadPID) + "-def"))
	legacy := mk(prefix + strconv.Itoa(deadPID) + "-abc")
	staleLegacy := stale(mk(prefix + strconv.Itoa(deadPID) + "-def"))
	foreign := stale(mk("someone-elses-" + strconv.Itoa(deadPID) + "-abc"))
	noPID := stale(mk(prefix + "notapid-abc"))
	file := filepath.Join(base, here+strconv.Itoa(deadPID)+"-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	got := Reap(base)
	slices.Sort(got)
	want := []string{dead, staleOtherNS, staleLegacy}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("Reap removed %v, want only %v", got, want)
	}
	for _, p := range []string{live, otherNS, legacy, foreign, noPID, file} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was removed: %v", filepath.Base(p), err)
		}
	}
}
