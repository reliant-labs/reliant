package cli

import (
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// frozenShape declares an enforcing deploy freeze, which a control plane that
// advertises the bundle features alone does not judge.
func frozenShape() release.Shape {
	policy := release.DefaultDeliveryPolicy()
	policy.Freeze = &release.ShapeFreeze{
		Mode: release.DeliveryEnforce, AllowRollback: true, Override: release.FreezeOverrideReason,
		Windows: []release.ShapeFreezeWindow{{Name: "weekend", Reason: "x", Timezone: "UTC", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"}},
	}
	shape := releaseShape("api", release.UnitApplierForge)
	shape.DeliveryPolicy = &policy
	return shape
}

func judgesNothing() *declarationPlane {
	plane := newDeclarationPlane()
	plane.features = release.BundleDocFeatures()
	return plane
}

// withUnreachablePlane points the declaration at a server that has gone away:
// a real connection failure, met by the capability query.
func withUnreachablePlane(t *testing.T) {
	t.Helper()
	server := httptest.NewServer(nil)
	url := server.URL
	server.Close()
	prev := envDeclarationClient
	envDeclarationClient = func(string, *KCLEntities) (cloudCaller, string, error) {
		return cloud.NewClient(cloud.Endpoint{Env: "prod", URL: url, TokenEnv: "T"}, cloud.Credential{Token: "rlat_test"}), url, nil
	}
	t.Cleanup(func() { envDeclarationClient = prev })
}

// unreadableHistory is a ledger whose promotion history cannot be read.
type unreadableHistory struct{ hostedBindingsStub }

func (unreadableHistory) HistoryPage(context.Context, string, historyQuery) (historyPage, error) {
	return historyPage{}, errors.New("history is down")
}

// ranHistory is a ledger that holds one promotion, of version.
type ranHistory struct {
	hostedBindingsStub
	version string
}

func (h ranHistory) HistoryPage(context.Context, string, historyQuery) (historyPage, error) {
	return historyPage{Promotions: []release.Promotion{{Env: "prod", Release: h.version}}}, nil
}

func promoteFrozen(t *testing.T, store *hostedStore, version string) (string, error) {
	t.Helper()
	return runHostedPromote(t, store, version, promoteOptions{
		Ledger: envLedger{Bindings: store, Releases: store, Hosted: true, Rendered: prodBoundTo("")},
	})
}

// A new release is refused with nothing recorded, so it has not "run" in the
// env and stays refused; a release that did run is a rollback and goes on.
func TestPromotionRefusesANewReleaseAndLetsARollbackThrough(t *testing.T) {
	deploy, store := hostedPromoteFixture(t, "v1", "v2")
	plane := judgesNothing()
	withDeclarationPlane(t, plane, frozenShape(), commitOf("f"))
	before := deploy.callCount(procPromote)

	for _, attempt := range []string{"first", "second"} {
		out, err := promoteFrozen(t, store, "v3")
		if !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "delivery_policy.freeze") || !strings.Contains(err.Error(), "NOTHING WAS RECORDED") {
			t.Fatalf("%s attempt = %v, want the freeze refusal\n%s", attempt, err, out)
		}
	}
	if n := deploy.callCount(procPromote) - before; n != 0 {
		t.Fatalf("%d promotion(s) recorded for a refused release", n)
	}

	out, err := promoteFrozen(t, store, "v1")
	if err != nil {
		t.Fatalf("rollback = %v\n%s", err, out)
	}
	if deploy.callCount(procPromote) == before {
		t.Errorf("the rollback recorded no promotion\n%s", out)
	}
	for _, want := range []string{"delivery_policy.freeze", "v1 already ran in prod", "NOT enforced", "keeps the declaration it had"} {
		if !strings.Contains(out, want) {
			t.Errorf("the rollback's warning does not say %q:\n%s", want, out)
		}
	}
	if n := plane.count(procEnsureEnv); n != 0 {
		t.Errorf("%d declaration(s) sent to a control plane that does not judge the freeze", n)
	}
}

func TestPromotionWarnsPastAnUnreadableHistoryAndAnUnreachableControlPlane(t *testing.T) {
	plane := judgesNothing()
	withDeclarationPlane(t, plane, frozenShape(), commitOf("f"))
	ledger := envLedger{Hosted: true, Rendered: prodBoundTo(""), Bindings: unreadableHistory{}, Releases: hostedReleasesStub{}}
	declare := func() (string, error) {
		var err error
		out := captureStdout(t, func() { _, err = declareForPromotion(context.Background(), "prod", "v3", ledger, nil) })
		return out, err
	}

	out, err := declare()
	if err != nil {
		t.Fatalf("with no readable history = %v\n%s", err, out)
	}
	for _, want := range []string{"history could not be read", "history is down", "delivery_policy.freeze", "NOT enforced"} {
		if !strings.Contains(out, want) {
			t.Errorf("the warning does not say %q:\n%s", want, out)
		}
	}

	withUnreachablePlane(t)
	out, err = declare()
	if err != nil || !strings.Contains(out, "declaration was not recorded") {
		t.Fatalf("unreachable control plane = %v, want only the warning\n%s", err, out)
	}
}

// A composed or built release carries its declaration in its bundle, which
// editing the checkout does not change: the refusal says so.
func TestPromotionRefusalOfASealedDeclarationSaysWhatChangesIt(t *testing.T) {
	_, store := hostedPromoteFixture(t)
	plane := judgesNothing()
	withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
	digest := plane.recordBundle(t, "v1", frozenShape(), release.Provenance{Commit: commitOf("a")})
	noteBundleRecorded(t, "v1", digest)

	_, err := declareForPromotion(context.Background(), "prod", "v1", envLedger{Hosted: true, Rendered: prodBoundTo(""), Bindings: store}, nil)
	if !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "--rerecord-bundle") || !strings.Contains(err.Error(), "manifests included") {
		t.Fatalf("promotion = %v, want the refusal and what changes a sealed declaration", err)
	}
}

// A private change is refused on a rollback too: going on would publish it.
// The other refusals a rollback passes must not be met first.
func TestRollbackDoesNotPassAPrivateChangeRefusal(t *testing.T) {
	trafficGate := frozenShape()
	trafficGate.DeliveryPolicy.HealthGate = &release.ShapeHealthGate{
		Mode: release.DeliveryAudit, After: []string{"staging"}, Require: release.HealthGateRequireTraffic,
	}
	for _, tc := range []struct {
		name  string
		shape release.Shape
	}{
		{"a freeze", frozenShape()},
		{"a gate on real traffic", trafficGate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deploy, store := hostedPromoteFixture(t, "v1", "v2")
			shape := tc.shape
			shape.Changes = map[string]release.ShapeChange{"ranker": privateRanker()}
			plane := judgesNothing()
			withDeclarationPlane(t, plane, shape, commitOf("f"))
			before := deploy.callCount(procPromote)

			out, err := runHostedPromote(t, store, "v1", promoteOptions{
				Ledger: envLedger{Bindings: store, Releases: store, Hosted: true, Rendered: prodBoundTo("")},
			})
			if err == nil || !strings.Contains(err.Error(), "private changes (ranker)") {
				t.Fatalf("rollback = %v, want the private-change refusal\n%s", err, out)
			}
			if n := deploy.callCount(procPromote) - before; n != 0 {
				t.Errorf("%d promotion(s) recorded", n)
			}
			if n := plane.count(procEnsureEnv); n != 0 {
				t.Errorf("%d declaration(s) sent", n)
			}
		})
	}
}

