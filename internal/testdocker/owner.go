package testdocker

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// The owner labels: which test process a container belongs to, in a form a
// reaper on the same host can prove dead.
//
//	forge.test.owner.host   the kernel boot id and pid namespace of the owner
//	forge.test.owner.pid    its pid
//	forge.test.owner.start  its start time (/proc/<pid>/stat field 22)
//
// WHY. A test removes its containers in t.Cleanup, which never runs when the
// test binary is killed (SIGKILL, `timeout -k`, a -timeout panic, an agent
// session ending). forge's ClickHouse, OpenBao, ClickStack and k3d test
// containers ran for days on a shared CI host that way (2026-12-17), one at
// 82% CPU for 8 days. HostLabel and PIDLabel let ReapStale spare a live run on
// the next run of the same suite, but a hostname is shared across pid
// namespaces and a pid is reused, so neither proves a process gone. The triple
// names one process for the life of the kernel: control-plane's disk janitor
// force-removes any container carrying OwnerPIDLabel whose owner it can prove
// dead (same host key, and the pid gone or started at another time).
//
// The keys and value formats are a contract with control-plane
// (internal/testdocker/owner.go, scripts/lib/gate-containers.sh): change them
// there and here together, or not at all. Where /proc cannot say (not Linux)
// the owner labels are omitted, and such a resource falls back to ReapStale's
// age rule.
const (
	OwnerHostLabel  = "forge.test.owner.host"
	OwnerPIDLabel   = "forge.test.owner.pid"
	OwnerStartLabel = "forge.test.owner.start"
)

// procOwner is pid's host key and start time, or two empty strings where
// /proc cannot say.
func procOwner(pid int) (host, start string) {
	host, ok := procHostKey()
	if !ok {
		return "", ""
	}
	start, err := procStart(pid)
	if err != nil {
		return "", ""
	}
	return host, start
}

// procHostKey names the process table a pid belongs to: the kernel's boot id
// plus the pid namespace, e.g. "3b1f…/pid:[4026531836]".
func procHostKey() (string, bool) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", false
	}
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return "", false
	}
	return hostKey(string(boot), ns)
}

// hostKey joins a boot_id file's contents and a pid namespace link. A part
// that is empty, or that would not survive a label value (a newline, a tab,
// or the '@' and '=' k3d's --runtime-label splits on), yields no key.
func hostKey(boot, ns string) (string, bool) {
	boot = strings.TrimSpace(boot)
	key := boot + "/" + ns
	if boot == "" || ns == "" || strings.ContainsAny(key, "\t\n\r@=") {
		return "", false
	}
	return key, true
}

// procStart reads field 22 (starttime) of /proc/<pid>/stat.
func procStart(pid int) (string, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	return parseStatStart(string(b))
}

// parseStatStart reads starttime out of a /proc/<pid>/stat line. The comm
// field before it may hold spaces and parentheses, so fields are counted
// after the last ')'.
func parseStatStart(stat string) (string, error) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return "", errors.New("testdocker: unreadable /proc stat")
	}
	// After ')': field 3 (state) onward, so starttime (22) is index 19.
	f := strings.Fields(stat[i+1:])
	if len(f) < 20 {
		return "", errors.New("testdocker: short /proc stat")
	}
	if _, err := strconv.ParseUint(f[19], 10, 64); err != nil {
		return "", fmt.Errorf("testdocker: /proc stat starttime %q: %w", f[19], err)
	}
	return f[19], nil
}

// ownerPairs is the owner labels naming o, as KEY=VALUE, or none where o
// does not carry all three.
func ownerPairs(o origin) []string {
	if o.procHost == "" || o.pid <= 0 || o.start == "" {
		return nil
	}
	return []string{
		OwnerHostLabel + "=" + o.procHost,
		OwnerPIDLabel + "=" + strconv.Itoa(o.pid),
		OwnerStartLabel + "=" + o.start,
	}
}

// K3dRuntimeLabels is the `k3d cluster create` flags that put owner's labels
// (LabelPairs) on every node container of the cluster, so a k3d cluster a
// killed test left behind is reaped like any other test container.
func K3dRuntimeLabels(owner string) []string {
	return k3dRuntimeLabelArgs(LabelPairs(owner))
}

func k3dRuntimeLabelArgs(pairs []string) []string {
	var args []string
	for _, p := range pairs {
		// KEY=VALUE@NODEFILTER: "all" is every node (servers, agents and the
		// load balancer when there is one), and matches a cluster of any shape.
		args = append(args, "--runtime-label", p+"@all")
	}
	return args
}

// ComposeLabels writes a compose override file that puts owner's labels
// (LabelPairs) on each of services' containers, and returns its path: pass it
// as a second `-f` after the project's own compose file, so a compose stack a
// killed test left behind is reaped like any other test container, without
// touching the file under test. List services with `docker compose config
// --services`.
func ComposeLabels(t testing.TB, owner string, services ...string) string {
	t.Helper()
	mustOwner(t, owner)
	if len(services) == 0 {
		t.Fatal("testdocker: ComposeLabels needs at least one service")
	}
	path := filepath.Join(t.TempDir(), "forge-test-labels.compose.yml")
	if err := atomicfile.WriteFile(path, []byte(composeOverride(LabelPairs(owner), services)), 0o644); err != nil {
		t.Fatalf("testdocker: writing the compose label override: %v", err)
	}
	return path
}

// composeOverride is a compose file labelling services with pairs. Every
// string is double-quoted: Go's quoting of these is valid YAML.
func composeOverride(pairs, services []string) string {
	var b strings.Builder
	b.WriteString("services:\n")
	for _, s := range services {
		fmt.Fprintf(&b, "  %s:\n    labels:\n", strconv.Quote(s))
		for _, p := range pairs {
			fmt.Fprintf(&b, "      - %s\n", strconv.Quote(p))
		}
	}
	return b.String()
}
