// Copyright (c) 2026 Reliant Labs
package cgroupmem

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// In a container the memory is its limit's, and what its files hold can be
// had back.
func TestMachineMemoryIsTheContainersWhereThatIsLess(t *testing.T) {
	root := t.TempDir()
	write := func(path, content string) string {
		t.Helper()
		file := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	meminfo := write("meminfo", "MemTotal:       134217728 kB\nMemFree: 1 kB\nMemAvailable:   67108864 kB\n")
	self := write("self", "0::/daemon/self\n")
	if total, available, ok := machineMemory(meminfo, filepath.Join(root, "none"), self); !ok || total != 128*gib || available != 64*gib {
		t.Fatalf("the machine's: %d, %d, %v", total/gib, available/gib, ok)
	}
	write("fs/daemon/memory.max", fmt.Sprint(16*gib))
	write("fs/daemon/memory.current", fmt.Sprint(14*gib))
	write("fs/daemon/memory.stat", fmt.Sprintf("anon %d\ninactive_file %d\n", 10*gib, 4*gib))
	total, available, ok := machineMemory(meminfo, filepath.Join(root, "fs"), self)
	if !ok || total != 16*gib || available != 6*gib {
		t.Fatalf("the container's: %d, %d, %v; want 16 and 6 GiB", total/gib, available/gib, ok)
	}
	if _, _, ok := machineMemory(filepath.Join(root, "missing"), root, self); ok {
		t.Fatal("known without /proc/meminfo")
	}
}

// What a cgroup has left under memory.high does not count the files the
// kernel can drop, and one without that limit has no answer.
func TestUnderHigh(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		"memory.current": fmt.Sprint(99 * gib), "memory.high": fmt.Sprint(100 * gib),
		"memory.stat": fmt.Sprintf("anon %d\nactive_file %d\n", 69*gib, 30*gib),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if high, left, ok := NewReader(dir).UnderHigh(); !ok || high != 100*gib || left != 31*gib {
		t.Fatalf("UnderHigh = %d, %d GiB, %v; want 100 and 31", high/gib, left/gib, ok)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory.high"), []byte("max\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := NewReader(dir).UnderHigh(); ok {
		t.Fatal("a cgroup without memory.high has one")
	}
}
