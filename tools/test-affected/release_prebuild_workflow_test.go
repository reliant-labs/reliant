package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The release.yml decisions the prebuild script cannot see: which dispatches the
// release-plan job admits, and which jobs and steps run when it selected a prebuild
// (build-backend skipped) or did not. The job and step `if:` expressions are read
// from the workflow and evaluated here, so breaking a platform job's condition, or
// dropping the dispatch precondition, fails this test instead of a release.

type releaseWorkflow struct {
	Jobs map[string]*releaseJob `yaml:"jobs"`
}

type releaseJob struct {
	Needs   any               `yaml:"needs"`
	If      string            `yaml:"if"`
	Outputs map[string]string `yaml:"outputs"`
	Steps   []releaseStep     `yaml:"steps"`
}

type releaseStep struct {
	Name string            `yaml:"name"`
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
	With map[string]any    `yaml:"with"`
}

func (j *releaseJob) needs() []string {
	switch n := j.Needs.(type) {
	case string:
		return []string{n}
	case []any:
		var out []string
		for _, v := range n {
			out = append(out, fmt.Sprint(v))
		}
		return out
	}
	return nil
}

func loadReleaseWorkflow(t *testing.T) *releaseWorkflow {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf releaseWorkflow
	if err := yaml.Unmarshal(b, &wf); err != nil {
		t.Fatalf("parse release.yml: %v", err)
	}
	return &wf
}

func (wf *releaseWorkflow) job(t *testing.T, id string) *releaseJob {
	t.Helper()
	j := wf.Jobs[id]
	if j == nil {
		t.Fatalf("release.yml has no job %q", id)
	}
	return j
}

var releasePlatformJobs = map[string]string{"release-macos": "mac", "release-linux": "linux", "release-windows": "win"}

// TestReleasePrebuildDispatchIsAdmittedByScript: a prebuild dispatch runs the
// script's admit (proven by scripts/test-release-prebuild.sh to refuse a non-dry or
// package-version-mismatched prebuild) on the dispatch's own inputs, first, and
// only when prebuild_version is set, so an ordinary dispatch is unaffected.
func TestReleasePrebuildDispatchIsAdmittedByScript(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	plan := wf.job(t, "release-plan")
	idx, admit := -1, releaseStep{}
	for i, s := range plan.Steps {
		if s.Name == "Prebuild preconditions" {
			idx, admit = i, s
		}
	}
	if idx < 0 {
		t.Fatal(`release-plan has no "Prebuild preconditions" step`)
	}
	if want := `bash scripts/release-prebuild.sh admit "$V" "$DRY" electron/package.json`; strings.TrimSpace(admit.Run) != want {
		t.Errorf("Prebuild preconditions runs %q, want %q", admit.Run, want)
	}
	if admit.Env["V"] != "${{ inputs.prebuild_version }}" || admit.Env["DRY"] != "${{ inputs.dry_run }}" {
		t.Errorf("Prebuild preconditions must pass the dispatch inputs: env %v", admit.Env)
	}
	for _, c := range []struct {
		version string
		want    bool
	}{{"v1.2.3", true}, {"", false}} {
		ctx := map[string]any{"inputs.prebuild_version": c.version}
		if got := evalStepIf(t, admit.If, ctx); got != c.want {
			t.Errorf("Prebuild preconditions with prebuild_version=%q runs=%v, want %v", c.version, got, c.want)
		}
	}
	// Before anything is built or uploaded: a refused dispatch produces nothing.
	for _, s := range plan.Steps[:idx] {
		if s.Uses != "" && !strings.HasPrefix(s.Uses, "actions/checkout@") {
			t.Errorf("step %q (%s) runs before the prebuild preconditions", s.Name, s.Uses)
		}
	}
	if got := plan.Outputs["prebuilt_run"]; got != "${{ steps.prebuilt.outputs.run }}" {
		t.Errorf("release-plan.outputs.prebuilt_run = %q, want the prebuilt step's run", got)
	}
	// Nothing else starts until the dispatch is admitted, and the later jobs, which
	// read both answers from prepare, get release-plan's.
	for id, j := range wf.Jobs {
		if id != "release-plan" && len(j.needs()) == 0 {
			t.Errorf("job %s needs no other job: it runs even when the prebuild preconditions refuse the dispatch", id)
		}
	}
	for _, out := range []string{"version", "prebuilt_run"} {
		if got, want := wf.job(t, "prepare").Outputs[out], "${{ needs.release-plan.outputs."+out+" }}"; got != want {
			t.Errorf("prepare.outputs.%s = %q, want %q", out, got, want)
		}
	}
}

