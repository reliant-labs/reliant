// Copyright (c) 2025 Reliant Labs
//go:build linux

package credsandbox

import (
	"context"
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

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// TestMain lets this test binary stand in for the reliant binary as the sandbox
// helper, as cmd/reliant's main does.
func TestMain(m *testing.M) {
	Dispatch()
	runTestStarter()
	runSwapImage()
	removeKilledRunFixtures()
	code := m.Run()
	// A sandboxed script whose `cd` into its fixture failed once wrote its
	// probes (a .bashrc, newtop) into this package's directory, and they were
	// committed. Every write belongs under t.TempDir(): anything else left
	// here fails the run.
	if entries, err := os.ReadDir("."); err == nil {
		for _, e := range entries {
			if !belongsInPackageDir(e) {
				fmt.Fprintf(os.Stderr, "credsandbox tests left %s in the package directory; write fixtures under t.TempDir()\n", e.Name())
				code = 1
			}
		}
	}
	os.Exit(code)
}

// belongsInPackageDir reports whether e is part of this package's directory: a
// Go file, or one of its two subpackages, the gate backend's and
// credsandboxtest.
func belongsInPackageDir(e os.DirEntry) bool {
	if e.IsDir() {
		return e.Name() == "gate" || e.Name() == "credsandboxtest"
	}
	return strings.HasSuffix(e.Name(), ".go")
}

func TestOnlyGoFilesAndSubpackagesBelongInThePackageDir(t *testing.T) {
	for kind, names := range map[string]map[string]bool{
		"file":      {"a.go": true, "gate": false, "credsandboxtest": false, "newtop": false, ".bashrc": false},
		"directory": {"gate": true, "credsandboxtest": true, "newtop": false, ".cache": false, "a.go": false},
	} {
		dir := t.TempDir()
		for name := range names {
			path := filepath.Join(dir, name)
			if kind == "directory" {
				require.NoError(t, os.Mkdir(path, 0o700))
			} else {
				require.NoError(t, os.WriteFile(path, nil, 0o600))
			}
		}
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, entries, len(names))
		for _, e := range entries {
			assert.Equal(t, names[e.Name()], belongsInPackageDir(e), "a %s named %s", kind, e.Name())
		}
	}
}

// fixturePrefix starts the name of every fixture directory a test makes in
// this package's directory (os.MkdirTemp(".", ".credsandbox-<what>-")), where
// the sandboxed command can reach it: its /tmp is private.
const fixturePrefix = ".credsandbox-"

// removeKilledRunFixtures removes the fixture directories a run killed
// mid-test left behind: its t.Cleanup never ran. The release gate reruns a
// package that timed out in the same checkout, and the leftover failed the
// rerun's check below though every test passed (v1.56.2-rc.2). No test of
// this package runs in parallel, so none is live when its binary starts. The
// re-executed run of TestSandbox_ALinkedTargetIsReadOnlyThroughItsOtherMounts
// starts inside its parent's run, so it leaves the directory alone. Anything
// else left behind still fails the check.
func removeKilledRunFixtures() {
	if os.Getenv(aliasMountEnv) != "" {
		return
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), fixturePrefix) {
			_ = os.RemoveAll(e.Name())
		}
	}
}

func selfPath(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	return self
}

// requireSandbox skips on a host that does not allow unprivileged user, mount
// and PID namespaces (the package fails closed there; see TestRefusesWhen...),
// unless the run requires the sandbox (RequiredEnv): a gate that must prove it
// fails instead of passing with every sandbox test skipped.
func requireSandbox(t *testing.T) {
	t.Helper()
	if err := Available(selfPath(t)); err != nil {
		if os.Getenv(RequiredEnv) == "1" { //nolint:forbidigo // the gate's explicit request, not the host's state
			t.Fatalf("%s=1 but %s: %v", RequiredEnv, SandboxHostRequirement, err)
		}
		t.Skipf("this host does not allow the sandbox: %v", err)
	}
}

// TestHostAllowsTheSandbox is a gate's preflight: with RequiredEnv=1 it fails,
// naming what the host lacks, unless this process can build the sandbox. Run
// it up front (go test -run '^TestHostAllowsTheSandbox$' ./internal/credsandbox/)
// to call a host that cannot prove the sandbox unproven before any test runs.
func TestHostAllowsTheSandbox(t *testing.T) {
	if os.Getenv(RequiredEnv) != "1" { //nolint:forbidigo // the gate's explicit request, not the host's state
		t.Skipf("only a gate that requires the sandbox (%s=1) asks", RequiredEnv)
	}
	requireSandbox(t)
}

