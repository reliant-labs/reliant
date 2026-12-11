package release

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// assetSiteSnapshot is the hosted site snapshot with one observability asset
// in its layer, so hydration has both halves to rebuild.
func assetSiteSnapshot(t *testing.T) (Snapshot, []byte) {
	t.Helper()
	s, _ := hostedSiteSnapshot(t)
	asset := `{"id":"overview"}`
	s.Assets = []SnapshotAsset{{Path: BundleDashboardsPath + "/overview.json", Data: []byte(asset), Digest: SpecDigest([]byte(asset))}}
	layer := buildLayer(t,
		layerEntry{Name: "manifests/hosted/000-staticsite-web.yaml", Body: string(s.Resources[0].Spec)},
		layerEntry{Name: BundleDashboardsPath + "/overview.json", Body: asset},
	)
	if err := ValidateSnapshotLayer(s, layer); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	return s, layer
}

func TestSnapshotLayerRoundTripsTheLogicalSnapshot(t *testing.T) {
	s, manifests := assetSiteSnapshot(t)
	want, err := s.Digest()
	if err != nil {
		t.Fatal(err)
	}
	layer, err := EncodeSnapshotLayer(s)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := EncodeSnapshotLayer(s)
	if !bytes.Equal(layer, again) {
		t.Fatal("one snapshot encoded twice produced two layers; the bundle digest would not be a function of its input")
	}
	if bytes.Contains(layer, s.Resources[0].Spec) {
		t.Fatal("the snapshot layer carries resource bytes the manifests layer already holds")
	}
	packed, err := DecodeSnapshotLayer(layer)
	if err != nil {
		t.Fatal(err)
	}
	hydrated, err := HydrateSnapshot(packed, manifests)
	if err != nil {
		t.Fatal(err)
	}
	got, err := hydrated.Digest()
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("hydrated digest %s, sealed %s", got, want)
	}
	if !reflect.DeepEqual(hydrated, s) {
		t.Fatal("hydration did not rebuild the snapshot that was packed")
	}
}