// TestReleaseBackendBuildsTheCommittedSources: the backend matrix starts beside the
// web build, not after it. It takes no artifact of an earlier job: the generated Go
// sources are committed, and prepare fails, which stops every platform job and the
// CLI archives, if its own build changed them.
func TestReleaseBackendBuildsTheCommittedSources(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	backend, prepare := wf.job(t, "build-backend"), wf.job(t, "prepare")
	if got := strings.Join(backend.needs(), ","); got != "release-plan" {
		t.Errorf("build-backend needs %q, want release-plan alone: anything more makes six backends wait", got)
	}
	for _, s := range backend.Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact@") {
			t.Errorf("build-backend step %q downloads an artifact; it builds from its checkout alone", s.Name)
		}
	}
	webAt, checkAt := -1, -1
	var check releaseStep
	for i, s := range prepare.Steps {
		if strings.Contains(s.Run, "npm run build") {
			webAt = i
		}
		if strings.Contains(s.Run, "git status --porcelain") {
			checkAt, check = i, s
		}
	}
	if webAt < 0 || checkAt < webAt || check.If != "" {
		t.Fatalf("prepare must compare the generated sources with the commit after its build (step %d), always; have step %d, if %q", webAt, checkAt, check.If)
	}
	for _, id := range []string{"release-macos", "release-linux", "release-windows", "cli-archives"} {
		results := map[string]string{"prepare": "failure", "build-backend": "success"}
		ctx := map[string]any{
			"needs.prepare.result":               "failure",
			"needs.prepare.outputs.prebuilt_run": "",
			"needs.build-backend.result":         "success",
		}
		if evalJobIf(t, wf.job(t, id), results, ctx) {
			t.Errorf("%s runs after a failed prepare", id)
		}
	}

	// The check itself, in a repository: silent on the committed files, a failure on
	// a changed, a new and an ignored one.
	repo := t.TempDir()
	run := func(script string) (string, error) {
		cmd := exec.Command("bash", "-c", script)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(script string) {
		t.Helper()
		if out, err := run(script); err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
	}
	must(`git init -q . && mkdir -p gen internal/workflow/runtime/schema && echo a >gen/a.go && echo '/gen/ignored/' >.gitignore &&
		echo d >internal/workflow/runtime/schema/field_descriptions.go && git add -A &&
		git -c user.name=t -c user.email=t@example.com commit -qm x`)
	for _, c := range []struct {
		name, change string
		ok           bool
	}{
		{"unchanged", ":", true},
		{"a change elsewhere", "echo x >other.go", true},
		{"a changed file", "echo b >gen/a.go", false},
		{"a new file", "echo b >gen/b.go", false},
		{"an ignored file", "mkdir -p gen/ignored && echo b >gen/ignored/c.go", false},
		{"a deleted file", "rm internal/workflow/runtime/schema/field_descriptions.go", false},
	} {
		must("git reset -q --hard && git clean -qfdx && " + c.change)
		if out, err := run(check.Run); (err == nil) != c.ok {
			t.Errorf("%s: err %v, want ok=%v\n%s", c.name, err, c.ok, out)
		}
	}
}