// coverageWarning is what the Go runtime of a binary built with -cover prints
// as it exits with no GOCOVERDIR. The sandbox's init is this test binary, which
// the merge gate builds with -cover, and it runs with the command's environment,
// so it prints this after the command's output. It is not the command's output,
// so no test should see it.
const coverageWarning = "warning: GOCOVERDIR not set, no coverage data emitted\n"

// run executes script under the sandbox with plan and returns its combined
// output, minus what this test binary's coverage instrumentation added to it.
func run(t *testing.T, plan Plan, script string) (string, int) {
	t.Helper()
	cmd := exec.Command("bash", "-c", script)
	// Started in the test's own temp root, which its private /tmp carries
	// (ownTmpDir): the fake homes are under it.
	cmd.Dir = filepath.Dir(t.TempDir())
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")} //nolint:forbidigo // the test's own PATH for the command under test
	if refusal := Apply(cmd, selfPath(t), plan); refusal != "" {
		t.Fatalf("sandbox refused: %s", refusal)
	}
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		require.True(t, ok, "%v", err)
		code = ee.ExitCode()
	}
	return strings.TrimSuffix(string(out), coverageWarning), code
}

// fakeHome is a home directory laid out like a daemon's, with a credential in
// every place the review named.
func fakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(home, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	write(".reliant/daemon.json", "PAT-daemon")
	write(".reliant/forge-token-cache.json", "PAT-cache")
	write(".reliant/reliant.md", "memory")
	write(".reliant/other.txt", "other")
	write(".config/forge/credentials.json", "PAT-forge")
	write(".config/forge/storage.json", "storage")
	write(".git-credentials", "PAT-git")
	write(".bashrc", "# rc")
	write("work/a.txt", "work")
	return home
}

func planFor(home string) Plan {
	return Plan{
		Hide: []string{
			filepath.Join(home, ".reliant/daemon.json"),
			filepath.Join(home, ".reliant/forge-token-cache.json"),
			filepath.Join(home, ".config/forge/credentials.json"),
			filepath.Join(home, ".git-credentials"),
		},
		ReadOnly: []string{filepath.Join(home, ".bashrc"), filepath.Join(home, ".reliant/reliant.md")},
	}
}

func TestSandbox_HidesCredentialFilesAndKeepsTheRest(t *testing.T) {
	testkit.Slow(t, "builds real user, mount and PID namespaces and overlays for the command")
	requireSandbox(t)
	home := fakeHome(t)

	out, code := run(t, planFor(home), `
cd "`+home+`" || exit 97
for f in .reliant/daemon.json .reliant/forge-token-cache.json .config/forge/credentials.json .git-credentials; do
  if cat "$f" 2>/dev/null; then echo "LEAK $f"; fi
  [ -e "$f" ] && echo "VISIBLE $f"
done
echo "kept: $(cat work/a.txt) $(cat .reliant/other.txt) $(cat .config/forge/storage.json)"
`)
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "PAT-", "no credential content may reach the command")
	assert.NotContains(t, out, "LEAK")
	assert.NotContains(t, out, "VISIBLE")
	assert.Contains(t, out, "kept: work other storage")
}

func TestSandbox_CommandCanStillWriteItsWorkspace(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)

	out, code := run(t, planFor(home), `cd "`+home+`/work" && echo new > b.txt && echo edited >> a.txt && mkdir sub && echo ok`)
	require.Equal(t, 0, code, out)

	b, err := os.ReadFile(filepath.Join(home, "work/b.txt"))
	require.NoError(t, err)
	assert.Equal(t, "new\n", string(b), "writes under the workspace reach the real disk")
	a, err := os.ReadFile(filepath.Join(home, "work/a.txt"))
	require.NoError(t, err)
	assert.Equal(t, "workedited\n", string(a))
}

