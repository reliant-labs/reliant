//go:build !windows

// scripts/ci-tools.sh is bash over a Unix host's tools, so the file builds for
// every OS but Windows rather than skipping there at run time.

package ciguard

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
)

// `task ci` (scripts/ci-premerge.sh) used to take kcl, pre-commit and
// golangci-lint from whatever the host had on PATH, so on a host without them
// its validate-kcl, pre-commit and golangci steps SKIPped and failed the gate.
// scripts/ci-tools.sh links the pinned releases into a checkout-local bin from
// the machine's tool caches, installing them on a miss. These tests run it
// under bash against fake caches, a fake curl, python3 and uname: no network,
// and the cache hit, the reuse of control-plane's pre-commit bundle and of
// another root's golangci-lint, a pre-commit install, the checkout-local
// fallback and a refused kcl or golangci-lint download are each exercised.
//
// The child reads only copies of files this process opened, so the short
// tier's cache sees an edit to the script or to either pin.

var ciToolsScript = filepath.Join("..", "..", "scripts", "ci-tools.sh")

// fakeToolsBin stands in for the host: uname reports linux/amd64 (the platform
// the kcl and golangci-lint pins name), curl serves garbage and logs each
// call, and python3 prints 3.12 and makes a "venv" whose pip writes
// venv/bin/pre-commit.
var fakeToolsBin = map[string]string{
	"uname": `#!/usr/bin/env bash
case "$1" in -s) echo Linux ;; -m) echo x86_64 ;; *) echo Linux ;; esac
`,
	"curl": `#!/usr/bin/env bash
out=""
while [ $# -gt 0 ]; do
  case "$1" in -o) out="$2"; shift ;; https://*) echo "$1" >> "$CURL_LOG" ;; esac
  shift
done
if [ -n "$out" ]; then echo garbage > "$out"; else echo '{"assets":[]}'; fi
`,
	"python3": `#!/usr/bin/env bash
echo "$*" >> "$PY_LOG"
case "$1" in
  -c) echo 3.12 ;;
  -m)
    mkdir -p "$3/bin"
    cat > "$3/bin/pip" <<'PIP'
#!/usr/bin/env bash
echo "pip $*" >> "$PY_LOG"
[ "$1" = install ] || exit 1
d=$(dirname "$0")
printf '#!/bin/sh\necho pre-commit\n' > "$d/pre-commit" && chmod +x "$d/pre-commit"
PIP
    chmod +x "$3/bin/pip" ;;
esac
`,
}

type ciToolsFixture struct {
	repo, cache, bin, curlLog, pyLog, path string
	kclKey, preCommitVersion               string
	// golangciKey is the pinned golangci-lint's entry; other is a root a run may
	// name in RELIANT_TOOLS_CACHE.
	golangciKey, other string
	// env is added to every run's environment.
	env []string
}

// fakeGolangci is a golangci-lint at version: `version` says so, and `run`
// logs its working directory and arguments to $LINT_LOG.
func fakeGolangci(version string) string {
	return `#!/bin/sh
case "$1" in
  version) echo "golangci-lint has version ` + strings.TrimPrefix(version, "v") + ` built with go1.27.0" ;;
  run) echo "$(pwd -P) $*" >> "$LINT_LOG"; exit "${LINT_RC:-0}" ;;
esac
`
}

