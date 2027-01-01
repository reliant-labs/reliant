package cli

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// Who records an env's declaration, and from what (promote_declaration.go):
// the promotion records the promoted release's, from its bundle of record; a
// release cut records only the first declaration of an env the control plane
// has never seen; --declare-at-build restores the old overwrite, deprecated.

// declarationPlane is a control plane that KEEPS what it is told, the way the
// real one does: an EnsureEnvironment carrying a shape stores it as the env's
// declaration (and sets declared_at), one without leaves it alone, and
// GetBundle answers the bundles a test recorded. That is what lets a test
// assert the declaration an env ends up with after a sequence of builds and
// promotions, not merely which calls were made.
type declarationPlane struct {
	mu       sync.Mutex
	envs     map[string]*planeEnv
	bundles  map[string]map[string]any // digest → DeployBundle
	clusters []map[string]any
	// features is GetCapabilities' list; nil answers as a control plane that
	// does not serve it.
	features []string
	// ensureErr is what EnsureEnvironment answers instead of storing.
	ensureErr error
	lookupErr error
	bundleErr error
	// onEnsure runs on every EnsureEnvironment, before it is answered.
	onEnsure func()
	calls    []string
	// ensures are the EnsureEnvironment request bodies, in order.
	ensures []map[string]any
}

type planeEnv struct {
	id   string
	spec map[string]any // the last ensure that carried a shape
}

func newDeclarationPlane() *declarationPlane {
	return &declarationPlane{envs: map[string]*planeEnv{}, bundles: map[string]map[string]any{}}
}

func (p *declarationPlane) Call(_ context.Context, proc string, req, out any) error {
	raw, _ := json.Marshal(req)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	p.mu.Lock()
	p.calls = append(p.calls, proc)
	onEnsure := p.onEnsure
	p.mu.Unlock()
	var reply any
	switch proc {
	case deploytarget.ProcDeployCapabilities:
		if p.features == nil {
			return &cloud.Error{HTTPStatus: 404, Code: "unimplemented", Message: "no such procedure " + proc}
		}
		reply = map[string]any{"bundleDocumentFeatures": p.features}
	case "controlplane.v1.DeployService/ListEnvironments":
		if p.lookupErr != nil {
			return p.lookupErr
		}
		p.mu.Lock()
		var rows []map[string]any
		for name, e := range p.envs {
			row := map[string]any{"id": e.id, "name": name, "project": "acme"}
			if e.spec != nil {
				row["declaredAt"] = "2026-11-30T00:00:00Z"
			}
			rows = append(rows, row)
		}
		p.mu.Unlock()
		reply = map[string]any{"environments": rows}
	case procEnsureEnv:
		if onEnsure != nil {
			onEnsure()
		}
		p.mu.Lock()
		p.ensures = append(p.ensures, body)
		p.mu.Unlock()
		if p.ensureErr != nil {
			return p.ensureErr
		}
		spec, _ := body["spec"].(map[string]any)
		name, _ := spec["name"].(string)
		p.mu.Lock()
		e, ok := p.envs[name]
		if !ok {
			e = &planeEnv{id: "env-" + name}
			p.envs[name] = e
		}
		if _, declares := spec["shape"]; declares {
			e.spec = spec
		}
		p.mu.Unlock()
		reply = map[string]any{"environment": map[string]any{"id": e.id, "name": name}, "created": !ok}
	case procGetBundle:
		if p.bundleErr != nil {
			return p.bundleErr
		}
		digest, _ := body["digest"].(string)
		p.mu.Lock()
		b, ok := p.bundles[digest]
		p.mu.Unlock()
		if !ok {
			return &cloud.Error{HTTPStatus: 404, Code: cloud.CodeNotFound, Message: "no such bundle"}
		}
		reply = map[string]any{"bundle": b}
	case procListClusters:
		reply = map[string]any{"clusters": p.clusters}
	default:
		return &cloud.Error{HTTPStatus: 404, Code: "unimplemented", Message: "no such procedure " + proc}
	}
	if out == nil {
		return nil
	}
	b, _ := json.Marshal(reply)
	return json.Unmarshal(b, out)
}