// A file the daemon replaces by rename (an atomic credential refresh) must not
// show up through the sandbox: hiding is by absence, not by a mount over the
// old file.
func TestSandbox_ARenamedCredentialFileStaysHidden(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)
	gate := filepath.Join(home, "gate")
	require.NoError(t, syscallMkfifo(gate))

	cmd := exec.Command("bash", "-c", `cd "`+home+`" || exit 97; echo ready > work/ready; read x < gate; cat .reliant/daemon.json 2>/dev/null; ls .reliant`)
	cmd.Dir = home
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")} //nolint:forbidigo // the test's own PATH for the command under test
	require.Empty(t, Apply(cmd, selfPath(t), planFor(home)))
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Start())

	waitFor(t, filepath.Join(home, "work/ready"))
	tmp := filepath.Join(home, ".reliant/daemon.json.tmp")
	require.NoError(t, os.WriteFile(tmp, []byte("PAT-rotated"), 0o600))
	require.NoError(t, os.Rename(tmp, filepath.Join(home, ".reliant/daemon.json")))
	require.NoError(t, os.WriteFile(gate, []byte("go\n"), 0o600))
	require.NoError(t, cmd.Wait())

	assert.NotContains(t, out.String(), "PAT-")
	assert.NotContains(t, out.String(), "daemon.json")
}

func TestSandbox_AReadOnlyFileCannotBePlantedWith(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)

	out, code := run(t, planFor(home), `cd "`+home+`" || exit 97; echo '# planted' >> .bashrc; echo "rc=$?"; echo hijack > .reliant/reliant.md; echo "rc=$?"; echo edit > work/a.txt && echo work-writable`)
	assert.Equal(t, 0, code, out)
	assert.Equal(t, 2, strings.Count(out, "rc=1"), out)
	assert.Contains(t, out, "work-writable")

	rc, err := os.ReadFile(filepath.Join(home, ".bashrc"))
	require.NoError(t, err)
	assert.Equal(t, "# rc", string(rc), "the real startup file is untouched")
}

func TestSandbox_ItsOwnProcessTreeOnly(t *testing.T) {
	requireSandbox(t)

	out, code := run(t, Plan{}, `ls /proc | grep -c '^[0-9][0-9]*$'; echo pid1=$(cat /proc/1/comm 2>&1)`)
	require.Equal(t, 0, code, out)
	lines := strings.Fields(out)
	require.NotEmpty(t, lines)
	assert.LessOrEqual(t, lines[0], "6", "a handful of processes (the init, bash, ls, grep), not the machine's: %s", out)
	assert.NotContains(t, out, "cat: /proc/1/comm", "the init is visible by name only")
}

func TestSandbox_CannotReadTheDaemonsEnvironmentThroughProc(t *testing.T) {
	requireSandbox(t)
	t.Setenv("RELIANT_SANDBOX_TEST_SECRET", "env-secret-value")

	out, code := run(t, Plan{}, `
for p in $(ls /proc | grep '^[0-9][0-9]*$'); do
  tr '\0' '\n' < /proc/$p/environ 2>/dev/null | grep RELIANT_SANDBOX_TEST_SECRET
done
echo done`)
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "env-secret-value")
}

func TestSandbox_HasNoCapabilitiesAndCannotGainAny(t *testing.T) {
	requireSandbox(t)

	home := fakeHome(t)
	out, code := run(t, planFor(home), `
grep -E '^(CapInh|CapPrm|CapEff|CapBnd|CapAmb|NoNewPrivs):' /proc/self/status
mount -t tmpfs none /tmp 2>&1 && echo MOUNT-OK
# A namespace of its own gives root over ITS mounts only. Mounts the sandbox made are
# locked against it, so it can neither unmount them nor see what they cover.
unshare --user --map-root-user --mount sh -c '
  umount "`+home+`/.reliant" 2>&1; umount "`+home+`" 2>&1
  cat "`+home+`/.reliant/daemon.json" "`+home+`/.git-credentials" 2>&1' 2>&1
true`)
	assert.Equal(t, 0, code, out)
	for _, c := range []string{"CapInh", "CapPrm", "CapEff", "CapBnd", "CapAmb"} {
		assert.Contains(t, out, c+":\t0000000000000000", out)
	}
	assert.Contains(t, out, "NoNewPrivs:\t1")
	assert.NotContains(t, out, "MOUNT-OK", "the command cannot mount")
	assert.NotContains(t, out, "PAT-", "a nested namespace does not undo the sandbox")
}

// Files the command creates directly in a directory the sandbox had to rebuild
// (the home directory, when a credential file lives in it) are on the sandbox's
// own tmpfs and are gone when it exits. Entries that existed, and everything
// below them, are the real ones. This pins the cost so it is not a surprise.
func TestSandbox_NewEntriesInARebuiltDirectoryDoNotOutliveTheCommand(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)

	out, code := run(t, planFor(home), `cd "`+home+`" || exit 97; echo x > newtop; echo y > work/inner; cat newtop`)
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "x")

	_, err := os.Stat(filepath.Join(home, "newtop"))
	assert.True(t, os.IsNotExist(err), "a new top-level entry in a rebuilt directory is not kept")
	inner, err := os.ReadFile(filepath.Join(home, "work/inner"))
	require.NoError(t, err)
	assert.Equal(t, "y\n", string(inner), "an entry below an existing one is the real directory")
}

