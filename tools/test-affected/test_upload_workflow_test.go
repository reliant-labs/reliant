package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The Tests view's uploads (no gate had ever uploaded a run): main's runs from
// ci.yml's test-upload job, through scripts/test-upload.sh, which always asks
// forge to upload and lets forge find the credential (FORGE_CONTROL_PLANE_TOKEN,
// else the job's GitHub Actions OIDC identity). These pin where id-token may be
// held: by main's code only.

type uploadWorkflow struct {
	On          map[string]any `yaml:"on"`
	Permissions any            `yaml:"permissions"`
	Jobs        map[string]*struct {
		Name            string            `yaml:"name"`
		If              string            `yaml:"if"`
		Environment     any               `yaml:"environment"`
		ContinueOnError any               `yaml:"continue-on-error"`
		Permissions     map[string]string `yaml:"permissions"`
		Steps           []mqStep          `yaml:"steps"`
	} `yaml:"jobs"`
}

func loadUploadWorkflow(t *testing.T, rel string) *uploadWorkflow {
	t.Helper()
	var wf uploadWorkflow
	if err := yaml.Unmarshal(readRepo(t, rel), &wf); err != nil {
		t.Fatalf("parse %s: %v", rel, err)
	}
	return &wf
}

// noLocalActions fails a step of an id-token job that runs a local composite
// action: internal/version's pin test reads only the workflow's own steps, and
// ./.github/actions/setup runs actions by tag, so a job holding an OIDC
// identity sets up Go with the pinned setup-go instead.
func noLocalActions(t *testing.T, where string, steps []mqStep) {
	t.Helper()
	for _, s := range steps {
		if strings.HasPrefix(s.Uses, "./") {
			t.Errorf("%s runs the local action %s while holding id-token; its actions are not pinned to reviewed commits", where, s.Uses)
		}
	}
}

// TestMainTestUploadHoldsOIDC: ci.yml's upload of main's runs holds id-token
// and uploads with forge's OIDC exchange alone (no token passed to the step),
// and only a push to main of this repository reaches it.
func TestMainTestUploadHoldsOIDC(t *testing.T) {
	rel := ".github/workflows/ci.yml"
	j := loadUploadWorkflow(t, rel).Jobs["test-upload"]
	if j == nil {
		t.Fatalf("%s has no test-upload job", rel)
	}
	want := map[string]string{"contents": "read", "id-token": "write"}
	if !reflect.DeepEqual(j.Permissions, want) {
		t.Errorf("test-upload permissions %v, want exactly %v", j.Permissions, want)
	}
	// Pin the conjunction, not just the presence of clauses: an OR or a
	// trailing `|| true` would expose the upload identity to PR code.
	const mainOnly = "${{ !cancelled() && github.event_name == 'push' && github.ref == 'refs/heads/main' && github.repository == 'reliant-labs/reliant' }}"
	if j.If != mainOnly {
		t.Errorf("test-upload if=%q, want %q: id-token is for main's own code", j.If, mainOnly)
	}
	if j.ContinueOnError != true {
		t.Error("test-upload must be continue-on-error")
	}
	noLocalActions(t, rel+" job test-upload", j.Steps)
	// The upload runs on the OIDC exchange alone: a token passed to the step
	// would win (cloud.ResolveCredentialFor) and the exchange would never run.
	var uploads int
	for _, s := range j.Steps {
		if !strings.Contains(s.Run, "scripts/test-upload.sh") {
			continue
		}
		uploads++
		if _, ok := s.Env["FORGE_CONTROL_PLANE_TOKEN"]; ok {
			t.Errorf("test-upload's upload step sets FORGE_CONTROL_PLANE_TOKEN; it uploads with the job's OIDC identity")
		}
	}
	if uploads != 1 {
		t.Errorf("test-upload has %d steps running scripts/test-upload.sh, want 1", uploads)
	}
}