// recordBundle states a release's bundle of record for prod, as the control
// plane holds it, and returns its digest.
func (p *declarationPlane) recordBundle(t *testing.T, version string, shape release.Shape, prov release.Provenance) string {
	t.Helper()
	encoded, err := shape.Canonical().Encode()
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(encoded, &wire); err != nil {
		t.Fatal(err)
	}
	digest := sha("bundle-" + version)
	p.mu.Lock()
	// Recording a bundle ensures its env (with no declaration), as
	// RecordBundle does.
	if _, ok := p.envs["prod"]; !ok {
		p.envs["prod"] = &planeEnv{id: "env-prod"}
	}
	p.bundles[digest] = map[string]any{
		"id": "bundle-" + version, "digest": digest, "releaseVersion": version,
		"shape": wire, "provenance": deploytarget.ProvenanceWireFields(prov),
		"createdAt": "2026-11-30T00:00:00Z",
	}
	p.mu.Unlock()
	return digest
}

// declaredWith is what the plane holds for prod: the shape, the commit it was
// declared from, who applies it and the connected cluster it binds.
type declaredWith struct {
	workloads    []string
	commit       string
	hubConverged any
	bindings     []string
}

func (p *declarationPlane) declared(t *testing.T) (declaredWith, bool) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	e, ok := p.envs["prod"]
	if !ok || e.spec == nil {
		return declaredWith{}, false
	}
	raw, _ := json.Marshal(e.spec["shape"])
	var shape release.Shape
	if err := json.Unmarshal(raw, &shape); err != nil {
		t.Fatalf("stored shape: %v", err)
	}
	var out declaredWith
	for _, w := range shape.Workloads {
		out.workloads = append(out.workloads, w.Name)
	}
	by, _ := e.spec["declaredBy"].(map[string]any)
	out.commit, _ = by["commit"].(string)
	out.hubConverged = e.spec["hubConverged"]
	bindings, _ := e.spec["clusterBindings"].([]any)
	for _, b := range bindings {
		m, _ := b.(map[string]any)
		id, _ := m["clusterId"].(string)
		out.bindings = append(out.bindings, id)
	}
	return out, true
}

func (p *declarationPlane) count(proc string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.calls {
		if c == proc {
			n++
		}
	}
	return n
}

// withDeclarationPlane points every declaration at plane, and the checkout's
// projection at head: what `forge env shape` would print from this tree.
func withDeclarationPlane(t *testing.T, plane *declarationPlane, head release.Shape, headCommit string) {
	t.Helper()
	prevClient, prevProject := envDeclarationClient, projectEnvShapeFn
	envDeclarationClient = func(string, *KCLEntities) (cloudCaller, string, error) {
		return plane, "https://cp.example.test", nil
	}
	projectEnvShapeFn = func(_ context.Context, _ io.Writer, envName string) (envShapeDoc, error) {
		return envShapeDoc{Project: "acme", Env: envName, Kind: string(head.Kind), Shape: head,
			Provenance: release.Provenance{Commit: headCommit, ForgeVersion: "v9.9.9"}}, nil
	}
	t.Cleanup(func() { envDeclarationClient, projectEnvShapeFn = prevClient, prevProject })
	withProjectName(t, "acme")
}

// isolateRecordedBundles gives the test an empty set of the bundle digests
// this process recorded, and puts the previous set back after it: a digest a
// test notes for (env, release) must not reach a later test's promotion of
// the same names.
func isolateRecordedBundles(t *testing.T) {
	t.Helper()
	recordedBundleMu.Lock()
	previous := recordedBundleDigests
	recordedBundleDigests = map[string]string{}
	recordedBundleMu.Unlock()
	t.Cleanup(func() {
		recordedBundleMu.Lock()
		recordedBundleDigests = previous
		recordedBundleMu.Unlock()
	})
}

// noteBundleRecorded states that this process recorded (or reused) version's
// bundle for prod on the way to its promotion, as ensureHostedReleaseBundle
// does.
func noteBundleRecorded(t *testing.T, version, digest string) {
	t.Helper()
	noteRecordedBundles(version, []bundleWriteOutcome{{Env: "prod", Digest: digest, Recorded: true}})
	t.Cleanup(func() {
		recordedBundleMu.Lock()
		delete(recordedBundleDigests, "prod\x00"+version)
		recordedBundleMu.Unlock()
	})
}

// releaseShape is a release's declared shape: one cluster workload, and the
// hub or forge applying its one delivery unit.
func releaseShape(workload, applier string) release.Shape {
	return release.Shape{
		Kind:      release.EnvSelfManaged,
		Workloads: []release.ShapeWorkload{{Name: workload, Runtime: "cluster", Cluster: "gke-prod", Artifact: workload}},
		Clusters:  []string{"gke-prod"},
		Units:     []release.ShapeUnit{{Name: release.DefaultDeliveryUnit, Applier: applier}},
	}.Canonical()
}