// TestReleaseJobsWithAndWithoutPrebuild evaluates the job and step conditions: with
// a selected prebuild, build-backend is skipped and every platform still runs and
// publishes the prebuild instead of building; without one, everything builds as
// before; a failed prepare runs no platform.
func TestReleaseJobsWithAndWithoutPrebuild(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	backend := wf.job(t, "build-backend")
	for _, c := range []struct {
		name          string
		plan, prepare string
		prebuilt      string
		backendResult string // when build-backend runs
		wantBackend   bool
		wantPlatforms map[string]bool
	}{
		{"a tag with no prebuild builds everything", "success", "success", "", "success", true,
			map[string]bool{"release-macos": true, "release-linux": true, "release-windows": true}},
		{"a tag with a prebuild skips the backend and still runs every platform", "success", "success", "4242", "", false,
			map[string]bool{"release-macos": true, "release-linux": true, "release-windows": true}},
		{"a failed prepare runs no platform; the backends beside it may finish", "success", "failure", "", "success", true,
			map[string]bool{"release-macos": false, "release-linux": false, "release-windows": false}},
		{"a failed prepare runs nothing, even with a prebuild output", "success", "failure", "4242", "", false,
			map[string]bool{"release-macos": false, "release-linux": false, "release-windows": false}},
		{"a failed backend build grounds Windows", "success", "success", "", "failure", true,
			map[string]bool{"release-windows": false}},
		{"a failed plan runs nothing", "failure", "skipped", "", "", false,
			map[string]bool{"release-macos": false, "release-linux": false, "release-windows": false}},
	} {
		t.Run(c.name, func(t *testing.T) {
			results := map[string]string{"release-plan": c.plan, "prepare": c.prepare}
			ctx := map[string]any{
				"needs.prepare.result":                    c.prepare,
				"needs.prepare.outputs.prebuilt_run":      c.prebuilt,
				"needs.release-plan.outputs.prebuilt_run": c.prebuilt,
				// Tag events have no workflow_dispatch dry_run input.
				"github.event.inputs.dry_run": "",
				// A first attempt: nothing saved to reuse.
				"github.run_attempt":        "1",
				"steps.earlier.outputs.run": "",
			}
			gotBackend := evalJobIf(t, backend, results, ctx)
			if gotBackend != c.wantBackend {
				t.Fatalf("build-backend runs=%v, want %v", gotBackend, c.wantBackend)
			}
			results["build-backend"] = "skipped"
			if gotBackend {
				results["build-backend"] = c.backendResult
			}
			ctx["needs.build-backend.result"] = results["build-backend"]
			for id, want := range c.wantPlatforms {
				j := wf.job(t, id)
				if got := evalJobIf(t, j, results, ctx); got != want {
					t.Errorf("%s runs=%v, want %v", id, got, want)
				}
				if want && c.prepare == "success" {
					for _, dryRun := range []string{"", "true"} {
						ctx["github.event.inputs.dry_run"] = dryRun
						checkPlatformSteps(t, id, j, ctx, c.prebuilt != "", dryRun == "true")
					}
					ctx["github.event.inputs.dry_run"] = ""
				}
			}
		})
	}
}

// checkPlatformSteps: a platform job either builds (electron/scripts/pack-desktop.js,
// the one electron-builder call it shares with forge's reliant-desktop build) or
// downloads saved artifacts (the prebuild run's, or this run's from an earlier
// attempt: reuse), never both. Both paths publish through the script unless this
// is a dry run.
func checkPlatformSteps(t *testing.T, id string, j *releaseJob, ctx map[string]any, reuse, dryRun bool) {
	t.Helper()
	plat := releasePlatformJobs[id]
	var built, downloaded, published bool
	for _, s := range j.Steps {
		for _, line := range strings.Split(s.Run, "\n") {
			line = strings.TrimSpace(line)
			if strings.Contains(line, "electron-builder") && !strings.HasPrefix(line, "#") && !strings.Contains(line, "pack-desktop.js") {
				t.Errorf("%s step %q runs electron-builder directly (%q); package through electron/scripts/pack-desktop.js", id, s.Name, line)
			}
		}
		if !evalStepIf(t, s.If, ctx) {
			continue
		}
		switch {
		case strings.Contains(s.Run, "node scripts/pack-desktop.js "+plat+" "):
			built = true
		case strings.Contains(s.Run, "scripts/release-prebuild.sh publish "+plat+" "):
			published = true
		case strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.With["run-id"] == "${{ needs.prepare.outputs.prebuilt_run || steps.earlier.outputs.run }}":
			downloaded = true
		}
	}
	if built == reuse || downloaded != reuse || published == dryRun {
		t.Errorf("%s with saved-build=%v dry-run=%v: built=%v downloaded-saved=%v published=%v", id, reuse, dryRun, built, downloaded, published)
	}
}

