package cli

// A BUNDLE THAT CARRIES ITS SNAPSHOT BY LAYER REFERENCE, ON THE WIRE
// (pkg/release snapshot_layer_ref.go; the control-plane contract):
//
//   - RecordBundle sends the snapshot layer as `snapshotLayer`, beside
//     `manifestsLayer`, after hydrating the snapshot itself;
//   - a control plane answers for such a bundle with `layeredSnapshot` (the
//     packed snapshot) and `layeredSnapshotDigest`, leaving `snapshot` and
//     `snapshotDigest` empty; forge reads them as a packed snapshot
//     (SnapshotLayered) and proves preservation by rebuilding it from the
//     manifests layer it holds;
//   - a promotion of such a bundle is a composition base.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/pkg/release"
)

func layerTestDigest(c string) string { return "sha256:" + strings.Repeat(c, 64) }

// layeredBundleFixture builds a v2 bundle whose snapshot cannot ride inline:
// two consumers, plus dashboards whose bytes would push an inline config past
// bundle.MaxManifestBytes.
func layeredBundleFixture(t *testing.T) bundle.Bundle {
	t.Helper()
	in := bundle.BuildInput{
		Project: "shop", Env: "prod", Release: "v1",
		Provenance: release.Provenance{Repo: "github.com/acme/shop", Commit: strings.Repeat("a", 40), ForgeVersion: "test"},
		Shape:      bundle.ShapeInput{Kind: release.EnvPersistent, Clusters: []string{"cluster"}},
		CreatedAt:  time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	src := release.Source{Repo: "github.com/acme/shop", Ref: "main", Commit: strings.Repeat("a", 40)}
	a := release.SnapshotArtifact{Kind: release.KindOCI, Location: "registry.test/shop", Content: layerTestDigest("a"),
		Platforms: []string{"linux/amd64"}, Origin: release.ArtifactOrigin{Release: "v1", Source: &src}}
	id, err := release.ArtifactIdentity(a)
	if err != nil {
		t.Fatal(err)
	}
	decl := release.Snapshot{Schema: release.SnapshotSchema, Project: in.Project, Environment: in.Env, Source: src,
		PolicyDigest: layerTestDigest("b"), Artifacts: map[release.ArtifactID]release.SnapshotArtifact{id: a}}
	for _, name := range []string{"api", "worker"} {
		key := release.ConsumerKey{Cluster: "cluster", Workload: name}
		decl.Consumers = append(decl.Consumers, release.Consumer{DependenciesDeclared: true, Key: key, Slots: []string{"container:" + name}})
		decl.Selected = append(decl.Selected, key)
		decl.Closure = append(decl.Closure, key)
		decl.Bindings = append(decl.Bindings, release.ConsumerBinding{Consumer: key, Slot: "container:" + name, Artifact: id})
		decl.Decisions = append(decl.Decisions, release.CompositionDecision{Consumer: key, Action: "build", Reason: "bootstrap"})
		in.Shape.Manifests += "# cluster: cluster\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: " + name +
			"\n  namespace: shop\n  annotations:\n    forge.dev/release-owners: '[\"" + name + "\"]'\nspec:\n  template:\n    spec:\n" +
			"      containers:\n        - name: " + name + "\n          image: registry.test/shop@" + layerTestDigest("a") + "\n---\n"
	}
	for _, name := range []string{"big-a", "big-b"} {
		dashboard := fmt.Sprintf(`{"id":%q,"pad":%q}`, name, strings.Repeat("x", int(bundle.MaxManifestBytes)*3/5))
		in.Observability = append(in.Observability, bundle.ObservabilityFile{Path: release.BundleDashboardsPath + "/" + name + ".json", Data: []byte(dashboard)})
	}
	s, err := bundle.SnapshotInventory(context.Background(), in, decl)
	if err != nil {
		t.Fatal(err)
	}
	in.Snapshot = &s
	built, err := bundle.Build(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := built.Layer(release.BundleSnapshotLayer); !ok {
		t.Fatal("fixture: the bundle did not carry its snapshot by layer reference")
	}
	return built
}

// snapshotCapabilities is GetCapabilities from a control plane that seals.
var snapshotCapabilities = map[string]any{
	"snapshotSchemaVersions": []string{release.SnapshotSchema},
	"immutableSnapshotSeals": true,
	"frozenPromotionBundles": true,
}

// layeredBundleReply is the control plane's answer for a layered bundle:
// the packed snapshot under the layered fields, the legacy ones empty.
func layeredBundleReply(b bundle.Bundle, packed release.Snapshot) map[string]any {
	return map[string]any{
		"bundle": map[string]any{
			"id": "bnd_1", "environmentId": "env_prod", "releaseVersion": "v1",
			"digest": b.Digest, "reference": "ghcr.io/acme/shop/bundle.v1/prod@" + b.Digest,
			"createdAt":             "2026-12-01T00:00:00Z",
			"layeredSnapshot":       packed,
			"layeredSnapshotDigest": b.Doc.SnapshotDigest,
		},
		"created": true,
	}
}

func recordLayered(t *testing.T, f *fakeDSOTCaller, b bundle.Bundle, layers ...[]byte) (release.BundleRecord, error) {
	t.Helper()
	rec, _, err := hostedBundleClient{client: f}.RecordBundle(context.Background(), "prod", "env_prod",
		"ghcr.io/acme/shop/bundle.v1/prod", b.Manifest, b.ConfigBlob(), release.Run{}, layers...)
	return rec, err
}

func TestRecordBundleSendsTheSnapshotLayerAndReadsTheLayeredAnswer(t *testing.T) {
	t.Parallel()
	built := layeredBundleFixture(t)
	manifests, _ := built.Layer(release.BundleManifestsLayer)
	snapshotLayer, _ := built.Layer(release.BundleSnapshotLayer)
	f := &fakeDSOTCaller{replies: map[string]any{
		procDeployCapabilities: snapshotCapabilities,
		procRecordBundle:       layeredBundleReply(built, release.PackedSnapshot(*built.Doc.Snapshot)),
	}}
	rec, err := recordLayered(t, f, built, manifests, snapshotLayer)
	if err != nil {
		t.Fatal(err)
	}
	body := f.body(t, procRecordBundle)
	wantFields(t, body, map[string]any{
		"environmentId":  "env_prod",
		"config":         base64.StdEncoding.EncodeToString(built.ConfigBlob()),
		"manifestsLayer": base64.StdEncoding.EncodeToString(manifests),
		// RecordDeployBundleRequest.snapshot_layer (tag 8), proto3 JSON.
		"snapshotLayer": base64.StdEncoding.EncodeToString(snapshotLayer),
	})
	if !rec.SnapshotLayered || rec.Snapshot == nil || rec.SnapshotDigest != built.Doc.SnapshotDigest {
		t.Fatalf("record = layered %v, snapshot %v, digest %s; want the packed snapshot under the sealed digest",
			rec.SnapshotLayered, rec.Snapshot != nil, rec.SnapshotDigest)
	}
	if err := release.ValidatePackedSnapshot(*rec.Snapshot); err != nil {
		t.Fatalf("the record's snapshot is not packed: %v", err)
	}
}

func TestRecordBundleRefusesALayeredSealTheServerDidNotPreserve(t *testing.T) {
	t.Parallel()
	built := layeredBundleFixture(t)
	manifests, _ := built.Layer(release.BundleManifestsLayer)
	snapshotLayer, _ := built.Layer(release.BundleSnapshotLayer)
	other := release.PackedSnapshot(*built.Doc.Snapshot)
	other.Resources = append([]release.SnapshotResource(nil), other.Resources...)
	other.Resources[0].Digest = layerTestDigest("e")
	legacyOnly := layeredBundleReply(built, release.PackedSnapshot(*built.Doc.Snapshot))
	b := legacyOnly["bundle"].(map[string]any)
	delete(b, "layeredSnapshot")
	delete(b, "layeredSnapshotDigest")
	for name, reply := range map[string]any{
		"another packed snapshot under the sealed digest": layeredBundleReply(built, other),
		"no snapshot at all (a server that dropped it)":   legacyOnly,
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDSOTCaller{replies: map[string]any{procDeployCapabilities: snapshotCapabilities, procRecordBundle: reply}}
			if _, err := recordLayered(t, f, built, manifests, snapshotLayer); err == nil || !strings.Contains(err.Error(), "did not preserve") {
				t.Fatalf("want the preservation refusal, got %v", err)
			}
		})
	}
}