// A health gate on real traffic stops a new release and lets a rollback
// through. The gate is never sent without the ask.
func TestPromotionWithAGateOnTrafficStopsANewReleaseOnly(t *testing.T) {
	deploy, store := hostedPromoteFixture(t, "v1", "v2")
	policy := release.DefaultDeliveryPolicy()
	policy.HealthGate = &release.ShapeHealthGate{
		Mode: release.DeliveryEnforce, After: []string{"staging"}, Require: release.HealthGateRequireTraffic,
	}
	shape := releaseShape("api", release.UnitApplierForge)
	shape.DeliveryPolicy = &policy
	plane := judgesNothing()
	withDeclarationPlane(t, plane, shape, commitOf("f"))
	before := deploy.callCount(procPromote)

	if out, err := promoteFrozen(t, store, "v3"); !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "health_gate.require") {
		t.Fatalf("new release = %v, want the refusal\n%s", err, out)
	}
	if n := deploy.callCount(procPromote) - before; n != 0 {
		t.Fatalf("%d promotion(s) recorded for a refused release", n)
	}
	out, err := promoteFrozen(t, store, "v1")
	if err != nil {
		t.Fatalf("rollback = %v\n%s", err, out)
	}
	for _, want := range []string{"health_gate.require", "v1 already ran in prod", "NOT enforced"} {
		if !strings.Contains(out, want) {
			t.Errorf("the rollback's warning does not say %q:\n%s", want, out)
		}
	}
	if n := plane.count(procEnsureEnv); n != 0 {
		t.Errorf("%d declaration(s) sent", n)
	}
}