// TestTestUploadScriptAlwaysAsksToUpload runs scripts/test-upload.sh in a
// fixture repository with a stub forge: with no token it still asks forge to
// upload (forge then tries the job's OIDC identity), and it exits 0 whatever
// forge does, warning when there is no recorded run.
func TestTestUploadScriptAlwaysAsksToUpload(t *testing.T) {
	requireShellTools(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	script := readRepo(t, "scripts/test-upload.sh")
	setup := func(t *testing.T, forgeExit string, withRun bool) string {
		t.Helper()
		dir := t.TempDir()
		if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
			t.Fatalf("git init: %v\n%s", err, out)
		}
		if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		writeExec(t, filepath.Join(dir, "scripts", "test-upload.sh"), string(script))
		writeExec(t, filepath.Join(dir, "scripts", "forge.sh"), "#!/usr/bin/env bash\necho \"forge-args: $*\"\nexit "+forgeExit+"\n")
		if withRun {
			run := filepath.Join(dir, ".forge", "tests", "runs", "01RUN")
			if err := os.MkdirAll(run, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(run, "run.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	env := map[string]string{"FORGE_CONTROL_PLANE_TOKEN": "", "ACTIONS_ID_TOKEN_REQUEST_URL": "", "GITHUB_ACTIONS": "true"}
	const sha = "0123456789abcdef0123456789abcdef01234567"

	// The credential line names the path forge takes first, never a value, and
	// never stops the upload: a job with id-token and no token uploads by OIDC.
	for _, tc := range []struct {
		name, token, oidcURL, want string
	}{
		{"oidc only", "", "https://token.actions.example/req", "credential: this job's GitHub Actions OIDC identity"},
		{"token wins", "SECRET-TOKEN-VALUE", "https://token.actions.example/req", "credential: FORGE_CONTROL_PLANE_TOKEN\n"},
		{"neither", "", "", "credential: no FORGE_CONTROL_PLANE_TOKEN and no GitHub Actions OIDC identity"},
	} {
		dir := setup(t, "0", true)
		ok, out := ciShellIn(t, dir, "scripts/test-upload.sh "+sha, map[string]string{
			"FORGE_CONTROL_PLANE_TOKEN": tc.token, "ACTIONS_ID_TOKEN_REQUEST_URL": tc.oidcURL, "GITHUB_ACTIONS": "true",
		})
		if !ok || !strings.Contains(out, tc.want) || !strings.Contains(out, "forge-args: test report --commit "+sha+" --upload\n") {
			t.Errorf("%s: want exit 0, %q and an upload request; ok=%v:\n%s", tc.name, tc.want, ok, out)
		}
		if strings.Contains(out, "SECRET-TOKEN-VALUE") || strings.Contains(out, "::warning") {
			t.Errorf("%s: the script printed the token or warned on its own:\n%s", tc.name, out)
		}
	}

	for _, forgeExit := range []string{"0", "2"} {
		dir := setup(t, forgeExit, true)
		ok, out := ciShellIn(t, dir, "scripts/test-upload.sh "+sha, env)
		if !ok {
			t.Errorf("forge exit %s: the script failed; it must always exit 0:\n%s", forgeExit, out)
		}
		if !strings.Contains(out, "forge-args: test report --commit "+sha+" --upload\n") {
			t.Errorf("forge exit %s, no token: forge was not asked to upload:\n%s", forgeExit, out)
		}
		if strings.Contains(out, "--upload=false") || strings.Contains(out, "::warning") {
			t.Errorf("forge exit %s: the script downgraded or warned on its own; the credential is forge's to find:\n%s", forgeExit, out)
		}
	}

	dir := setup(t, "0", false)
	ok, out := ciShellIn(t, dir, "scripts/test-upload.sh "+sha, env)
	if !ok || !strings.Contains(out, "::warning title=Test results not uploaded::no recorded test run") || strings.Contains(out, "forge-args:") {
		t.Errorf("no recorded run: want exit 0, a warning and no forge call; ok=%v:\n%s", ok, out)
	}
}

// TestReleaseGateKeepsEveryPartsTestRuns: every release-gate part keeps the
// runs it recorded for test-upload, not only the test parts. lint, generate,
// webbuild and compile record their steps as lanes with no test results
// (scripts/release-gate.sh record_step); a step that kept only go and web
// dropped them before they reached the upload. The kept path is the private
// checkout's run directory under the RELEASE_GATE_DIR the gate step sets.
func TestReleaseGateKeepsEveryPartsTestRuns(t *testing.T) {
	j := loadCIWorkflow(t).job(t, "release-gate")
	parts := map[string]bool{}
	include, _ := j.Strategy.Matrix["include"].([]any)
	for _, e := range include {
		if m, ok := e.(map[string]any); ok {
			if p, ok := m["part"].(string); ok {
				parts[p] = true
			}
		}
	}
	for _, p := range []string{"lint", "generate", "webbuild", "compile", "go", "web"} {
		if !parts[p] {
			t.Errorf("release-gate matrix has no part %q (has %v); this test pins that its runs are kept", p, parts)
		}
	}
	var gate, keep *ciStep
	for i := range j.Steps {
		s := &j.Steps[i]
		if strings.Contains(s.Run, "task release:gate") {
			gate = s
		}
		if s.Name == "Keep the recorded test runs (main only)" {
			keep = s
		}
	}
	if gate == nil || keep == nil {
		t.Fatalf("release-gate has no `task release:gate` step (%v) or no \"Keep the recorded test runs (main only)\" step (%v)", gate != nil, keep != nil)
	}
	// Pin the whole condition: main's pushes, every part. A part filter
	// (matrix.part, matrix.label) drops the other parts' runs.
	const mainOnly = "${{ !cancelled() && github.event_name == 'push' && github.ref == 'refs/heads/main' }}"
	if keep.If != mainOnly {
		t.Errorf("Keep the recorded test runs if=%q, want %q: every part's runs, on main only", keep.If, mainOnly)
	}
	if !strings.HasPrefix(keep.Uses, "actions/upload-artifact@") {
		t.Errorf("Keep the recorded test runs uses %q, want actions/upload-artifact", keep.Uses)
	}
	if name, _ := keep.With["name"].(string); name != "test-runs-${{ env.artifact }}" {
		t.Errorf("Keep the recorded test runs artifact %q, want test-runs-${{ env.artifact }} (one per part and shard; test-upload downloads test-runs-*)", name)
	}
	if !strings.Contains(gate.Run, `RELEASE_GATE_DIR="${RUNNER_TEMP}/release-gate"`) {
		t.Errorf("the release:gate step no longer sets RELEASE_GATE_DIR=${RUNNER_TEMP}/release-gate, where the kept path points:\n%s", gate.Run)
	}
	if path, _ := keep.With["path"].(string); path != "${{ runner.temp }}/release-gate/snap/.forge/tests/runs" {
		t.Errorf("Keep the recorded test runs path %q, want the private checkout's runs, ${{ runner.temp }}/release-gate/snap/.forge/tests/runs", path)
	}
}