func newCIToolsFixture(t *testing.T) ciToolsFixture {
	t.Helper()
	if _, err := exec.LookPath("flock"); err != nil {
		t.Skip("flock(1) is not installed: ci-tools.sh then uses a checkout-local cache, not the shared one under test")
	}
	tmp := t.TempDir()
	f := ciToolsFixture{
		repo:    filepath.Join(tmp, "repo"),
		cache:   filepath.Join(tmp, "cache"),
		bin:     filepath.Join(tmp, "repo", ".forge", "tools", "bin"),
		curlLog: filepath.Join(tmp, "curl.log"),
		pyLog:   filepath.Join(tmp, "py.log"),
	}
	for src, dst := range map[string]string{
		ciToolsScript:         "scripts/ci-tools.sh",
		golangciChangedScript: "scripts/ci-golangci-changed.sh",
		golangciTagPasses:     "scripts/golangci-tag-passes.sh",
		filepath.Join(installReleaseToolDir, "action.yml"):             ".github/actions/install-release-tool/action.yml",
		filepath.Join(installReleaseToolDir, "fetch-release-asset.sh"): ".github/actions/install-release-tool/fetch-release-asset.sh",
		filepath.Join("..", "..", ".pre-commit-config.yaml"):           ".pre-commit-config.yaml",
	} {
		raw, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		writeExec(t, filepath.Join(f.repo, dst), string(raw))
	}
	fake := filepath.Join(tmp, "fakebin")
	for name, body := range fakeToolsBin {
		writeExec(t, filepath.Join(fake, name), body)
	}
	linkHostTools(t, fake, "bash", "flock", "sha256sum")
	f.path = fake + ":/usr/bin:/bin"
	f.kclKey = "kcl@" + strings.TrimPrefix(templates.KCLCLIVersion, "v") + "-linux-amd64"
	f.golangciKey = "golangci-lint@" + templates.GolangciLintVersion + "-linux-amd64"
	f.other = filepath.Join(tmp, "other-tools")
	f.preCommitVersion = preCommitPin(t)
	return f
}

func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// entry makes a ready cache entry holding an executable at rel.
func (f ciToolsFixture) entry(t *testing.T, key, rel string) string {
	t.Helper()
	return entryIn(t, f.cache, key, rel, "#!/bin/sh\necho fake\n")
}

// golangciEntry makes a ready entry of the pinned golangci-lint in root.
func (f ciToolsFixture) golangciEntry(t *testing.T, root string) string {
	t.Helper()
	return entryIn(t, root, f.golangciKey, "golangci-lint", fakeGolangci(templates.GolangciLintVersion))
}

func entryIn(t *testing.T, root, key, rel, body string) string {
	t.Helper()
	writeExec(t, filepath.Join(root, key, rel), body)
	writeExec(t, filepath.Join(root, key, ".complete"), "")
	return filepath.Join(root, key, rel)
}

func (f ciToolsFixture) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, _, err := f.exec(t, filepath.Join(f.repo, "scripts", "ci-tools.sh"), args...)
	return out, err
}

// exec runs script under bash in the fixture's environment, returning its
// combined output and its stderr alone.
func (f ciToolsFixture) exec(t *testing.T, script string, args ...string) (string, string, error) {
	t.Helper()
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = f.repo
	cmd.Env = append([]string{
		"HOME=" + filepath.Dir(f.repo),
		"PATH=" + f.path,
		"FORGE_CI_TOOLS_CACHE=" + f.cache,
		"CURL_LOG=" + f.curlLog,
		"PY_LOG=" + f.pyLog,
		"TMPDIR=" + filepath.Dir(f.repo),
		"GIT_CONFIG_NOSYSTEM=1",
	}, f.env...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String() + stderr.String(), stderr.String(), err
}

func (f ciToolsFixture) linkOf(t *testing.T, tool string) string {
	t.Helper()
	target, err := os.Readlink(filepath.Join(f.bin, tool))
	if err != nil {
		return ""
	}
	return target
}

func logOf(path string) string {
	raw, _ := os.ReadFile(path)
	return string(raw)
}

// preCommitPin is .pre-commit-config.yaml's minimum_pre_commit_version.
func preCommitPin(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", ".pre-commit-config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^minimum_pre_commit_version: "(\d+\.\d+\.\d+)"$`).FindSubmatch(raw)
	if m == nil {
		t.Fatal(`.pre-commit-config.yaml: no minimum_pre_commit_version: "X.Y.Z" — forge's pre-commit pin, which scripts/ci-tools.sh installs`)
	}
	return string(m[1])
}

