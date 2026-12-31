// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// With no network a command has its own loopback and nothing else: not this
// machine's listeners, not an address outside it, not the name resolver.
func TestWrapNoNetwork_ReachesOnlyItsOwnLoopback(t *testing.T) {
	requireSandbox(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	home := fakeHome(t)
	script := `(exec 3<>/dev/tcp/127.0.0.1/` + port + `) 2>/dev/null && echo HOST-LISTENER
(exec 3<>/dev/tcp/127.0.0.1/1) 2>&1
test -S /run/` + resolverSocket + ` && echo RESOLVER
echo INTERFACES $(tail -n +3 /proc/net/dev | cut -d: -f1)`
	runWith := func(wrap func(*exec.Cmd, string, Writable) string, extra string) string {
		cmd := exec.Command("bash", "-c", script+extra)
		cmd.Dir = home
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home} //nolint:forbidigo // the test's own PATH
		require.Empty(t, wrap(cmd, daemonpolicy.CredentialsNone, Writable{}))
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", out)
		return string(out)
	}

	assert.Contains(t, runWith(Wrap, ""), "HOST-LISTENER", "the listener is reachable with a network")

	out := runWith(WrapNoNetwork, "\n(exec 3<>/dev/tcp/192.0.2.1/80) 2>&1; true")
	assert.NotContains(t, out, "HOST-LISTENER")
	assert.NotContains(t, out, "RESOLVER")
	assert.Contains(t, out, "Connection refused", "its own loopback is up")
	assert.Contains(t, out, "Network is unreachable", "nothing outside it")
	assert.Contains(t, out, "INTERFACES lo\n")
}

func TestWrapNoNetwork_RefusesRatherThanRunWithANetwork(t *testing.T) {
	cmd := exec.Command("true")
	assert.NotEmpty(t, WrapNoNetwork(cmd, daemonpolicy.CredentialsInherit, Writable{}))
}

// Without a network, Go still builds and tests a package whose modules the
// machine already has.
func TestWrapNoNetwork_GoTestsRunFromTheModuleCache(t *testing.T) {
	testkit.Slow(t, "compiles and runs a package's tests with the go command")
	requireSandbox(t)
	cmd := exec.Command("go", "test", "-count=1", "-run", "Credentials", "../daemonpolicy")
	cmd.Env = os.Environ() //nolint:forbidigo // the test's own go environment
	require.Empty(t, WrapNoNetwork(cmd, daemonpolicy.CredentialsNone, Writable{}))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "ok")
}