// TestReleaseRetryPublishesTheSavedBuild: rc-train re-runs a failed platform job
// (control-plane#4858), and a signed rebuild has other bytes under the same names,
// which release-prebuild.sh publish refuses for a key already on R2 (write-once).
// So each platform job saves its build as this run's artifact BEFORE "Upload to
// R2", and a later attempt that finds it publishes it instead of building. The
// lookup is release-prebuild.sh earlier (retried with backoff; proven by
// scripts/test-release-prebuild.sh): one that never answers builds like an
// attempt with nothing saved, and tells "Upload to R2" so (SAVED_BUILD_LOOKUP),
// which then refuses a key a feed references that R2 holds with other bytes.
func TestReleaseRetryPublishesTheSavedBuild(t *testing.T) {
	wf := loadReleaseWorkflow(t)
	artifact := map[string]string{"release-macos": "macos-builds", "release-linux": "linux-builds", "release-windows": "windows-builds"}
	for id := range releasePlatformJobs {
		j := wf.job(t, id)
		idx := func(match func(releaseStep) bool) int {
			for i, s := range j.Steps {
				if match(s) {
					return i
				}
			}
			return -1
		}
		reuseAt := idx(func(s releaseStep) bool { return s.ID == "earlier" })
		buildAt := idx(func(s releaseStep) bool { return strings.Contains(s.Run, "node scripts/pack-desktop.js ") })
		saveAt := idx(func(s releaseStep) bool {
			return strings.HasPrefix(s.Uses, "actions/upload-artifact@") && s.With["name"] == artifact[id]
		})
		r2At := idx(func(s releaseStep) bool { return strings.Contains(s.Run, "scripts/release-prebuild.sh publish ") })
		if reuseAt < 0 || buildAt < 0 || saveAt < 0 || r2At < 0 {
			t.Fatalf("%s: want the reuse, build, save and publish steps; have %d %d %d %d", id, reuseAt, buildAt, saveAt, r2At)
		}
		if reuseAt >= buildAt || buildAt >= saveAt || saveAt >= r2At {
			t.Errorf("%s: want reuse (%d) < build (%d) < save %s (%d) < Upload to R2 (%d): a partial upload must come from a saved build", id, reuseAt, buildAt, artifact[id], saveAt, r2At)
		}
		if want := `bash scripts/release-prebuild.sh earlier "$GITHUB_REPOSITORY" "$GITHUB_RUN_ID" ` + artifact[id] + ` >> "$GITHUB_OUTPUT"`; strings.TrimSpace(j.Steps[reuseAt].Run) != want {
			t.Errorf("%s: the reuse step runs %q, want %q", id, j.Steps[reuseAt].Run, want)
		}
		if got := j.Steps[r2At].Env["SAVED_BUILD_LOOKUP"]; got != "${{ steps.earlier.outputs.lookup }}" {
			t.Errorf("%s: Upload to R2 has SAVED_BUILD_LOOKUP %q, want the reuse step's lookup: a rebuild after a failed lookup must publish under its rules", id, got)
		}
		for _, c := range []struct {
			name           string
			attempt, saved string
			wantReuseStep  bool
			wantSaved      bool
		}{
			{"a first attempt builds and saves", "1", "", false, false},
			// Also a retry whose lookup failed: lookup=failed sets no run.
			{"a retry with no saved build builds and saves", "2", "", true, false},
			{"a retry with a saved build publishes it", "3", "4242", true, true},
		} {
			ctx := map[string]any{
				"needs.prepare.result":               "success",
				"needs.prepare.outputs.prebuilt_run": "",
				"github.event.inputs.dry_run":        "",
				"github.run_attempt":                 c.attempt,
				"steps.earlier.outputs.run":          c.saved,
			}
			if got := evalStepIf(t, j.Steps[reuseAt].If, ctx); got != c.wantReuseStep {
				t.Errorf("%s, %s: reuse step runs=%v, want %v", id, c.name, got, c.wantReuseStep)
			}
			if got := evalStepIf(t, j.Steps[saveAt].If, ctx); got == c.wantSaved {
				t.Errorf("%s, %s: save step runs=%v, want %v (a reused build is already saved)", id, c.name, got, !c.wantSaved)
			}
			checkPlatformSteps(t, id, j, ctx, c.wantSaved, false)
		}
		// A prebuild is never looked for in this run: the reuse step is skipped.
		ctx := map[string]any{"needs.prepare.outputs.prebuilt_run": "4242", "github.run_attempt": "2"}
		if evalStepIf(t, j.Steps[reuseAt].If, ctx) {
			t.Errorf("%s: the reuse step runs with a prebuild selected", id)
		}
	}
}