// Static-site well-known files are checked while the env is projected, which
// used to be warned past: the promotion was recorded and only the publish
// refused.
func TestPromotionIsNotRecordedForWellKnownFilesTheControlPlaneCannotServe(t *testing.T) {
	deploy, store := hostedPromoteFixture(t, "v1")
	plane := judgesNothing()
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("f"))
	entities := &KCLEntities{
		ControlPlane: &ControlPlaneEntity{Type: "control_plane", Endpoint: "https://cp.example.test"},
		Frontends: []FrontendEntity{{
			Name: "web", Type: "vite", Path: "frontends/web", Image: "ghcr.io/acme/web",
			Runtime:   FrontendRuntime{Type: FrontendRuntimeHosted},
			WellKnown: map[string]string{"assetlinks.json": "[]"},
		}},
	}
	projectEnvShapeFn = func(ctx context.Context, _ io.Writer, env string) (envShapeDoc, error) {
		if _, _, err := hostedBundleObjects(ctx, t.TempDir(), env, entities); err != nil {
			return envShapeDoc{}, err
		}
		t.Fatal("the projection did not refuse the well-known files")
		return envShapeDoc{}, nil
	}
	before := deploy.callCount(procPromote)

	out, err := promoteFrozen(t, store, "v2")
	if !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "wellKnown") {
		t.Fatalf("promotion = %v, want the well-known refusal\n%s", err, out)
	}
	if n := deploy.callCount(procPromote) - before; n != 0 {
		t.Errorf("%d promotion(s) recorded", n)
	}
}

// The build's declaration has no rollback: a rollback names a release, which
// is not built.
func TestBuildDeclarationStopsOnARefusalAndWarnsWhenUnreachable(t *testing.T) {
	plane := judgesNothing()
	withDeclarationPlane(t, plane, frozenShape(), commitOf("a"))
	prevRender := renderKCLForDeclaration
	t.Cleanup(func() { renderKCLForDeclaration = prevRender })
	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return prodBoundTo(""), nil }

	err := recordEnvBuildDeclaration(context.Background(), "prod")
	if !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "delivery_policy.freeze") {
		t.Fatalf("build declaration = %v, want the freeze refusal", err)
	}
	// An unconnected cluster is refused the same way.
	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return prodBoundTo("gone"), nil }
	if err := recordEnvBuildDeclaration(context.Background(), "prod"); !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), `connected cluster "gone"`) {
		t.Fatalf("unconnected cluster = %v, want the refusal", err)
	}
	if n := plane.count(procEnsureEnv); n != 0 {
		t.Errorf("%d declaration(s) sent", n)
	}

	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return prodBoundTo(""), nil }
	withUnreachablePlane(t)
	out := captureStdout(t, func() { err = recordEnvBuildDeclaration(context.Background(), "prod") })
	if err != nil || !strings.Contains(out, "declaration was not recorded") {
		t.Fatalf("unreachable control plane = %v, want only the warning\n%s", err, out)
	}
}

// A publishing build refuses before it pushes, not after the images are up and
// the release is cut.
func TestPublishingBuildRefusesAnUnjudgedSettingBeforeThePush(t *testing.T) {
	plane := judgesNothing()
	shape := frozenShape()
	withDeclarationPlane(t, plane, shape, commitOf("a"))
	projectEnvShapeFn = func(_ context.Context, _ io.Writer, env string) (envShapeDoc, error) {
		return envShapeDoc{Project: "acme", Env: env, Kind: string(shape.Kind), Shape: shape, entities: prodBoundTo("")}, nil
	}
	prevLedger, prevRecorder := bundleLedgerFor, bundleRecorderForEnv
	t.Cleanup(func() { bundleLedgerFor, bundleRecorderForEnv = prevLedger, prevRecorder })
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{Bindings: hostedBindingsStub{}, Releases: hostedReleasesStub{}, Hosted: true}, nil
	}
	features := release.BundleDocFeatures()
	bundleRecorderForEnv = func(context.Context, string, string, envLedger) (bundleRecorder, error) {
		return hostedRecordStoreFor(&fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{"bundleDocumentFeatures": features}}}, "p"), nil
	}

	err := preflightPlacementBuild(t.Context(), prodBoundTo(""), buildOptions{env: "prod", push: true})
	if !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "delivery_policy.freeze") {
		t.Fatalf("publishing build = %v, want the freeze refusal", err)
	}
	if err := preflightPlacementBuild(t.Context(), prodBoundTo(""), buildOptions{env: "prod"}); err != nil {
		t.Errorf("refused a compile-only build: %v", err)
	}
	shape = frozenShape()
	features = append(release.BundleDocFeatures(), release.CapabilityEnforcesDeployFreeze)
	plane.features = features
	if err := preflightPlacementBuild(t.Context(), prodBoundTo(""), buildOptions{env: "prod", push: true}); err != nil {
		t.Errorf("refused a control plane that judges the freeze: %v", err)
	}
}

