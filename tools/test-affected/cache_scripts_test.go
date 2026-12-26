package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func scriptFixture(t *testing.T, name string) string {
	t.Helper()
	if testing.Short() {
		t.Skip("real shell/compiler subprocesses; runs in full scoped tests")
	}
	root := t.TempDir()
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", name))
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, root, "scripts/"+name, string(b), 0755)
	return root
}
func putFixture(t *testing.T, root, name, body string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}
func runFixture(root, script string, env []string, args ...string) ([]byte, error) {
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "scripts", script)}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

func TestGeneratorNeverReusesUnprovenRuntime(t *testing.T) {
	root := scriptFixture(t, "proto-generate-atomic.sh")
	putFixture(t, root, "template.yaml", "inputs:\n  - directory: contract\n", 0644)
	putFixture(t, root, "contract/input.proto", "contract-v1", 0644)
	putFixture(t, root, "plugin.js", "plugin-v1", 0644)
	buf := filepath.Join(root, "buf")
	generator := "#!/usr/bin/env bash\nset -euo pipefail\ncat template.yaml >/dev/null\ninput=$(cat contract/input.proto)\nplugin=$(cat plugin.js)\nwhile [ \"$1\" != -o ]; do shift; done\nmkdir -p \"$2/gen\"\nprintf '%s:%s:BUF-V1' \"$input\" \"$plugin\" >\"$2/gen/result\"\n"
	putFixture(t, root, "buf", generator, 0755)
	env := []string{"BUF=" + buf, "XDG_CACHE_HOME=" + filepath.Join(root, "cache")}
	run := func() {
		t.Helper()
		if out, err := runFixture(root, "proto-generate-atomic.sh", env, "template.yaml", "gen"); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	read := func() string {
		t.Helper()
		b, e := os.ReadFile(filepath.Join(root, "gen/result"))
		if e != nil {
			t.Fatal(e)
		}
		return string(b)
	}
	run()
	original := read()
	// Same command path, pins and template, different executable bytes.
	putFixture(t, root, "buf", strings.ReplaceAll(generator, "BUF-V1", "BUF-V2"), 0755)
	run()
	if read() == original {
		t.Fatal("changed executable was skipped")
	}
	putFixture(t, root, "buf", generator, 0755)
	run()
	if read() != original {
		t.Fatal("restored executable reused fake output")
	}
	putFixture(t, root, "plugin.js", "plugin-v2", 0644)
	run()
	if !strings.Contains(read(), "plugin-v2") {
		t.Fatal("installed plugin edit was skipped")
	}
	putFixture(t, root, "gen/result", "hand edit", 0644)
	run()
	if read() == "hand edit" {
		t.Fatal("altered output was accepted")
	}
	before := read()
	if err := os.Remove(filepath.Join(root, "contract/input.proto")); err != nil {
		t.Fatal(err)
	}
	if out, err := runFixture(root, "proto-generate-atomic.sh", env, "template.yaml", "gen"); err == nil {
		t.Fatalf("failed input read accepted: %s", out)
	}
	if read() != before {
		t.Fatal("failure replaced existing output")
	}
}

// A hosted runner (16 GiB) ran out of memory with forge generate beside the
// other phases (reliant#1772 in the merge queue, three times): under the
// threshold it must run alone; on the 64 GiB dev host it stays concurrent.
func TestMergeGateRunsGenerateAloneOnASmallHost(t *testing.T) {
	root := scriptFixture(t, "merge-gate.sh")
	b, err := os.ReadFile(filepath.Join(root, "scripts/merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// The memory budget alone: the CPU budget after it reads mem_gib.
	start, end := "mem_kib=$(awk", "# ── the gate's CPU budget"
	_, rest, ok := strings.Cut(string(b), start)
	if !ok {
		t.Fatalf("merge-gate missing the memory budget %q", start)
	}
	block, _, ok := strings.Cut(rest, end)
	if !ok {
		t.Fatalf("merge-gate memory budget does not end at %q", end)
	}
	if !strings.Contains(string(b), `elif [ "$gen_alone" = 1 ]; then`) {
		t.Fatal("merge-gate computes gen_alone but never sequences generate on it")
	}
	// A generate that failed alone must not schedule docs after build, and whatever
	// did start is waited for even on failure: cleanup removes the scratch checkouts.
	for _, want := range []string{
		`[ "$dgen" = true ] && [ "$fail" = 0 ] && docs_after_build=1`,
		"\nfor p in ${pids[@]+\"${pids[@]}\"}; do wait \"$p\" || fail=1; done\n",
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("merge-gate must contain %q", want)
		}
	}
	for _, tc := range []struct {
		env  []string
		want string
	}{
		{[]string{"MG_MEM_GIB=16"}, "1"},
		{[]string{"MG_MEM_GIB=64"}, "0"},
		{[]string{"MG_MEM_GIB=64", "MG_GEN_ALONE_GIB=128"}, "1"},
		{[]string{"MG_MEM_GIB=0"}, "0"},                        // unknown size: the concurrent default
		{[]string{"MG_MEM_GIB=lots"}, "0"},                     // not a count: unknown
		{[]string{"MG_MEM_GIB=16", "MG_GEN_ALONE_GIB=x"}, "1"}, // not a count: the default 32
	} {
		cmd := exec.Command("bash", "-c", start+block+"\necho \"$gen_alone\"")
		cmd.Env = append(os.Environ(), tc.env...)
		// CPU-budget diagnostics belong on stderr, not in the result.
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v\n%s", tc.env, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != tc.want {
			t.Errorf("%v: gen_alone=%q, want %q", tc.env, got, tc.want)
		}
	}
}

// The daemon bounds a slotted gate with memory.high on a cgroup above it (12 GiB
// on a 126 GiB machine): that is the memory the gate has, not the machine's.
func TestMergeGateSizesToItsOwnCgroupsMemoryLimit(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	start, end := strings.Index(string(b), "cg_max=$(cat"), strings.Index(string(b), "# ── the gate's CPU budget")
	if start < 0 || end <= start {
		t.Fatal("merge-gate has no memory budget section")
	}
	const gib = 1 << 30
	for _, tc := range []struct {
		name, leafHigh, leafMax, cmdHigh, allHigh, env string
		want                                           string // mem_gib cmd_gib gate_gib gen_alone
	}{
		{"no limit", "max", "max", "max", "max", "", "126 0 126 0"},
		{"the limit all commands share", "max", "max", "max", fmt.Sprint(106 * gib), "", "106 0 106 0"},
		{"files unreadable", "", "", "", "", "", "126 0 126 0"},
		{"the command's memory.high", "max", "max", fmt.Sprint(12 * gib), "max", "", "126 12 12 1"},
		{"the tightest on the path", "max", fmt.Sprint(8 * gib), fmt.Sprint(12 * gib), "max", "", "126 8 8 1"},
		{"a wide limit keeps generate concurrent", "max", "max", fmt.Sprint(64 * gib), "max", "", "126 64 64 0"},
		{"above the machine", "max", "max", fmt.Sprint(500 * gib), "max", "", "126 500 126 0"},
		{"under a GiB is a limit still", "max", fmt.Sprint(gib / 2), "max", "max", "", "126 1 1 1"},
		{"not a size", "lots", "max", "max", "max", "", "126 0 126 0"},
		{"both", "max", "max", fmt.Sprint(12 * gib), fmt.Sprint(106 * gib), "", "106 12 12 1"},
		{"MG_MEM_GIB wins", "max", "max", fmt.Sprint(12 * gib), "max", "MG_MEM_GIB=64", "64 0 64 0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for path, v := range map[string]string{"commands/cmd-7-1/heavy/memory.high": tc.leafHigh, "commands/cmd-7-1/heavy/memory.max": tc.leafMax, "commands/cmd-7-1/memory.high": tc.cmdHigh, "commands/memory.high": tc.allHigh} {
				if v != "" {
					putFixture(t, root, path, v+"\n", 0o644)
				}
			}
			section := strings.ReplaceAll(string(b[start:end]), "/sys/fs/cgroup", root)
			section = strings.ReplaceAll(section, "$(sed -n 's/^0:://p' /proc/self/cgroup 2>/dev/null)", "/commands/cmd-7-1/heavy")
			cmd := exec.Command("bash", "-c", "set -uo pipefail; unset MG_MEM_GIB MG_GEN_ALONE_GIB; export "+tc.env+" _=; mem_kib=$((126 * 1048576))\n"+section+"\necho $mem_gib $cmd_gib $gate_gib $gen_alone")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if got := strings.TrimSpace(string(out)); got != tc.want {
				t.Errorf("mem_gib cmd_gib gate_gib gen_alone = %q, want %q", got, tc.want)
			}
		})
	}
}