func TestSnapshotLayerHydrationFailsClosed(t *testing.T) {
	s, manifests := assetSiteSnapshot(t)
	layer, err := EncodeSnapshotLayer(s)
	if err != nil {
		t.Fatal(err)
	}
	packed, err := DecodeSnapshotLayer(layer)
	if err != nil {
		t.Fatal(err)
	}
	spec := string(s.Resources[0].Spec)
	asset := string(s.Assets[0].Data)
	for name, layer := range map[string][]byte{
		"resource bytes changed": buildLayer(t,
			layerEntry{Name: "manifests/hosted/000-staticsite-web.yaml", Body: spec + "# tampered\n"},
			layerEntry{Name: BundleDashboardsPath + "/overview.json", Body: asset}),
		"resource moved order": buildLayer(t,
			layerEntry{Name: "manifests/hosted/001-staticsite-web.yaml", Body: spec},
			layerEntry{Name: BundleDashboardsPath + "/overview.json", Body: asset}),
		"asset bytes changed": buildLayer(t,
			layerEntry{Name: "manifests/hosted/000-staticsite-web.yaml", Body: spec},
			layerEntry{Name: BundleDashboardsPath + "/overview.json", Body: `{"id":"other"}`}),
		"asset missing": buildLayer(t,
			layerEntry{Name: "manifests/hosted/000-staticsite-web.yaml", Body: spec}),
		"extra resource": buildLayer(t,
			layerEntry{Name: "manifests/hosted/000-staticsite-web.yaml", Body: spec},
			layerEntry{Name: "manifests/hosted/001-configmap-x.yaml", Body: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n"},
			layerEntry{Name: BundleDashboardsPath + "/overview.json", Body: asset}),
	} {
		if _, err := HydrateSnapshot(packed, layer); err == nil {
			t.Errorf("%s: hydration accepted a manifests layer that disagrees with the snapshot", name)
		}
	}
	if _, err := HydrateSnapshot(packed, manifests); err != nil {
		t.Fatalf("the untampered layer must hydrate: %v", err)
	}
}

func TestSnapshotLayerDecodeIsStrict(t *testing.T) {
	s, _ := assetSiteSnapshot(t)
	gzipJSON := func(v any) []byte {
		raw, _ := json.Marshal(v)
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write(raw)
		_ = gz.Close()
		return buf.Bytes()
	}
	unpacked := gzipJSON(s) // bytes present: not a packed snapshot
	if _, err := DecodeSnapshotLayer(unpacked); err == nil {
		t.Error("a snapshot layer carrying resource bytes was accepted")
	}
	var fields map[string]any
	raw, _ := json.Marshal(PackedSnapshot(s))
	_ = json.Unmarshal(raw, &fields)
	fields["surprise"] = true
	if _, err := DecodeSnapshotLayer(gzipJSON(fields)); err == nil {
		t.Error("a snapshot layer with an unknown field was accepted")
	}
	if _, err := DecodeSnapshotLayer([]byte("not gzip")); err == nil {
		t.Error("a snapshot layer that is not gzip was accepted")
	}
}

func TestLayeredBundleDocWireForm(t *testing.T) {
	s, manifests := assetSiteSnapshot(t)
	s.Declaration = &Shape{Kind: EnvPersistent}
	digest, err := s.Digest()
	if err != nil {
		t.Fatal(err)
	}
	shape, err := ProjectSnapshotShape(s)
	if err != nil {
		t.Fatal(err)
	}
	configDigest, err := ConfigDigest(shape)
	if err != nil {
		t.Fatal(err)
	}
	clusters, trees, err := SnapshotDelivery(s)
	if err != nil {
		t.Fatal(err)
	}
	inline := BundleDoc{Schema: SnapshotBundleSchema, Project: "app", Env: "prod", Release: "v1", Snapshot: &s, SnapshotDigest: digest,
		Shape: shape, ConfigDigest: configDigest, ClusterPaths: clusters, Trees: trees,
		Provenance: Provenance{Repo: "github.com/acme/app", Commit: strings.Repeat("a", 40), ForgeVersion: "test"}}
	inline.CreatedAt = inline.CreatedAt.AddDate(2026, 0, 0)
	if err := inline.Validate(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	layered, snapshotLayer, err := inline.WithSnapshotLayer()
	if err != nil {
		t.Fatal(err)
	}
	if layered.Snapshot != nil || layered.SnapshotLayer == nil || layered.SnapshotDigest != digest {
		t.Fatalf("layered form = snapshot %v, layer %v, digest %s", layered.Snapshot != nil, layered.SnapshotLayer, layered.SnapshotDigest)
	}
	config, err := json.Marshal(layered)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeBundleDoc(config)
	if err != nil {
		t.Fatalf("the layered config must decode: %v", err)
	}
	hydrated, err := decoded.HydrateSnapshot(snapshotLayer, manifests)
	if err != nil {
		t.Fatalf("the layered config must hydrate: %v", err)
	}
	if hydrated.Snapshot == nil || !reflect.DeepEqual(*hydrated.Snapshot, s) {
		t.Fatal("hydrating the layered document did not rebuild the sealed snapshot")
	}

	// Both forms at once is never a config blob.
	both, _ := json.Marshal(hydrated)
	if _, err := DecodeBundleDoc(both); err == nil {
		t.Error("a config carrying its snapshot inline and by layer was decoded")
	}
	// A layer that is not the one the config names is refused.
	other := append([]byte(nil), snapshotLayer...)
	other[len(other)-1] ^= 0xff
	if _, err := decoded.HydrateSnapshot(other, manifests); err == nil {
		t.Error("a snapshot layer whose digest differs from the config's reference was accepted")
	}
	// A config whose snapshot digest names a different snapshot is refused
	// at hydration, after every byte matched.
	lying := decoded
	lying.SnapshotDigest = SpecDigest([]byte("another snapshot"))
	if _, err := lying.HydrateSnapshot(snapshotLayer, manifests); err == nil {
		t.Error("a layered config naming another snapshot's digest hydrated")
	}
	// The reference is checked on decode: a v1 document cannot carry one.
	v1 := layered
	v1.Schema = BundleSchema
	v1.SnapshotDigest = ""
	if err := v1.Validate(); err == nil {
		t.Error("a v1 document carrying a snapshot layer validated")
	}
}

// A ledger answers for a layered bundle with the packed snapshot: checked by
// its structure beside a canonical digest, never by a digest of its own.
func TestCheckFrozenSnapshotTakesEachFormByItsOwnRule(t *testing.T) {
	s, _ := assetSiteSnapshot(t)
	digest, err := s.Digest()
	if err != nil {
		t.Fatal(err)
	}
	packed := PackedSnapshot(s)
	if err := CheckFrozenSnapshot(s, digest, false); err != nil {
		t.Errorf("whole snapshot: %v", err)
	}
	if err := CheckFrozenSnapshot(packed, digest, true); err != nil {
		t.Errorf("packed snapshot: %v", err)
	}
	for name, check := range map[string]error{
		"a whole snapshot under another digest": CheckFrozenSnapshot(s, SpecDigest([]byte("other")), false),
		"a packed snapshot read as whole":       CheckFrozenSnapshot(packed, digest, false),
		"a whole snapshot read as packed":       CheckFrozenSnapshot(s, digest, true),
		"a packed snapshot with no digest":      CheckFrozenSnapshot(packed, "", true),
	} {
		if !errors.Is(check, ErrInvalid) {
			t.Errorf("%s: want ErrInvalid, got %v", name, check)
		}
	}
}

func TestPromotionValidatesALayeredSnapshot(t *testing.T) {
	s, _ := assetSiteSnapshot(t)
	digest, err := s.Digest()
	if err != nil {
		t.Fatal(err)
	}
	packed := PackedSnapshot(s)
	p := Promotion{Env: s.Environment, Release: "v1", Kind: KindPromote, Snapshot: &packed, SnapshotDigest: digest,
		SnapshotLayered: true, BundleID: "bundle-1", BundleDigest: SpecDigest([]byte("bundle"))}
	if err := p.Validate(); err != nil {
		t.Fatalf("a layered promotion must validate: %v", err)
	}
	unflagged := p
	unflagged.SnapshotLayered = false
	if err := unflagged.Validate(); err == nil {
		t.Error("a packed snapshot validated as a whole one")
	}
	bare := p
	bare.Snapshot = nil
	if err := bare.Validate(); err == nil {
		t.Error("a layered promotion with no snapshot validated")
	}
}
