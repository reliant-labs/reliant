//go:build !windows

// scripts/gate-tools.sh and scripts/ci-tools.sh are bash over a Unix host's
// tools, so the file builds for every OS but Windows.

package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	gateToolsScript = filepath.Join("..", "..", "scripts", "gate-tools.sh")
	gateScript      = filepath.Join("..", "..", "scripts", "gate.sh")
	e2eSuiteFile    = filepath.Join(workflowsDir, "e2e-suite.yml")
	installMigrate  = filepath.Join("..", "..", ".github", "actions", "install-migrate", "action.yml")
)

// gateToolsFixture is a checkout holding the real scripts/gate-tools.sh, a
// scripts/ci-tools.sh stub that logs its arguments and writes the tools its
// --only names into BIN, and a host of fakes: go builds a fake forge whose
// `tools install` writes the codegen tools into $GOBIN; docker answers with
// $DOCKER_SERVER. PATH is the host dir plus the few coreutils the script
// runs, so a tool the host dir lacks is missing.
func gateToolsFixture(t *testing.T, without ...string) (root, path string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	root = t.TempDir()
	raw, err := os.ReadFile(gateToolsScript)
	if err != nil {
		t.Fatal(err)
	}
	fixtureFile2(t, root, "scripts/gate-tools.sh", string(raw))
	fixtureFile2(t, root, "scripts/ci-tools.sh", `#!/usr/bin/env bash
echo "ci-tools $*" >>"$FIXTURE_ROOT/calls"
[[ ${CI_TOOLS_RC:-0} == 0 ]] || exit "$CI_TOOLS_RC"
only=$2 bin=$3
IFS=, read -ra ts <<<"$only"
for t in "${ts[@]}"; do printf '#!/bin/sh\n' >"$bin/$t"; chmod +x "$bin/$t"; done
`)
	host := map[string]string{
		"git": "#!/usr/bin/env bash\ncase $* in *--show-toplevel*) echo \"$FIXTURE_ROOT\";; *) echo abc1234;; esac\n",
		"go": `#!/usr/bin/env bash
echo "go $*" >>"$FIXTURE_ROOT/calls"
[[ $1 == build ]] || exit 0
[[ ${GO_BUILD_RC:-0} == 0 ]] || exit "$GO_BUILD_RC"
while (($#)); do [[ $1 == -o ]] && out=$2; shift; done
cat >"$out" <<'FORGE'
#!/usr/bin/env bash
echo "forge $*" >>"$FIXTURE_ROOT/calls"
[[ ${FORGE_TOOLS_RC:-0} == 0 ]] || exit "$FORGE_TOOLS_RC"
for t in protoc-gen-go protoc-gen-connect-go goimports; do printf '#!/bin/sh\n' >"$GOBIN/$t"; chmod +x "$GOBIN/$t"; done
FORGE
chmod +x "$out"
`,
		"docker": "#!/usr/bin/env bash\necho \"${DOCKER_SERVER-29.0}\"\n",
	}
	for _, name := range []string{"node", "npm", "npx", "pnpm", "k3d", "kubectl", "helm"} {
		host[name] = "#!/bin/sh\nexit 0\n"
	}
	for name, body := range host {
		if !slices.Contains(without, name) {
			fixtureFile2(t, root, "host/"+name, body)
		}
	}
	sys := filepath.Join(root, "sys")
	if err := os.MkdirAll(sys, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bash", "mkdir", "mv", "mktemp", "rm", "cat", "chmod"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is not installed", name)
		}
		if err := os.Symlink(p, filepath.Join(sys, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root, filepath.Join(root, "host") + ":" + sys
}

func fixtureFile2(t *testing.T, root, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	fixtureFile(t, root, name, content)
}

func runGateTools(t *testing.T, root, path string, args []string, env ...string) (int, string) {
	t.Helper()
	// The fixture's own bash (gateToolsFixture linked it into sys/).
	cmd := exec.Command(filepath.Join(root, "sys", "bash"), append([]string{filepath.Join(root, "scripts", "gate-tools.sh")}, args...)...)
	cmd.Dir = root
	cmd.Env = append([]string{"PATH=" + path, "FIXTURE_ROOT=" + root, "HOME=" + root, "TMPDIR=" + root}, env...)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	if exit, ok := err.(*exec.ExitError); ok {
		return exit.ExitCode(), string(out)
	}
	t.Fatal(err)
	return 0, ""
}

// TestGateToolsProvisionsOrRefuses pins gate-tools.sh's contract: it
// provisions forge's pinned tools (scripts/ci-tools.sh), forge built from the
// checkout and its codegen tools, and exits 2 (UNPROVEN) on a missing host
// tool, a silent docker daemon or a failed provisioning, naming the cause, and
// 1 only when forge itself does not build.
func TestGateToolsProvisionsOrRefuses(t *testing.T) {
	const allTools = "ci-tools --only kcl,pre-commit,golangci-lint,buf,task,dlv,migrate "
	for _, tc := range []struct {
		name    string
		mode    string
		without []string
		env     []string
		code    int
		want    string
		noTools bool // ci-tools.sh must not have run
	}{
		{name: "provisions", mode: "test", want: "every tool the lanes need resolves"},
		{name: "missing-host-tool", mode: "test", without: []string{"helm"}, code: 2, want: "host tool(s) not on PATH: helm", noTools: true},
		{name: "silent-docker-daemon", mode: "test", env: []string{"DOCKER_SERVER="}, code: 2, want: "no daemon answers", noTools: true},
		{name: "reliant-gate-needs-no-docker", mode: "test", without: []string{"docker", "k3d", "kubectl", "helm"}, env: []string{"RELIANT_GATE=1"}, want: "every tool the lanes need resolves"},
		{name: "pinned-tool-install-failed", mode: "test", env: []string{"CI_TOOLS_RC=1"}, code: 2, want: "could not provision the pinned tools"},
		{name: "forge-does-not-build", mode: "test", env: []string{"GO_BUILD_RC=1"}, code: 1, want: "forge does not build"},
		{name: "codegen-tools-failed", mode: "test", env: []string{"FORGE_TOOLS_RC=1"}, code: 2, want: "forge tools install could not provision"},
		{name: "ptrace-scope-1", mode: "test", env: []string{"PTRACE=1"}, code: 2, want: "kernel.yama.ptrace_scope is 1", noTools: true},
		{name: "ptrace-scope-1-without-e2e", mode: "test", env: []string{"PTRACE=1", "GATE_SELECTED_LANES=unit-1 cli-2"}, want: "every tool the lanes need resolves"},
		{name: "lint", mode: "lint"},
		{name: "lint-install-failed", mode: "lint", env: []string{"CI_TOOLS_RC=1"}, code: 2, want: "could not provision golangci-lint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path := gateToolsFixture(t, tc.without...)
			bin := filepath.Join(root, ".forge", "tools", "bin")
			scope := filepath.Join(root, "ptrace_scope")
			ptrace := "0"
			for _, e := range tc.env {
				if v, ok := strings.CutPrefix(e, "PTRACE="); ok {
					ptrace = v
				}
			}
			if err := os.WriteFile(scope, []byte(ptrace+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			code, out := runGateTools(t, root, path, []string{tc.mode, bin}, append(tc.env, "GATE_PTRACE_SCOPE_FILE="+scope)...)
			if code != tc.code {
				t.Fatalf("exit %d, want %d:\n%s", code, tc.code, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("output lacks %q:\n%s", tc.want, out)
			}
			calls := logOf(filepath.Join(root, "calls"))
			if tc.noTools && strings.Contains(calls, "ci-tools") {
				t.Errorf("provisioned after a host check failed:\n%s", calls)
			}
			switch {
			case tc.mode == "lint":
				if !strings.Contains(calls, "ci-tools --only golangci-lint "+bin) || strings.Contains(calls, "go build") {
					t.Errorf("the lint stage provisions golangci-lint alone:\n%s", calls)
				}
			case tc.code == 0:
				for _, want := range []string{allTools + bin, "go build -ldflags -X github.com/reliant-labs/forge/internal/buildinfo.DevForgeRoot=" + root, "forge tools install --force protoc-gen-go protoc-gen-connect-go goimports"} {
					if !strings.Contains(calls, want) {
						t.Errorf("calls lack %q:\n%s", want, calls)
					}
				}
				if _, err := os.Stat(filepath.Join(bin, "forge")); err != nil {
					t.Errorf("no forge in %s: %v", bin, err)
				}
			}
		})
	}
}

// shellArray is the words of `name=(...)` on one line of a bash script.
func shellArray(t *testing.T, body, name string) []string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `=\(([^)]*)\)$`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no %s=(...) line", name)
	}
	return strings.Fields(m[1])
}

// TestGateToolsCoverTheE2ESuitesTools: the tools gate-tools.sh requires are
// exactly the ones e2e-suite.yml verifies before a shard runs (and that list
// holds every tool requireTool asks for, TestE2ESuiteVerifiesEveryRequiredTool),
// and every one forge pins is provisioned, not left to the host.
func TestGateToolsCoverTheE2ESuitesTools(t *testing.T) {
	script := readText(t, gateToolsScript)
	suite := readText(t, e2eSuiteFile)
	m := regexp.MustCompile(`(?m)^\s*for tool in ([^;]+); do$`).FindStringSubmatch(suite)
	if m == nil {
		t.Fatalf("%s: no `for tool in ...; do` verify loop", e2eSuiteFile)
	}
	want := strings.Fields(m[1])
	got := shellArray(t, script, "required_tools")
	if !slices.Equal(got, want) {
		t.Errorf("gate-tools.sh required_tools = %q, want e2e-suite.yml's %q", got, want)
	}
	host := shellArray(t, script, "host_tools")
	provisioned := []string{"kcl", "pre-commit", "golangci-lint", "buf", "task", "dlv", "migrate", "forge", "protoc-gen-go", "protoc-gen-connect-go", "goimports"}
	for _, tool := range want {
		if !slices.Contains(host, tool) && !slices.Contains(provisioned, tool) {
			t.Errorf("%s is required but neither provisioned nor a host tool", tool)
		}
		if slices.Contains(host, tool) && slices.Contains(provisioned, tool) {
			t.Errorf("%s is both provisioned and required of the host", tool)
		}
	}
	if !strings.Contains(script, "--only "+strings.Join(provisioned[:7], ",")+" ") {
		t.Errorf("gate-tools.sh does not provision %v through scripts/ci-tools.sh", provisioned[:7])
	}
}

// TestCIToolsPinsMatchTheWorkflows: what scripts/ci-tools.sh installs for the
// gate is what Actions installs. dlv is e2e-suite.yml's go install line,
// migrate the install-migrate action's (which tracks go.mod), pre-commit
// .pre-commit-config.yaml's (which e2e-suite.yml's pipx line repeats), and
// buf, task, kcl and golangci-lint the install-release-tool action's.
func TestCIToolsPinsMatchTheWorkflows(t *testing.T) {
	if testing.Short() {
		t.Skip("execs bash; runs in task test")
	}
	// Read here too, so the test cache sees an edit to any input.
	suite := readText(t, e2eSuiteFile)
	migrate := readText(t, installMigrate)
	gomod := readText(t, filepath.Join("..", "..", "go.mod"))
	action := readText(t, filepath.Join(installReleaseToolDir, "action.yml"))
	_ = readText(t, ciToolsScript)
	out, err := exec.Command("bash", ciToolsScript, "--pins").CombinedOutput()
	if err != nil {
		t.Fatalf("ci-tools.sh --pins: %v\n%s", err, out)
	}
	pins := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		tool, version, _ := strings.Cut(line, " ")
		pins[tool] = version
	}
	one := func(src, re string) string {
		t.Helper()
		ms := regexp.MustCompile(re).FindAllStringSubmatch(src, -1)
		if len(ms) != 1 {
			t.Fatalf("want exactly one match of %s, got %d", re, len(ms))
		}
		return ms[0][1]
	}
	want := map[string]string{
		"dlv":        one(suite, `(?m)^\s*go install github\.com/go-delve/delve/cmd/dlv@(v[0-9.]+)\s*$`),
		"migrate":    one(migrate, `(?m)go install -tags postgres github\.com/golang-migrate/migrate/v4/cmd/migrate@(v[0-9.]+)\s*$`),
		"pre-commit": one(suite, `pipx install pre-commit==([0-9.]+)`),
	}
	for _, tool := range []string{"buf", "task", "kcl", "golangci-lint"} {
		want[tool] = one(action, `(?m)^\s*`+regexp.QuoteMeta(tool)+`\)\s+set -- \S+ (v[0-9.]+) `)
	}
	for tool, v := range want {
		if pins[tool] != v {
			t.Errorf("ci-tools.sh pins %s %q, the workflows install %q", tool, pins[tool], v)
		}
	}
	if gm := one(gomod, `(?m)^\s*github\.com/golang-migrate/migrate/v4 (v[0-9.]+)`); gm != want["migrate"] {
		t.Errorf("install-migrate installs migrate %s, go.mod links %s: bump them together", want["migrate"], gm)
	}
}