// The queue's 16 GiB runner ran out of memory with vite builds (the renderer's
// release build alone peaked at 11.8 GB RSS) beside test, tsc -b and lint
// (#2935 and #3009, two entries each). On a small host the gate defers the
// release build until every other phase has been waited for, and runs it
// before an --amend failure resets the tree; on a bigger host it still
// launches beside the rest.
func TestMergeGateDefersTheViteBuildsOnASmallHost(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot, "scripts", "merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	defer_ := strings.Index(src, "if [ \"$gen_alone\" = 1 ]; then\n    bundles_after=1\n  else\n")
	webBG := strings.Index(src, "phase webbuild scripts/web-release-build.sh & pids+=($!)")
	waitAll := strings.Index(src, "\nfor p in ${pids[@]+\"${pids[@]}\"}; do wait \"$p\" || fail=1; done\n")
	run := strings.Index(src, "\nif [ \"${bundles_after:-0}\" = 1 ]; then run_bundles || fail=1; fi\n")
	reset := strings.Index(src, "\nif [ \"$amend\" = 1 ] && [ \"$fail\" != 0 ]")
	for name, i := range map[string]int{"the small-host branch": defer_,
		"the background release build": webBG, "the wait for every phase": waitAll, "the deferred run": run, "the --amend reset": reset} {
		if i < 0 {
			t.Fatalf("merge-gate.sh has no %s", name)
		}
	}
	if !(defer_ < webBG && webBG < waitAll && waitAll < run && run < reset) {
		t.Fatal("merge-gate.sh must launch the release build in the background only off a small host, and run it deferred after waiting for every phase and before the --amend reset")
	}
	if !strings.Contains(src, " typecheck webbuild golangci ") {
		t.Error("the summary table must list the webbuild phase's row")
	}
}

