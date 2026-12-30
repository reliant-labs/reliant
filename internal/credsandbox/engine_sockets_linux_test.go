// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"bufio"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// engineRoot is a short directory outside the private /tmp: a socket's path
// is limited to about 100 bytes, and one in /tmp is out of view anyway.
func engineRoot(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	root, err := os.MkdirTemp(home, ".cs-")
	if err != nil {
		t.Skipf("needs a writable home: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	root, err = filepath.EvalSymlinks(root)
	require.NoError(t, err)
	return root
}

// listen answers ENGINE on a socket at path, in place of one that is there.
func listen(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	_ = os.Remove(path)
	l, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("ENGINE"))
			_ = c.Close()
		}
	}()
}

const askEngines = `echo running; read -r _
python3 - "$@" <<'P'
import socket, sys
for p in sys.argv[1:]:
    s = socket.socket(socket.AF_UNIX)
    try:
        s.connect(p); print(s.recv(9).decode())
    except OSError:
        print("no")
P
`

// reached starts a command with plan, calls meanwhile once the command has
// said that it runs, and returns what it then gets from each of sockets.
func reached(t *testing.T, plan *Plan, dir string, meanwhile func(), sockets ...string) string {
	t.Helper()
	cmd := exec.Command("bash", append([]string{"-c", askEngines, "ask"}, sockets...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir} //nolint:forbidigo // the test's own PATH for the command under test
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	if plan != nil {
		require.Empty(t, Apply(cmd, selfPath(t), *plan))
		defer Release(cmd)
	}
	require.NoError(t, cmd.Start())
	out := bufio.NewScanner(stdout)
	require.True(t, out.Scan(), "the command did not start: %v", out.Err())
	require.Equal(t, "running", out.Text())
	meanwhile()
	_, err = stdin.Write([]byte("\n"))
	require.NoError(t, err)
	var lines []string
	for out.Scan() {
		lines = append(lines, out.Text())
	}
	require.NoError(t, cmd.Wait())
	return strings.Join(lines, " ")
}

// A container engine's socket is out of the command's reach wherever the plan
// knows one: there when the command starts, missing, or replaced while it runs.
func TestSandbox_EngineSocketsStayHiddenWhenTheyAreRecreated(t *testing.T) {
	testkit.Slow(t, "runs commands in real user, mount and PID namespaces")
	requireSandbox(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3 to connect to a socket")
	}
	for _, start := range []string{"there", "missing"} {
		t.Run(start, func(t *testing.T) {
			root := engineRoot(t)
			work, runtime := filepath.Join(root, "work"), filepath.Join(root, "run")
			require.NoError(t, os.MkdirAll(work, 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(runtime, "systemd", "resolve"), 0o755))
			require.NoError(t, os.MkdirAll(filepath.Join(root, "o"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(root, "o", "beside"), nil, 0o600))
			sockets := []string{
				filepath.Join(runtime, "docker.sock"),
				filepath.Join(runtime, "podman", "podman.sock"),
				filepath.Join(runtime, "containerd", "containerd.sock"),
				filepath.Join(runtime, "user", "1", "docker.sock"),
				filepath.Join(root, "o", "d.sock"),             // DOCKER_HOST
				filepath.Join(root, "p", "podman.sock"),        // CONTAINER_HOST
				filepath.Join(root, "u", "docker.sock"),        // XDG_RUNTIME_DIR
				filepath.Join(root, "u", "podman/podman.sock"), // XDG_RUNTIME_DIR
			}
			for _, s := range sockets {
				if start == "there" {
					listen(t, s)
				}
			}
			t.Setenv("HOME", root)
			base := Plan{Runtime: runtime, Hide: runtimeHidden(runtime)}
			plan := buildPlan(base, planEnv{home: root, cwd: work, env: []string{"HOME=" + root}, daemonEnv: []string{
				"DOCKER_HOST=unix://" + sockets[4], "CONTAINER_HOST=unix://" + sockets[5], "XDG_RUNTIME_DIR=" + filepath.Join(root, "u"),
			}})
			require.Empty(t, plan.EngineConflicts)
			// The name resolver's, as for a command without a network: in a
			// directory that is kept.
			resolver := filepath.Join(runtime, resolverSocket)
			if start == "there" {
				listen(t, resolver)
			}
			sockets = append(sockets, resolver)
			plan.Sockets = append(plan.Sockets, resolver)
			replace := func() {
				for _, s := range sockets {
					listen(t, s)
				}
			}
			all := func(answer string) string {
				return strings.TrimSpace(strings.Repeat(answer+" ", len(sockets)))
			}
			if start == "there" {
				assert.Equal(t, all("no"), reached(t, &plan, work, func() {}, sockets...), "the engine as it was")
			}
			assert.Equal(t, all("no"), reached(t, &plan, work, replace, sockets...), "the engine made them while the command ran")
			assert.Equal(t, all("ENGINE"), reached(t, nil, work, func() {}, sockets...), "the control: without the sandbox they answer")

			out, code := run(t, plan, "ls '"+runtime+"' '"+runtime+"/systemd' '"+filepath.Join(root, "o")+"'")
			require.Zero(t, code, out)
			assert.Contains(t, out, "resolve")
			assert.Contains(t, out, "beside", "what lies beside a socket stays")
			assert.NotContains(t, out, "sock")
		})
	}
}

// The machine's own /run as a command gets it: names still resolve, and no
// engine's socket is there. The machine's engines are only looked for.
func TestSandbox_NamesResolveInThePrivateRuntimeDirectory(t *testing.T) {
	testkit.Slow(t, "runs a command in real user, mount and PID namespaces")
	requireSandbox(t)
	home := fakeHome(t)
	t.Setenv("HOME", home)
	plan := PlanFor(filepath.Join(home, "work"), []string{"HOME=" + home, "PATH=/usr/bin:/bin"}, Writable{})
	require.Equal(t, "/run", plan.Runtime)
	host, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		t.Skipf("this machine has no resolv.conf: %v", err)
	}
	out, code := run(t, plan, `for s in /run/docker.sock /var/run/docker.sock /run/containerd/containerd.sock /run/podman/podman.sock; do [ ! -e $s ] || echo "SOCKET $s"; done
getent hosts localhost >/dev/null && echo RESOLVES; cat /etc/resolv.conf`)
	require.Zero(t, code, out)
	assert.NotContains(t, out, "SOCKET")
	assert.Contains(t, out, "RESOLVES\n"+string(host))
}

// A socket whose directory must stay real refuses the command when it is the
// daemon's engine, and is the command's own when only its environment names it.
func TestBuildPlan_AnEngineSocketInTheCommandsOwnDirectory(t *testing.T) {
	m := newMachine(t)
	env := []string{"DOCKER_HOST=unix://" + filepath.Join(m.a, "d.sock")}
	want := filepath.Join(m.a, "d.sock")

	p := buildPlan(Plan{Runtime: "/run"}, planEnv{home: m.home, cwd: m.a, daemonEnv: env})
	assert.Equal(t, []string{want}, p.EngineConflicts)
	assert.Contains(t, engineRefusal(p.EngineConflicts), want)

	p = buildPlan(Plan{Runtime: "/run"}, planEnv{home: m.home, cwd: m.a, env: env})
	assert.Empty(t, p.EngineConflicts)
	assert.NotContains(t, p.Sockets, want)
	assert.Contains(t, p.Sockets, "/run/docker.sock")
}