// evalJobIf applies GitHub's rule: a condition without a status function is
// ANDed with success() of the job's needs.
func evalJobIf(t *testing.T, j *releaseJob, results map[string]string, ctx map[string]any) bool {
	t.Helper()
	success := true
	for _, n := range j.needs() {
		r, ok := results[n]
		if !ok {
			t.Fatalf("no result for need %q", n)
		}
		success = success && r == "success"
	}
	return evalIf(t, j.If, ctx, success)
}

// evalStepIf treats the previous steps as successful.
func evalStepIf(t *testing.T, cond string, ctx map[string]any) bool {
	t.Helper()
	return evalIf(t, cond, ctx, true)
}

func evalIf(t *testing.T, cond string, ctx map[string]any, success bool) bool {
	t.Helper()
	expr := strings.TrimSpace(cond)
	if strings.HasPrefix(expr, "${{") && strings.HasSuffix(expr, "}}") {
		expr = strings.TrimSpace(expr[3 : len(expr)-2])
	}
	if expr == "" {
		return success
	}
	v, err := evalGHExpr(expr, ctx, success)
	if err != nil {
		t.Fatalf("evaluate %q: %v", expr, err)
	}
	b := truthy(v)
	if !strings.Contains(expr, "always()") && !strings.Contains(expr, "success()") &&
		!strings.Contains(expr, "failure()") && !strings.Contains(expr, "cancelled()") {
		b = b && success
	}
	return b
}

// evalGHExpr evaluates the subset of GitHub Actions expressions release.yml's
// conditions use: context paths, '...' strings, ==, !=, !, &&, ||, parentheses and
// always()/success(). A context path missing from ctx is an error, never ”.
func evalGHExpr(expr string, ctx map[string]any, success bool) (any, error) {
	p := &ghExprParser{src: expr, ctx: ctx, success: success}
	p.next()
	v, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.tok != "" {
		return nil, fmt.Errorf("unexpected %q", p.tok)
	}
	return v, nil
}

type ghExprParser struct {
	src     string
	pos     int
	tok     string
	ctx     map[string]any
	success bool
}

