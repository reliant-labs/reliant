// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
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

// Every place a network service keeps the resolv.conf that /etc/resolv.conf
// links to stays readable in the private /run, and up to date when the service
// replaces the file while the command runs.
func TestSandbox_ResolvConfUnderThePrivateRuntimeDirectory(t *testing.T) {
	testkit.Slow(t, "runs a command in real user, mount and PID namespaces for each place")
	requireSandbox(t)
	for _, rel := range []string{
		"systemd/resolve/stub-resolv.conf", "systemd/resolve/resolv.conf", "NetworkManager/resolv.conf",
		"NetworkManager/no-stub-resolv.conf", "resolvconf/resolv.conf", "connman/resolv.conf",
	} {
		t.Run(rel, func(t *testing.T) {
			root := engineRoot(t)
			work, runtime := filepath.Join(root, "work"), filepath.Join(root, "run")
			conf, link := filepath.Join(runtime, rel), filepath.Join(root, "resolv.conf")
			require.NoError(t, os.MkdirAll(work, 0o755))
			require.NoError(t, os.MkdirAll(filepath.Dir(conf), 0o755))
			require.NoError(t, os.WriteFile(conf, []byte("nameserver 192.0.2.1\n"), 0o644))
			require.NoError(t, os.Symlink(filepath.Join("run", rel), link))
			t.Setenv("HOME", root)
			plan := buildPlan(Plan{Runtime: runtime, Hide: runtimeHidden(runtime)}, planEnv{home: root, cwd: work, env: []string{"HOME=" + root}})

			cmd := exec.Command("bash", "-c", `cat "$1"; read -r _; cat "$1"`, "read", link)
			cmd.Dir = work
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root} //nolint:forbidigo // the test's own PATH for the command under test
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			stdout, err := cmd.StdoutPipe()
			require.NoError(t, err)
			require.Empty(t, Apply(cmd, selfPath(t), plan))
			defer Release(cmd)
			require.NoError(t, cmd.Start())
			out := bufio.NewScanner(stdout)
			require.True(t, out.Scan(), "the file is not readable: %v", out.Err())
			assert.Equal(t, "nameserver 192.0.2.1", out.Text())
			require.NoError(t, os.WriteFile(conf+".new", []byte("nameserver 192.0.2.2\n"), 0o644))
			require.NoError(t, os.Rename(conf+".new", conf))
			_, err = stdin.Write([]byte("\n"))
			require.NoError(t, err)
			require.True(t, out.Scan(), "the replaced file is not readable: %v", out.Err())
			assert.Equal(t, "nameserver 192.0.2.2", out.Text())
			require.NoError(t, cmd.Wait())
		})
	}
}

// A sandbox around this one has put something over a socket, or the socket is
// mounted at a second path. Those mounts need a mount namespace of the test's
// own, so the test re-executes itself under unshare.
func TestSandbox_AnEngineSocketUnderAnotherMount(t *testing.T) {
	testkit.Slow(t, "re-executes the test under unshare and builds real user, mount and PID namespaces")
	if os.Getenv(aliasMountEnv) != "" {
		socketUnderAnotherMount(t)
		return
	}
	if err := exec.Command("unshare", "--user", "--map-root-user", "--mount", "true").Run(); err != nil {
		t.Skipf("this host cannot make the mounts (unshare --user --mount: %v)", err)
	}
	requireSandbox(t)
	for _, tool := range []string{"python3", "git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("needs %s", tool)
		}
	}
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