// A pipeline re-run as a rollback (`forge env build <env> --release <one the
// env ran>`) reaches the checks a build makes before a release is written.
// None of the ones that used to warn stops it.
func TestRerunningThePipelineOfAReleaseTheEnvRanIsNotStopped(t *testing.T) {
	plane := judgesNothing()
	gates := release.DefaultDeliveryPolicy()
	gates.RequiredGates = &release.ShapeRequiredGates{Mode: release.DeliveryEnforce, Names: []string{"e2e"}}
	shape := releaseShape("api", release.UnitApplierForge)
	shape.DeliveryPolicy = &gates
	withDeclarationPlane(t, plane, shape, commitOf("a"))
	projected := func(_ context.Context, _ io.Writer, env string) (envShapeDoc, error) {
		return envShapeDoc{Project: "acme", Env: env, Kind: string(shape.Kind), Shape: shape, entities: prodBoundTo("")}, nil
	}
	projectEnvShapeFn = projected
	prevLedger, prevRecorder, prevRender := bundleLedgerFor, bundleRecorderForEnv, renderKCLForDeclaration
	t.Cleanup(func() {
		bundleLedgerFor, bundleRecorderForEnv, renderKCLForDeclaration = prevLedger, prevRecorder, prevRender
	})
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{Bindings: ranHistory{version: "v1"}, Releases: hostedReleasesStub{}, Hosted: true}, nil
	}
	bundleRecorderForEnv = func(context.Context, string, string, envLedger) (bundleRecorder, error) {
		return hostedRecordStoreFor(&fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{"bundleDocumentFeatures": release.BundleDocFeatures()}}}, "p"), nil
	}
	renderKCLForDeclaration = func(context.Context, string, string) (*KCLEntities, error) { return prodBoundTo(""), nil }

	// The check before the push, and the declaration a cut records for an env
	// that has none yet, with and without --declare-at-build.
	steps := map[string]func(version string) error{
		"pre-push check": func(version string) error {
			return preflightPlacementBuild(t.Context(), prodBoundTo(""), buildOptions{env: "prod", release: version})
		},
		"first declaration": func(version string) error {
			return recordDeclarationBeforeBuild(t.Context(), buildOptions{env: "prod", release: version}, true, false)
		},
		"declare at build": func(version string) error {
			return recordDeclarationBeforeBuild(t.Context(), buildOptions{env: "prod", release: version, declareAtBuild: true}, true, false)
		},
	}
	for name, step := range steps {
		var err error
		out := captureStdout(t, func() { err = step("v1") })
		if err != nil || !strings.Contains(out, "v1 already ran in prod") || !strings.Contains(out, "required_gates") {
			t.Errorf("%s of a ran release = %v, want the warning\n%s", name, err, out)
		}
		if err := step("v2"); !errors.Is(err, release.ErrRefused) {
			t.Errorf("%s of a new release = %v, want the refusal", name, err)
		}
	}
	ran := bundleLedgerFor
	bundleLedgerFor = func(context.Context, string, string) (envLedger, error) {
		return envLedger{Bindings: unreadableHistory{}, Releases: hostedReleasesStub{}, Hosted: true}, nil
	}
	for name, step := range steps {
		var err error
		out := captureStdout(t, func() { err = step("v2") })
		if err != nil || !strings.Contains(out, "history could not be read") {
			t.Errorf("%s with no readable history = %v, want the warning\n%s", name, err, out)
		}
	}
	bundleLedgerFor = ran
	if n := plane.count(procEnsureEnv); n != 0 {
		t.Errorf("%d declaration(s) sent", n)
	}

	// Rendering the bundle, where well-known files are refused.
	refused := requireSnapshotResourceFeatures(t.Context(), &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{}}},
		[]release.SnapshotResource{linkedSnapshotResource()})
	projectEnvShapeFn = func(context.Context, io.Writer, string) (envShapeDoc, error) {
		return envShapeDoc{}, refused
	}
	write := func(version string) (bundleWriteOutcome, string, error) {
		var out strings.Builder
		got, err := writeEnvBundle(t.Context(), t.TempDir(), "prod", bundleBuildInputs{Release: version, Now: bundleTestNow, Pushed: true, errOut: &out})
		return got, out.String(), err
	}
	if got, out, err := write("v1"); err != nil || !got.Skipped || !strings.Contains(out, "v1 already ran in prod") {
		t.Errorf("rendering a ran release = %+v, %v, want a skipped bundle and the warning\n%s", got, err, out)
	}
	// Neither a release the env never ran nor a push that names none is a
	// rollback.
	for _, version := range []string{"v2", ""} {
		if _, _, err := write(version); !errors.Is(err, release.ErrRefused) {
			t.Errorf("rendering release %q = %v, want the refusal", version, err)
		}
	}

	// What the bundle itself is checked for failed such a build before, and
	// still does, before the push.
	projectEnvShapeFn = projected
	shape = frozenShape()
	if err := steps["pre-push check"]("v1"); !errors.Is(err, release.ErrRefused) || !strings.Contains(err.Error(), "delivery_policy.freeze") {
		t.Errorf("freeze on a ran release = %v, want the bundle's refusal", err)
	}
}