func TestSandbox_PassesExitStatusAndSignals(t *testing.T) {
	requireSandbox(t)

	_, code := run(t, Plan{}, `exit 7`)
	assert.Equal(t, 7, code)

	_, code = run(t, Plan{}, `nosuchcommand_xyz`)
	assert.Equal(t, 127, code)
}

func TestSandbox_DoesNotLeakTheHelpersOwnVariable(t *testing.T) {
	requireSandbox(t)

	out, code := run(t, Plan{}, `env`)
	require.Equal(t, 0, code, out)
	assert.NotContains(t, out, specFDEnv)
}

func TestSandbox_HidesAFileUnderEveryPathTheDiskHas(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)
	// The same directory through a second path (a bind mount made by the test's
	// own namespace is not possible without privilege, so a symlinked parent
	// stands in for the platform's second mount of the disk).
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(home, alias))

	plan := Plan{Hide: []string{filepath.Join(alias, ".reliant/daemon.json")}}
	out, code := run(t, plan, `cat "`+filepath.Join(home, ".reliant/daemon.json")+`" 2>&1; echo "rc=$?"`)
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "PAT-daemon")
	assert.Contains(t, out, "rc=1")
}

func TestSandbox_RefusesWhenTheHelperIsMissing(t *testing.T) {
	cmd := exec.Command("true")
	refusal := Apply(cmd, filepath.Join(t.TempDir(), "no-such-binary"), Plan{})
	assert.Contains(t, refusal, "not run")
	assert.Contains(t, refusal, "credential files")
}

func TestAliasPaths_FollowsTheSameDiskThroughOtherMounts(t *testing.T) {
	mounts := parseMounts(strings.Join([]string{
		`1 1 8:0 /home /home/workspace rw - ext4 /dev/d rw`,
		`2 1 8:0 / /mnt/workspace-disk rw - ext4 /dev/d rw`,
		`3 1 0:34 /abc-daemon.json /home/workspace/.reliant/daemon.json rw - virtiofs x rw`,
		`4 1 8:0 /tmp /tmp rw - ext4 /dev/d rw`,
	}, "\n"))

	got := aliasPaths([]string{"/home/workspace/.config/forge/credentials.json"}, mounts)
	assert.Equal(t, []string{"/mnt/workspace-disk/home/.config/forge/credentials.json"}, got)

	got = aliasPaths([]string{"/mnt/workspace-disk/home/.config/forge/credentials.json"}, mounts)
	assert.Equal(t, []string{"/home/workspace/.config/forge/credentials.json"}, got)

	// The file the platform bind-mounts over is the same file on the disk underneath.
	got = aliasPaths([]string{"/home/workspace/.reliant/daemon.json"}, mounts)
	assert.Empty(t, got, "a different device: its aliases are the other mounts of THAT device only")
}

func TestUnescapeMount(t *testing.T) {
	assert.Equal(t, "/a b/c", unescapeMount(`/a\040b/c`))
	assert.Equal(t, "/plain", unescapeMount("/plain"))
}