// run_bundles runs the selected release build, and fails if it did.
func TestMergeGateRunBundlesRunsEachSelectedBuildInTurn(t *testing.T) {
	root := scriptFixture(t, "merge-gate.sh")
	b, err := os.ReadFile(filepath.Join(root, "scripts/merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "run_bundles() {")
	if i < 0 {
		t.Fatal("merge-gate has no run_bundles function")
	}
	fn, _, ok := strings.Cut(src[i:], "\n}\n")
	if !ok {
		t.Fatal("run_bundles does not end")
	}
	for _, tc := range []struct {
		name, web, fail, want string
		rc                    int
	}{
		{"release build", "true", "", "webbuild", 0},
		{"release build, failing", "true", "webbuild", "webbuild", 1},
		{"none selected", "false", "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := filepath.Join(t.TempDir(), "calls")
			script := fn + "\n}\n" + `phase() { printf '%s ' "$1" >>"$CALLS"; [ "$1" != "$FAIL" ]; }` + "\nrun_bundles"
			cmd := exec.Command("bash", "-c", script)
			cmd.Env = append(os.Environ(), "CALLS="+calls, "FAIL="+tc.fail, "webbuild="+tc.web, "gate_gib=15")
			out, err := cmd.CombinedOutput()
			rc := 0
			if ee, ok := err.(*exec.ExitError); ok {
				rc = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(calls)
			if strings.TrimSpace(string(got)) != tc.want || rc != tc.rc {
				t.Fatalf("phases %q rc %d, want %q rc %d\n%s", got, rc, tc.want, tc.rc, out)
			}
		})
	}
}

// On a small host the test phase waits for a generate running alone (avg 313s
// in the merge queue, before the test phase's own ~281s). prewarm_tests
// compiles the selected test packages in that shadow: niced, a quarter of the
// budget, compile-only (`go list -export`, never a 2.7 GiB link), with the
// test phase's -buildvcs=false so its cache entries are the ones go test
// reuses. It never fails the gate, and the gate waits for it before testing.
func TestMergeGatePrewarmsTestsBesideAGenerateRunningAlone(t *testing.T) {
	root := scriptFixture(t, "merge-gate.sh")
	b, err := os.ReadFile(filepath.Join(root, "scripts/merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	_, rest, ok := strings.Cut(src, `elif [ "$gen_alone" = 1 ]; then`)
	if !ok {
		t.Fatal("merge-gate has no gen_alone branch")
	}
	branch, _, _ := strings.Cut(rest, "\n    else ")
	pre, gen, wait := strings.Index(branch, "phase prewarm prewarm_tests &"), strings.Index(branch, "phase generate gen_forge"), strings.Index(branch, `wait "$prewarm_pid"`)
	if pre < 0 || gen < 0 || wait < 0 || pre > gen || gen > wait {
		t.Fatalf("the gen_alone branch must start prewarm, then generate, then wait for prewarm:\n%s", branch)
	}
	fn, _, ok := strings.Cut(src[strings.Index(src, "prewarm_tests() {"):], "\n}\n")
	if !ok || !strings.HasPrefix(fn, "prewarm_tests() {") {
		t.Fatal("merge-gate has no prewarm_tests function")
	}
	bin := filepath.Join(root, "bin")
	putFixture(t, root, "bin/go", "#!/bin/sh\necho \"$GOMAXPROCS $*\" >>\"$GO_ARGS\"\nexit \"${GO_RC:-0}\"\n", 0755)
	for _, tc := range []struct {
		name, gofull, packages, rc, want string
	}{
		{"selected packages", "false", `["./internal/a/...","./internal/b"]`, "0", "2 list -buildvcs=false -e -test -export -p 2 ./internal/a/... ./internal/b"},
		{"a full lane", "true", `[]`, "0", "2 list -buildvcs=false -e -test -export -p 2 ./..."},
		{"a compile error is the test phase's", "false", `["./internal/a"]`, "1", "2 list -buildvcs=false -e -test -export -p 2 ./internal/a"},
		{"nothing selected", "false", `[]`, "0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			plan := filepath.Join(dir, "plan.json")
			putFixture(t, dir, "plan.json", `{"go":{"packages":`+tc.packages+`}}`, 0644)
			args := filepath.Join(dir, "args")
			cmd := exec.Command("bash", "-c", fn+"\n}\nprewarm_tests")
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "GO_ARGS="+args, "GO_RC="+tc.rc,
				"gofull="+tc.gofull, "run_plan="+plan, "quarter=2")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("prewarm_tests failed the gate: %v\n%s", err, out)
			}
			got, _ := os.ReadFile(args)
			if strings.TrimSpace(string(got)) != tc.want {
				t.Fatalf("go invoked as %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

func TestRegeneratedSelectionPreparesNewDependencies(t *testing.T) {
	root := scriptFixture(t, "merge-gate.sh")
	b, err := os.ReadFile(filepath.Join(root, "scripts/merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	// Extract the real functions, including npm_install: only package-manager
	// executables are faked, so no network or shared node_modules is touched.
	extract := func(start, end string) string {
		t.Helper()
		_, rest, ok := strings.Cut(string(b), start)
		if !ok {
			t.Fatalf("merge-gate missing fixture start %q", start)
		}
		body, _, ok := strings.Cut(rest, end)
		if !ok {
			t.Fatalf("merge-gate missing fixture end %q", end)
		}
		return start + body
	}
	selection := extract("j() {", "load_selection || exit 1")
	deps := extract("npm_install() {", "\nprepare_dependencies\n")
	full := LaneFull{Full: true}
	for _, tc := range []struct {
		name       string
		initial    Plan
		next       Plan
		changedWeb bool
		wantState  string // Go, web, Electron, docs, typecheck, forge, hooks-only, web test count
		wantDeps   []string
		failedDir  string
	}{
		{
			// A selected web lane type-checks too (#1768): vitest strips types.
			name:      "expanded web tests and full generation",
			next:      Plan{Go: GoPlan{LaneFull: full}, Web: WebPlan{Tests: []string{"generated.test.ts"}}, ForgeGen: ForgeGenPlan{LaneFull: full}},
			wantState: "true|false|false|false|true|true|false|1",
			wantDeps:  []string{"pnpm frontends/web", "pnpm tools/protoc-gen-es"},
		},
		{
			name:      "expanded full web lane",
			next:      Plan{Web: WebPlan{LaneFull: full}},
			wantState: "false|true|false|false|true|false|false|0",
			wantDeps:  []string{"pnpm frontends/web"},
		},
		{
			name:       "generated web source needs typecheck without tests",
			changedWeb: true,
			wantState:  "false|false|false|false|true|false|false|0",
			wantDeps:   []string{"pnpm frontends/web"},
		},
		{
			name:      "hook-only generation needs no protoc install",
			next:      Plan{ForgeGen: ForgeGenPlan{LaneFull: full, HooksOnly: true}},
			wantState: "false|false|false|false|false|true|true|0",
		},
		{
			name:      "hook-only to full generation prepares protoc",
			initial:   Plan{ForgeGen: ForgeGenPlan{LaneFull: full, HooksOnly: true}},
			next:      Plan{ForgeGen: ForgeGenPlan{LaneFull: full}},
			wantState: "false|false|false|false|false|true|false|0",
			wantDeps:  []string{"pnpm tools/protoc-gen-es"},
		},
		{
			// Electron and docs run in the merge gate again (#1768). Electron's
			// tests need its node_modules (with its install script, which
			// fetches the binary); docs generation installs nothing.
			name:      "electron lane installs electron; docs installs nothing",
			next:      Plan{Electron: ElectronPlan{LaneFull: full}, DocGen: DocGenPlan{LaneFull: full}},
			wantState: "false|false|true|true|false|false|false|0",
			wantDeps:  []string{"pnpm electron"},
		},
		{
			name:      "new dependency failure is propagated after waiting",
			next:      Plan{ForgeGen: ForgeGenPlan{LaneFull: full}},
			wantState: "false|false|false|false|false|true|false|0",
			wantDeps:  []string{"pnpm tools/protoc-gen-es"},
			failedDir: "tools/protoc-gen-es",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, plan := range map[string]Plan{"plan-1.json": tc.initial, "plan-2.json": tc.next} {
				data, err := json.Marshal(plan)
				if err != nil {
					t.Fatal(err)
				}
				putFixture(t, dir, name, string(data), 0644)
			}
			for _, d := range []string{"frontends/web", "electron", "tools/protoc-gen-es"} {
				putFixture(t, dir, filepath.Join(d, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n", 0644)
			}
			// Assert the actual frozen-install commands, not just selected dirs.
			// The fake writes node_modules as a real install does (the gate
			// stamps its .modules.yaml after a success).
			putFixture(t, dir, "bin/pnpm", `#!/usr/bin/env bash
set -euo pipefail
# electron keeps its install script (it fetches the binary); everything else ignores scripts.
if [[ $3 = electron ]]; then
  [[ $# = 6 && $1 = install && $2 = --dir && $4 = --frozen-lockfile && $5 = --config.confirmModulesPurge=false && $6 = --reporter=silent ]]
else
  [[ $# = 7 && $1 = install && $2 = --dir && $4 = --frozen-lockfile && $5 = --ignore-scripts && $6 = --config.confirmModulesPurge=false && $7 = --reporter=silent ]]
fi
printf 'pnpm %s\n' "$3" >>"$INSTALL_LOG"
[[ $3 != "$FAILED_DIR" ]]
mkdir -p "$3/node_modules"
`, 0755)
			putFixture(t, dir, "changed-1", "", 0644)
			changed := ""
			if tc.changedWeb {
				changed = "frontends/web/generated.ts\n"
			}
			putFixture(t, dir, "changed-2", changed, 0644)
			// Invoke initial and regenerated selection/preparation in ONE shell:
			// stale flags and missing second-plan dependencies must both fail.
			wantFail := "0"
			if tc.failedDir != "" {
				wantFail = "1"
			}
			body := `#!/usr/bin/env bash
set -euo pipefail
base=unused
regen=0
fail=0
phase() { shift; "$@"; }
git() { cat "$changed_file"; }
` + selection + deps + `
changed_file=changed-1
run_plan=plan-1.json
load_selection
INSTALL_LOG="$PWD/initial-deps"
export INSTALL_LOG
prepare_dependencies
[[ $fail = 0 ]]
changed_file=changed-2
run_plan=plan-2.json
load_selection
INSTALL_LOG="$PWD/regenerated-deps"
prepare_dependencies
printf '%s|%s|%s|%s|%s|%s|%s|%s\n' "$gofull" "$webfull" "$elec" "$dgen" "$typecheck" "$fgen" "$hooks_only" "$nweb"
[[ $fail = ` + wantFail + ` ]]
`
			putFixture(t, dir, "scripts/selection.sh", body, 0755)
			env := []string{"PATH=" + filepath.Join(dir, "bin") + ":" + os.Getenv("PATH"), "FAILED_DIR=" + tc.failedDir}
			out, err := runFixture(dir, "selection.sh", env)
			if err != nil || strings.TrimSpace(string(out)) != tc.wantState {
				t.Fatalf("regenerated selection/dependencies: %v, state %q; want %q", err, out, tc.wantState)
			}
			readDeps := func(name string) []string {
				t.Helper()
				b, err := os.ReadFile(filepath.Join(dir, name))
				if err != nil && !os.IsNotExist(err) {
					t.Fatal(err)
				}
				lines := strings.FieldsFunc(strings.TrimSpace(string(b)), func(r rune) bool { return r == '\n' })
				slices.Sort(lines) // Installs run concurrently; completion order is not contractual.
				return lines
			}
			if got := readDeps("initial-deps"); len(got) != 0 {
				t.Fatalf("initial selection installed unselected dependencies: %q", got)
			}
			if got := readDeps("regenerated-deps"); !slices.Equal(got, tc.wantDeps) {
				t.Fatalf("newly selected installs = %q; want exactly %q", got, tc.wantDeps)
			}
		})
	}
}

// Exercise the gate's actual compiler and package script, not a tsc substitute.
func TestTypecheckPinnedTsgoRejectsInvalidSource(t *testing.T) {
	root := scriptFixture(t, "web-typecheck.sh") // Real compiler: full tier only.
	(&orderRepo{t: t}).git(root, "init", "-q")
	// Absolute: repoRoot is relative to this package. From the fixture's
	// frontends/web, the relative path to the installed shim named the
	// fixture's own shim, which exec'd itself forever: the release gate's
	// 5-minute timeout on reliant main at 3338c9e9e17b (control-plane#3901).
	web, err := filepath.Abs(filepath.Join(repoRoot, "frontends/web"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(web, "node_modules/@typescript/native-preview/package.json")); os.IsNotExist(err) {
		t.Skip("install frontends/web dependencies to run the pinned tsgo regression")
	} else if err != nil {
		t.Fatal(err)
	}
	type packageInfo struct {
		Version         string            `json:"version"`
		Scripts         map[string]string `json:"scripts"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	readPackage := func(path string) packageInfo {
		t.Helper()
		var pkg packageInfo
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read package (run task deps:web first): %v", err)
		}
		if err := json.Unmarshal(data, &pkg); err != nil {
			t.Fatal(err)
		}
		return pkg
	}
	pkg := readPackage(filepath.Join(web, "package.json"))
	installed := readPackage(filepath.Join(web, "node_modules/@typescript/native-preview/package.json"))
	if pin := pkg.DevDependencies["@typescript/native-preview"]; pin == "" || installed.Version != pin {
		t.Fatalf("installed tsgo %q does not match pin %q; run task deps:web", installed.Version, pin)
	}
	if pkg.Scripts["typecheck"] != "tsgo -b" {
		t.Fatalf("gate no longer exercises tsgo: %q", pkg.Scripts["typecheck"])
	}
	fixturePackage, err := json.Marshal(map[string]any{"scripts": map[string]string{"typecheck": pkg.Scripts["typecheck"]}})
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, root, "frontends/web/package.json", string(fixturePackage), 0644)
	// Invoke the installed shim at its original path so pnpm's relative paths
	// still work. All compiler output stays in the fixture.
	compiler := filepath.Join(web, "node_modules/.bin/tsgo")
	putFixture(t, root, "frontends/web/node_modules/.bin/tsgo", "#!/bin/sh\nexec '"+strings.ReplaceAll(compiler, "'", "'\\''")+"' \"$@\"\n", 0755)
	putFixture(t, root, "frontends/web/tsconfig.json", `{"compilerOptions":{"composite":true,"types":[],"outDir":"node_modules/.tmp/tsgo","tsBuildInfoFile":"node_modules/.tmp/state.tsbuildinfo"},"include":["src.ts"]}`, 0644)
	putFixture(t, root, "frontends/web/src.ts", "export const n: number = 1;", 0644)
	if out, err := runFixture(root, "web-typecheck.sh", nil); err != nil {
		t.Fatalf("valid source rejected: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "frontends/web/node_modules/.tmp/.typecheck-owner")); err != nil {
		t.Fatalf("successful run left no owner stamp: %v", err)
	}
	putFixture(t, root, "frontends/web/src.ts", `export const n: number = "invalid";`, 0644)
	if out, err := runFixture(root, "web-typecheck.sh", nil); err == nil || !strings.Contains(string(out), "TS2322") {
		t.Fatalf("tsgo gate accepted invalid source after a successful run: %v %s", err, out)
	}
}

func TestMergeGateBudgetsTsgoParallelism(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(repoRoot, "scripts/merge-gate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `phase typecheck env GOMAXPROCS="$quarter" scripts/web-typecheck.sh`) {
		t.Fatal("typecheck must receive the merge gate's quarter CPU budget")
	}
}

func TestTypecheckBackdatedCrossCheckoutAndHardlinks(t *testing.T) {
	if testing.Short() {
		t.Skip("real TypeScript compiler; runs in full scoped tests")
	}
	tsc := os.Getenv("TEST_TSC_BINARY")
	if tsc == "" {
		var err error
		tsc, err = exec.LookPath("tsc")
		if err != nil {
			t.Skip("set TEST_TSC_BINARY to run real TypeScript regression")
		}
	}
	a := scriptFixture(t, "web-typecheck.sh")
	b := scriptFixture(t, "web-typecheck.sh")
	r := &orderRepo{t: t}
	for _, root := range []string{a, b} {
		r.git(root, "init", "-q")
		putFixture(t, root, "frontends/web/tsconfig.json", `{"compilerOptions":{"composite":true,"declaration":true,"outDir":"node_modules/.tmp/tsc","tsBuildInfoFile":"node_modules/.tmp/state.tsbuildinfo"},"include":["src.ts"]}`, 0644)
		putFixture(t, root, "frontends/web/package.json", `{"scripts":{"typecheck":"`+tsc+` -b"}}`, 0644)
		putFixture(t, root, "frontends/web/src.ts", "export const n: number = 1;", 0644)
	}
	cache := filepath.Join(t.TempDir(), "shared")
	env := []string{"RELIANT_TSC_CACHE=" + cache}
	if out, err := runFixture(a, "web-typecheck.sh", env); err != nil {
		t.Fatalf("prime: %v %s", err, out)
	}
	src := filepath.Join(a, "frontends/web/node_modules/.tmp")
	dst := filepath.Join(b, "frontends/web/node_modules/.tmp")
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cp", "-al", src, dst).CombinedOutput(); err != nil {
		t.Fatalf("hardlink: %v %s", err, out)
	}
	before, err := os.ReadFile(filepath.Join(src, "state.tsbuildinfo"))
	if err != nil {
		t.Fatal(err)
	}
	putFixture(t, b, "frontends/web/src.ts", `export const n: number = "invalid";`, 0644)
	old := time.Unix(1, 0)
	if err := os.Chtimes(filepath.Join(b, "frontends/web/src.ts"), old, old); err != nil {
		t.Fatal(err)
	}
	// Both gates run with the same nominal shared cache and initially hardlinked
	// build state. B must report the bad source despite its older mtime.
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() { out, err := runFixture(a, "web-typecheck.sh", env); done <- result{out, err} }()
	out, badErr := runFixture(b, "web-typecheck.sh", env)
	good := <-done
	if good.err != nil {
		t.Fatalf("valid checkout: %v %s", good.err, good.out)
	}
	if badErr == nil || !strings.Contains(string(out), "TS2322") {
		t.Fatalf("backdated invalid source skipped: %v %s", badErr, out)
	}
	after, err := os.ReadFile(filepath.Join(src, "state.tsbuildinfo"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("other checkout's state was overwritten")
	}
}

// The second run in a checkout reuses its own incremental state (no --force)
// and still sees an edit made since.
func TestTypecheckReusesOwnStateAndSeesNewEdits(t *testing.T) {
	tsc := os.Getenv("TEST_TSC_BINARY")
	if tsc == "" {
		var err error
		if tsc, err = exec.LookPath("tsc"); err != nil {
			t.Skip("set TEST_TSC_BINARY to run real TypeScript regression")
		}
	}
	a := scriptFixture(t, "web-typecheck.sh")
	(&orderRepo{t: t}).git(a, "init", "-q")
	putFixture(t, a, "frontends/web/tsconfig.json", `{"compilerOptions":{"composite":true,"declaration":true,"outDir":"node_modules/.tmp/tsc","tsBuildInfoFile":"node_modules/.tmp/state.tsbuildinfo"},"include":["src.ts"]}`, 0644)
	putFixture(t, a, "frontends/web/package.json", `{"scripts":{"typecheck":"`+tsc+` -b"}}`, 0644)
	putFixture(t, a, "frontends/web/src.ts", "export const n: number = 1;", 0644)
	if out, err := runFixture(a, "web-typecheck.sh", nil); err != nil {
		t.Fatalf("first run: %v %s", err, out)
	}
	if _, err := os.Stat(filepath.Join(a, "frontends/web/node_modules/.tmp/.typecheck-owner")); err != nil {
		t.Fatalf("first run left no owner stamp: %v", err)
	}
	putFixture(t, a, "frontends/web/src.ts", `export const n: number = "invalid";`, 0644)
	if out, err := runFixture(a, "web-typecheck.sh", nil); err == nil || !strings.Contains(string(out), "TS2322") {
		t.Fatalf("incremental run missed a new error: %v %s", err, out)
	}
}
