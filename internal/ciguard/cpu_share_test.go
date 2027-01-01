//go:build !windows

// scripts/ci-cpu-share.sh is bash over a Unix host's cgroups, so the file
// builds for every OS but Windows rather than skipping there at run time.

package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// `task ci` runs a dozen steps at once, and each sized itself to the whole
// machine: three gates on one 48-CPU host each ran 48 wide. The gate now runs
// on pkg/hostslot's DefaultShare for the heavy-slot holders running when it
// starts (scripts/ci-cpu-share.sh), unless FORGE_HEAVY_SHARE or an exported
// GOMAXPROCS already says, and each step on a part of it. These run the script
// under bash with a fake nproc (32), a fake forge printing the slot status, and
// a fake cgroup tree.
//
// The child reads a copy of the script this process wrote, so the short tier's
// cache sees an edit to it.
func TestGateCPUShare(t *testing.T) {
	requireBash4(t)
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not on PATH: the script reads the slot status with it")
	}
	src := readText(t, filepath.Join("..", "..", "scripts", "ci-cpu-share.sh"))
	for _, tc := range []struct {
		name string
		// holders is the slot status's holder count; "" makes forge fail.
		holders string
		// child and parent are the cgroups' cpu.max ("" for none).
		child, parent string
		mem           string
		env           []string
		want          string
	}{
		{"alone keeps the machine", "0", "", "", "128", nil, "32 share of 32 CPUs (nproc), 128 GiB, 1 busy"},
		{"inside its own slot", "1", "", "", "128", []string{"FORGE_SLOT_HELD=tok"}, "32 share of 32 CPUs (nproc), 128 GiB, 1 busy"},
		{"four busy, memory-bound", "3", "", "", "64", nil, "6 share of 32 CPUs (nproc), 64 GiB, 4 busy"},
		{"four busy, CPU-bound", "3", "", "", "512", nil, "12 share of 32 CPUs (nproc), 512 GiB, 4 busy"},
		{"memory unknown", "3", "", "", "0", nil, "12 share of 32 CPUs (nproc), 0 GiB, 4 busy"},
		{"many busy floors at 2", "40", "", "", "512", nil, "2 share of 32 CPUs (nproc), 512 GiB, 41 busy"},
		{"status unreadable", "", "", "", "128", nil, "16 share of 32 CPUs (nproc), 128 GiB, heavy-slot holders unreadable, assumed 3"},
		{"cpu.max shrinks the machine", "0", "400000 100000", "", "128", nil, "4 share of 4 CPUs (cgroup cpu.max), 128 GiB, 1 busy"},
		{"tighter ancestor", "0", "800000 100000", "200000 100000", "128", nil, "2 share of 2 CPUs (cgroup cpu.max), 128 GiB, 1 busy"},
		{"fractional quota", "0", "150000 100000", "", "128", nil, "1 share of 1 CPUs (cgroup cpu.max), 128 GiB, 1 busy"},
		{"GOMAXPROCS wins", "3", "", "", "64", []string{"GOMAXPROCS=10"}, "10 GOMAXPROCS from the environment"},
		{"GOMAXPROCS above the quota", "0", "400000 100000", "", "64", []string{"GOMAXPROCS=10"}, "4 GOMAXPROCS from the environment"},
		{"GOMAXPROCS not a count", "3", "", "", "64", []string{"GOMAXPROCS=0"}, "6 share of 32 CPUs (nproc), 64 GiB, 4 busy"},
		{"FORGE_HEAVY_SHARE wins", "3", "", "", "64", []string{"GOMAXPROCS=10", "FORGE_HEAVY_SHARE=20"}, "20 FORGE_HEAVY_SHARE"},
		{"FORGE_HEAVY_SHARE off", "3", "", "", "64", []string{"FORGE_HEAVY_SHARE=off"}, "0 FORGE_HEAVY_SHARE=off"},
		{"FORGE_HEAVY_SHARE auto", "3", "", "", "64", []string{"FORGE_HEAVY_SHARE=auto"}, "6 share of 32 CPUs (nproc), 64 GiB, 4 busy"},
		// Unreadable or garbage inputs still give a number: forge#3121 printed
		// an empty share when nproc printed nothing (reliant#3959 reverted the
		// same shape of bug in reliant's merge gate).
		{"status prints nothing", "none", "", "", "128", nil, "16 share of 32 CPUs (nproc), 128 GiB, heavy-slot holders unreadable, assumed 3"},
		{"status holders null", "null", "", "", "128", nil, "16 share of 32 CPUs (nproc), 128 GiB, heavy-slot holders unreadable, assumed 3"},
		{"memory not a count", "3", "", "", "1x", nil, "12 share of 32 CPUs (nproc), 0 GiB, 4 busy"},
		{"garbage cpu.max", "0", "abc 100000", "400000 0", "128", nil, "32 share of 32 CPUs (nproc), 128 GiB, 1 busy"},
		{"nproc prints nothing", "0", "", "", "128", []string{"NPROC_EMPTY=1"}, "4 share of 4 CPUs (nproc), 128 GiB, 1 busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			cg := filepath.Join(dir, "cg")
			for _, d := range []string{bin, filepath.Join(cg, "parent", "child")} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			forge := "#!/bin/sh\nexit 1\n"
			switch tc.holders {
			case "":
			case "none":
				forge = "#!/bin/sh\n:\n"
			case "null":
				forge = "#!/bin/sh\necho '{\"holders\": null}'\n"
			default:
				forge = "#!/bin/sh\njq -n --argjson n " + tc.holders + " '{class: \"heavy\", slots: 16, holders: [range($n) | {slot: .}]}'\n"
			}
			nproc := "#!/bin/sh\necho 32\n"
			files := map[string]string{
				filepath.Join(bin, "forge"):    forge,
				filepath.Join(dir, "share.sh"): src,
			}
			if slices.Contains(tc.env, "NPROC_EMPTY=1") {
				// No CPU count from nproc or sysctl at all.
				nproc = "#!/bin/sh\n:\n"
				files[filepath.Join(bin, "sysctl")] = "#!/bin/sh\nexit 1\n"
			}
			files[filepath.Join(bin, "nproc")] = nproc
			if tc.child != "" {
				files[filepath.Join(cg, "parent", "child", "cpu.max")] = tc.child + "\n"
			}
			if tc.parent != "" {
				files[filepath.Join(cg, "parent", "cpu.max")] = tc.parent + "\n"
			}
			for path, body := range files {
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", filepath.Join(dir, "share.sh"))
			env := []string{"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
				"CI_CPU_SHARE_CGROUP_ROOT=" + cg, "CI_CPU_SHARE_CGROUP=/parent/child", "CI_CPU_SHARE_MEM_GIB=" + tc.mem}
			cmd.Env = append(env, tc.env...)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("ci-cpu-share.sh: %v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("ci-cpu-share.sh = %q, want %q", got, tc.want)
			}
		})
	}

	// The gate runs on it, test-short on half.
	premerge := readText(t, premergeScript)
	for _, want := range []string{"< <(scripts/ci-cpu-share.sh)", "export GOMAXPROCS=", "test_short() { GOMAXPROCS=$test_procs "} {
		if !strings.Contains(premerge, want) {
			t.Errorf("%s does not contain %q: the gate must size its steps from scripts/ci-cpu-share.sh", premergeScript, want)
		}
	}
}
