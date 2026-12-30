// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// coveredDirEnv and nestedCoverHomeEnv name the fixture to the re-executed half
// of the two tests below that run in namespaces of their own.
const (
	coveredDirEnv      = "CREDSANDBOX_TEST_COVERED_DIR"
	nestedCoverHomeEnv = "CREDSANDBOX_TEST_NESTED_COVER_HOME"
)

// A mount that a later mount on a directory above it covers stays in the mount
// table, and no path reaches it: makeReadOnly leaves it out instead of failing
// on the plain directory its path now names. Every mount a path does reach is
// still made read-only, the ones on the covering mount included.
func TestMakeReadOnly_ACoveredMountIsLeftOutAndAReachableOneIsReadOnly(t *testing.T) {
	if dir := os.Getenv(coveredDirEnv); dir != "" {
		// dir/covered is mounted, then dir is covered by a mount that has a
		// plain directory of that name and a mount of its own beside it.
		covered, reachable := filepath.Join(dir, "covered"), filepath.Join(dir, "reachable")
		require.NoError(t, unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""))
		require.NoError(t, unix.Mount("tmpfs", covered, "tmpfs", 0, ""))
		require.NoError(t, unix.Mount("tmpfs", dir, "tmpfs", 0, ""))
		require.NoError(t, os.Mkdir(covered, 0o755))
		require.NoError(t, os.Mkdir(reachable, 0o755))
		require.NoError(t, unix.Mount("tmpfs", reachable, "tmpfs", 0, ""))
		require.NoError(t, os.WriteFile(filepath.Join(reachable, "before"), nil, 0o600))

		require.NoError(t, makeReadOnly(dir))

		for _, d := range []string{dir, covered, reachable} {
			assert.ErrorIs(t, os.WriteFile(filepath.Join(d, "after"), nil, 0o600), unix.EROFS, "%s", d)
		}
		return
	}
	requireSandbox(t)
	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "covered"), 0o755))
	cmd := exec.Command(selfPath(t), "-test.v", "-test.run=^"+t.Name()+"$")
	// An empty directory, for TestMain's check of what tests leave.
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), coveredDirEnv+"="+dir) //nolint:forbidigo // the re-executed test needs this one's environment
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	namespaces(cmd.SysProcAttr)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "--- PASS", "%s", out)
}