// prodBoundTo is prod's render with its one cluster bound to a connected cluster.
func prodBoundTo(connected string) *KCLEntities {
	return &KCLEntities{
		ControlPlane: &ControlPlaneEntity{Type: "control_plane", Endpoint: "https://cp.example.test"},
		Workloads: []WorkloadEntity{{Name: "api", Runtime: RuntimeEntity{Type: RuntimeCluster,
			Cluster: &ClusterRuntime{Cluster: "gke-prod", ConnectedCluster: connected}}}},
	}
}

func commitOf(c string) string { return strings.Repeat(c, 40) }

// runReleaseCut runs `forge env build prod --release <v> --no-build <extra>`:
// the real command, so the assertion is about what a cut DOES, not what a
// helper would do if called. The cut itself fails afterwards (there is no
// project to cut from); the declaration step is before it.
func runReleaseCut(t *testing.T, version string, extra ...string) string {
	t.Helper()
	t.Chdir(t.TempDir())
	cmd := newEnvBuildCmd()
	cmd.SetArgs(append([]string{"prod", "--release", version, "--no-build"}, extra...))
	cmd.SetContext(context.Background())
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	return captureStdout(t, func() { _ = cmd.Execute() })
}

// TestOverlappingCutKeepsTheRunningReleasesDeclaration is the release train's
// case (control-plane#4298): release N's promotion declared prod; the cut of
// N+1, whose render declares a different shape, a different applier and a
// different cluster binding, runs while N is rolling out; the declaration is
// still N's. Then N+1's promotion records N+1's.
func TestOverlappingCutKeepsTheRunningReleasesDeclaration(t *testing.T) {
	plane := newDeclarationPlane()
	plane.clusters = []map[string]any{{"id": "cl-us", "name": "prod-us"}, {"id": "cl-eu", "name": "prod-eu"}}
	shapeN, shapeN1 := releaseShape("api", release.UnitApplierHub), releaseShape("api-v2", release.UnitApplierForge)
	// The checkout the cut and N+1's promotion run from is N+1's.
	withDeclarationPlane(t, plane, shapeN1, commitOf("b"))
	digestN := plane.recordBundle(t, "v1.0.0", shapeN, release.Provenance{Commit: commitOf("a"), ForgeVersion: "v9.9.9"})
	digestN1 := plane.recordBundle(t, "v1.1.0", shapeN1, release.Provenance{Commit: commitOf("b"), ForgeVersion: "v9.9.9"})

	// Release N is promoted from its own checkout: bound to prod-us.
	noteBundleRecorded(t, "v1.0.0", digestN)
	if _, err := declareForPromotion(context.Background(), "prod", "v1.0.0",
		envLedger{Hosted: true, Rendered: prodBoundTo("prod-us")}, nil); err != nil {
		t.Fatalf("promote N: %v", err)
	}
	wantN := declaredWith{workloads: []string{"api"}, commit: commitOf("a"), hubConverged: true, bindings: []string{"cl-us"}}
	if got, _ := plane.declared(t); !sameDeclaration(got, wantN) {
		t.Fatalf("after N's promotion prod is declared %+v, want N's %+v", got, wantN)
	}

	// The cut of N+1, from a checkout bound to prod-eu.
	withDeclaredEntities(t, prodBoundTo("prod-eu"))
	ensuresBefore := plane.count(procEnsureEnv)
	out := runReleaseCut(t, "v1.1.0")
	if n := plane.count(procEnsureEnv) - ensuresBefore; n != 0 {
		t.Errorf("the cut of N+1 made %d EnsureEnvironment call(s) on a declared env", n)
	}
	if got, _ := plane.declared(t); !sameDeclaration(got, wantN) {
		t.Fatalf("the cut of N+1 overwrote prod's declaration while N runs: %+v, want N's %+v", got, wantN)
	}
	if !strings.Contains(out, "declared on https://cp.example.test already") {
		t.Errorf("the cut must say it left the declaration alone and why:\n%s", out)
	}

	// N+1's promotion records N+1's: its shape, its applier, its binding.
	noteBundleRecorded(t, "v1.1.0", digestN1)
	if _, err := declareForPromotion(context.Background(), "prod", "v1.1.0",
		envLedger{Hosted: true, Rendered: prodBoundTo("prod-eu")}, nil); err != nil {
		t.Fatalf("promote N+1: %v", err)
	}
	wantN1 := declaredWith{workloads: []string{"api-v2"}, commit: commitOf("b"), hubConverged: false, bindings: []string{"cl-eu"}}
	if got, _ := plane.declared(t); !sameDeclaration(got, wantN1) {
		t.Fatalf("after N+1's promotion prod is declared %+v, want N+1's %+v", got, wantN1)
	}
}

