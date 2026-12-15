package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// A project straight out of `forge project new --service item --frontend web`
// (NOT --claimable) deploys its prod anonymously with no edit, and the same
// file still deploys signed in.
//
// The owner's report: an agent scaffolded a project, ran `forge env deploy
// prod --claimable`, was refused because the API and its migration job asked
// for forge's default 250m / 1 GiB and the database for 10 GiB, and had to
// hand-size prod to the claimable plan. Neither default is a choice the author
// made, and the platform provisions the plan's own caps whatever is declared,
// so under the claimable plan a size left to forge is the plan's
// (deploy.ClaimableLimits.SizedWorkload / SizedDatabase).
//
// The caps are forge's compiled-in copy of the control plane's
// (deploy.ClaimableLimitsFallback, from internal/claimablecaps): the numbers
// the deploy path judges by offline, and what control-plane's
// TestForgeFallbackMatchesThePublishedLimits pins to its planlimits.
func TestScaffold_ProdFitsTheClaimablePlanWithoutEdits(t *testing.T) {
	testkit.Slow(t, "scaffolds a project and evaluates its prod KCL")
	kclplugin.Register()
	dir := scaffoldWorkloadModelProject(t)
	kclplugin.UsePortStoreReadOnly(filepath.Join(dir, ".forge", "ports-prod.json"))
	raw, err := kclrender.Run(dir, filepath.Join(dir, "deploy", "kcl", "prod"), []string{"env=prod"})
	if err != nil {
		t.Fatalf("render prod: %v", err)
	}
	e, err := parseKCLEntities(raw)
	if err != nil {
		t.Fatalf("decode prod: %v", err)
	}
	if declaresClaimable(e) {
		t.Fatal("the default scaffold declares claimable = True; this test is about a prod scaffolded without --claimable")
	}

	caps := deploy.ClaimableLimitsFallback()
	if !caps.SizesUndeclared {
		t.Fatal("the compiled-in caps say the platform does not size undeclared workloads; this test pins the current platform")
	}
	restore := useClaimableLimits(claimableLimitsSource{limits: caps})
	if reasons := claimableAdmission("prod", e, caps); len(reasons) > 0 {
		restore()
		t.Fatalf("a freshly scaffolded prod does not fit the claimable plan (%s):\n  %s", caps.WorkloadShape(), strings.Join(reasons, "\n  "))
	}

	// What the capacity pre-flight sends (CheckDeployCapacity) fits the
	// totals the control plane holds an anonymous deploy to: each of the
	// service's replicas and its migration job at the per-pod caps, and each
	// database at its declared cap (control-plane planlimits
	// ClaimableCaps.aggregateCeiling).
	restorePreview := useClaimablePreview()
	group, err := buildHostedGroup("prod", e)
	restorePreview()
	restore()
	if err != nil || group == nil {
		t.Fatalf("hosted group: %v", err)
	}
	items, err := deploytarget.PreflightHosted(*group)
	if err != nil {
		t.Fatalf("claimable preflight: %v", err)
	}
	demand := deploytarget.DemandOf(items, 0)
	pods := int64(caps.MaxServices*caps.MaxReplicas + caps.MaxMigrationJobs)
	if demand.CPUMillicores > caps.WorkloadCPUMillicores*pods || demand.MemoryBytes > caps.WorkloadMemoryBytes*pods ||
		demand.StorageGiB > int64(caps.DatabaseDeclaredStorageGiB)*int64(caps.MaxDatabases*caps.DatabaseInstances) {
		t.Errorf("capacity demand %s is over the claimable plan's totals (%d pods at %s, %d GiB of database)",
			demand, pods, caps.WorkloadShape(), caps.DatabaseDeclaredStorageGiB)
	}

	// The same file deploys signed in: the billed plan judges the defaults
	// on its shape band, untouched by the claimable sizing.
	standard, err := buildHostedGroup("prod", e)
	if err != nil || standard == nil || standard.HostedPlan != deploy.HostedPlanStandard {
		t.Fatalf("standard hosted group: %+v, %v", standard, err)
	}
	if _, err := deploytarget.PreflightHosted(*standard); err != nil {
		t.Errorf("the scaffolded prod no longer deploys signed in: %v", err)
	}

	// The fit is the sizing rule, not slack in the caps: a control plane that
	// predates it judges forge's defaults as declared, and forge refuses
	// before any build, naming the field, the value, the cap and the edit.
	strict := caps
	strict.SizesUndeclared = false
	defer useClaimableLimits(claimableLimitsSource{limits: strict})()
	got := strings.Join(claimableAdmission("prod", e, strict), "\n")
	for _, want := range []string{
		`workload "api" asks for 250m of CPU (at most 125m, no burst) and 1024 MiB of memory (at most 128 MiB, no burst)`,
		"resources = fw.Resources {cpuRequestMillicores = 125, cpuLimitMillicores = 125, memoryRequestBytes = forge.mib(128), memoryLimitBytes = forge.mib(128)}",
		`database "acme" asks for 10 GiB of storage (at most 1 GiB)`,
		"spec = {storageGiB = 1}",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("an older control plane's refusal lacks %q:\n%s", want, got)
		}
	}
}