// Only a mount the table proves covered is left out: one a path still reaches
// stays in, however it is stacked.
func TestUncovered_LeavesOutOnlyWhatALaterMountCovers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		table []string
		want  []string // the IDs that stay
	}{
		{"a mount on a directory above covers it, and what is mounted on it", []string{
			`1 0 8:1 / / rw - ext4 /dev/d rw`,
			`2 1 8:1 /a/b /a/b rw - ext4 /dev/d rw`,
			`3 2 8:1 /a/b/c /a/b/c rw - ext4 /dev/d rw`,
			`4 1 0:50 / /a rw - overlay overlay rw`,
			`5 4 0:51 / /a/d rw - tmpfs tmpfs rw`,
		}, []string{"1", "4", "5"}},
		{"a mount stacked on a directory covers what was mounted in it", []string{
			`1 0 8:1 / / rw - ext4 /dev/d rw`,
			`2 1 8:1 /a /a rw - ext4 /dev/d rw`,
			`3 2 0:51 / /a/b rw - tmpfs tmpfs rw`,
			`4 2 8:1 /a /a rw - ext4 /dev/d rw`,
			`5 4 0:51 / /a/b rw - tmpfs tmpfs rw`,
		}, []string{"1", "2", "4", "5"}},
		{"mounts beside each other and inside each other stay", []string{
			`1 0 8:1 / / rw - ext4 /dev/d rw`,
			`2 1 0:51 / /a rw - tmpfs tmpfs rw`,
			`3 2 0:52 / /a/b rw - tmpfs tmpfs rw`,
			`4 1 0:53 / /ab rw - tmpfs tmpfs rw`,
			`5 2 0:54 / /a/bc rw - tmpfs tmpfs rw`,
		}, []string{"1", "2", "3", "4", "5"}},
		{"a mount over the root hides nothing from a process rooted below it", []string{
			`1 0 8:1 / / rw - ext4 /dev/d rw`,
			`2 1 0:51 / /a rw - tmpfs tmpfs rw`,
			`3 1 0:52 / / rw - tmpfs tmpfs rw`,
		}, []string{"1", "2", "3"}},
		{"a mount whose parent the table does not list stays", []string{
			`7 3 0:51 / /a/b rw - tmpfs tmpfs rw`,
			`8 4 0:52 / /a rw - tmpfs tmpfs rw`,
		}, []string{"7", "8"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, m := range uncovered(parseMounts(strings.Join(tc.table, "\n"))) {
				got = append(got, m.id)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// A PR check runs its tests in a sandbox, and some of them start one of their
// own over a directory the outer one already keeps private. The outer one's
// hand-off inside that directory makes the kernel refuse the inner overlay, so
// the inner one makes the directory read-only; the mounts the outer overlay
// covers there are not part of that.
func TestSandbox_StartsInsideAnotherWhoseOverlayCoversMounts(t *testing.T) {
	if home := os.Getenv(nestedCoverHomeEnv); home != "" {
		startInnerSandboxOverCoveredMounts(t, home)
		return
	}
	requireSandbox(t)
	if err := overlayAvailable(); err != nil {
		t.Skipf("no overlay to cover the outer sandbox's mounts with: %v", err)
	}
	home := fakeHome(t)
	shared := filepath.Join(home, "shared")
	require.NoError(t, os.MkdirAll(filepath.Join(shared, "handoff"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(shared, "store"), 0o755))
	policy := filepath.Join(shared, "store", "policy.json")
	require.NoError(t, os.WriteFile(policy, []byte("{}"), 0o600))
	// An empty directory to start in, for TestMain's check of what tests leave.
	empty := filepath.Join(home, "work", "empty")
	require.NoError(t, os.Mkdir(empty, 0o755))
	// The outer sandbox's /tmp is private, and go test builds this binary there.
	self, err := os.ReadFile(selfPath(t))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(home, "work", "credsandbox.test"), self, 0o755))

	cmd := exec.Command("bash", "-c", `cd "`+empty+`" || exit 97; exec ../credsandbox.test -test.v -test.run='^`+t.Name()+`$'`)
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, nestedCoverHomeEnv + "=" + home, //nolint:forbidigo // the test's own PATH for the command under test
		RequiredEnv + "=" + os.Getenv(RequiredEnv)} //nolint:forbidigo // the gate's explicit request, not the host's state
	require.Empty(t, Apply(cmd, selfPath(t), Plan{
		// The read-only file is a mount, and so is the directory holding it,
		// which the overlay then covers.
		ReadOnly:    []string{policy},
		Overlay:     []Overlay{{Path: shared, Cache: true}},
		Passthrough: []string{filepath.Join(shared, "handoff")},
	}))
	b, err := cmd.CombinedOutput()
	out := string(b)
	require.NoError(t, err, "%s", out)
	if strings.Contains(out, "--- SKIP") {
		t.Skipf("skipped inside the outer sandbox:\n%s", out)
	}

	assert.Contains(t, out, "inner rc=0", "the inner sandbox did not run its command")
	assert.Contains(t, out, "shared: read-only")
	assert.Contains(t, out, "store: read-only")
	assert.Contains(t, out, "handoff: read-only")
}

// startInnerSandboxOverCoveredMounts is the re-executed half of the test above:
// inside the outer sandbox, it runs a command in one of its own.
func startInnerSandboxOverCoveredMounts(t *testing.T, home string) {
	requireSandbox(t)
	cmd := exec.Command("bash", "-c", `
for d in shared shared/store shared/handoff; do
  if (echo x > "$d/inner") 2>/dev/null; then echo "${d##*/}: writable"; else echo "${d##*/}: read-only"; fi
done`)
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} //nolint:forbidigo // the test's own PATH for the command under test
	require.Empty(t, Apply(cmd, selfPath(t), Plan{Overlay: []Overlay{{Path: filepath.Join(home, "shared"), Cache: true}}}))
	out, _ := cmd.CombinedOutput() // its status is in what the outer half reads
	t.Logf("inner rc=%d\n%s", cmd.ProcessState.ExitCode(), out)
}
