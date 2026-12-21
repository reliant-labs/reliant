package testdocker

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// K3dStaleAfter is how long every node of a test's k3d cluster must have been
// stopped before ReapStaleK3d deletes the cluster. It is the disk janitor's
// JANITOR_K3D_HOURS (control-plane scripts/disk-janitor), so a run and the
// janitor agree on what is left behind.
const K3dStaleAfter = 6 * time.Hour

// k3dClusterLabel is the label k3d puts on every container of a cluster,
// naming the cluster.
const k3dClusterLabel = "k3d.cluster"

// ReapStaleK3d deletes the k3d clusters an earlier run of owner's suite left
// behind when it was killed before its cleanup ran (an exit 137 under gate
// load skips t.Cleanup): a cluster whose node containers carry owner's label
// (K3dRuntimeLabels), or, for one made before that label, carry no owner
// label at all and are named "<prefix>-<digits>", the name the suite gives its
// clusters. Call it before the suite's `k3d cluster create`, so a killed run
// is reaped by the next one.
//
// A cluster goes only when every node container has exited (or never
// started), the most recent of them stopped more than K3dStaleAfter ago, and
// no node names a process still alive on this host (HostLabel, PIDLabel). A
// running node keeps the cluster whatever its age: another run of the suite,
// in another worktree, may be using it. Failures are logged, not failed;
// reaping is housekeeping, not the test.
func ReapStaleK3d(t testing.TB, owner, prefix string) {
	t.Helper()
	mustOwner(t, owner)
	if prefix == "" {
		t.Fatalf("testdocker: ReapStaleK3d(%q) needs the suite's cluster name prefix", owner)
	}
	out, err := exec.Command("docker", "ps", "-aq", "--no-trunc", "--filter", "label="+k3dClusterLabel).Output()
	if err != nil {
		t.Logf("testdocker: listing k3d containers: %v", err)
		return
	}
	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return
	}
	label := func(k string) string { return `{{index .Config.Labels "` + k + `"}}` }
	format := strings.Join([]string{label(k3dClusterLabel), "{{.State.Status}}", "{{.Created}}", "{{.State.FinishedAt}}",
		label(OwnerLabel), label(HostLabel), label(PIDLabel)}, "\t")
	out, err = exec.Command("docker", append([]string{"container", "inspect", "-f", format}, ids...)...).Output()
	if err != nil {
		// A container removed between the two calls fails the whole inspect;
		// the next run judges again.
		t.Logf("testdocker: inspecting k3d containers: %v", err)
		return
	}
	stale := staleK3dClusters(string(out), owner, prefix, time.Now(), K3dStaleAfter, self(), processAlive)
	if len(stale) == 0 {
		return
	}
	// k3d delete updates kubeconfig too. Keep that read-modify-write off the
	// caller's config, which another suite may be updating concurrently.
	dir, err := os.MkdirTemp("", "testdocker-k3d-*")
	if err != nil {
		t.Logf("testdocker: isolating k3d kubeconfig: %v", err)
		return
	}
	defer func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Logf("testdocker: removing private k3d kubeconfig: %v", err)
		}
	}()
	for _, name := range stale {
		cmd := exec.Command("k3d", "cluster", "delete", name)
		cmd.Env = append(cmd.Environ(), "KUBECONFIG="+filepath.Join(dir, "config"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Logf("testdocker: deleting %s's stale k3d cluster %s: %v\n%s", owner, name, err, out)
			continue
		}
		// A registry made beside the cluster carries its name; k3d leaves it.
		// Never forced: docker refuses to remove one still running.
		_ = exec.Command("docker", "rm", "-v", "k3d-"+name+"-registry").Run()
		t.Logf("testdocker: deleted %s's k3d cluster %s, every node stopped more than %s ago", owner, name, K3dStaleAfter)
	}
}

// k3dNode is one container of a k3d cluster, as ReapStaleK3d reads it.
type k3dNode struct {
	status   string
	created  time.Time
	finished time.Time
	owner    string
	host     string
	pid      string
}

// staleK3dClusters reads `cluster<TAB>status<TAB>created<TAB>finished<TAB>owner<TAB>host<TAB>pid`
// lines, one per k3d container, and returns the names of owner's clusters
// left behind (ReapStaleK3d's rule), sorted.
func staleK3dClusters(out, owner, prefix string, now time.Time, after time.Duration, here origin, alive func(pid int) bool) []string {
	byName := map[string][]k3dNode{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimRight(line, "\r"), "\t")
		if len(f) < 7 || f[0] == "" {
			continue
		}
		n := k3dNode{status: f[1], owner: f[4], host: f[5], pid: strings.TrimSpace(f[6])}
		var ok bool
		if n.created, ok = parseCreated(f[2]); !ok {
			// A node whose age cannot be read keeps its cluster: a zero
			// time here would read as the oldest possible.
			n.status = "unreadable"
		}
		n.finished, _ = parseCreated(f[3])
		byName[f[0]] = append(byName[f[0]], n)
	}
	named := regexp.MustCompile(`^` + regexp.QuoteMeta(prefix) + `-[0-9]+$`)
	var stale []string
	for name, nodes := range byName {
		if k3dClusterStale(name, nodes, owner, named, now, after, here, alive) {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	return stale
}

func k3dClusterStale(name string, nodes []k3dNode, owner string, named *regexp.Regexp, now time.Time, after time.Duration, here origin, alive func(pid int) bool) bool {
	labelled := false
	for _, n := range nodes {
		switch n.owner {
		case owner:
			labelled = true
		case "":
		default:
			return false // another suite's
		}
	}
	if !labelled && !named.MatchString(name) {
		return false
	}
	var stopped time.Time // when the cluster's last node stopped
	for _, n := range nodes {
		switch n.status {
		case "exited", "dead", "created":
		default:
			return false // running, paused, restarting, or unreadable
		}
		if here.host != "" && n.host == here.host {
			if pid, err := strconv.Atoi(n.pid); err == nil && pid > 0 && alive(pid) {
				return false // its run is still going on this host
			}
		}
		// A node that never started has docker's zero FinishedAt: it last ran
		// when it was made.
		last := n.created
		if n.finished.After(last) {
			last = n.finished
		}
		if last.After(stopped) {
			stopped = last
		}
	}
	return now.Sub(stopped) > after
}