// inSandbox runs script with args in dir with plan, and returns all it prints.
func inSandbox(t *testing.T, plan Plan, dir, script string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{"-c", script, "in"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOCACHE="+filepath.Join(dir, "gocache")) //nolint:forbidigo // the test's own go environment
	require.Empty(t, Apply(cmd, selfPath(t), plan))
	defer Release(cmd)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func socketUnderAnotherMount(t *testing.T) {
	requireSandbox(t)
	fixture := func(t *testing.T) (plan Plan, work, socket string) {
		root := engineRoot(t)
		work, socket = filepath.Join(root, "work"), filepath.Join(root, "o", "d.sock")
		require.NoError(t, os.MkdirAll(work, 0o755))
		listen(t, socket)
		t.Setenv("HOME", root)
		return buildPlan(Plan{}, planEnv{home: root, cwd: work, env: []string{"HOME=" + root}, daemonEnv: []string{"DOCKER_HOST=unix://" + socket}}), work, socket
	}
	bind := func(t *testing.T, from, to string) {
		require.NoError(t, unix.Mount(from, to, "", unix.MS_BIND, ""), "binding %s at %s", from, to)
		t.Cleanup(func() { _ = unix.Unmount(to, unix.MNT_DETACH) })
	}
	standIn := func(t *testing.T, root, cover string) string {
		if cover != "a file" {
			return os.DevNull
		}
		with := filepath.Join(root, "stand-in")
		require.NoError(t, os.WriteFile(with, []byte("stand-in\n"), 0o644))
		return with
	}
	// What an enclosing sandbox covers the socket with stays where it is, also
	// when the plan hides the socket's path, as a real one does.
	for _, cover := range []string{"the null device", "a file"} {
		for _, hidden := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, hidden %t", cover, hidden), func(t *testing.T) {
				plan, work, socket := fixture(t)
				if hidden {
					plan.Hide = append(plan.Hide, socket)
				}
				with := standIn(t, filepath.Dir(work), cover)
				bind(t, with, socket)
				out, err := inSandbox(t, plan, work, `ls -d "$1" "$2"
git init -q r && git -C r -c user.name=t -c user.email=t@t commit -q --allow-empty -m x && echo GIT-OK
go list -f '{{.Stale}}' errors >/dev/null && echo GO-OK`, with, socket)
				require.NoError(t, err, "%s", out)
				assert.Contains(t, out, with+"\n", "the stand-in's own place")
				assert.Contains(t, out, "GIT-OK")
				assert.Contains(t, out, "GO-OK")
				assert.NotContains(t, out, socket+"\n")
			})
		}
	}
	// The same in the command's own directory, which must stay real.
	t.Run("a file, in the command's own directory", func(t *testing.T) {
		root := engineRoot(t)
		work := filepath.Join(root, "work")
		socket := filepath.Join(work, "d.sock")
		listen(t, socket)
		t.Setenv("HOME", root)
		plan := buildPlan(Plan{Hide: []string{socket}}, planEnv{home: root, cwd: work, env: []string{"HOME=" + root}, daemonEnv: []string{"DOCKER_HOST=unix://" + socket}})
		require.Equal(t, []string{socket}, plan.EngineConflicts)
		with := standIn(t, root, "a file")
		bind(t, with, socket)
		out, err := inSandbox(t, plan, work, `cat "$1"; echo kept >beside`, with)
		require.NoError(t, err, "%s", out)
		assert.Contains(t, out, "stand-in\n")
		assert.FileExists(t, filepath.Join(work, "beside"))
	})
	// The socket's directory is the command's own directory through a second
	// mount: it stays real, and the socket in it is covered and named.
	for _, hidden := range []bool{false, true} {
		t.Run(fmt.Sprintf("its directory is the command's own, hidden %t", hidden), func(t *testing.T) {
			root := engineRoot(t)
			first, second := filepath.Join(root, "p"), filepath.Join(root, "disk", "p")
			require.NoError(t, os.MkdirAll(second, 0o755))
			socket := filepath.Join(first, "d.sock")
			listen(t, socket)
			bind(t, first, second)
			t.Setenv("HOME", root)
			plan := buildPlan(Plan{}, planEnv{home: root, cwd: second, env: []string{"HOME=" + root}, daemonEnv: []string{"DOCKER_HOST=unix://" + socket}})
			if hidden {
				plan.Hide = append(plan.Hide, socket)
			}
			seen := filepath.Join(second, "d.sock")
			require.Empty(t, plan.EngineConflicts, "the plan does not know the mounts")
			assert.Equal(t, "ENGINE ENGINE", reached(t, nil, second, func() {}, socket, seen), "the control: without the sandbox both answer")
			out, err := inSandbox(t, plan, second, strings.Replace(askEngines, "read -r _", "echo kept >beside", 1), socket, seen)
			require.NoError(t, err, "%s", out)
			assert.Contains(t, out, "running\nno\nno\n")
			assert.Equal(t, 1, strings.Count(out, engineConflictNotice([]string{seen})), "%s", out)
			assert.FileExists(t, filepath.Join(first, "beside"), "what the command wrote there stays")
		})
	}
	t.Run("the socket at a second path", func(t *testing.T) {
		plan, work, socket := fixture(t)
		second := filepath.Join(filepath.Dir(work), "s", "second.sock")
		require.NoError(t, os.MkdirAll(filepath.Dir(second), 0o755))
		require.NoError(t, os.WriteFile(second, nil, 0o600))
		bind(t, socket, second)
		assert.Equal(t, "ENGINE ENGINE", reached(t, nil, work, func() {}, socket, second), "the control: without the sandbox both answer")
		assert.Equal(t, "no no", reached(t, &plan, work, func() {}, socket, second))
	})
}

// nestedEngineEnv names the fixture to the re-executed half of the nested test.
const nestedEngineEnv = "CREDSANDBOX_TEST_NESTED_ENGINE"

