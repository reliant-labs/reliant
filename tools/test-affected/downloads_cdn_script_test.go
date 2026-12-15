package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"gopkg.in/yaml.v3"
)

// TestDownloadsCDNScript runs scripts/test-downloads-cdn.sh, the hermetic self-test
// of the Cloudflare edge config of downloads.reliantlabs.io: a plan writes nothing,
// an apply adds its cache rules beside the zone's own (never replacing the ruleset),
// patches only a rule that drifted, turns on Tiered Cache, and creates the IP-free
// Logpush job through the ownership challenge; the token never reaches argv.
func TestDownloadsCDNScript(t *testing.T) {
	testkit.Slow(t, "runs scripts/test-downloads-cdn.sh (bash and jq subprocesses)",
		testkit.Inputs("scripts/downloads-cdn.sh", "scripts/test-downloads-cdn.sh"))
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is not on PATH: scripts/downloads-cdn.sh needs it")
	}
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "test-downloads-cdn.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/test-downloads-cdn.sh: %v\n%s", err, out)
	}
}

// TestDownloadsCDNCIScript runs scripts/test-downloads-cdn-ci.sh, the hermetic
// self-test of what the Downloads CDN config workflow runs: a plan never
// applies and fails on drift, a conflict or an error; an apply writes only
// after a plan with changes pending and fails unless the strict re-plan is in
// sync; a ref other than main runs nothing.
func TestDownloadsCDNCIScript(t *testing.T) {
	testkit.Slow(t, "runs scripts/test-downloads-cdn-ci.sh (bash subprocesses)",
		testkit.Inputs("scripts/downloads-cdn-ci.sh", "scripts/test-downloads-cdn-ci.sh"))
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "test-downloads-cdn-ci.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/test-downloads-cdn-ci.sh: %v\n%s", err, out)
	}
}

// TestDownloadsCDNWorkflow pins downloads-cdn.yml, the only place the
// Cloudflare token that can write the zone runs: it runs from main alone,
// reads the repo and nothing more, plans unless apply is asked for, and hands
// every verdict to scripts/downloads-cdn-ci.sh.
func TestDownloadsCDNWorkflow(t *testing.T) {
	var wf struct {
		On          map[string]any `yaml:"on"`
		Permissions map[string]any `yaml:"permissions"`
		Concurrency struct {
			CancelInProgress *bool `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
		Jobs map[string]*struct {
			If    string   `yaml:"if"`
			Steps []mqStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(readRepo(t, ".github/workflows/downloads-cdn.yml"), &wf); err != nil {
		t.Fatalf("parse downloads-cdn.yml: %v", err)
	}
	if _, ok := wf.On["workflow_dispatch"]; !ok {
		t.Error("downloads-cdn.yml is not dispatchable")
	}
	if _, ok := wf.On["schedule"]; !ok {
		t.Error("downloads-cdn.yml has no schedule: drift would go unseen")
	}
	if len(wf.Permissions) != 1 || wf.Permissions["contents"] != "read" {
		t.Errorf("workflow permissions %v, want contents: read alone", wf.Permissions)
	}
	if wf.Concurrency.CancelInProgress == nil || *wf.Concurrency.CancelInProgress {
		t.Error("an apply must never be cancelled mid-write: cancel-in-progress must be false")
	}
	job := wf.Jobs["cdn"]
	if job == nil || len(wf.Jobs) != 1 {
		t.Fatalf("want the one job cdn, have %v", sortedKeys(wf.Jobs))
	}
	if job.If != "github.ref == 'refs/heads/main'" {
		t.Errorf("job if %q: a dispatch from another ref would run that ref's scripts with the token", job.If)
	}
	runs := map[string]string{}
	for _, s := range job.Steps {
		if strings.Contains(s.Run, "downloads-cdn") {
			runs[s.Run] = s.If
		} else if s.Run != "" {
			t.Errorf("step %q runs %q: every step with the token goes through scripts/downloads-cdn-ci.sh", s.Name, s.Run)
		}
		if s.Uses != "" && !strings.HasPrefix(s.Uses, "actions/checkout@") {
			t.Errorf("step %q uses %s: only checkout belongs in this job", s.Name, s.Uses)
		}
		if _, ok := s.With["ref"]; ok {
			t.Errorf("step %q checks out another ref: this job runs main's scripts", s.Name)
		}
	}
	want := map[string]string{
		"scripts/downloads-cdn-ci.sh plan":  "${{ !inputs.apply }}",
		"scripts/downloads-cdn-ci.sh apply": "${{ inputs.apply }}",
	}
	if len(runs) != len(want) {
		t.Errorf("steps running downloads-cdn: %v, want exactly %v", runs, want)
	}
	for run, cond := range want {
		if got, ok := runs[run]; !ok || got != cond {
			t.Errorf("step %q: if %q, want %q", run, got, cond)
		}
	}
}

// TestVerifyEdgeCacheScript runs scripts/test-verify-edge-cache.sh, the hermetic
// self-test of release.yml's edge-cacheability check: every versioned object
// immutable for a year and cached by the edge, every feed short-lived, each
// object fetched once, one byte.
func TestVerifyEdgeCacheScript(t *testing.T) {
	testkit.Slow(t, "runs scripts/test-verify-edge-cache.sh (bash subprocesses)",
		testkit.Inputs("scripts/verify-edge-cache.sh", "scripts/test-verify-edge-cache.sh"))
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "test-verify-edge-cache.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/test-verify-edge-cache.sh: %v\n%s", err, out)
	}
}

// TestReleaseWorkflowPublishesWithCacheControl holds release.yml to the one
// uploader that sets Cache-Control: electron-builder packages without
// publishing (its s3 publisher cannot set the header), every platform uploads
// through scripts/release-prebuild.sh, and the release is checked cacheable.
func TestReleaseWorkflowPublishesWithCacheControl(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(repoRoot, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	wf := string(b)
	for _, want := range []string{
		`node scripts/pack-desktop.js mac "$CONFIG" never`,
		`node scripts/pack-desktop.js linux "$CONFIG" never`,
		`node scripts/pack-desktop.js win "$CONFIG" never`,
		`scripts/verify-edge-cache.sh "$VERSION" --channel "$CHANNEL"`,
	} {
		if !strings.Contains(wf, want) {
			t.Errorf("release.yml no longer contains %q", want)
		}
	}
	// electron-builder --publish always would upload every object a second
	// time, without Cache-Control, racing the script's upload.
	for _, bad := range []string{"'always'", `"always"`, "PUBLISH_FLAG"} {
		if strings.Contains(wf, bad) {
			t.Errorf("release.yml contains %s: electron-builder publishes again, without Cache-Control", bad)
		}
	}
	if n := strings.Count(wf, "- name: Upload to R2\n        if: github.event.inputs.dry_run != 'true'\n"); n != 3 {
		t.Errorf("release.yml has %d platform \"Upload to R2\" steps that run on every real release, want 3 (mac, linux, win)", n)
	}
}