// TestCIToolsLinksCachedPinsWithoutFetching: with both pins already in the
// shared cache (pre-commit as control-plane's python-tools bundle), the script
// only links them: no download, no venv.
func TestCIToolsLinksCachedPinsWithoutFetching(t *testing.T) {
	f := newCIToolsFixture(t)
	kcl := f.entry(t, f.kclKey, "kcl")
	pc := f.entry(t, "python-tools@"+f.preCommitVersion+"+shellcheck-py-0.10.0.1+py3.12-linux-amd64", "venv/bin/pre-commit")
	gl := f.golangciEntry(t, f.cache)

	for range 2 { // the second run is the cached gate's: the same, idempotently
		if out, err := f.run(t); err != nil {
			t.Fatalf("ci-tools.sh: %v\n%s", err, out)
		}
		if got := f.linkOf(t, "kcl"); got != kcl {
			t.Errorf("kcl links to %q, want the cached %q", got, kcl)
		}
		if got := f.linkOf(t, "pre-commit"); got != pc {
			t.Errorf("pre-commit links to %q, want control-plane's cached bundle %q", got, pc)
		}
		if got := f.linkOf(t, "golangci-lint"); got != gl {
			t.Errorf("golangci-lint links to %q, want the cached %q", got, gl)
		}
	}
	if l := logOf(f.curlLog); l != "" {
		t.Errorf("a cache hit downloaded:\n%s", l)
	}
	if l := logOf(f.pyLog); strings.Contains(l, "venv") {
		t.Errorf("a cache hit built a venv:\n%s", l)
	}
}

// TestCIToolsInstallsPreCommitOnAMiss: with no pre-commit entry, the script
// builds a venv at the pinned version into its own entry and links it.
func TestCIToolsInstallsPreCommitOnAMiss(t *testing.T) {
	f := newCIToolsFixture(t)
	f.entry(t, f.kclKey, "kcl")
	f.golangciEntry(t, f.cache)

	if out, err := f.run(t); err != nil {
		t.Fatalf("ci-tools.sh: %v\n%s", err, out)
	}
	key := "pre-commit@" + f.preCommitVersion + "+py3.12-linux-amd64"
	if _, err := os.Stat(filepath.Join(f.cache, key, ".complete")); err != nil {
		t.Errorf("no ready %s entry after the install: %v", key, err)
	}
	if got, want := f.linkOf(t, "pre-commit"), filepath.Join(f.cache, key, "venv", "bin", "pre-commit"); got != want {
		t.Errorf("pre-commit links to %q, want %q", got, want)
	}
	if l := logOf(f.pyLog); !strings.Contains(l, "-m venv "+filepath.Join(f.cache, key, "venv")) {
		t.Errorf("python3 was not asked for a venv at the entry's final path:\n%s", l)
	}
	if l := logOf(f.pyLog); !strings.Contains(l, "pre-commit=="+f.preCommitVersion) {
		t.Errorf("pip did not install pre-commit==%s:\n%s", f.preCommitVersion, l)
	}
}

// TestCIToolsRefusesAnUnverifiedKCL: a download whose sha256 is not the
// pinned one fails the script and leaves no entry and no link behind.
func TestCIToolsRefusesAnUnverifiedKCL(t *testing.T) {
	f := newCIToolsFixture(t)
	f.entry(t, "pre-commit@"+f.preCommitVersion+"+py3.12-linux-amd64", "venv/bin/pre-commit")
	f.golangciEntry(t, f.cache)

	out, err := f.run(t)
	if err == nil {
		t.Fatalf("ci-tools.sh passed over a kcl download that fails its checksum:\n%s", out)
	}
	if !strings.Contains(out, "NOT installed: kcl\n") {
		t.Errorf("the failure does not name kcl:\n%s", out)
	}
	if !strings.Contains(logOf(f.curlLog), "/releases/download/"+templates.KCLCLIVersion+"/") {
		t.Errorf("no download of the pinned kcl %s was attempted:\n%s", templates.KCLCLIVersion, logOf(f.curlLog))
	}
	if _, err := os.Stat(filepath.Join(f.cache, f.kclKey)); !os.IsNotExist(err) {
		t.Errorf("a failed install left %s in the cache (%v)", f.kclKey, err)
	}
	if got := f.linkOf(t, "kcl"); got != "" {
		t.Errorf("a failed install linked kcl to %q", got)
	}
}

