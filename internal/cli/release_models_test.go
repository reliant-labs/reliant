package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/sbom"
	"github.com/reliant-labs/forge/internal/vulnscan"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	testModelRepo = "registry.example/acme/models/support-assistant"
	testCarRepo   = "registry.example/acme/modelcars/support-assistant"
)

var (
	testModelDigest = "sha256:" + strings.Repeat("a", 64)
	testCarDigest   = "sha256:" + strings.Repeat("b", 64)
)

// stubModelRegistry answers both registry reads from fixed digests, so no
// test reaches a network.
func stubModelRegistry(t *testing.T, pack, car string) {
	t.Helper()
	prevPack, prevCar, prevVerify := modelDigestResolver, externalImageDigestResolver, modelcarVerifier
	t.Cleanup(func() {
		modelDigestResolver, externalImageDigestResolver, modelcarVerifier = prevPack, prevCar, prevVerify
	})
	modelcarVerifier = func(_ context.Context, packRef, carRef string) error {
		if !strings.HasPrefix(packRef, testModelRepo+"@") || !strings.HasPrefix(carRef, testCarRepo+"@") {
			return fmt.Errorf("unexpected modelcar verification %s against %s", carRef, packRef)
		}
		return nil
	}
	modelDigestResolver = func(_ context.Context, ref string) (string, error) {
		if !strings.HasPrefix(ref, testModelRepo+"@") {
			return "", fmt.Errorf("unexpected ModelPack lookup %s", ref)
		}
		return pack, nil
	}
	externalImageDigestResolver = func(_ context.Context, ref string) (string, []string, error) {
		if !strings.HasPrefix(ref, testCarRepo+"@") {
			return "", nil, fmt.Errorf("unexpected image lookup %s", ref)
		}
		return car, []string{"linux/amd64"}, nil
	}
}

func modelEntities() *KCLEntities {
	return &KCLEntities{Models: []ModelOutput{{Name: "support-assistant", Ref: testModelRepo + "@" + testModelDigest, Modelcar: testCarRepo + "@" + testCarDigest, Contract: "openai-chat"}}}
}

func TestHarvestModelArtifactsRecordsBothDigestsAsModelVariants(t *testing.T) {
	stubModelRegistry(t, testModelDigest, testCarDigest)
	got, err := harvestModelArtifacts(context.Background(), modelEntities())
	if err != nil {
		t.Fatal(err)
	}
	r := release.Release{Version: "v14", Artifacts: got}
	want := []release.ModelRecord{{Name: "support-assistant", Repository: testModelRepo, Digest: testModelDigest, ModelcarRepository: testCarRepo, ModelcarDigest: testCarDigest}}
	if m := r.Models(); len(m) != 1 || m[0] != want[0] {
		t.Fatalf("Models() = %+v", m)
	}
	car := got[release.VariantArtifactName(testCarRepo, release.ModelcarVariant("support-assistant"))]
	if car.Kind != release.KindOCI || car.Mode != release.ModeVariant || len(car.Platforms) != 1 {
		t.Fatalf("modelcar entry %+v", car)
	}
	if len(r.SharedDigests()) != 0 || countOCIArtifacts(r) != 0 {
		t.Fatal("a model is counted or pinned as a workload image")
	}
	if none, err := harvestModelArtifacts(context.Background(), &KCLEntities{}); err != nil || len(none) != 0 {
		t.Fatalf("an env with no models recorded %v (%v)", none, err)
	}
}

