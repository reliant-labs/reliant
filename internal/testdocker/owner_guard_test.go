package testdocker

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

var (
	// A detached `docker run`: its container outlives a killed test binary.
	detachedRun = regexp.MustCompile(`"run",\s*(?:"--rm",\s*)?(?:"-d"|"--detach")|"-d",\s*"--rm"`)
	// A compose invocation (its `up` is then a stack that outlives the test).
	composeRun = regexp.MustCompile(`(?:"docker",\s*|\[\]string\{)"compose",`)
	k3dCreate  = regexp.MustCompile(`"cluster",\s*"create"`)
	// What labels a detached run: Labels(…) itself, or a variable holding it.
	labelled = regexp.MustCompile(`Labels\(|\blabels\.\.\.`)
)

// ownerGuardExempt is the test files that name a container-creating command
// without creating anything, each with why.
var ownerGuardExempt = map[string]string{
	"internal/k3dkmsg/kmsg_test.go":         "k3d create argv fixtures for the /dev/kmsg seam; no cluster is created",
	"internal/k3dkmsg/kmsg_host_test.go":    "k3d create argv fixtures for the /dev/kmsg seam; no cluster is created",
	"internal/cli/k3d_kmsg_test.go":         "createK3dCluster runs against stubbed seams; no cluster is created",
	"internal/cli/dev_cluster_cov_test.go":  "k3d is a fake script on PATH; no cluster is created",
	"internal/cli/cluster_phase_test.go":    "createK3dCluster and ensureDeclaredCluster run against stubbed seams",
	"internal/cli/kubeconfig_lock_test.go":  "an argv rewrite under test; nothing is run",
	"internal/storage/daemon_scope_test.go": "detached run literals are scope.args argv fixtures only; no container is created by them",
}

// TestTestContainersCarryOwnerLabels keeps every container a forge test
// starts reapable once its test binary is killed: a detached `docker run`
// carries Labels, a compose stack ComposeLabels, a k3d cluster
// K3dRuntimeLabels, and the test reaps its own suite's left-behind clusters
// first (ReapStaleK3d), so a killed run's cluster goes on the next run. Without them a killed run's ClickHouse, OpenBao and k3d
// containers ran for days on a shared CI host (2026-12-17), because nothing
// could prove their owner gone (owner.go).
//
// It reads test files, and the test-support packages beside them (a package
// named *test, such as obsbackend/obstest), as text.
func TestTestContainersCarryOwnerLabels(t *testing.T) {
	var found []string
	eachTestFile(t, func(rel, src string) { found = append(found, unlabelledContainers(rel, src)...) })
	sort.Strings(found)
	if len(found) > 0 {
		t.Errorf("these tests start containers a reaper cannot trace to their owner process:\n\n  %s\n\n"+
			"Label them (internal/testdocker):\n"+
			"  docker run -d:        append(args, testdocker.Labels(\"<suite>\")...)\n"+
			"  docker compose up:    -f testdocker.ComposeLabels(t, \"<suite>\", <services>...) after the project's own -f\n"+
			"  k3d cluster create:   append(args, testdocker.K3dRuntimeLabels(\"<suite>\")...), after\n"+
			"                        testdocker.ReapStaleK3d(t, \"<suite>\", \"<cluster name prefix>\")\n"+
			"A test that only names such a command (a stubbed runner) goes in ownerGuardExempt with why.",
			strings.Join(found, "\n  "))
	}
}

// eachTestFile calls visit with every test file of the module and every file
// of a test-support package, ownerGuardExempt's aside.
func eachTestFile(t *testing.T, visit func(rel, src string)) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root %s: %v", root, err)
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "testdata", "vendor", ".forge", ".tools":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if _, ok := ownerGuardExempt[rel]; ok || strings.HasPrefix(rel, "internal/testdocker/") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.HasSuffix(path, "_test.go") && !testSupportPackage.Match(src) {
			return nil
		}
		visit(rel, string(src))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var testSupportPackage = regexp.MustCompile(`(?m)^package \w+test$`)

// unlabelledContainers is file's container-creating calls that carry no
// owner labels, as "file:line: what" (a whole-file finding names line 1's
// file only).
func unlabelledContainers(file, src string) []string {
	var out []string
	lines := strings.Split(src, "\n")
	for _, loc := range detachedRun.FindAllStringIndex(src, -1) {
		line := strings.Count(src[:loc[0]], "\n")
		// The flags are built in one statement: look a few lines either side.
		window := strings.Join(lines[max(0, line-3):min(len(lines), line+6)], "\n")
		if !labelled.MatchString(window) {
			out = append(out, file+":"+itoa(int64(line+1))+": detached docker run without testdocker.Labels")
		}
	}
	if composeRun.MatchString(src) && strings.Contains(src, `"up"`) && !strings.Contains(src, "ComposeLabels(") {
		out = append(out, file+": docker compose up without testdocker.ComposeLabels")
	}
	if k3dCreate.MatchString(src) && !strings.Contains(src, "K3dRuntimeLabels(") {
		out = append(out, file+": k3d cluster create without testdocker.K3dRuntimeLabels")
	}
	if k3dCreate.MatchString(src) && !strings.Contains(src, "ReapStaleK3d(") {
		out = append(out, file+": k3d cluster create without testdocker.ReapStaleK3d")
	}
	return out
}

func TestUnlabelledContainers(t *testing.T) {
	for _, c := range []struct {
		name, src string
		want      int
	}{
		{"labelled run", `args := append([]string{"run", "-d", "--name", n}, testdocker.Labels("x")...)`, 0},
		{"labels variable", "labels := testdocker.Labels(\"x\")\nrun(append([]string{\"run\", \"-d\"}, labels...)...)", 0},
		{"bare run", `exec.Command("docker", "run", "-d", "--rm", "--name", n, img)`, 1},
		{"rm first", `exec.Command("docker", "run", "--rm", "-d", img)`, 1},
		{"foreground run", `exec.Command("docker", "run", "--rm", img)`, 0},
		{"compose up", `exec.Command("docker", append([]string{"compose", "-p", p}, a...)...); compose("up", "-d")`, 1},
		{"labelled compose", `exec.Command("docker", "compose", "up"); testdocker.ComposeLabels(t, "x", "svc")`, 0},
		{"k3d create", `k3dkmsg.AddArgs([]string{"cluster", "create", name})`, 2},
		{"labelled k3d", `append([]string{"cluster", "create", name}, testdocker.K3dRuntimeLabels("x")...)`, 1},
		{"labelled and reaped k3d", `testdocker.ReapStaleK3d(t, "x", "fx"); append([]string{"cluster", "create", name}, testdocker.K3dRuntimeLabels("x")...)`, 0},
	} {
		if got := unlabelledContainers("f_test.go", c.src); len(got) != c.want {
			t.Errorf("%s: unlabelledContainers = %q; want %d finding(s)", c.name, got, c.want)
		}
	}
}
