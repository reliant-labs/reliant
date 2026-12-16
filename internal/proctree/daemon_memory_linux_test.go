// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeMemoryTree lays out a cgroup filesystem under a temp dir: each entry
// of files is a path relative to it and the content of that control file.
func fakeMemoryTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

const (
	slice = "/system.slice"
	unit  = slice + "/reliant-daemon.service"
	self  = unit + "/self"
)

// systemdTree is ovh-build-1's layout: the daemon in <unit>/self, with the
// unit and its slice granting the protection given.
func systemdTree(t *testing.T, sliceMin, unitMin, unitMax string) string {
	return fakeMemoryTree(t, map[string]string{
		slice + "/memory.min": sliceMin, slice + "/memory.low": "0", slice + "/memory.max": "max",
		unit + "/memory.min": unitMin, unit + "/memory.low": "0", unit + "/memory.max": unitMax,
		self + "/memory.min": "0", self + "/memory.low": "0", self + "/memory.max": "max",
	})
}

// A big machine's daemon claims the full reservation, as memory.min and
// memory.low, and with every ancestor granting protection it holds.
func TestProtectDaemonMemoryClaimsTheReservation(t *testing.T) {
	root := systemdTree(t, "4294967296", "2147483648", "max")
	p, err := protectDaemonMemory(root, self, 125<<30)
	if err != nil {
		t.Fatal(err)
	}
	if p.bytes != daemonMemoryReserve || p.withheldBy != "" {
		t.Fatalf("protection = %+v, want %d bytes, held", p, daemonMemoryReserve)
	}
	for _, name := range []string{"memory.min", "memory.low"} {
		if got := readFile(t, filepath.Join(root, self, name)); got != "2147483648" {
			t.Fatalf("%s = %s, want 2147483648", name, got)
		}
	}
}

// The ancestor that voids the claim is named: a slice with no MemoryMin= is
// what a stock systemd host has.
func TestProtectDaemonMemoryNamesTheAncestorWithholdingIt(t *testing.T) {
	root := systemdTree(t, "0", "2147483648", "max")
	p, err := protectDaemonMemory(root, self, 125<<30)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(root, slice); p.withheldBy != want {
		t.Fatalf("withheldBy = %q, want %q", p.withheldBy, want)
	}
}

// A small pod keeps most of its memory for its commands: an eighth at most.
func TestProtectDaemonMemoryIsBoundedBySmallLimits(t *testing.T) {
	root := systemdTree(t, "0", "0", "4294967296")
	p, err := protectDaemonMemory(root, self, 125<<30)
	if err != nil {
		t.Fatal(err)
	}
	if p.bytes != 512<<20 {
		t.Fatalf("protection = %d, want %d (an eighth of the 4 GiB limit)", p.bytes, 512<<20)
	}
}

// An operator's larger reservation stands.
func TestProtectDaemonMemoryLeavesALargerReservation(t *testing.T) {
	root := systemdTree(t, "1", "1", "max")
	if err := os.WriteFile(filepath.Join(root, self, "memory.min"), []byte("8589934592\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := protectDaemonMemory(root, self, 125<<30)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(root, self, "memory.min")); got != "8589934592" || p.bytes != 8<<30 {
		t.Fatalf("memory.min = %s, protection %d: an operator's 8 GiB must stand", got, p.bytes)
	}
}

// Without the memory controller there is nothing to claim, and it says so.
func TestProtectDaemonMemoryWithoutTheController(t *testing.T) {
	root := fakeMemoryTree(t, map[string]string{self + "/cgroup.procs": ""})
	if _, err := protectDaemonMemory(root, self, 125<<30); err == nil ||
		!strings.Contains(err.Error(), "memory controller") {
		t.Fatalf("err = %v, want the memory controller named", err)
	}
}