// TestGateLintIsMainsLintJob: `gate.sh lint` runs what ci.yml's Lint job runs
// (golangci-lint over the root and pkg/, then once per build-tag pass
// scripts/golangci-tag-passes.sh lists, go vet, go vet -tags
// e2e,ml_serving_e2e, scripts/ci-gofmt.sh), plus `forge lint` over forge
// itself unless GATE_FORGE_LINT=0: forge gates its own lint as it asks every
// project to.
func TestGateLintIsMainsLintJob(t *testing.T) {
	gate := readText(t, gateScript)
	lint := gate[strings.Index(gate, "\n  lint)\n"):]
	ci := readText(t, ciWorkflow)
	job := ci[strings.Index(ci, "\n  lint:\n"):]
	job = job[:strings.Index(job[1:], "\n  test-short:\n")]
	for _, pair := range [][2]string{
		{"golangci-lint run || rc=1", "uses: golangci/golangci-lint-action@"},
		{"(cd pkg && golangci-lint run) || rc=1", "working-directory: pkg"},
		{"scripts/golangci-tag-passes.sh", "scripts/golangci-tag-passes.sh"},
		{`(cd "${p[0]}" && golangci-lint run --build-tags="${p[1]}" "${p[@]:2}") || rc=1`, `(cd "${p[0]}" && golangci-lint run --build-tags="${p[1]}" "${p[@]:2}") || rc=1`},
		{"vet() { go vet ./...; }", "run: go vet ./..."},
		{"gofmt_clean() { scripts/ci-gofmt.sh; }", "run: scripts/ci-gofmt.sh"},
		{`go vet -tags e2e,ml_serving_e2e "${p[@]}"`, `go vet -tags e2e,ml_serving_e2e "${pkgs[@]}"`},
	} {
		if !strings.Contains(lint, pair[0]) {
			t.Errorf("gate.sh lint lacks %q", pair[0])
		}
		if !strings.Contains(job, pair[1]) {
			t.Errorf("ci.yml's lint job lacks %q: gate.sh lint must change with it", pair[1])
		}
	}
	if !strings.Contains(lint, "lanes=(golangci vet vet_e2e gofmt_clean)") || !strings.Contains(lint, `[[ ${GATE_FORGE_LINT:-1} == 0 ]] || lanes+=(forge_lint)`) {
		t.Error("gate.sh lint must run golangci, vet, vet_e2e and gofmt_clean, and forge lint unless GATE_FORGE_LINT=0")
	}
}

