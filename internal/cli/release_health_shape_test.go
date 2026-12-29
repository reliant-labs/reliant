package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

// renderReleaseHealth renders a one-workload env with the given
// `release_health = ...` expression ("" for none) through the seam
// `forge env shape` uses, and returns the decoded entities.
func renderReleaseHealth(t *testing.T, decl string) *KCLEntities {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: renders KCL; runs in task test")
	}
	dir := t.TempDir()
	if decl != "" {
		decl = "release_health = " + decl
	}
	files := map[string]string{
		"kcl.mod": "[package]\nname = \"releasehealth\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
		"main.k": `import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    ` + decl + `
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
`,
	}
	for f, c := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	e, err := parseKCLEntities(out)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return e
}

// forge.ReleaseHealth {} renders exactly release.DefaultReleaseHealth: the two
// halves hold the defaults separately, and this keeps them from drifting.
func TestReleaseHealthDefaultsAgreeWithKCL(t *testing.T) {
	e := renderReleaseHealth(t, "forge.ReleaseHealth {}")
	if e.ReleaseHealth == nil {
		t.Fatal("an env that declares release_health rendered none")
	}
	want := release.DefaultReleaseHealth()
	want.Quiet = release.DeclaredQuietDefault
	if !reflect.DeepEqual(*e.ReleaseHealth, want) {
		t.Errorf("KCL and Go disagree on the defaults:\n kcl %+v\n go  %+v", *e.ReleaseHealth, want)
	}
}

// quiet is written into every shape, so an env that declares no policy records
// the declared default, and one that opts out records that.
func TestQuietIsAlwaysWrittenToTheShape(t *testing.T) {
	want := release.DefaultReleaseHealth()
	want.Quiet = release.QuietHealthChecks
	for name, e := range map[string]*KCLEntities{
		"no render field": {},
		"defaults":        {ReleaseHealth: &want},
		// A hand-written env document need not state quiet.
		"a policy without quiet": {ReleaseHealth: func() *release.ShapeReleaseHealth { h := release.DefaultReleaseHealth(); return &h }()},
	} {
		if got := shapeReleaseHealthOf(e); got == nil || !reflect.DeepEqual(*got, want) {
			t.Errorf("%s: shape policy = %+v, want %+v", name, got, want)
		}
	}
	for decl, quiet := range map[string]string{
		"":                       release.QuietHealthChecks,
		"forge.ReleaseHealth {}": release.QuietHealthChecks,
		`forge.ReleaseHealth {quiet = "inconclusive"}`: release.QuietInconclusive,
	} {
		if got := shapeReleaseHealthOf(renderReleaseHealth(t, decl)); got == nil || got.Quiet != quiet {
			t.Errorf("%q: shape policy = %+v, want quiet %q", decl, got, quiet)
		}
	}
}

// KCL -> render contract -> shape field, and what KCL accepts the shape
// validates.
func TestReleaseHealthReachesTheShape(t *testing.T) {
	e := renderReleaseHealth(t, `forge.ReleaseHealth {
        window = "30m"
        max_p95_ratio = 2
        fail_on = ["latency", "new_issue", "error_rate", "seo_regressed"]
        require_baseline = "every"
        regressed_issue_min_events = 1
        error_rate_min_errors = 1
        baseline_window = "48h"
        alert_baseline_min_firings = 0
        seo_max_score_drop = 0
        a11y_max_score_drop = 25
        services = {"temporal-worker": forge.ReleaseHealthService {skip = ["latency", "ai_latency"]}}
    }`)
	got := shapeReleaseHealthOf(e)
	if got == nil {
		t.Fatal("a non-default policy was not recorded")
	}
	want := release.DefaultReleaseHealth()
	want.Quiet = release.QuietHealthChecks
	want.WindowSeconds = 1800
	want.MaxP95Ratio = 2
	want.FailOn = []string{release.HealthErrorRate, release.HealthLatency, release.HealthNewIssue, release.HealthSEORegressed}
	want.RequireBaseline = release.BaselineEvery
	want.RegressedIssueMinEvents = 1
	want.ErrorRateMinErrors = 1
	want.BaselineWindowSeconds = 172800
	zero := 0
	want.AlertBaselineMinFirings = &zero
	twentyFive := 25
	want.SEOMaxScoreDrop, want.A11yMaxScoreDrop = &zero, &twentyFive
	want.Services = map[string]release.ShapeReleaseHealthService{"temporal-worker": {Skip: []string{release.HealthAILatency, release.HealthLatency}}}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("shape policy:\n got  %+v\n want %+v", *got, want)
	}
	if err := (release.Shape{Kind: release.EnvSelfManaged, ReleaseHealth: got}).Canonical().Validate(); err != nil {
		t.Errorf("a policy KCL accepted must satisfy the shape's validation: %v", err)
	}
}
