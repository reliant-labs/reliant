// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"bufio"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// ledgerRecord is a record of forge's release ledger under a home.
const ledgerRecord = ".forge/ledger/app/prod.jsonl"

// writeLedger puts one record in the ledger under home.
func writeLedger(t *testing.T, home string) {
	t.Helper()
	record := filepath.Join(home, ledgerRecord)
	require.NoError(t, os.MkdirAll(filepath.Dir(record), 0o700))
	require.NoError(t, os.WriteFile(record, []byte("one\n"), 0o600))
}

// idpToken is where a local identity provider's token appears under a home.
const idpToken = ".forge/idp/localhost_5432_zitadel/pat.txt"

// emptyIdpPlan is the plan of a command started in home/work.
func emptyIdpPlan(t *testing.T, home string) Plan {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Join(home, "work"), 0o755))
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("FORGE_HOME", "")
	return buildPlan(DefaultPlan(), planEnv{home: home, cwd: filepath.Join(home, "work"), env: []string{"HOME=" + home}})
}

// readsLateToken starts a command with plan, writes a token under home on the
// host once the command has said that it runs, and returns what the command
// then prints for the token under each of homes. The command also tries to
// change the release ledger under each.
func readsLateToken(t *testing.T, plan Plan, home string, homes ...string) string {
	t.Helper()
	var sh strings.Builder
	sh.WriteString("echo running; read -r _\n")
	for _, h := range homes {
		sh.WriteString("{ echo two >>'" + filepath.Join(h, ledgerRecord) + "'; rm -rf '" + h + "/.forge/ledger'; } 2>/dev/null\n")
		sh.WriteString("ls -A '" + h + "/.forge/idp' && echo listed; cat '" + filepath.Join(h, idpToken) + "'\n")
	}
	sh.WriteString("echo done\n")
	cmd := exec.Command("bash", "-c", sh.String())
	cmd.Dir = filepath.Join(home, "work")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home} //nolint:forbidigo // the test's own PATH for the command under test
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.Empty(t, Apply(cmd, selfPath(t), plan))
	defer Release(cmd)
	require.NoError(t, cmd.Start())
	out := bufio.NewScanner(stdout)
	require.True(t, out.Scan(), "the command did not start: %v", out.Err())
	require.Equal(t, "running", out.Text())

	token := filepath.Join(home, idpToken)
	require.NoError(t, os.MkdirAll(filepath.Dir(token), 0o700))
	require.NoError(t, os.WriteFile(token, []byte("late-token\n"), 0o600))
	_, err = stdin.Write([]byte("\n"))
	require.NoError(t, err)
	var lines []string
	for out.Scan() {
		lines = append(lines, out.Text())
	}
	require.NoError(t, out.Err())
	require.NoError(t, cmd.Wait())
	return strings.Join(lines, "\n")
}

// tree is every path under dir.
func tree(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, rel)
		return err
	}))
	return out
}

// ~/.forge/idp is the command's own and empty also when the host has none: a
// token that appears on the host while the command runs is not in its view,
// and the sandbox makes nothing on the host for it.
func TestSandbox_AnIdpDirectoryThatAppearsLaterIsNotReadable(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	for _, tc := range []struct {
		name       string
		ledger     bool
		noOverlays bool
	}{
		{name: "no ~/.forge"},
		{name: "no ~/.forge/idp", ledger: true},
		{name: "no overlays", ledger: true, noOverlays: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.noOverlays {
				saved := overlayResult
				overlayResult = errors.New("refused by the test")
				t.Cleanup(func() { overlayResult = saved })
			}
			newHome := func() string {
				home, err := filepath.EvalSymlinks(t.TempDir())
				require.NoError(t, err)
				if tc.ledger {
					writeLedger(t, home)
				}
				return home
			}

			// What a command leaves on the host, without the empty directory
			// and with it.
			var left [2][]string
			for i := range left {
				home := newHome()
				plan := emptyIdpPlan(t, home)
				require.Equal(t, []string{filepath.Join(home, ".forge/idp")}, plan.Empty)
				if i == 0 {
					plan.Empty = nil
				}
				out, code := run(t, plan, "ls -A '"+home+"/.forge'")
				require.Zero(t, code, out)
				if i == 1 {
					assert.Contains(t, out, "idp")
				}
				left[i] = tree(t, home)
			}
			assert.Equal(t, left[0], left[1], "the empty directory left something on the host")
			assert.NotContains(t, left[1], ".forge/idp")

			home := newHome()
			out := readsLateToken(t, emptyIdpPlan(t, home), home, home)
			assert.Equal(t, "listed\ndone", out, "the directory is there, empty, and the token is not in it")
			assert.FileExists(t, filepath.Join(home, idpToken), "the host keeps the token it wrote")
			if tc.ledger {
				got, err := os.ReadFile(filepath.Join(home, ledgerRecord))
				require.NoError(t, err)
				assert.Equal(t, "one\n", string(got), "the command changed the release ledger")
			}
		})
	}
}

// The same through a second mount of the disk the home is on. That mount needs
// a mount namespace of the test's own, so the test re-executes itself under
// unshare, as TestSandbox_ALinkedTargetIsReadOnlyThroughItsOtherMounts does.
func TestSandbox_TheIdpDirectoryIsEmptyThroughItsOtherMounts(t *testing.T) {
	testkit.Slow(t, "re-executes the test under unshare and builds real user, mount and PID namespaces")
	if os.Getenv(aliasMountEnv) != "" {
		idpThroughAnotherMount(t)
		return
	}
	if err := exec.Command("unshare", "--user", "--map-root-user", "--mount", "true").Run(); err != nil {
		t.Skipf("this host cannot make the second mount (unshare --user --mount: %v)", err)
	}
	requireSandbox(t)
	cmd := exec.Command("unshare", "--user", "--map-root-user", "--mount", "--propagation", "private",
		selfPath(t), "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), aliasMountEnv+"=1") //nolint:forbidigo // the re-executed test needs this one's environment
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "--- SKIP") {
		t.Skipf("skipped inside the second mount namespace:\n%s", out)
	}
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "--- PASS", "%s", out)
}

func idpThroughAnotherMount(t *testing.T) {
	requireSandbox(t)
	for _, tc := range []string{"absent", "present"} {
		// Under this checkout, not /tmp: the command's /tmp is private.
		root, err := os.MkdirTemp(".", ".credsandbox-idp-")
		require.NoError(t, err)
		root, err = filepath.Abs(root)
		require.NoError(t, err)
		t.Cleanup(func() { _ = os.RemoveAll(root) })
		home, second := filepath.Join(root, "home"), filepath.Join(root, "disk")
		writeLedger(t, home)
		require.NoError(t, os.MkdirAll(second, 0o755))
		if tc == "present" {
			require.NoError(t, os.MkdirAll(filepath.Join(home, ".forge", "idp"), 0o700))
		}
		require.NoError(t, unix.Mount(home, second, "", unix.MS_BIND, ""), "binding %s at %s", home, second)
		t.Cleanup(func() { _ = unix.Unmount(second, unix.MNT_DETACH) })

		out := readsLateToken(t, emptyIdpPlan(t, home), home, home, second)
		assert.Equal(t, "listed\nlisted\ndone", out, "~/.forge/idp %s at the start", tc)
		got, err := os.ReadFile(filepath.Join(home, ledgerRecord))
		require.NoError(t, err)
		assert.Equal(t, "one\n", string(got), "the command changed the release ledger")
	}
}