// A credential DIRECTORY in a scratch dir (an outer sandbox's GH_CONFIG_DIR,
// a DOCKER_CONFIG under /tmp) cannot be covered with /dev/null: it is covered
// with an empty read-only directory, and the command still runs.
func TestSandbox_HidesACredentialDirectoryInAScratchDir(t *testing.T) {
	requireSandbox(t)
	dir, err := os.MkdirTemp("/tmp", "credsandbox-dir-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	require.NoError(t, os.WriteFile(filepath.Join(dir, "hosts.yml"), []byte("PAT-gh"), 0o600))

	out, code := run(t, Plan{Hide: []string{dir}}, `
cat "`+dir+`/hosts.yml" 2>/dev/null && echo LEAK
ls -A "`+dir+`"
touch "`+dir+`/planted" 2>/dev/null && echo PLANTED
echo ran`)
	require.Equal(t, 0, code, out)
	assert.NotContains(t, out, "PAT-")
	assert.NotContains(t, out, "LEAK")
	assert.NotContains(t, out, "hosts.yml")
	assert.NotContains(t, out, "PLANTED")
	assert.Contains(t, out, "ran")
}

// The descriptors Apply hands the helper (the run directory, its parent and
// the spec pipe) are closed in the parent once Start returns: os/exec does not
// own a caller's ExtraFiles, and a long-lived daemon that kept them would run
// out of descriptors. Not parallel: it counts this process's descriptors.
func TestSandbox_ReleaseClosesTheParentsCopiesOfTheHelpersDescriptors(t *testing.T) {
	requireSandbox(t)
	openFDs := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		require.NoError(t, err)
		return len(entries)
	}
	own, err := os.Open(os.DevNull)
	require.NoError(t, err)
	defer own.Close()
	before := openFDs()
	for i := 0; i < 10; i++ {
		cmd := exec.Command("true")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")} //nolint:forbidigo // the test's own PATH for the command under test
		cmd.ExtraFiles = []*os.File{own}
		require.Empty(t, Apply(cmd, selfPath(t), Plan{}))
		require.NoError(t, cmd.Start())
		Release(cmd)
		Release(cmd) // idempotent
		require.NoError(t, cmd.Wait())
		_, held := sandboxFiles.Load(cmd)
		require.False(t, held)
	}
	assert.LessOrEqual(t, openFDs(), before+2, "each sandboxed command left descriptors open in the parent")
	// The caller's own ExtraFiles are the caller's: never closed.
	_, err = own.Stat()
	require.NoError(t, err)
}

func TestPlanFor_KeepsOnlyWhatACommandNeedsUnderRun(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"user/1000", "dbus", "snapd", "systemd/private", "systemd/resolve", "systemd/journal", "lock", "udev"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "snapd.socket"), nil, 0o600))
	old := runtimeRoot
	runtimeRoot = root
	t.Cleanup(func() { runtimeRoot = old })
	home := t.TempDir()
	t.Setenv("HOME", home)

	p := PlanFor(home, []string{"HOME=" + home, "PATH=/usr/bin"}, Writable{})

	for _, hidden := range []string{"user", "dbus", "snapd", "snapd.socket", "systemd/private"} {
		assert.Contains(t, p.Hide, filepath.Join(root, hidden))
	}
	for _, kept := range []string{"systemd", "systemd/resolve", "systemd/journal", "lock", "udev"} {
		assert.NotContains(t, p.Hide, filepath.Join(root, kept))
	}
}

func TestPlanFor_WhatLaterCommandsRunIsPrivateAndUpdateStateReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	trusted, policy := filepath.Join(home, "trusted"), filepath.Join(home, "policy.json")
	for _, d := range []string{trusted, filepath.Join(home, ".local", "bin"), filepath.Join(home, ".local", "share", "kcl"), filepath.Join(home, ".kube", "cache")} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	require.NoError(t, os.WriteFile(policy, []byte("{}"), 0o600))

	p := PlanFor(filepath.Join(home, "work"), []string{
		"HOME=" + home, "PATH=/usr/bin", "GOCACHEPROG=/usr/bin/true cache prog --trusted " + trusted, "FORGE_STORAGE_POLICY=" + policy,
	}, Writable{})

	var private []string
	for _, o := range p.Overlay {
		private = append(private, o.Path)
	}
	for _, rel := range []string{"trusted", ".npm", ".local/bin", ".local/share/kcl", ".kube/cache"} {
		assert.Contains(t, private, filepath.Join(home, rel))
	}
	assert.Contains(t, p.ReadOnly, policy)
	assert.Contains(t, p.ReadOnly, filepath.Join(home, ".reliant", "upgrade"))
	assert.Contains(t, p.Seal, filepath.Join(home, ".reliant", "upgrade"), "nor can a command be the one to make it")
}

