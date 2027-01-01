package testdocker

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// k3dRow is one `docker container inspect` line as ReapStaleK3d formats it.
func k3dRow(cluster, status string, created, finished time.Time, owner, host, pid string) string {
	ts := func(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
	return strings.Join([]string{cluster, status, ts(created), ts(finished), owner, host, pid}, "\t") + "\n"
}

func TestStaleK3dClusters(t *testing.T) {
	never := time.Time{} // docker's FinishedAt for a container that never started
	h := func(hours int) time.Time { return labelNow.Add(-time.Duration(hours) * time.Hour) }
	const owner = "cli-k3d-ml-kueue"
	alive := func(pid int) bool { return pid == 777 }
	out := "" +
		// owner's, every node exited 10h ago: goes
		k3dRow("fkue-1", "exited", h(12), h(10), owner, "box-b", "1") +
		k3dRow("fkue-1", "exited", h(12), h(10), owner, "box-b", "1") +
		// made before the label, named by the suite: goes
		k3dRow("fkue-2", "exited", h(12), h(10), "", "", "") +
		// never started, made 10h ago: goes
		k3dRow("fkue-3", "created", h(10), never, owner, "", "") +
		// a running node keeps it, however old
		k3dRow("fkue-4", "exited", h(48), h(40), owner, "", "") +
		k3dRow("fkue-4", "running", h(48), never, owner, "", "") +
		// the last node stopped 1h ago
		k3dRow("fkue-5", "exited", h(12), h(10), owner, "", "") +
		k3dRow("fkue-5", "exited", h(12), h(1), owner, "", "") +
		// its test process is alive on this host
		k3dRow("fkue-6", "exited", h(12), h(10), owner, here.host, "777") +
		// another suite's, even under the suite's name
		k3dRow("fkue-7", "exited", h(12), h(10), "cli-k3d-ml-spares", "", "") +
		// unlabelled and not the suite's name
		k3dRow("dev", "exited", h(12), h(10), "", "", "") +
		k3dRow("fkue-x", "exited", h(12), h(10), "", "", "") +
		k3dRow("other-fkue-8", "exited", h(12), h(10), "", "", "") +
		// owner's label under any name: goes
		k3dRow("renamed", "exited", h(12), h(10), owner, "", "") +
		// a dead process on this host does not keep it
		k3dRow("fkue-9", "dead", h(12), h(10), owner, here.host, "778") +
		// an unreadable creation time keeps it
		"fkue-10\texited\tsoon\t" + h(10).Format(time.RFC3339Nano) + "\t" + owner + "\t\t\n" +
		"short\tline\n"
	got := staleK3dClusters(out, owner, "fkue", labelNow, K3dStaleAfter, here, alive)
	want := []string{"fkue-1", "fkue-2", "fkue-3", "fkue-9", "renamed"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("staleK3dClusters = %q; want %q", got, want)
	}
}

func TestStaleK3dClustersWaitsTheWholeStaleAge(t *testing.T) {
	stopped := labelNow.Add(-K3dStaleAfter)
	out := k3dRow("fmlr-1", "exited", stopped.Add(-time.Hour), stopped, "x", "", "")
	if got := staleK3dClusters(out, "x", "fmlr", labelNow, K3dStaleAfter, here, processAlive); len(got) != 0 {
		t.Errorf("a cluster stopped exactly K3dStaleAfter ago was reaped: %q", got)
	}
	if got := staleK3dClusters(out, "x", "fmlr", labelNow.Add(time.Second), K3dStaleAfter, here, processAlive); !slices.Equal(got, []string{"fmlr-1"}) {
		t.Errorf("a cluster stopped just over K3dStaleAfter ago was kept: %q", got)
	}
}

func TestReapStaleK3d(t *testing.T) {
	old := time.Now().Add(-10 * time.Hour)

	t.Run("deletes the stale cluster and its registry, and only it", func(t *testing.T) {
		f := installFakeDocker(t, map[string]fakeReply{
			"ps": {Stdout: "id1\nid2\n"},
			"container inspect": {Stdout: k3dRow("fray-1", "exited", old, old, "", "", "") +
				k3dRow("fray-2", "running", old, time.Time{}, "", "", "")},
		})
		l := &logTB{TB: t}
		ReapStaleK3d(l, "cli-k3d-ml-kuberay", "fray")

		ps := f.find(t, "ps")
		if !slices.Contains(ps, "label=k3d.cluster") {
			t.Errorf("listing must be k3d's containers, argv = %v", ps)
		}
		if in := f.find(t, "container", "inspect"); in == nil || !slices.Equal(in[len(in)-2:], []string{"id1", "id2"}) {
			t.Errorf("inspect argv = %v, want it to name every listed container", in)
		}
		var deletes [][]string
		for _, c := range f.calls(t) {
			if len(c) > 2 && c[0] == "k3d" && c[2] == "delete" {
				deletes = append(deletes, c)
			}
		}
		if !reflect.DeepEqual(deletes, [][]string{{"k3d", "cluster", "delete", "fray-1"}}) {
			t.Errorf("k3d deletes = %v, want only fray-1", deletes)
		}
		if rm := f.find(t, "rm"); !slices.Equal(rm, []string{"rm", "-v", "k3d-fray-1-registry"}) {
			t.Errorf("registry removal = %v, want an unforced rm of fray-1's registry", rm)
		}
		if got := strings.Join(l.logs, "\n"); !strings.Contains(got, "deleted cli-k3d-ml-kuberay's k3d cluster fray-1") {
			t.Errorf("logs = %q, want the deletion", got)
		}
	})

	for _, explicit := range []bool{false, true} {
		name := "default kubeconfig"
		if explicit {
			name = "explicit kubeconfig"
		}
		t.Run("preserves caller's "+name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			config := filepath.Join(home, ".kube", "config")
			if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
				t.Fatal(err)
			}
			const original = "caller's shared contexts\n"
			if err := os.WriteFile(config, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("KUBECONFIG", "")
			if explicit {
				t.Setenv("KUBECONFIG", config)
			}
			installFakeDocker(t, map[string]fakeReply{
				"ps":                {Stdout: "id1\n"},
				"container inspect": {Stdout: k3dRow("fray-1", "exited", old, old, "x", "", "")},
				"k3d cluster":       {WriteKubeconfig: true},
			})
			l := &logTB{TB: t}
			ReapStaleK3d(l, "x", "fray")
			if !strings.Contains(strings.Join(l.logs, "\n"), "deleted x's k3d cluster fray-1") {
				t.Fatalf("reaping did not complete: %v", l.logs)
			}
			got, err := os.ReadFile(config)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != original {
				t.Errorf("caller's kubeconfig changed: %q", got)
			}
		})
	}

	t.Run("no k3d containers runs no inspect", func(t *testing.T) {
		f := installFakeDocker(t, nil)
		ReapStaleK3d(&logTB{TB: t}, "x", "fray")
		if c := f.find(t, "container", "inspect"); c != nil {
			t.Errorf("inspect ran with nothing listed: %v", c)
		}
	})

	t.Run("a failing delete is logged, not fatal, and keeps the registry", func(t *testing.T) {
		f := installFakeDocker(t, map[string]fakeReply{
			"ps":                {Stdout: "id1\n"},
			"container inspect": {Stdout: k3dRow("fray-1", "exited", old, old, "x", "", "")},
			"k3d cluster":       {Stderr: "cannot delete\n", Exit: 1},
		})
		l := &logTB{TB: t}
		ReapStaleK3d(l, "x", "fray")
		if got := strings.Join(l.logs, "\n"); !strings.Contains(got, "deleting x's stale k3d cluster fray-1") || !strings.Contains(got, "cannot delete") {
			t.Errorf("logs = %q, want the delete failure with k3d's output", got)
		}
		if l.fatal != "" {
			t.Errorf("a delete failure was fatal: %s", l.fatal)
		}
		if rm := f.find(t, "rm"); rm != nil {
			t.Errorf("the registry was removed though the cluster was not: %v", rm)
		}
	})

	t.Run("a failing inspect is logged and deletes nothing", func(t *testing.T) {
		f := installFakeDocker(t, map[string]fakeReply{
			"ps":                {Stdout: "id1\n"},
			"container inspect": {Stderr: "No such container: id1\n", Exit: 1},
		})
		l := &logTB{TB: t}
		ReapStaleK3d(l, "x", "fray")
		if !strings.Contains(strings.Join(l.logs, "\n"), "inspecting k3d containers") {
			t.Errorf("logs = %v, want the inspect failure", l.logs)
		}
		if c := f.find(t, "k3d"); c != nil {
			t.Errorf("k3d ran after a failed inspect: %v", c)
		}
	})

	t.Run("an empty prefix is fatal before docker runs", func(t *testing.T) {
		f := installFakeDocker(t, nil)
		l := &logTB{TB: t}
		runFatal(l, func() { ReapStaleK3d(l, "x", "") })
		if !strings.Contains(l.fatal, "prefix") {
			t.Errorf("fatal = %q, want a prefix complaint", l.fatal)
		}
		if c := f.calls(t); len(c) != 0 {
			t.Errorf("docker ran for an empty prefix: %v", c)
		}
	})
}