func TestHarvestModelArtifactsFailsClosed(t *testing.T) {
	cases := map[string]struct {
		mutate    func(*ModelOutput)
		pack, car string
		want      string
	}{
		"tagged ref":           {func(m *ModelOutput) { m.Ref = testModelRepo + ":v1" }, testModelDigest, testCarDigest, "not digest-pinned"},
		"tag beside digest":    {func(m *ModelOutput) { m.Modelcar = testCarRepo + ":v1@" + testCarDigest }, testModelDigest, testCarDigest, "carries a tag"},
		"pack moved":           {func(*ModelOutput) {}, "sha256:" + strings.Repeat("c", 64), testCarDigest, "not the declared digest"},
		"modelcar moved":       {func(*ModelOutput) {}, testModelDigest, "sha256:" + strings.Repeat("c", 64), "not the declared digest"},
		"modelcar is the pack": {func(m *ModelOutput) { m.Modelcar = m.Ref }, testModelDigest, testCarDigest, "modelcar is the ModelPack itself"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			stubModelRegistry(t, tc.pack, tc.car)
			e := modelEntities()
			tc.mutate(&e.Models[0])
			if _, err := harvestModelArtifacts(context.Background(), e); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestHarvestModelArtifactsRefusesAModelcarOfOtherFiles: a modelcar whose
// files differ from its ModelPack refuses the cut, naming the file; the
// verification is asked of exactly the declared pair.
//
// Mutation that fails it: drop the modelcarVerifier call from
// harvestModelArtifacts.
func TestHarvestModelArtifactsRefusesAModelcarOfOtherFiles(t *testing.T) {
	stubModelRegistry(t, testModelDigest, testCarDigest)
	var asked [2]string
	modelcarVerifier = func(_ context.Context, packRef, carRef string) error {
		asked = [2]string{packRef, carRef}
		return fmt.Errorf("/models/model.safetensors differs")
	}
	_, err := harvestModelArtifacts(context.Background(), modelEntities())
	if err == nil || !strings.Contains(err.Error(), "does not hold the files of ModelPack") || !strings.Contains(err.Error(), "/models/model.safetensors differs") {
		t.Fatalf("err = %v, want the cut refused naming the differing file", err)
	}
	if want := [2]string{testModelRepo + "@" + testModelDigest, testCarRepo + "@" + testCarDigest}; asked != want {
		t.Fatalf("verified %v, want the declared pair %v", asked, want)
	}
}

// TestModelInputBindsModelcarThroughExternalImagePath pins what a
// `model:<name>` release input becomes in a snapshot: KCL resolves it to the
// modelcar reference, and the existing external-image path binds the slot to
// a registry-verified oci artifact at that digest, keeping no tag.
func TestModelInputBindsModelcarThroughExternalImagePath(t *testing.T) {
	stubModelRegistry(t, testModelDigest, testCarDigest)
	key := release.ConsumerKey{Cluster: "gpu", Workload: "support-assistant"}
	entities := &KCLEntities{ReleaseManifestConsumers: []releaseManifestConsumer{{Name: key.Workload, Cluster: key.Cluster, ReleaseInputs: map[string]string{"input:support-assistant": testCarRepo + "@" + testCarDigest}}}}
	candidate := release.Snapshot{Artifacts: map[release.ArtifactID]release.SnapshotArtifact{}}
	run := &compositionRun{Entities: entities}
	if err := addSelectedCompositionBinding(context.Background(), &candidate, run, entities, buildOptions{release: "v14"}, nil, key, "input:support-assistant"); err != nil {
		t.Fatal(err)
	}
	b := candidate.Bindings[0]
	a := candidate.Artifacts[b.Artifact]
	if a.Kind != release.KindOCI || a.Location != testCarRepo || a.Content != testCarDigest || a.Origin.External == nil || b.Tag != "" {
		t.Fatalf("binding %+v artifact %+v", b, a)
	}
}

func TestRenderReleasesShowListsModels(t *testing.T) {
	var out bytes.Buffer
	doc := releasesShowDoc{Env: "prod", Models: []release.ModelRecord{{Name: "support-assistant", Repository: testModelRepo, Digest: testModelDigest, ModelcarRepository: testCarRepo, ModelcarDigest: testCarDigest}}}
	renderReleasesShow(&out, doc)
	want := "models\n  support-assistant  " + testModelRepo + "@" + testModelDigest + "  modelcar " + testCarRepo + "@" + testCarDigest + "\n"
	if !strings.Contains(out.String(), want) {
		t.Fatalf("show lacks the models block:\n%s", out.String())
	}
}

func TestObsStatusShowsModelsOfReleaseInForce(t *testing.T) {
	h := newObsCheckHarness()
	var asked string
	h.releaseModels = func(_ context.Context, env, version string) ([]release.ModelRecord, error) {
		asked = env + "/" + version
		return []release.ModelRecord{{Name: "support-assistant", Repository: testModelRepo, Digest: testModelDigest}}, nil
	}
	out, errOut, err := h.run(t, cloudFacts(), statusCaller(), nil, "status", "prod", "--json")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	cur := decode(t, out)["current_release"].(map[string]any)
	models, _ := cur["models"].([]any)
	if asked != "prod/v2" || len(models) != 1 || models[0].(map[string]any)["digest"] != testModelDigest {
		t.Fatalf("asked %q, current_release = %v", asked, cur)
	}
	text, _, err := h.run(t, cloudFacts(), statusCaller(), nil, "status", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "models:\n  support-assistant  "+testModelRepo+"@"+testModelDigest) {
		t.Fatalf("text lacks the models line:\n%s", text)
	}
}

// ModelPack data is exempt, but modelcar images need clean evidence at both gates.
func TestModelArtifactsAtBothEvidenceGates(t *testing.T) {
	rel := sbomRelease(true)
	n, a := release.ModelArtifact(testModelRepo, release.ModelVariant("opt"), testModelDigest, nil)
	rel.Artifacts[n] = a
	n, a = release.ModelArtifact(testCarRepo, release.ModelcarVariant("opt"), testCarDigest, []string{"linux/amd64"})
	a.SBOM = rel.Artifacts["api"].SBOM
	rel.Artifacts[n] = a
	pol := enforcePolicy()
	pol.ProvenanceSBOM.Mode = release.DeliveryEnforce
	src := fakeVulnSource{scans: []vulnscan.ArtifactScan{
		{Artifact: "api", SBOMDigest: "sha256:x", Latest: scanWith(vulnTestNow.Add(-time.Hour))},
		{Artifact: n, SBOMDigest: a.SBOM.Digest, Latest: scanWith(vulnTestNow.Add(-time.Hour))},
	}}
	gates, _, err := judge(t, vulnPromoteInput{Policy: pol, Release: rel, Grades: pinnedVulnGrades(gatingPin, nil)}, src)
	if err != nil {
		t.Fatalf("a model release is refused at an evidence gate: %v", err)
	}
	if len(gates) < 2 {
		t.Fatalf("both gates must judge the release: %+v", gates)
	}
	for _, g := range gates {
		if g.Status != release.GateStatusPassed {
			t.Errorf("gate %s = %s: %s", g.Name, g.Status, g.Summary)
		}
	}
	if ships := shippingArtifacts(rel); len(ships) != 2 {
		t.Fatalf("evidence-gated artifacts = %v, want api and modelcar", ships)
	}
	if _, ok := release.NotApplicableSBOMRef(n, a); ok {
		t.Fatal("a modelcar must not be exempt")
	}
	missing := fakeVulnSource{scans: []vulnscan.ArtifactScan{src.scans[0], {Artifact: n, Reason: "no findings"}}}
	if _, _, err := judge(t, vulnPromoteInput{Policy: pol, Release: rel, Grades: pinnedVulnGrades(gatingPin, nil)}, missing); vulnRefusalReason(t, err) != reasonVulnGateUnscanned {
		t.Fatalf("a modelcar without scan evidence must refuse promotion: %v", err)
	}
	src.scans[1].Latest = scanWith(vulnTestNow.Add(-time.Hour), criticalFinding())
	if _, _, err := judge(t, vulnPromoteInput{Policy: pol, Release: rel, Grades: pinnedVulnGrades(gatingPin, nil)}, src); vulnRefusalReason(t, err) != reasonVulnGateBlocked {
		t.Fatalf("a vulnerable modelcar must refuse promotion: %v", err)
	}
	// Even a forged not_applicable ref cannot bypass the provenance gate.
	a.SBOM = &release.SBOMRef{Status: release.SBOMStatusNotApplicable, Reason: release.SBOMNotApplicableModel}
	rel.Artifacts[n] = a
	if _, _, err := judge(t, vulnPromoteInput{Policy: pol, Release: rel, Grades: pinnedVulnGrades(gatingPin, nil)}, src); err == nil {
		t.Fatal("a modelcar without SBOM evidence must refuse promotion")
	}
}

func TestModelcarSBOMTargetUsesRegistryImage(t *testing.T) {
	packName, pack := release.ModelArtifact(testModelRepo, release.ModelVariant("opt"), testModelDigest, nil)
	carName, car := release.ModelArtifact(testCarRepo, release.ModelcarVariant("opt"), testCarDigest, []string{"linux/amd64"})
	targets, refused := planReleaseSBOMTargets(context.Background(), sbomCut{ProjectDir: t.TempDir()}, map[string]release.Artifact{packName: pack, carName: car})
	if len(refused) != 0 || len(targets) != 1 {
		t.Fatalf("want only a modelcar scan, got %+v, refused %+v", targets, refused)
	}
	got := targets[0]
	if got.name != carName || got.target.Kind != sbom.KindRegistry || got.target.Ref != testCarRepo+"@"+testCarDigest || got.target.Subject != testCarDigest || got.target.Platform != "linux/amd64" {
		t.Fatalf("wrong modelcar target: %+v", got)
	}
	if ref, ok := release.NotApplicableSBOMRef(packName, pack); !ok || ref.Reason != release.SBOMNotApplicableModel {
		t.Fatalf("ModelPack must remain data: %+v", ref)
	}
}

// TestSealRecordsModelcarSBOMEvidence: a snapshot seal records evidence for
// a model's entries as a legacy cut does. Under the unit tests' "no syft",
// the modelcar records why it has no SBOM (so provenance_sbom judges it),
// and the ModelPack records not applicable.
func TestSealRecordsModelcarSBOMEvidence(t *testing.T) {
	stubModelRegistry(t, testModelDigest, testCarDigest)
	got, err := sealedModelArtifacts(context.Background(), modelEntities(), buildOptions{env: "dev", release: "v2"}, vulnTestNow)
	if err != nil {
		t.Fatal(err)
	}
	car := got[release.VariantArtifactName(testCarRepo, release.ModelcarVariant("support-assistant"))]
	pack := got[release.VariantArtifactName(testModelRepo, release.ModelVariant("support-assistant"))]
	if car.SBOM == nil || car.SBOM.Status != release.SBOMStatusUnavailable || car.SBOM.Reason == "" {
		t.Fatalf("the seal recorded no SBOM evidence for the modelcar: %+v", car.SBOM)
	}
	if !pack.SBOM.NotApplicable() || pack.SBOM.Reason != release.SBOMNotApplicableModel {
		t.Fatalf("the ModelPack must record not applicable: %+v", pack.SBOM)
	}
}

func TestServingOnlyEnvPushesNothingInsteadOfRefusing(t *testing.T) {
	plan, err := resolvePushPlan(buildOptions{env: "dev", push: true}, modelEntities())
	if err != nil || plan.push || len(plan.destinations) != 0 {
		t.Fatalf("a models-only env must push nothing, not refuse: %+v %v", plan, err)
	}
	if _, err := resolvePushPlan(buildOptions{env: "dev", push: true}, &KCLEntities{}); err == nil {
		t.Fatal("an env with neither workloads nor models must still refuse --push")
	}
}

// A ModelPack-only release has nothing to scan: both gates pass under enforce,
// while a release naming no artifact at all stays "could not determine".
func TestModelOnlyReleasePassesEvidenceGatesVersionOnlyDoesNot(t *testing.T) {
	modern := &release.Provenance{ForgeVersion: "v1.20.0"}
	rel := &release.Release{Version: "v1.7.0", Provenance: modern, Artifacts: map[string]release.Artifact{}}
	for _, m := range []struct{ repo, variant, digest string }{{testModelRepo, release.ModelVariant("opt"), testModelDigest}} {
		n, a := release.ModelArtifact(m.repo, m.variant, m.digest, nil)
		ref, _ := release.NotApplicableSBOMRef(n, a)
		a.SBOM = &ref
		rel.Artifacts[n] = a
	}
	pol := enforcePolicy()
	pol.ProvenanceSBOM.Mode = release.DeliveryEnforce
	gates, _, err := judge(t, vulnPromoteInput{Policy: pol, Release: rel, Grades: pinnedVulnGrades(gatingPin, nil)}, fakeVulnSource{})
	if err != nil {
		t.Fatalf("a model-only release is refused: %v", err)
	}
	for _, g := range gates {
		if g.Status != release.GateStatusPassed {
			t.Errorf("gate %s = %s: %s", g.Name, g.Status, g.Summary)
		}
	}
	empty := &release.Release{Version: "v1.7.0", Provenance: modern, Artifacts: map[string]release.Artifact{}}
	if _, _, err := judge(t, vulnPromoteInput{Policy: pol, Release: empty, Grades: pinnedVulnGrades(gatingPin, nil)}, fakeVulnSource{}); vulnRefusalReason(t, err) != reasonVulnGateUnscanned {
		t.Fatalf("a release naming nothing must stay unscanned: %v", err)
	}
}

func TestModelOnlyReleasePromotesWithNoImagePins(t *testing.T) {
	r := release.Release{Version: "v1", Artifacts: map[string]release.Artifact{}}
	n, a := release.ModelArtifact(testModelRepo, release.ModelVariant("opt"), testModelDigest, nil)
	r.Artifacts[n] = a
	pins, err := promoteTargetPins(t.Context(), t.TempDir(), "dev", r)
	if err != nil || len(pins) != 0 {
		t.Fatalf("a model-only release must promote with no image pins: %v %v", pins, err)
	}
	r.Artifacts["left-pad"] = release.Artifact{Kind: release.KindNPM, Mode: release.ModeShared, Version: "1.0.0"}
	_, err = resolveReleaseDigests(r)
	if err == nil || strings.Contains(err.Error(), "non-OCI (oci)") || !strings.Contains(err.Error(), "model, npm") {
		t.Fatalf("models beside packages must still refuse, naming what it holds: %v", err)
	}
}