// Later commands run with the daemon's environment: what it names is protected
// from a command whose own, filtered as a real one's is, does not name it.
func TestPlanFor_WhatTheDaemonsEnvironmentNamesIsProtected(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	shared := t.TempDir()
	policy := filepath.Join(shared, "storage.json")
	for _, d := range []string{"npm", "trusted", "trusted-prog", "go-build", "pnpm"} {
		require.NoError(t, os.MkdirAll(filepath.Join(shared, d), 0o755))
	}
	t.Setenv("npm_config_cache", filepath.Join(shared, "npm"))
	t.Setenv("FORGE_GO_TRUSTED_CACHE", filepath.Join(shared, "trusted"))
	t.Setenv("GOCACHEPROG", "/usr/bin/true cache prog --trusted "+filepath.Join(shared, "trusted-prog"))
	t.Setenv("GOCACHE", filepath.Join(shared, "go-build"))
	t.Setenv("pnpm_config_store_dir", filepath.Join(shared, "pnpm"))
	t.Setenv("FORGE_STORAGE_POLICY", policy)
	own := filepath.Join(home, "own-go-build")
	env := daemonpolicy.ChildEnv(context.Background(), map[string]string{"GOCACHE": own}, daemonpolicy.CredentialsNone)
	for _, name := range []string{"npm_config_cache", "FORGE_GO_TRUSTED_CACHE", "GOCACHEPROG", "pnpm_config_store_dir", "FORGE_STORAGE_POLICY"} {
		require.Empty(t, envValue(env, name), "%s does not reach the command", name)
	}

	p := PlanFor(filepath.Join(home, "work"), env, Writable{})

	private := map[string]string{}
	for _, o := range p.Overlay {
		private[o.Path] = o.Env
	}
	for _, d := range []string{"npm", "trusted", "trusted-prog", "go-build", "pnpm"} {
		name, ok := private[canonicalDir(filepath.Join(shared, d))]
		assert.True(t, ok, d)
		assert.Empty(t, name, "%s is not where the command's own tools look", d)
	}
	assert.Equal(t, "GOCACHE", private[canonicalDir(own)])
	assert.Contains(t, p.ReadOnly, policy)
	assert.Contains(t, p.Seal, policy, "nor can a command be the one to make it")
}

// A store of a credentialed command's, inside the hidden scratch directory, is
// left hidden: nothing is mounted there.
func TestPlanFor_AHiddenStoreTheDaemonNamesStaysHidden(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store := filepath.Join(home, CredScratchRel, "pnpm", "copy-store")
	require.NoError(t, os.MkdirAll(store, 0o755))
	t.Setenv("pnpm_config_store_dir", store)

	p := PlanFor(filepath.Join(home, "work"), []string{"HOME=" + home, "PATH=/usr/bin"}, Writable{})

	assert.Contains(t, p.Hide, filepath.Join(home, CredScratchRel))
	for _, o := range p.Overlay {
		assert.NotEqual(t, canonicalDir(store), o.Path)
	}
}

// Under the runtime directory the command sees what is kept and nothing else
// that was there when it started.
func TestSandbox_SeesOnlyWhatIsKeptUnderTheRuntimeDirectory(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)
	root := filepath.Join(home, "run")
	for _, d := range []string{"user", "systemd/resolve", "systemd/other"} {
		require.NoError(t, os.MkdirAll(filepath.Join(root, d), 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "systemd", "resolve", "stub"), []byte("ns"), 0o644))

	out, code := run(t, Plan{Hide: runtimeHidden(root)}, `cd "`+root+`" && cat systemd/resolve/stub; echo; ls; ls systemd`)

	assert.Equal(t, 0, code, out)
	assert.Contains(t, out, "ns")
	assert.NotContains(t, out, "user")
	assert.NotContains(t, out, "other")
}

// A service listening in a hidden directory cannot be reached from inside.
func TestSandbox_CannotReachASocketInAHiddenDirectory(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)
	dir := filepath.Join(home, "s")
	require.NoError(t, os.MkdirAll(dir, 0o700))
	t.Chdir(dir) // a socket's path is limited to about 100 bytes
	l, err := net.Listen("unix", "bus")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	probe := `test -S "` + filepath.Join(dir, "bus") + `" && echo VISIBLE; echo done`

	out, code := run(t, Plan{}, probe)
	require.Equal(t, 0, code, out)
	require.Contains(t, out, "VISIBLE", "the control: without hiding, the socket is there")

	out, code = run(t, Plan{Hide: []string{dir}}, probe)
	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "VISIBLE")
}

// On this machine's own /run: name resolution still works, and the user's and
// the system's service directories are empty.
func TestSandbox_TheMachinesRunDirectory(t *testing.T) {
	requireSandbox(t)
	home := fakeHome(t)
	p := Plan{Hide: runtimeHidden("/run")}

	out, code := run(t, p, `ls -A /run/user /run/dbus 2>/dev/null | grep -v ':$' | grep . && echo SERVICE; getent hosts localhost >/dev/null && echo RESOLVES; test ! -e /etc/resolv.conf || test -r /etc/resolv.conf && echo CONF; cd "`+home+`" && echo done`)

	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "SERVICE")
	assert.Contains(t, out, "RESOLVES")
	assert.Contains(t, out, "CONF")
}