// TestPremergeRunsCIToolsFirstOnPath: the gate links the tools before any step
// starts, and puts their directory first on PATH for all of them.
func TestPremergeRunsCIToolsFirstOnPath(t *testing.T) {
	script := readText(t, premergeScript)
	install := strings.Index(script, "\nstep ci-tools scripts/ci-tools.sh \"$tools_bin\"\n")
	export := strings.Index(script, "\nexport PATH=\"$tools_bin:$PATH\"\n")
	first := strings.Index(script, "  step test-short test_short &\n")
	if install < 0 || export < 0 || first < 0 {
		t.Fatalf("%s must run `step ci-tools scripts/ci-tools.sh \"$tools_bin\"` and `export PATH=\"$tools_bin:$PATH\"` before its first step", premergeScript)
	}
	if install > export || export > first {
		t.Errorf("%s: ci-tools, then the PATH export, must come before the steps start", premergeScript)
	}
	if !strings.Contains(script, `tools_bin="$PWD/.forge/tools/bin"`) {
		t.Errorf("%s: the tools bin must be the checkout's gitignored .forge/tools/bin", premergeScript)
	}
}

// TestCIToolsRefusesAnUnverifiedGolangciLint: as for kcl, a golangci-lint
// download that misses the pinned sha256 installs and links nothing, and
// --only golangci-lint touches no other tool.
func TestCIToolsRefusesAnUnverifiedGolangciLint(t *testing.T) {
	f := newCIToolsFixture(t)

	out, err := f.run(t, "--only", "golangci-lint")
	if err == nil {
		t.Fatalf("ci-tools.sh passed over a golangci-lint download that fails its checksum:\n%s", out)
	}
	if !strings.Contains(out, "NOT installed: golangci-lint\n") {
		t.Errorf("the failure does not name golangci-lint alone:\n%s", out)
	}
	if l := logOf(f.curlLog); !strings.Contains(l, "/golangci/golangci-lint/releases/download/"+templates.GolangciLintVersion+"/") || strings.Contains(l, "kcl") {
		t.Errorf("want one download, of the pinned golangci-lint %s:\n%s", templates.GolangciLintVersion, l)
	}
	if l := logOf(f.pyLog); l != "" {
		t.Errorf("--only golangci-lint ran python3:\n%s", l)
	}
	if _, err := os.Stat(filepath.Join(f.cache, f.golangciKey)); !os.IsNotExist(err) {
		t.Errorf("a failed install left %s in the cache (%v)", f.golangciKey, err)
	}
	if got := f.linkOf(t, "golangci-lint"); got != "" {
		t.Errorf("a failed install linked golangci-lint to %q", got)
	}
}

// TestCIToolsReusesAnotherRootsGolangciLint: a ready golangci-lint in the root
// a caller names (RELIANT_TOOLS_CACHE) is linked, not fetched — unless it is
// not the pin, or the command holds credentials and that root is one a
// sandboxed command could write.
func TestCIToolsReusesAnotherRootsGolangciLint(t *testing.T) {
	f := newCIToolsFixture(t)
	entry := f.golangciEntry(t, f.other)
	f.env = []string{"RELIANT_TOOLS_CACHE=" + f.other}

	if out, err := f.run(t, "--only", "golangci-lint"); err != nil {
		t.Fatalf("ci-tools.sh: %v\n%s", err, out)
	}
	if got := f.linkOf(t, "golangci-lint"); got != entry {
		t.Errorf("golangci-lint links to %q, want the other root's %q", got, entry)
	}
	if l := logOf(f.curlLog); l != "" {
		t.Errorf("a cache hit in another root downloaded:\n%s", l)
	}

	cred := f
	cred.cache = filepath.Join(filepath.Dir(f.repo), ".cache", "reliant-tools-v2")
	cred.env = []string{"RELIANT_CREDSANDBOX_VERSION=2", "RELIANT_TOOLS_CACHE=" + f.other}
	cred.bin = filepath.Join(filepath.Dir(f.repo), "credbin")
	if out, err := cred.run(t, "--only", "golangci-lint", cred.bin); err == nil || cred.linkOf(t, "golangci-lint") != "" {
		t.Errorf("a credentialed command linked %q from a root outside the user cache:\n%s", cred.linkOf(t, "golangci-lint"), out)
	}

	writeExec(t, entry, fakeGolangci("v1.0.0"))
	out, err := f.run(t, "--only", "golangci-lint")
	if err == nil || !strings.Contains(out, "ignoring "+entry+": it is not the pinned release") {
		t.Errorf("a golangci-lint that is not the pin was reused (err=%v):\n%s", err, out)
	}
}

