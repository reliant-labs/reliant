package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"oras.land/oras-go/v2/content/memory"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

const privateChangesYAML = `version: 2
changes:
  ranker:
    type: bool
    default: "off"
    variants:
      "off": false
      "on": true
`

// The cut is permanent and the images are pushed before the bundle, so a
// publishing build refuses a private change its control plane would publish
// before either, for every --bundle-envs destination.
func TestPublishingBuildRefusesPrivateChangesFirst(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "changes.yaml"), []byte(privateChangesYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	prevRender, prevCut := renderKCLForDeclaration, cutReleaseFromBuildStateFn
	prevLedger, prevRecorder := bundleLedgerFor, bundleRecorderForEnv
	t.Cleanup(func() {
		renderKCLForDeclaration, cutReleaseFromBuildStateFn = prevRender, prevCut
		bundleLedgerFor, bundleRecorderForEnv = prevLedger, prevRecorder
	})
	entities := &KCLEntities{Workloads: []WorkloadEntity{orderClusterWorkload("api", nil)}}
	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return entities, nil }
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{Bindings: hostedBindingsStub{}, Releases: hostedReleasesStub{}, Hosted: true}, nil
	}
	filters := append(release.BundleDocFeatures(), release.CapabilityFiltersPrivateChanges)
	features := map[string][]string{"prod": filters, "prod-eu": release.BundleDocFeatures()}
	bundleRecorderForEnv = func(_ context.Context, _, env string, _ envLedger) (bundleRecorder, error) {
		return hostedRecordStoreFor(&fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{"bundleDocumentFeatures": features[env]}}}, "p"), nil
	}
	cut := false
	cutReleaseFromBuildStateFn = func(context.Context, string, string, string, string, *KCLEntities, buildOptions) (releaseCutOutcome, error) {
		cut = true
		return releaseCutOutcome{}, nil
	}
	err := runEnvBuildCutOnly(t.Context(), buildOptions{env: "prod", release: "v1.2.3", bundleEnvs: "prod,prod-eu", outputDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), `env "prod-eu"`) || !strings.Contains(err.Error(), "private changes (ranker)") {
		t.Fatalf("cut = %v, want a refusal naming prod-eu and ranker", err)
	}
	if cut {
		t.Fatal("the release was cut before the refusal")
	}
	// The same destinations, both filtering, and a compile-only build (which
	// publishes nothing and asks no control plane) are not refused.
	features["prod-eu"] = filters
	if err := preflightPlacementBuild(t.Context(), entities, buildOptions{env: "prod", release: "v1.2.3", bundleEnvs: "prod,prod-eu"}); err != nil {
		t.Errorf("refused control planes that filter: %v", err)
	}
	features["prod"] = nil
	if err := preflightPlacementBuild(t.Context(), entities, buildOptions{env: "prod"}); err != nil {
		t.Errorf("refused a compile-only build: %v", err)
	}
	// Signed out, a push without a release warns and skips its bundle today:
	// it still does. A cut is permanent, so it does not go ahead unasked.
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{}, cloud.ErrNoCredential
	}
	if err := preflightPlacementBuild(t.Context(), entities, buildOptions{env: "prod", push: true}); err != nil {
		t.Errorf("refused a signed-out push: %v", err)
	}
	if err := preflightPlacementBuild(t.Context(), entities, buildOptions{env: "prod", release: "v1.2.3"}); !errors.Is(err, cloud.ErrNoCredential) {
		t.Errorf("signed-out cut = %v, want the credential error", err)
	}
}