// What the control plane would refuse is never sent.
func TestRecordBundleRefusesALayeredSealItCannotHydrate(t *testing.T) {
	t.Parallel()
	built := layeredBundleFixture(t)
	manifests, _ := built.Layer(release.BundleManifestsLayer)
	snapshotLayer, _ := built.Layer(release.BundleSnapshotLayer)
	tampered := append([]byte(nil), snapshotLayer...)
	tampered[len(tampered)/2] ^= 0xff
	for name, layers := range map[string][][]byte{
		"no snapshot layer":        {manifests},
		"a tampered layer":         {manifests, tampered},
		"no manifests layer":       {nil, snapshotLayer},
		"layers in the wrong slot": {snapshotLayer, manifests},
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeDSOTCaller{}
			if _, err := recordLayered(t, f, built, layers...); err == nil {
				t.Fatal("RecordBundle sent a layered seal it could not hydrate")
			}
			if len(f.calls) != 0 {
				t.Fatalf("nothing should have been sent; calls = %+v", f.calls)
			}
		})
	}
	// A snapshot layer for a bundle whose document names none is refused too.
	f := &fakeDSOTCaller{}
	if _, _, err := (hostedBundleClient{client: f}).RecordBundle(context.Background(), "prod", "env_prod", "r",
		[]byte(`{"schemaVersion":2}`), []byte(`{"schema":"forge.dev/bundle/v1"}`), release.Run{}, nil, snapshotLayer); err == nil || len(f.calls) != 0 {
		t.Fatalf("a stray snapshot layer was sent: err=%v calls=%+v", err, f.calls)
	}
}