// TestGateShardsTheFullLanesLikeCI: gate.sh runs the unit and internal/cli
// lanes as ci.yml's test and test-cli matrices do, through the one partition
// (scripts/ci-test-full-shard.sh) and with the same shard counts, each shard a
// lane of its own (unit-1.., cli-1..) so a red names its shard.
func TestGateShardsTheFullLanesLikeCI(t *testing.T) {
	gate := readText(t, gateScript)
	wf := readWorkflow(t)
	for _, tc := range []struct{ job, lane string }{{"test", "unit"}, {"test-cli", "cli"}} {
		var n []string
		for _, e := range wf.Jobs[tc.job].Strategy.Matrix.Include {
			f := strings.Fields(e["args"])
			if len(f) != 3 || f[0] != tc.lane {
				t.Fatalf("ci.yml %s matrix args %q, want %q I N", tc.job, e["args"], tc.lane)
			}
			n = append(n, f[2])
		}
		if len(n) == 0 {
			t.Fatalf("ci.yml %s has no matrix", tc.job)
		}
		if want := tc.lane + "_shards=" + n[0]; !strings.Contains(gate, "\n"+want+"\n") {
			t.Errorf("gate.sh lacks %q: its %s lanes must be ci.yml %s's %s shards", want, tc.lane, tc.job, n[0])
		}
	}
	if m := regexp.MustCompile(`(?m)^env:\n  GOFLAGS: (\S+)$`).FindStringSubmatch(readText(t, ciWorkflow)); m == nil || !strings.Contains(gate, "\nci_goflags="+m[1]+"\n") {
		t.Errorf("gate.sh's ci_goflags must be ci.yml's workflow-level GOFLAGS (%v), which its test jobs build under", m)
	}
	for _, want := range []string{
		// The shard's whole environment, as one line (not a literal that
		// starts with the variable: goexec's trimpath guard reads those as a
		// child environment this test builds).
		`shard() { GOFLAGS=$ci_goflags CI_TEST_TIMEOUT=$shard_timeout CI_TEST_JSON="$logs/$1-$(($2 + 1)).json" GO_TEST_VET=-vet=off scripts/ci-test-full-shard.sh "$1" "$2" "$3"; }`,
		"\nshard_timeout=60m\n",
		`unit-[1-9]*) PATH=$unit_path shard unit $((${1#unit-} - 1)) "$unit_shards" ;;`,
		`cli-[1-9]*) PATH=$cli_path shard cli $((${1#cli-} - 1)) "$cli_shards" ;;`,
		`guards) PATH=$cli_path guards ;;`,
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("gate.sh lacks %q", want)
		}
	}
	if strings.Contains(gate, "go test -race -count=1 -timeout 45m") {
		t.Error("gate.sh still runs internal/cli unsharded")
	}
}