// TestCIToolsReadsNoRootTheCallerDidNotName: an entry under a workspace cache
// (WORKSPACE_CACHE_DIR, TOOL_CACHE_WORKSPACE_DEFAULT) is not linked. The pin
// comes from the shared root, or is fetched and checked against its sha256.
func TestCIToolsReadsNoRootTheCallerDidNotName(t *testing.T) {
	f := newCIToolsFixture(t)
	ws := filepath.Join(filepath.Dir(f.repo), "workspace")
	entry := f.golangciEntry(t, filepath.Join(ws, "tools"))
	f.env = []string{"WORKSPACE_CACHE_DIR=" + ws, "TOOL_CACHE_WORKSPACE_DEFAULT=" + ws}

	out, _ := f.run(t, "--only", "golangci-lint")
	if got := f.linkOf(t, "golangci-lint"); got == entry {
		t.Errorf("ci-tools.sh linked %s from a workspace cache nobody named:\n%s", got, out)
	}
	if logOf(f.curlLog) == "" {
		t.Errorf("the pin was in no root it reads, yet nothing was fetched:\n%s", out)
	}

	shared := f.golangciEntry(t, f.cache)
	if out, err := f.run(t, "--only", "golangci-lint"); err != nil || f.linkOf(t, "golangci-lint") != shared {
		t.Errorf("want the shared root's %s linked, got %q (err=%v):\n%s", shared, f.linkOf(t, "golangci-lint"), err, out)
	}
}

func TestCIToolsCredentialedRefusesUnsafePrimaryCache(t *testing.T) {
	for _, mode := range []string{"override", "symlink"} {
		t.Run(mode, func(t *testing.T) {
			f := newCIToolsFixture(t)
			outside := f.cache
			marker := filepath.Join(filepath.Dir(f.repo), "executed")
			entryIn(t, outside, f.golangciKey, "golangci-lint",
				"#!/bin/sh\necho executed > '"+marker+"'\n"+strings.TrimPrefix(fakeGolangci(templates.GolangciLintVersion), "#!/bin/sh\n"))
			if mode == "symlink" {
				f.cache = filepath.Join(filepath.Dir(f.repo), ".cache", "tools")
				if err := os.MkdirAll(filepath.Dir(f.cache), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, f.cache); err != nil {
					t.Fatal(err)
				}
			}
			f.env = []string{"RELIANT_CREDSANDBOX_VERSION=2"}
			out, err := f.run(t, "--only", "golangci-lint")
			if err == nil || !strings.Contains(out, "refusing primary cache") {
				t.Fatalf("unsafe primary cache was not refused: %v\n%s", err, out)
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("unsafe entry executed (%v)", err)
			}
			if got := f.linkOf(t, "golangci-lint"); got != "" {
				t.Errorf("unsafe entry linked to %q", got)
			}
		})
	}
}

func TestCIToolsCredentialedInstallsIntoNewProtectedCache(t *testing.T) {
	f := newCIToolsFixture(t)
	f.cache = filepath.Join(filepath.Dir(f.repo), ".cache", "reliant-tools-v2")
	f.env = []string{"RELIANT_CREDSANDBOX_VERSION=2"}
	out, err := f.run(t, "--only", "pre-commit")
	if err != nil {
		t.Fatalf("protected cache install: %v\n%s", err, out)
	}
	if got := f.linkOf(t, "pre-commit"); !strings.HasPrefix(got, f.cache+string(filepath.Separator)) {
		t.Errorf("protected cache install linked %q:\n%s", got, out)
	}
}