// The response fields, read from proto3 JSON exactly as the control plane
// writes them: a bundle and a promotion answering in the layered form.
func TestLayeredSnapshotWireFields(t *testing.T) {
	t.Parallel()
	built := layeredBundleFixture(t)
	packed := release.PackedSnapshot(*built.Doc.Snapshot)
	packedJSON, err := json.Marshal(packed)
	if err != nil {
		t.Fatal(err)
	}
	digest := built.Doc.SnapshotDigest
	var w wireBundle
	if err := json.Unmarshal([]byte(`{"id":"bnd_1","digest":"`+built.Digest+`","createdAt":"2026-12-01T00:00:00Z",`+
		`"layeredSnapshot":`+string(packedJSON)+`,"layeredSnapshotDigest":"`+digest+`"}`), &w); err != nil {
		t.Fatal(err)
	}
	rec, err := bundleFromWire("prod", w)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.SnapshotLayered || rec.SnapshotDigest != digest || rec.Snapshot == nil {
		t.Fatalf("bundle = layered %v digest %s", rec.SnapshotLayered, rec.SnapshotDigest)
	}

	both := w
	both.Snapshot, both.SnapshotDigest = built.Doc.Snapshot, digest
	unpaired := w
	unpaired.LayeredSnapshot = nil
	packedAsWhole := wireBundle{ID: "bnd_1", Snapshot: &packed, SnapshotDigest: digest}
	wholeAsPacked := w
	wholeAsPacked.LayeredSnapshot = built.Doc.Snapshot
	foreign := w
	foreignEnv := packed
	foreignEnv.Environment = "staging"
	foreign.LayeredSnapshot = &foreignEnv
	for name, bad := range map[string]wireBundle{
		"both forms":                            both,
		"a layered digest with no snapshot":     unpaired,
		"a packed snapshot in the legacy field": packedAsWhole,
		"a whole snapshot in the layered field": wholeAsPacked,
		"another environment's snapshot":        foreign,
	} {
		if _, err := bundleFromWire("prod", bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	var wp wirePromotion
	if err := json.Unmarshal([]byte(`{"id":"prm_1","environmentId":"env_prod","releaseId":"rel_1","releaseVersion":"v1",`+
		`"kind":"DEPLOY_PROMOTION_KIND_PROMOTE","bundleId":"bnd_1","bundleDigest":"`+built.Digest+`",`+
		`"layeredSnapshot":`+string(packedJSON)+`,"layeredSnapshotDigest":"`+digest+`","createdAt":"2026-12-01T00:00:00Z"}`), &wp); err != nil {
		t.Fatal(err)
	}
	p, err := (&hostedStore{}).promotionFromWire("prod", wp)
	if err != nil {
		t.Fatal(err)
	}
	if !p.SnapshotLayered || p.SnapshotDigest != digest || p.Snapshot == nil {
		t.Fatalf("promotion = layered %v digest %s", p.SnapshotLayered, p.SnapshotDigest)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("a layered promotion read off the wire must validate: %v", err)
	}

	// It is a composition base: captured by its structure, its bytes
	// fetched from the bundle afterwards (verifyCompositionBase).
	got, err := captureCompositionBase(context.Background(), envLedger{Bindings: currentBindingStub{p}}, "prod", "current", false)
	if err != nil || got == nil || got.ID != p.ID {
		t.Fatalf("captureCompositionBase(layered promotion) = %v, %v", got, err)
	}
	p.SnapshotLayered = false
	if _, err := captureCompositionBase(context.Background(), envLedger{Bindings: currentBindingStub{p}}, "prod", "current", false); err == nil {
		t.Fatal("a packed snapshot was captured as a whole one")
	}
}