// The bundle write checks the checkout being deployed from, so a rollback from
// a checkout that declares the setting goes on whatever the release declares.
func TestReleaseBundleRefusalStopsANewReleaseOnly(t *testing.T) {
	refusal := (&release.BundleReader{Features: release.BundleDocFeatures()}).CheckDeliveryControls(frozenShape())
	prev := writeBundlesFn
	t.Cleanup(func() { writeBundlesFn = prev })
	written := error(refusal)
	writeBundlesFn = func(context.Context, string, []string, bundleBuildInputs) ([]bundleWriteOutcome, error) {
		return nil, written
	}
	_, store := hostedPromoteFixture(t, "v1")
	write := func(version string, bindings bindingStore) (string, error) {
		var out strings.Builder
		err := writeReleaseBundle(context.Background(), t.TempDir(), "prod", version,
			envLedger{Bindings: bindings, Releases: store, Hosted: true}, false, &out)
		return out.String(), err
	}

	if out, err := write("v2", store); !errors.Is(err, release.ErrRefused) {
		t.Fatalf("new release = %v, want the refusal\n%s", err, out)
	}
	for _, tc := range []struct {
		name, version, says string
		bindings            bindingStore
	}{
		{"rollback", "v1", "v1 already ran in prod", store},
		{"unreadable history", "v2", "history could not be read", unreadableHistory{}},
	} {
		out, err := write(tc.version, tc.bindings)
		if err != nil {
			t.Fatalf("%s = %v\n%s", tc.name, err, out)
		}
		for _, want := range []string{tc.says, "delivery_policy.freeze", "NOT enforced"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the warning does not say %q:\n%s", tc.name, want, out)
			}
		}
	}

	withUnreachablePlane(t)
	client, _, err := envDeclarationClient("prod", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, written = deploytarget.HostedBundleReader(t.Context(), client)
	if out, err := write("v2", store); err != nil || !strings.Contains(out, "could not be written") {
		t.Errorf("unreachable control plane = %v, want only the warning\n%s", err, out)
	}
}

// A missing capability met while a bundle is recorded is an answer, not a
// failure to deliver it.
func TestRecordingCapabilityRefusalsAreNotDeliveryFailures(t *testing.T) {
	snapshot := requireSnapshotCapabilities(t.Context(), &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{}}})
	wellKnown := requireSnapshotResourceFeatures(t.Context(), &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: map[string]any{}}},
		[]release.SnapshotResource{linkedSnapshotResource()})
	for name, err := range map[string]error{"snapshots": snapshot, "well-known files": wellKnown} {
		if !errors.Is(err, release.ErrRefused) || declarationUndeliverable(err) {
			t.Errorf("%s = %v, want a refusal", name, err)
		}
	}
}