// Promoting a recorded release records its declaration first: one with a
// private change is refused on a control plane that would publish it, with
// nothing recorded. It is not a delivery failure to warn about. A release
// recorded before the field promotes as before.
func TestPromotingARecordedPrivateChangeRefusesOnAnOldControlPlane(t *testing.T) {
	private := false
	shape := releaseShape("api", release.UnitApplierHub)
	shape.Changes = map[string]release.ShapeChange{"ranker": {
		Type: "bool", Default: "off", Public: &private,
		Variants: map[string]json.RawMessage{"off": json.RawMessage("false")},
	}}
	ledger := envLedger{Hosted: true, Rendered: prodBoundTo("")}
	promote := func(t *testing.T, features []string, shape release.Shape) (*declarationPlane, error) {
		plane := newDeclarationPlane()
		plane.features = features
		withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
		digest := plane.recordBundle(t, "v1.0.0", shape, release.Provenance{Commit: commitOf("a")})
		noteBundleRecorded(t, "v1.0.0", digest)
		_, err := declareForPromotion(context.Background(), "prod", "v1.0.0", ledger, nil)
		return plane, err
	}
	plane, err := promote(t, release.BundleDocFeatures(), shape)
	if err == nil || !strings.Contains(err.Error(), "private changes (ranker)") || !strings.Contains(err.Error(), "NOTHING WAS RECORDED") {
		t.Fatalf("promotion = %v, want a refusal", err)
	}
	if n := plane.count(procEnsureEnv); n != 0 {
		t.Errorf("%d declaration(s) sent", n)
	}
	if _, err := promote(t, append(release.BundleDocFeatures(), release.CapabilityFiltersPrivateChanges), shape); err != nil {
		t.Errorf("refused a control plane that filters: %v", err)
	}
	if _, err := promote(t, release.BundleDocFeatures(), releaseShape("api", release.UnitApplierHub)); err != nil {
		t.Errorf("refused a release with no private change: %v", err)
	}
}

// An import sends recorded shapes as they are. A dry run writes nothing, so it
// is not refused.
func TestImportLedgerRefusesPrivateChangesOnAnOldControlPlane(t *testing.T) {
	private := false
	in := newLedgerImport("p", "", false)
	in.bundles = []importBundle{{Bundle: release.BundleRecord{Env: "prod", Digest: sha("b"), Shape: release.Shape{
		Kind: release.EnvSelfManaged, Changes: map[string]release.ShapeChange{"ranker": {Public: &private}},
	}}}}
	plane := newDeclarationPlane()
	_, err := hostedImportClient{client: plane}.ImportLedger(context.Background(), in)
	if err == nil || !strings.Contains(err.Error(), `env "prod"`) || !strings.Contains(err.Error(), "private changes (ranker)") {
		t.Fatalf("import = %v, want a refusal", err)
	}
	if n := plane.count(procImportLedger); n != 0 {
		t.Errorf("%d import(s) sent", n)
	}
	in.dryRun = true
	_, _ = hostedImportClient{client: plane}.ImportLedger(context.Background(), in)
	if n := plane.count(procImportLedger); n != 1 {
		t.Errorf("a dry run sent %d import(s), want 1", n)
	}
}

func privateRanker() release.ShapeChange {
	private := false
	return release.ShapeChange{
		Type: "bool", Default: "off", Public: &private,
		Variants: map[string]json.RawMessage{"off": json.RawMessage("false")},
	}
}

// The build's declaration warns and carries on when it cannot reach the
// control plane. forge's own refusal is not that.
func TestBuildDeclarationDoesNotWarnPastAPrivateChangeRefusal(t *testing.T) {
	shape := releaseShape("api", release.UnitApplierHub)
	shape.Changes = map[string]release.ShapeChange{"ranker": privateRanker()}
	plane := newDeclarationPlane()
	plane.features = release.BundleDocFeatures()
	withDeclarationPlane(t, plane, shape, commitOf("a"))
	prevRender := renderKCLForDeclaration
	t.Cleanup(func() { renderKCLForDeclaration = prevRender })
	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return prodBoundTo(""), nil }
	err := recordEnvBuildDeclaration(context.Background(), "prod")
	if err == nil || !strings.Contains(err.Error(), "private changes (ranker)") {
		t.Fatalf("build declaration = %v, want the refusal", err)
	}
	if n := plane.count(procEnsureEnv); n != 0 {
		t.Errorf("%d declaration(s) sent", n)
	}
}

type heldRelease struct{ hostedReleasesStub }

func (heldRelease) Get(context.Context, string) (*release.Release, error) {
	return &release.Release{Version: "v1"}, nil
}