func sameDeclaration(a, b declaredWith) bool {
	return strings.Join(a.workloads, ",") == strings.Join(b.workloads, ",") && a.commit == b.commit &&
		a.hubConverged == b.hubConverged && strings.Join(a.bindings, ",") == strings.Join(b.bindings, ",")
}

// TestFirstCutDeclaresANeverDeclaredEnv: an env the control plane has never
// seen is declared by its first cut, so it reads "declared, not built yet"
// before anything is promoted to it.
func TestFirstCutDeclaresANeverDeclaredEnv(t *testing.T) {
	plane := newDeclarationPlane()
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("c"))
	withDeclaredEntities(t, prodBoundTo(""))

	runReleaseCut(t, "v1.0.0")
	got, ok := plane.declared(t)
	if !ok {
		t.Fatal("the first cut of a never-declared env recorded no declaration")
	}
	if got.commit != commitOf("c") || strings.Join(got.workloads, ",") != "api" {
		t.Errorf("the first cut declared %+v, want this checkout's render", got)
	}
}

// TestDeclareAtBuildRestoresTheCutsOverwrite: the deprecated opt-in (flag or
// environment variable) makes a cut overwrite an existing declaration, as
// every cut did, and says it is deprecated and what replaces it.
func TestDeclareAtBuildRestoresTheCutsOverwrite(t *testing.T) {
	for _, tc := range []struct {
		name string
		flag []string
		env  string
	}{
		{"flag", []string{"--declare-at-build"}, ""},
		{"environment", nil, "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(declareAtBuildEnv, tc.env)
			plane := newDeclarationPlane()
			withDeclarationPlane(t, plane, releaseShape("api-v2", release.UnitApplierForge), commitOf("b"))
			digest := plane.recordBundle(t, "v1.0.0", releaseShape("api", release.UnitApplierForge), release.Provenance{Commit: commitOf("a")})
			noteBundleRecorded(t, "v1.0.0", digest)
			if _, err := declareForPromotion(context.Background(), "prod", "v1.0.0", envLedger{Hosted: true, Rendered: prodBoundTo("")}, nil); err != nil {
				t.Fatal(err)
			}
			withDeclaredEntities(t, prodBoundTo(""))

			out := runReleaseCut(t, "v1.1.0", tc.flag...)
			if got, _ := plane.declared(t); got.commit != commitOf("b") {
				t.Errorf("--declare-at-build must overwrite the declaration with the cut's render; prod is declared from %s", got.commit)
			}
			for _, want := range []string{"deprecated", "env deploy prod <release>"} {
				if !strings.Contains(out, want) {
					t.Errorf("the opt-in must say %q:\n%s", want, out)
				}
			}
		})
	}
}