// The same in a sandbox inside a sandbox: a daemon that itself runs in one.
func TestSandbox_EngineSocketsStayHiddenInANestedSandbox(t *testing.T) {
	testkit.Slow(t, "runs a sandboxed command inside another one")
	requireSandbox(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3 to connect to a socket")
	}
	planFor := func(root string) (Plan, []string) {
		runtime := filepath.Join(root, "run")
		sockets := []string{filepath.Join(runtime, "docker.sock"), filepath.Join(root, "o", "d.sock")}
		return buildPlan(Plan{Runtime: runtime, Hide: runtimeHidden(runtime)}, planEnv{
			home: root, cwd: filepath.Join(root, "work"), env: []string{"HOME=" + root}, daemonEnv: []string{"DOCKER_HOST=unix://" + sockets[1]},
		}), sockets
	}
	if root := os.Getenv(nestedEngineEnv); root != "" { //nolint:forbidigo // set by the outer half of this test
		plan, sockets := planFor(root)
		got := reached(t, &plan, filepath.Join(root, "work"), func() {
			fmt.Println("INNER RUNNING")
			_, err := bufio.NewReader(os.Stdin).ReadString('\n')
			require.NoError(t, err)
		}, sockets...)
		fmt.Println("INNER GOT " + got)
		return
	}
	root := engineRoot(t)
	empty := filepath.Join(root, "work", "empty") // for TestMain's check of what tests leave
	require.NoError(t, os.MkdirAll(empty, 0o755))
	plan, sockets := planFor(root)
	for _, s := range sockets {
		listen(t, s)
	}
	// The outer sandbox's /tmp is private, and go test builds this binary there.
	// It goes to the cache directory: the home may be a small tmpfs.
	self, err := os.ReadFile(selfPath(t))
	require.NoError(t, err)
	cache, err := os.UserCacheDir()
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(cache, 0o755))
	binDir, err := os.MkdirTemp(cache, ".cs-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(binDir) })
	bin := filepath.Join(binDir, "credsandbox.test")
	require.NoError(t, os.WriteFile(bin, self, 0o755))

	cmd := exec.Command(bin, "-test.v", "-test.run=^"+t.Name()+"$")
	cmd.Dir = empty
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, nestedEngineEnv + "=" + root, RequiredEnv + "=" + os.Getenv(RequiredEnv)} //nolint:forbidigo // the test's own, for its other half
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	require.Empty(t, Apply(cmd, selfPath(t), plan))
	defer Release(cmd)
	require.NoError(t, cmd.Start())
	var all []string
	for out := bufio.NewScanner(stdout); out.Scan(); {
		all = append(all, out.Text())
		if out.Text() == "INNER RUNNING" {
			for _, s := range sockets {
				listen(t, s)
			}
			_, err := stdin.Write([]byte("\n"))
			require.NoError(t, err)
		}
	}
	got := strings.Join(all, "\n")
	require.NoError(t, cmd.Wait(), "%s", got)
	if strings.Contains(got, "--- SKIP") {
		t.Skipf("skipped inside the outer sandbox:\n%s", got)
	}
	assert.Contains(t, got, "INNER GOT no no\n")
}

// A socket whose directory must stay real is named to the command when it is
// the daemon's engine, and is the command's own when only its environment
// names it.
func TestBuildPlan_AnEngineSocketInTheCommandsOwnDirectory(t *testing.T) {
	m := newMachine(t)
	env := []string{"DOCKER_HOST=unix://" + filepath.Join(m.a, "d.sock")}
	want := filepath.Join(m.a, "d.sock")

	p := buildPlan(Plan{Runtime: "/run"}, planEnv{home: m.home, cwd: m.a, daemonEnv: env})
	assert.Equal(t, []string{want}, p.EngineConflicts)
	assert.NotContains(t, p.Sockets, want, "its directory stays real")

	p = buildPlan(Plan{Runtime: "/run"}, planEnv{home: m.home, cwd: m.a, env: env})
	assert.Empty(t, p.EngineConflicts)
	assert.NotContains(t, p.Sockets, want)
	assert.Contains(t, p.Sockets, "/run/docker.sock")

	assert.Empty(t, engineConflictNotice(nil), "nothing to say")
	assert.Equal(t, 1, strings.Count(engineConflictNotice([]string{want, "/x/d.sock"}), "\n"), "one line")
}

// The daemon's engine socket in the command's own directory: the command runs,
// the socket that is there is covered, what the command writes beside it
// stays, and one line on stderr names the socket.
func TestSandbox_AnEngineSocketInTheCommandsOwnDirectoryIsCoveredAndNamed(t *testing.T) {
	testkit.Slow(t, "runs a command in real user, mount and PID namespaces")
	requireSandbox(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3 to connect to a socket")
	}
	root := engineRoot(t)
	work := filepath.Join(root, "work")
	socket := filepath.Join(work, "d.sock")
	listen(t, socket)
	t.Setenv("HOME", root)
	t.Setenv("DOCKER_HOST", "unix://"+socket)
	cmd := exec.Command("bash", "-c", strings.Replace(askEngines, "read -r _", "echo kept >beside", 1), "ask", socket)
	cmd.Dir = work
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root} //nolint:forbidigo // the test's own PATH for the command under test
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	plan := PlanFor(work, cmd.Env, Writable{})
	require.Contains(t, plan.EngineConflicts, socket)
	require.Empty(t, Apply(cmd, selfPath(t), plan))
	defer Release(cmd)
	require.NoError(t, cmd.Run(), "%s", stderr.String())
	assert.Equal(t, "running\nno\n", stdout.String())
	assert.Equal(t, 1, strings.Count(stderr.String(), engineConflictNotice([]string{socket})), "%s", stderr.String())
	assert.FileExists(t, filepath.Join(work, "beside"))
}