// Deploying an existing release warns and carries on when its bundle cannot be
// written, for an env forge applies itself. Not past this refusal.
func TestDeployingAReleaseDoesNotWarnPastAPrivateChangeRefusal(t *testing.T) {
	refusal := (&release.BundleReader{}).CheckPrivateChanges(release.Shape{Changes: map[string]release.ShapeChange{"ranker": privateRanker()}})
	prev := writeBundlesFn
	t.Cleanup(func() { writeBundlesFn = prev })
	writeBundlesFn = func(context.Context, string, []string, bundleBuildInputs) ([]bundleWriteOutcome, error) {
		return nil, fmt.Errorf("write env prod's bundle: %w", refusal)
	}
	err := writeReleaseBundle(context.Background(), t.TempDir(), "prod", "v1", envLedger{Releases: heldRelease{}, Hosted: true}, false, io.Discard)
	if !errors.Is(err, refusal) {
		t.Fatalf("writeReleaseBundle = %v, want the refusal", err)
	}
}

// A release's bundle of record is re-sent as its own bytes, so those are
// checked too: the checkout they are deployed from need not declare the same.
func TestResendingARecordedBundleChecksItsOwnShape(t *testing.T) {
	testkit.Slow(t, "execs git")
	dir := newLedgerTestProject(t, "bundle-hosted-project")
	stream, forge := bundleTestStream, "v0.1.44-d6b5d722"
	stubEnvShapeStream(t, "bundle-hosted-project", &stream, &forge)
	writeHostedPushBaseFixture(t, dir, "prod", "ghcr.io/acme")
	changes := map[string]release.ShapeChange{"ranker": privateRanker()}
	render := projectEnvShapeFn
	t.Cleanup(func() { projectEnvShapeFn = render })
	projectEnvShapeFn = func(ctx context.Context, w io.Writer, env string) (envShapeDoc, error) {
		doc, err := render(ctx, w, env)
		doc.Shape.Changes = changes
		return doc, err
	}
	registry := memory.New()
	prevTarget, prevLedger, prevRecorder := bundlePushTarget, bundleLedgerFor, bundleRecorderForEnv
	t.Cleanup(func() { bundlePushTarget, bundleLedgerFor, bundleRecorderForEnv = prevTarget, prevLedger, prevRecorder })
	bundlePushTarget = func(context.Context, string, string, string) (bundle.Pusher, error) { return registry, nil }
	records := 0
	fake := &fakeDSOTCaller{replies: map[string]any{
		procEnsureEnv:          map[string]any{"environment": map[string]any{"id": "env_prod"}},
		procDeployCapabilities: map[string]any{"bundleDocumentFeatures": append(release.BundleDocFeatures(), release.CapabilityFiltersPrivateChanges)},
	}}
	fake.reply = func(proc string, body map[string]any) (any, bool) {
		if proc != procRecordBundle {
			return nil, false
		}
		records++
		var served map[string]any
		if err := json.Unmarshal([]byte(cpBundleFixture), &served); err != nil {
			t.Fatal(err)
		}
		served["digest"] = bundleDigestOfRequest(t, body)
		return map[string]any{"bundle": served, "created": true}, true
	}
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{Bindings: hostedBindingsStub{}, Releases: hostedReleasesStub{}, Hosted: true}, nil
	}
	bundleRecorderForEnv = func(context.Context, string, string, envLedger) (bundleRecorder, error) {
		return hostedRecordStore{client: fake, project: "bundle-hosted-project", resolver: stubEnvResolver{id: "env_prod"}}, nil
	}
	write := func() error {
		_, err := writeEnvBundle(t.Context(), dir, "prod", bundleBuildInputs{Release: "v1", Now: bundleTestNow, Pushed: true, errOut: io.Discard})
		return err
	}
	if err := write(); err != nil || records != 1 {
		t.Fatalf("cut: %v (%d records)", err, records)
	}
	// The control plane no longer filters, and the checkout no longer
	// declares the change.
	fake.replies[procDeployCapabilities] = map[string]any{"bundleDocumentFeatures": release.BundleDocFeatures()}
	changes = nil
	if err := write(); err == nil || !strings.Contains(err.Error(), "private changes (ranker)") {
		t.Fatalf("re-send = %v, want the refusal", err)
	}
	if records != 1 {
		t.Errorf("%d record(s), want the refused one not sent", records)
	}
}