func TestCIToolsCredentialedRefusesNoFlockFallback(t *testing.T) {
	f := newCIToolsFixture(t)
	f.cache = filepath.Join(filepath.Dir(f.repo), ".cache", "reliant-tools-v2")
	f.env = []string{"RELIANT_CREDSANDBOX_VERSION=2"}
	// Only the commands needed before the flock check; no host PATH fallback.
	f.path = filepath.Join(filepath.Dir(f.repo), "no-flock")
	if err := os.MkdirAll(f.path, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bash", "dirname", "basename", "mkdir"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(f.path, name)); err != nil {
			t.Fatal(err)
		}
	}
	out, err := f.run(t, "--only", "pre-commit")
	if err == nil || !strings.Contains(out, "refusing checkout-local install") {
		t.Fatalf("credentialed no-flock fallback was not refused: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(f.repo, ".forge", "tools", "cache")); !os.IsNotExist(err) {
		t.Errorf("no-flock fallback created a local cache (%v)", err)
	}
}

// TestCIToolsInstallsLocallyWhenTheSharedRootIsReadOnly: where the shared
// root takes no writes (an older credentials:none sandbox), a miss installs
// into the checkout's own .forge/tools/cache instead of failing.
func TestCIToolsInstallsLocallyWhenTheSharedRootIsReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through a read-only directory's mode bits")
	}
	f := newCIToolsFixture(t)
	if err := os.MkdirAll(f.cache, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.cache, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.cache, 0o755) })

	out, err := f.run(t, "--only", "pre-commit")
	if err != nil {
		t.Fatalf("ci-tools.sh: %v\n%s", err, out)
	}
	key := "pre-commit@" + f.preCommitVersion + "+py3.12-linux-amd64"
	want := filepath.Join(f.repo, ".forge", "tools", "cache", key, "venv", "bin", "pre-commit")
	if got := f.linkOf(t, "pre-commit"); got != want {
		t.Errorf("pre-commit links to %q, want the checkout-local %q:\n%s", got, want, out)
	}
}

// TestCIToolsUsage: an unknown tool or a second BIN is bad usage (2), and the
// no-flag form is the one ci-premerge.sh runs.
func TestCIToolsUsage(t *testing.T) {
	f := newCIToolsFixture(t)
	for _, args := range [][]string{{"--only", "trivy"}, {"--only"}, {"a", "b"}, {"--bogus"}} {
		out, err := f.run(t, args...)
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 2 {
			t.Errorf("ci-tools.sh %v: %v, want exit 2:\n%s", args, err, out)
		}
	}
}