// TestPromotionDeclaresTheReleasesBundleNotTheCheckout: the declaration a
// promotion records is the release's — its bundle of record's shape and
// provenance — even when the checkout it runs from renders something else.
// A release with no bundle to read falls back to the promotion's render.
func TestPromotionDeclaresTheReleasesBundleNotTheCheckout(t *testing.T) {
	plane := newDeclarationPlane()
	withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
	digest := plane.recordBundle(t, "v1.0.0", releaseShape("api", release.UnitApplierHub), release.Provenance{Commit: commitOf("a")})
	noteBundleRecorded(t, "v1.0.0", digest)

	ctx, err := declareForPromotion(context.Background(), "prod", "v1.0.0", envLedger{Hosted: true, Rendered: prodBoundTo("")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := plane.declared(t); got.commit != commitOf("a") || strings.Join(got.workloads, ",") != "api" || got.hubConverged != true {
		t.Fatalf("the promotion declared %+v, want release v1.0.0's bundle (commit a, workload api, hub-converged)", got)
	}
	// The deploy's own hosted ensure carries the same declaration.
	shape, by := deployDeclarationFor(ctx, "prod", deployOptions{})
	if shape == nil || by == nil || by.Commit != commitOf("a") {
		t.Errorf("the hosted publish after the promotion re-projected the checkout: declaredBy %+v", by)
	}

	// A sealed snapshot's record is used as given.
	sealed := release.BundleRecord{Digest: sha("sealed"), Shape: releaseShape("sealed-api", release.UnitApplierForge), Provenance: release.Provenance{Commit: commitOf("d")}}
	if _, err := declareForPromotion(context.Background(), "prod", "v2.0.0", envLedger{Hosted: true, Rendered: prodBoundTo("")}, &sealed); err != nil {
		t.Fatal(err)
	}
	if got, _ := plane.declared(t); got.commit != commitOf("d") {
		t.Errorf("a snapshot promotion declared %+v, want its sealed bundle's", got)
	}

	// No bundle recorded for the release: the promotion's render of it.
	if _, err := declareForPromotion(context.Background(), "prod", "v3.0.0", envLedger{Hosted: true, Rendered: prodBoundTo("")}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := plane.declared(t); got.commit != commitOf("f") {
		t.Errorf("with no bundle the promotion declared %+v, want this checkout's render", got)
	}
}

func TestPromotionKeepsDeclarationWhenEnsureIsUndeliverable(t *testing.T) {
	plane := newDeclarationPlane()
	plane.ensureErr = &cloud.Error{HTTPStatus: 503, Code: cloud.CodeUnavailable, Message: "down"}
	withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
	digest := plane.recordBundle(t, "v1.0.0", releaseShape("api", release.UnitApplierHub), release.Provenance{Commit: commitOf("a")})
	noteBundleRecorded(t, "v1.0.0", digest)

	ctx, err := declareForPromotion(context.Background(), "prod", "v1.0.0", envLedger{Hosted: true, Rendered: prodBoundTo("")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	shape, by := deployDeclarationFor(ctx, "prod", deployOptions{})
	if shape == nil || by == nil || by.Commit != commitOf("a") || len(shape.Workloads) != 1 || shape.Workloads[0].Name != "api" {
		t.Fatalf("hosted publish lost the bundle declaration after an undeliverable ensure: shape %+v, provenance %+v", shape, by)
	}
}

func TestPromotionBundleReadFailuresDoNotDeclareCheckout(t *testing.T) {
	unavailable := &cloud.Error{HTTPStatus: 503, Code: cloud.CodeUnavailable, Message: "down"}
	for _, tc := range []struct {
		name      string
		lookupErr error
		bundleErr error
		missing   bool
		fallback  bool
	}{
		{name: "lookup unavailable", lookupErr: unavailable},
		{name: "lookup not found", missing: true},
		{name: "bundle unavailable", bundleErr: unavailable},
		{name: "recorded bundle not found", bundleErr: &cloud.Error{HTTPStatus: 404, Code: cloud.CodeNotFound, Message: "missing"}},
		{name: "older server", bundleErr: &cloud.Error{HTTPStatus: 501, Code: cloud.CodeUnimplemented, Message: "old server"}, fallback: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plane := newDeclarationPlane()
			withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
			digest := plane.recordBundle(t, "v1.0.0", releaseShape("api", release.UnitApplierHub), release.Provenance{Commit: commitOf("a")})
			noteBundleRecorded(t, "v1.0.0", digest)
			plane.lookupErr, plane.bundleErr = tc.lookupErr, tc.bundleErr
			if tc.missing {
				delete(plane.envs, "prod")
			}
			_, err := declareForPromotion(context.Background(), "prod", "v1.0.0", envLedger{Hosted: true, Rendered: prodBoundTo("")}, nil)
			if tc.fallback {
				if err != nil {
					t.Fatal(err)
				}
				if got, ok := plane.declared(t); !ok || got.commit != commitOf("f") {
					t.Fatalf("older server fallback declaration = %+v, present %v", got, ok)
				}
			} else {
				if err == nil {
					t.Fatal("recorded bundle read failure did not stop promotion")
				}
				if n := plane.count(procEnsureEnv); n != 0 {
					t.Fatalf("bundle read failure made %d declaration writes", n)
				}
			}
		})
	}
}

// TestPromotionDeclaresNothingForALedgerWithoutAControlPlane: a file-ledger
// env, a LOCAL env and an offline ledger record nothing, and fail at nothing.
func TestPromotionDeclaresNothingForALedgerWithoutAControlPlane(t *testing.T) {
	plane := newDeclarationPlane()
	withDeclarationPlane(t, plane, releaseShape("api", release.UnitApplierForge), commitOf("a"))
	local := &KCLEntities{ControlPlane: &ControlPlaneEntity{Type: "control_plane", Endpoint: "https://cp.example.test"}}
	for name, l := range map[string]envLedger{
		"file ledger": {Rendered: prodBoundTo("")},
		"local env":   {Hosted: true, Rendered: local},
		"offline":     {Hosted: true, Rendered: prodBoundTo(""), Offline: &offlineBindings{}},
		"no render":   {Hosted: true},
	} {
		if _, err := declareForPromotion(context.Background(), "prod", "v1.0.0", l, nil); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := len(plane.calls); n != 0 {
		t.Errorf("a promotion whose ledger is no control plane made %d control-plane call(s): %v", n, plane.calls)
	}
}

// TestHostedPromotionDeclaresBeforeItWritesAndARefusalWritesNothing drives
// the real promotion: the declaration reaches the control plane BEFORE the
// promotion is written (the control plane judges the promotion against it),
// a refused declaration stops the deploy with nothing promoted, and an
// undeliverable one warns while the promotion goes on.
func TestHostedPromotionDeclaresBeforeItWritesAndARefusalWritesNothing(t *testing.T) {
	cases := []struct {
		name        string
		ensureErr   error
		wantErr     bool
		wantPromote bool
	}{
		{"recorded", nil, false, true},
		{"refused", &cloud.Error{HTTPStatus: 400, Code: cloud.CodeInvalidArgument, Message: "declared shape: unknown identity key"}, true, false},
		{"undeliverable", &cloud.Error{HTTPStatus: 503, Code: cloud.CodeUnavailable, Message: "down"}, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			deploy, store := hostedPromoteFixture(t, "v1")
			plane := newDeclarationPlane()
			plane.ensureErr = tc.ensureErr
			withDeclarationPlane(t, plane, releaseShape("head-only", release.UnitApplierForge), commitOf("f"))
			digest := plane.recordBundle(t, "v2", releaseShape("api", release.UnitApplierForge), release.Provenance{Commit: commitOf("a")})
			noteBundleRecorded(t, "v2", digest)
			promotesAtDeclare := -1
			plane.onEnsure = func() { promotesAtDeclare = deploy.callCount(procPromote) }
			promotesBefore := deploy.callCount(procPromote)

			out, err := runHostedPromote(t, store, "v2", promoteOptions{
				Ledger: envLedger{Bindings: store, Releases: store, Hosted: true, Rendered: prodBoundTo("")},
			})
			if (err != nil) != tc.wantErr {
				t.Fatalf("promote err = %v, want error: %v\n%s", err, tc.wantErr, out)
			}
			if promotesAtDeclare != promotesBefore {
				t.Errorf("the declaration reached the control plane after %d promotion(s), want before the write (%d)", promotesAtDeclare, promotesBefore)
			}
			if promoted := deploy.callCount(procPromote) > promotesBefore; promoted != tc.wantPromote {
				t.Errorf("promotion written = %v, want %v", promoted, tc.wantPromote)
			}
			switch tc.name {
			case "recorded":
				if got, _ := plane.declared(t); got.commit != commitOf("a") {
					t.Errorf("prod is declared %+v, want release v2's bundle", got)
				}
			case "refused":
				if !strings.Contains(err.Error(), "NOTHING WAS RECORDED") {
					t.Errorf("a refused declaration must say nothing was promoted: %v", err)
				}
			case "undeliverable":
				if !strings.Contains(out, "declaration was not recorded") {
					t.Errorf("an undeliverable declaration must warn:\n%s", out)
				}
			}
		})
	}
}

// TestPromotedUnitSplitFallsBackToTheRender: a shape that records no units
// (no split, or a bundle sealed before units were recorded) is answered by the
// promotion's render, so an inferred hub-converged env is not declared
// forge-applied by an old bundle.
func TestPromotedUnitSplitFallsBackToTheRender(t *testing.T) {
	split, err := promotedUnitSplit(release.Shape{Kind: release.EnvSelfManaged}, prodBoundTo("prod-us"))
	if err != nil {
		t.Fatal(err)
	}
	if !split.AllHub() {
		t.Errorf("a shape with no units must take the render's split (inferred: the hub converges it), got %s", split.Describe())
	}
	split, err = promotedUnitSplit(releaseShape("api", release.UnitApplierForge), prodBoundTo("prod-us"))
	if err != nil {
		t.Fatal(err)
	}
	if split.AnyHub() {
		t.Errorf("a shape that records its units is the release's answer, got %s", split.Describe())
	}
}