// TestGateLanesSeeTheirActionsJobsTools: gate.sh's unit, cli and guards lanes
// see exactly the tools their Actions jobs install (ci.yml's test, test-cli
// and test-short-warm: install-release-tool and install-migrate steps) beside
// ubuntu-latest's, every other gate-provisioned tool hidden; and job_path
// really hides them.
func TestGateLanesSeeTheirActionsJobsTools(t *testing.T) {
	gate := readText(t, gateScript)
	ci := readText(t, ciWorkflow)
	jobTools := func(job string) []string {
		body := ci[strings.Index(ci, "\n  "+job+":\n")+1:]
		if end := regexp.MustCompile(`\n  [a-z][a-z-]*:\n`).FindStringIndex(body[1:]); end != nil {
			body = body[:end[0]+1]
		}
		var tools []string
		for _, m := range regexp.MustCompile(`(?m)^\s+tool: (\S+)$`).FindAllStringSubmatch(body, -1) {
			tools = append(tools, m[1])
		}
		if strings.Contains(body, "uses: ./.github/actions/install-migrate") {
			tools = append(tools, "migrate")
		}
		slices.Sort(tools)
		return tools
	}
	sortedArray := func(name string) []string {
		a := shellArray(t, gate, name)
		slices.Sort(a)
		return a
	}
	for _, tc := range []struct{ job, array string }{{"test", "unit_job_tools"}, {"test-cli", "cli_job_tools"}, {"test-short-warm", "cli_job_tools"}} {
		if got, want := sortedArray(tc.array), jobTools(tc.job); !slices.Equal(got, want) {
			t.Errorf("gate.sh %s = %q, ci.yml %s installs %q", tc.array, got, tc.job, want)
		}
	}
	hidden := shellArray(t, gate, "gate_only_tools")
	for _, tool := range []string{"kcl", "pre-commit", "golangci-lint", "buf", "task", "dlv", "migrate", "forge", "protoc-gen-go", "protoc-gen-connect-go", "goimports"} {
		if !slices.Contains(hidden, tool) {
			t.Errorf("gate.sh provisions %s but gate_only_tools does not hide it from the lanes whose job lacks it", tool)
		}
	}

	// job_path itself: run the function from gate.sh over a PATH of two dirs.
	requireBash4(t)
	start := strings.Index(gate, "\njob_path() {")
	end := strings.Index(gate[start+1:], "\n}\n")
	fn := gate[start : start+1+end+3]
	tmp := t.TempDir()
	a, b := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for dir, names := range map[string][]string{a: {"kcl", "buf", "go"}, b: {"go", "pnpm", "node"}} {
		for _, n := range names {
			writeExec(t, filepath.Join(dir, n), "#!/bin/sh\n")
		}
	}
	script := "set -u\nlogs=" + tmp + "\ngate_only_tools=(kcl buf pnpm)\n" + fn + "\njob_path unit buf\n"
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(), "PATH="+a+":"+b+":/usr/bin:/bin")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("job_path: %v\n%s", err, out)
	}
	dir := strings.TrimSpace(string(out))
	for name, want := range map[string]string{"buf": filepath.Join(a, "buf"), "go": filepath.Join(a, "go"), "node": filepath.Join(b, "node")} {
		if got, err := os.Readlink(filepath.Join(dir, name)); err != nil || got != want {
			t.Errorf("%s -> %q (%v), want %q (first on PATH)", name, got, err, want)
		}
	}
	for _, name := range []string{"kcl", "pnpm"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); err == nil {
			t.Errorf("job_path linked %s, which the job does not have", name)
		}
	}
}
