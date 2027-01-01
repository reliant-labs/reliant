package kclplugin

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	kclinstall "kcl-lang.io/lib/go/install"
)

// TestRuntimeLoadsFromThisForgesOwnEntry: the native loader shares one
// directory between every KCL build on a machine, and a forge on another
// KCL release rewriting it is how a render ran on the wrong KCL (forge bug
// 1412da5b). The library this process maps must be the one in its own
// libkcl@<version>-…-<sha256> entry, whatever the shared directory holds,
// which stays untouched, and KCL_LIB_HOME must be back as it was once
// loaded, so a kcl CLI forge runs later cannot write into the entry.
//
// Runs in a fresh process, so this test, not another, is the first load.
func TestRuntimeLoadsFromThisForgesOwnEntry(t *testing.T) {
	if root := os.Getenv("KCLPLUGIN_ENTRY_CHILD"); root != "" {
		if err := Probe(); err != nil {
			t.Fatalf("Probe: %v", err)
		}
		if got := os.Getenv("KCL_LIB_HOME"); got != root {
			t.Errorf("KCL_LIB_HOME = %q after the load, want it restored to %q", got, root)
		}
		maps, err := os.ReadFile("/proc/self/maps")
		if err != nil {
			t.Fatal(err)
		}
		var mapped []string
		for _, line := range strings.Split(string(maps), "\n") {
			if strings.HasSuffix(line, "/libkcl.so") {
				fields := strings.Fields(line)
				mapped = append(mapped, fields[len(fields)-1])
			}
		}
		if len(mapped) == 0 {
			t.Fatalf("no libkcl.so mapped:\n%s", maps)
		}
		prefix := filepath.Join(root, "libkcl@"+kclinstall.KCL_VERSION+"-"+runtime.GOOS+"-"+runtime.GOARCH+"-")
		for _, m := range mapped {
			if !strings.HasPrefix(m, prefix) {
				t.Errorf("mapped %s, want this forge's entry %s…", m, prefix)
			}
		}
		return
	}
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc/self/maps")
	}
	if testing.Short() {
		t.Skip("re-execs the test binary")
	}
	// A shared directory claiming this release but holding other bytes:
	// the loader would have loaded it as is.
	root := t.TempDir()
	shared := map[string]string{
		"kcl.version": kclinstall.KCL_VERSION + "-" + runtime.GOOS + "-" + runtime.GOARCH,
		"libkcl.so":   "another KCL release's library",
	}
	for name, body := range shared {
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestRuntimeLoadsFromThisForgesOwnEntry$", "-test.v")
	cmd.Env = append(os.Environ(), "KCLPLUGIN_ENTRY_CHILD="+root, "KCL_LIB_HOME="+root)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	for name, body := range shared {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != body {
			t.Errorf("the shared %s was touched (%q, %v): another forge may be loading it", name, got, err)
		}
	}
}