func (p *ghExprParser) next() {
	for p.pos < len(p.src) && p.src[p.pos] == ' ' {
		p.pos++
	}
	if p.pos >= len(p.src) {
		p.tok = ""
		return
	}
	s := p.src[p.pos:]
	for _, op := range []string{"&&", "||", "==", "!=", "!", "(", ")"} {
		if strings.HasPrefix(s, op) {
			p.tok, p.pos = op, p.pos+len(op)
			return
		}
	}
	if s[0] == '\'' {
		i := 1
		for i < len(s) {
			if s[i] == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i += 2
					continue
				}
				break
			}
			i++
		}
		p.tok, p.pos = s[:min(i+1, len(s))], p.pos+min(i+1, len(s))
		return
	}
	i := 0
	for i < len(s) && (s[i] == '_' || s[i] == '.' || s[i] == '-' ||
		(s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	if i == 0 {
		i = 1
	}
	p.tok, p.pos = s[:i], p.pos+i
}

func (p *ghExprParser) or() (any, error) {
	l, err := p.and()
	for err == nil && p.tok == "||" {
		p.next()
		var r any
		if r, err = p.and(); err == nil && !truthy(l) {
			l = r
		}
	}
	return l, err
}

func (p *ghExprParser) and() (any, error) {
	l, err := p.cmp()
	for err == nil && p.tok == "&&" {
		p.next()
		var r any
		if r, err = p.cmp(); err == nil && truthy(l) {
			l = r
		}
	}
	return l, err
}

func (p *ghExprParser) cmp() (any, error) {
	l, err := p.unary()
	if err != nil || (p.tok != "==" && p.tok != "!=") {
		return l, err
	}
	op := p.tok
	p.next()
	r, err := p.unary()
	if err != nil {
		return nil, err
	}
	ls, lok := l.(string)
	rs, rok := r.(string)
	if !lok || !rok {
		return nil, fmt.Errorf("compare only strings, got %#v %s %#v", l, op, r)
	}
	eq := strings.EqualFold(ls, rs)
	return eq == (op == "=="), nil
}

func (p *ghExprParser) unary() (any, error) {
	switch tok := p.tok; {
	case tok == "!":
		p.next()
		v, err := p.unary()
		return !truthy(v), err
	case tok == "(":
		p.next()
		v, err := p.or()
		if err != nil {
			return nil, err
		}
		if p.tok != ")" {
			return nil, fmt.Errorf("want ), got %q", p.tok)
		}
		p.next()
		return v, nil
	case strings.HasPrefix(tok, "'"):
		p.next()
		if len(tok) < 2 || !strings.HasSuffix(tok, "'") {
			return nil, fmt.Errorf("unterminated string %s", tok)
		}
		return strings.ReplaceAll(tok[1:len(tok)-1], "''", "'"), nil
	case tok == "always" || tok == "success":
		p.next()
		if p.tok != "(" {
			return nil, fmt.Errorf("want ( after %s", tok)
		}
		p.next()
		if p.tok != ")" {
			return nil, fmt.Errorf("%s() takes no arguments", tok)
		}
		p.next()
		return tok == "always" || p.success, nil
	case tok == "":
		return nil, fmt.Errorf("unexpected end")
	default:
		p.next()
		if p.tok == "(" {
			return nil, fmt.Errorf("function %s() is not supported", tok)
		}
		v, ok := p.ctx[tok]
		if !ok {
			return nil, fmt.Errorf("context %q is not in the scenario", tok)
		}
		return v, nil
	}
}

func truthy(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return x != ""
	}
	return v != nil
}

// TestGHExprEvaluator pins the evaluator the workflow tests rely on.
func TestGHExprEvaluator(t *testing.T) {
	ctx := map[string]any{"a": "x", "b": "", "needs.build-backend.result": "success"}
	for expr, want := range map[string]bool{
		"a == 'x'":                          true,
		"a != 'x'":                          false,
		"b == ''":                           true,
		"!b":                                true,
		"always() && b != ''":               false,
		"always() && (b != '' || a == 'X')": true,
		"needs.build-backend.result == 'success' && a == 'it''s'": false,
		"b || a":    true,
		"a && b":    false,
		"success()": false,
	} {
		v, err := evalGHExpr(expr, ctx, false)
		if err != nil {
			t.Fatalf("%s: %v", expr, err)
		}
		if truthy(v) != want {
			t.Errorf("%s = %v, want %v", expr, v, want)
		}
	}
	for _, bad := range []string{"missing == ''", "startsWith(a, 'x')", "a == 'x", "(a == 'x'"} {
		if _, err := evalGHExpr(bad, ctx, true); err == nil {
			t.Errorf("%s: want an error", bad)
		}
	}
}