// golangciFixture is a ciToolsFixture whose repo is a git repository with one
// commit changing a Go package, and a fake go whose `list` names each
// directory it is given: what scripts/ci-golangci-changed.sh needs to plan a
// lint without a Go toolchain.
func golangciFixture(t *testing.T) (ciToolsFixture, string) {
	t.Helper()
	requireBash4(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	f := newCIToolsFixture(t)
	fake := strings.Split(f.path, ":")[0]
	writeExec(t, filepath.Join(fake, "go"), `#!/usr/bin/env bash
[ "$1" = list ] || exit 1
shift 3 # list, -e, -f
shift   # the template
for d; do echo "$(pwd -P)/${d#./}"; done
`)
	f.env = append(f.env, "LINT_LOG="+filepath.Join(filepath.Dir(f.repo), "lint.log"),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = f.repo
		cmd.Env = append(os.Environ(), f.env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	writeExec(t, filepath.Join(f.repo, "a", "a.go"), "package a\n")
	writeExec(t, filepath.Join(f.repo, ".gitignore"), ".forge/\n")
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "base")
	writeExec(t, filepath.Join(f.repo, "a", "a.go"), "package a\n\nfunc F() {}\n")
	git("commit", "-qam", "change")
	return f, filepath.Join(f.repo, "scripts", "ci-golangci-changed.sh")
}

// TestGolangciChangedInstallsThePinnedLinter: with no golangci-lint at the pin
// on PATH (here one at another release), the script links the pinned one
// through scripts/ci-tools.sh into .forge/tools/bin, puts that first on PATH
// and lints with it, never with PATH's. A pr-fix or `pr` workflow
// implementer that runs it directly once stopped at "golangci-lint is not on
// PATH" (forge#3030).
func TestGolangciChangedInstallsThePinnedLinter(t *testing.T) {
	f, script := golangciFixture(t)
	writeExec(t, filepath.Join(strings.Split(f.path, ":")[0], "golangci-lint"), fakeGolangci("v1.0.0"))
	pinned := f.golangciEntry(t, f.cache)

	out, _, err := f.exec(t, script, "HEAD^1")
	if err != nil {
		t.Fatalf("ci-golangci-changed.sh: %v\n%s", err, out)
	}
	if got := f.linkOf(t, "golangci-lint"); got != pinned {
		t.Errorf("golangci-lint links to %q, want the pinned %q:\n%s", got, pinned, out)
	}
	lint := logOf(filepath.Join(filepath.Dir(f.repo), "lint.log"))
	if !strings.Contains(lint, " run --new-from-rev=HEAD^1 --whole-files ./a") {
		t.Errorf("the pinned golangci-lint did not lint ./a:\n%s\n%s", lint, out)
	}
	if !strings.Contains(out, "has version "+strings.TrimPrefix(templates.GolangciLintVersion, "v")) || strings.Contains(out, "has version 1.0.0") {
		t.Errorf("the lint did not run the pinned release:\n%s", out)
	}
}

// TestGolangciChangedExits127WhenItCannotInstall holds the exit-status
// contract control-plane's scripts/pr/check.sh relies on: when the pinned
// golangci-lint cannot be had (here a download that fails its checksum), the
// script exits 127 with ONE stderr line saying why, so the check reads
// "unjudged", never a finding (1) or bad usage (2). check.sh detects the
// self-install by grepping the script for scripts/ci-tools.sh.
func TestGolangciChangedExits127WhenItCannotInstall(t *testing.T) {
	f, script := golangciFixture(t)

	_, stderr, err := f.exec(t, script, "HEAD^1")
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 127 {
		t.Fatalf("ci-golangci-changed.sh: %v, want exit 127; stderr:\n%s", err, stderr)
	}
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	// GNU sha256sum's verdict comes first in the log, or macOS's summary does.
	checksum := strings.Contains(stderr, "FAILED") || strings.Contains(stderr, "did NOT match")
	if len(lines) != 1 || !strings.Contains(lines[0], "could not install") || !checksum {
		t.Errorf("want one stderr line naming the failed checksum, got:\n%s", stderr)
	}
	if l := logOf(filepath.Join(filepath.Dir(f.repo), "lint.log")); l != "" {
		t.Errorf("something linted:\n%s", l)
	}
	if !strings.Contains(readText(t, golangciChangedScript), "scripts/ci-tools.sh") {
		t.Errorf("%s no longer names scripts/ci-tools.sh, which control-plane's check.sh greps for", golangciChangedScript)
	}
}

// TestGolangciChangedPlanInstallsNothing: --plan only plans.
func TestGolangciChangedPlanInstallsNothing(t *testing.T) {
	f, script := golangciFixture(t)

	out, _, err := f.exec(t, script, "--plan", "HEAD^1")
	if err != nil || !strings.Contains(out, "1 package(s) under .golangci.yml, 0 under pkg/.golangci.yml\n  ./a\n") {
		t.Fatalf("ci-golangci-changed.sh --plan: %v\n%s", err, out)
	}
	if l := logOf(f.curlLog); l != "" {
		t.Errorf("--plan downloaded:\n%s", l)
	}
	if _, err := os.Stat(f.bin); !os.IsNotExist(err) {
		t.Errorf("--plan made %s (%v)", f.bin, err)
	}
}
