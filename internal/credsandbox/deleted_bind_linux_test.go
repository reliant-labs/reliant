// Copyright (c) 2025 Reliant Labs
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

// deletedBindHomeEnv and failingBindDirEnv name the fixture to the re-executed
// half of the two tests below.
const (
	deletedBindHomeEnv = "CREDSANDBOX_TEST_DELETED_BIND_HOME"
	failingBindDirEnv  = "CREDSANDBOX_TEST_FAILING_BIND_DIR"
)

// A PR check runs its tests in a sandbox, and some of them start one of their
// own. The outer one binds each file of the home by itself, so when the host
// replaces such a file by rename (less does it to ~/.lesshst) the outer one
// keeps the deleted file, which the kernel refuses to bind again. The inner one
// goes without it, instead of refusing every command.
func TestSandbox_StartsInsideAnotherWhoseBoundFileWasReplaced(t *testing.T) {
	if home := os.Getenv(deletedBindHomeEnv); home != "" {
		startInnerSandbox(t, home)
		return
	}
	requireSandbox(t)
	home := fakeHome(t)
	replaced := filepath.Join(home, ".lesshst")
	require.NoError(t, os.WriteFile(replaced, []byte("old\n"), 0o600))
	// Hidden by the inner sandbox alone: what makes it rebuild the home.
	require.NoError(t, os.WriteFile(filepath.Join(home, "inner-secret"), []byte("PAT-inner"), 0o600))
	gate := filepath.Join(home, "work", "gate")
	require.NoError(t, syscallMkfifo(gate))
	// An empty directory to start in, for TestMain's check of what tests leave.
	empty := filepath.Join(home, "work", "empty")
	require.NoError(t, os.Mkdir(empty, 0o755))
	// The outer sandbox's /tmp is private, and go test builds this binary there.
	self, err := os.ReadFile(selfPath(t))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(home, "work", "credsandbox.test"), self, 0o755))

	cmd := exec.Command("bash", "-c", `cd "`+empty+`" || exit 97; echo ready > ../ready; read -r _ < ../gate; exec ../credsandbox.test -test.v -test.run='^`+t.Name()+`$'`)
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, deletedBindHomeEnv + "=" + home, //nolint:forbidigo // the test's own PATH for the command under test
		RequiredEnv + "=" + os.Getenv(RequiredEnv)} //nolint:forbidigo // the gate's explicit request, not the host's state
	require.Empty(t, Apply(cmd, selfPath(t), planFor(home)))
	var b strings.Builder
	cmd.Stdout, cmd.Stderr = &b, &b
	require.NoError(t, cmd.Start())

	waitFor(t, filepath.Join(home, "work", "ready"))
	require.NoError(t, os.WriteFile(replaced+".tmp", []byte("new\n"), 0o600))
	require.NoError(t, os.Rename(replaced+".tmp", replaced))
	require.NoError(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	err = cmd.Wait()
	out := b.String()
	require.NoError(t, err, "%s", out)
	if strings.Contains(out, "--- SKIP") {
		t.Skipf("skipped inside the outer sandbox:\n%s", out)
	}

	assert.Contains(t, out, "inner rc=0", "the inner sandbox did not run its command")
	assert.Contains(t, out, "replaced: absent")
	assert.Contains(t, out, "secret: absent")
	assert.Contains(t, out, "kept: work # rc", "the entries beside it are still there")
	got, err := os.ReadFile(replaced)
	require.NoError(t, err)
	assert.Equal(t, "new\n", string(got), "a file the command made under the missing name reached the host")
}

// startInnerSandbox is the re-executed half of the test above: inside the outer
// sandbox, it runs a command in one of its own.
func startInnerSandbox(t *testing.T, home string) {
	requireSandbox(t)
	cmd := exec.Command("bash", "-c", `
[ -e .lesshst ] && echo "replaced: visible" || echo "replaced: absent"
[ -e inner-secret ] && echo "secret: visible" || echo "secret: absent"
echo "kept: $(cat work/a.txt) $(cat .bashrc)"
echo planted > .lesshst`)
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} //nolint:forbidigo // the test's own PATH for the command under test
	require.Empty(t, Apply(cmd, selfPath(t), Plan{Hide: []string{filepath.Join(home, "inner-secret")}}))
	out, _ := cmd.CombinedOutput() // its status is in what the outer half reads
	t.Logf("inner rc=%d\n%s", cmd.ProcessState.ExitCode(), out)
}

// Only a deleted file is left out: an entry that cannot be bound for any other
// reason stops the start. An unbindable mount stands in for one; the sandbox
// would make it bindable first, so the test calls rebuildWithout itself, in the
// namespaces the sandbox's init has.
func TestRebuildWithout_AnotherBindErrorStillStopsTheStart(t *testing.T) {
	if dir := os.Getenv(failingBindDirEnv); dir != "" {
		held := filepath.Join(dir, "held")
		require.NoError(t, unix.Mount(held, held, "", unix.MS_BIND, ""))
		require.NoError(t, unix.Mount("", held, "", unix.MS_UNBINDABLE, ""))
		err := rebuildWithout(dir, []string{"hidden"})
		require.ErrorIs(t, err, unix.EINVAL)
		assert.ErrorContains(t, err, "binding "+held)
		return
	}
	requireSandbox(t)
	dir := t.TempDir()
	for _, name := range []string{"held", "hidden"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	}
	cmd := exec.Command(selfPath(t), "-test.v", "-test.run=^"+t.Name()+"$")
	// An empty directory, for TestMain's check of what tests leave.
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), failingBindDirEnv+"="+dir) //nolint:forbidigo // the re-executed test needs this one's environment
	cmd.SysProcAttr = &syscall.SysProcAttr{}
	namespaces(cmd.SysProcAttr)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "--- PASS", "%s", out)
}

func TestDeleted_IsAFileThatIsGoneAndNotOneThatIsThere(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	assert.True(t, deleted(path), "nothing there")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	assert.False(t, deleted(path), "a file with a name")
	assert.False(t, deleted(filepath.Join(path, "x")), "a path that cannot be looked at")
}
