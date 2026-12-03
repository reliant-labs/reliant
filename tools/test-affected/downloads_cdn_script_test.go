package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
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
