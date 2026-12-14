package bundle

// A SNAPSHOT TOO LARGE FOR THE CONFIG RIDES IN A LAYER OF ITS OWN
// (pkg/release snapshot_layer_ref.go). These pin the bundle half: Build writes
// the layered form only when the inline config would exceed MaxManifestBytes
// and the reader names release.CapabilitySnapshotLayer, Fetch reads it back
// hydrated and refuses every way the two layers could disagree, and a small
// snapshot keeps today's bytes exactly.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/memory"

	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// layeredReader is a control plane that reads a snapshot by layer reference.
func layeredReader() *release.BundleReader {
	return &release.BundleReader{Features: append(release.BundleDocFeatures(), release.CapabilitySnapshotLayer)}
}

// largeSnapshotInput is snapshotFixture's inventory carrying dashboards
// large enough that the snapshot cannot ride inline: the asset's bytes are
// base64 in an inline config. pad varies the dashboards, so two calls with
// different pads seal two different snapshots.
func largeSnapshotInput(t *testing.T, pad string) BuildInput {
	t.Helper()
	in, decl := snapshotFixture(t)
	// Two, as an asset is bounded below the config's own bound.
	for _, name := range []string{"big-a", "big-b"} {
		dashboard := fmt.Sprintf(`{"id":%q,"pad":%q}`, name, strings.Repeat(pad, int(MaxManifestBytes)*3/5))
		in.Observability = append(in.Observability, ObservabilityFile{Path: release.BundleDashboardsPath + "/" + name + ".json", Data: []byte(dashboard)})
	}
	s, err := SnapshotInventory(context.Background(), in, decl)
	if err != nil {
		t.Fatal(err)
	}
	in.Snapshot = &s
	return in
}

func manifestOf(t *testing.T, b Bundle) ocispec.Manifest {
	t.Helper()
	var m ocispec.Manifest
	if err := json.Unmarshal(b.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestBuildCarriesALargeSnapshotByLayerReference(t *testing.T) {
	for name, reader := range map[string]*release.BundleReader{"machine ledger": nil, "capable control plane": layeredReader()} {
		t.Run(name, func(t *testing.T) {
			in := largeSnapshotInput(t, "x")
			in.Reader = reader
			built := mustBuild(t, in)

			m := manifestOf(t, built)
			if got := layerMediaTypes(m); !reflect.DeepEqual(got, []string{release.BundleManifestsLayer, release.BundleSnapshotLayer}) {
				t.Fatalf("layers = %v; want the manifests layer FIRST (what Flux and a layer-0 reader apply), then the snapshot layer", got)
			}
			config := built.ConfigBlob()
			if int64(len(config)) > MaxManifestBytes {
				t.Fatalf("layered config is %d bytes, over the %d-byte bound", len(config), MaxManifestBytes)
			}
			wire, err := release.DecodeBundleDoc(config)
			if err != nil {
				t.Fatalf("the layered config must decode strictly: %v", err)
			}
			want, _ := in.Snapshot.Digest()
			if wire.Snapshot != nil || wire.SnapshotLayer == nil || wire.SnapshotDigest != want {
				t.Fatalf("config carries snapshot=%v layer=%v digest=%s; want only the reference and the logical digest %s",
					wire.Snapshot != nil, wire.SnapshotLayer, wire.SnapshotDigest, want)
			}
			layer, ok := built.Layer(release.BundleSnapshotLayer)
			if !ok || wire.SnapshotLayer.Digest != release.SpecDigest(layer) || m.Layers[1].Digest.String() != wire.SnapshotLayer.Digest {
				t.Fatal("the config's reference, the OCI descriptor and the snapshot layer's bytes must name one blob")
			}
			// In memory the document is the hydrated form, as Fetch returns it.
			if built.Doc.Snapshot == nil || built.Doc.SnapshotLayer == nil || built.Doc.SnapshotDigest != want {
				t.Fatal("Bundle.Doc must carry the whole snapshot and its reference")
			}
			if again := mustBuild(t, in); again.Digest != built.Digest {
				t.Fatalf("a layered bundle built twice has two digests (%s, %s)", built.Digest, again.Digest)
			}

			// Push, then Fetch through the registry path every reader uses.
			ctx := context.Background()
			store := memory.New()
			if _, err := Push(ctx, store, built); err != nil {
				t.Fatalf("Push: %v", err)
			}
			fetched, err := Fetch(ctx, registryOf(t, store, built), built.Digest)
			if err != nil {
				t.Fatalf("Fetch: %v", err)
			}
			if fetched.Doc.Snapshot == nil || !reflect.DeepEqual(*fetched.Doc.Snapshot, *in.Snapshot) {
				t.Fatal("Fetch must hydrate the sealed snapshot exactly")
			}
			if !bytes.Equal(fetched.SnapshotLayer, layer) {
				t.Fatal("Fetch must hand back the snapshot layer's bytes, for a caller that re-records the bundle")
			}
			if fetched.Doc.SnapshotLayer == nil || *fetched.Doc.SnapshotLayer != *wire.SnapshotLayer {
				t.Fatal("the fetched document must keep its reference")
			}
		})
	}
}

// registryOf serves what Push wrote to store, resolving the bundle's manifest.
func registryOf(t *testing.T, store *memory.Store, b Bundle) Resolver {
	t.Helper()
	desc, ok := b.descriptorOf(ocispec.MediaTypeImageManifest)
	if !ok {
		t.Fatal("bundle has no manifest descriptor")
	}
	return pushedStore{Store: store, manifest: desc}
}

type pushedStore struct {
	*memory.Store
	manifest ocispec.Descriptor
}

func (p pushedStore) Resolve(context.Context, string) (ocispec.Descriptor, error) {
	return p.manifest, nil
}

func TestBuildRefusesALargeSnapshotToAReaderWithoutSnapshotLayer(t *testing.T) {
	in := largeSnapshotInput(t, "x")
	in.Reader = &release.BundleReader{Features: release.BundleDocFeatures()}
	_, err := Build(context.Background(), in)
	var tooLarge *ConfigTooLargeError
	if !errors.As(err, &tooLarge) || !tooLarge.SnapshotLayerUnsupported || !errors.Is(err, release.ErrInvalid) {
		t.Fatalf("want a ConfigTooLargeError naming the missing capability, got %v", err)
	}
	for _, want := range []string{"bundle config exceeds", release.CapabilitySnapshotLayer, "upgrade the control plane"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message %q does not say %q", err, want)
		}
	}
}

// A snapshot that fits keeps today's bytes, whatever the reader can read: a
// small env's bundle digest never moves because a control plane upgraded.
func TestBuildKeepsASmallSnapshotInline(t *testing.T) {
	in, decl := snapshotFixture(t)
	s, err := SnapshotInventory(context.Background(), in, decl)
	if err != nil {
		t.Fatal(err)
	}
	in.Snapshot = &s
	in.Reader = &release.BundleReader{Features: release.BundleDocFeatures()}
	plain := mustBuild(t, in)
	in.Reader = layeredReader()
	capable := mustBuild(t, in)
	if plain.Digest != capable.Digest {
		t.Fatalf("a snapshot that fits must not change form for a capable reader (%s, %s)", plain.Digest, capable.Digest)
	}
	if got := layerMediaTypes(manifestOf(t, capable)); !reflect.DeepEqual(got, []string{release.BundleManifestsLayer}) {
		t.Fatalf("layers = %v; a small snapshot rides inline", got)
	}
	if capable.Doc.SnapshotLayer != nil || bytes.Contains(capable.ConfigBlob(), []byte(`"snapshot_layer"`)) {
		t.Fatal("an inline bundle names no snapshot layer")
	}
	fetched, err := Fetch(context.Background(), newMemStore(capable), capable.Digest)
	if err != nil {
		t.Fatalf("an inline snapshot bundle must still fetch: %v", err)
	}
	if fetched.SnapshotLayer != nil || fetched.Doc.Snapshot == nil {
		t.Fatal("an inline bundle fetches with its snapshot and no snapshot layer")
	}
}

func TestFetchRefusesASnapshotLayerThatDisagrees(t *testing.T) {
	ctx := context.Background()
	in := largeSnapshotInput(t, "x")
	built := mustBuild(t, in)
	other := mustBuild(t, largeSnapshotInput(t, "y"))
	otherLayer, _ := other.Layer(release.BundleSnapshotLayer)
	otherDesc, _ := other.descriptorOf(release.BundleSnapshotLayer)
	layer, _ := built.Layer(release.BundleSnapshotLayer)
	snapshotDesc, _ := built.descriptorOf(release.BundleSnapshotLayer)

	smallIn, decl := snapshotFixture(t)
	s, err := SnapshotInventory(ctx, smallIn, decl)
	if err != nil {
		t.Fatal(err)
	}
	smallIn.Snapshot = &s
	inline := mustBuild(t, smallIn)

	unknown := ocispec.Descriptor{MediaType: "application/vnd.someone.else.v1+json", Digest: snapshotDesc.Digest, Size: snapshotDesc.Size}
	cases := map[string]struct {
		res     Resolver
		wantErr error
	}{
		"tampered snapshot layer bytes": {res: &tamperingResolver{Resolver: newMemStore(built), corrupt: release.BundleSnapshotLayer}},
		"a snapshot layer the document does not name": {res: withBlob(patchedManifest(t, built, func(m *ocispec.Manifest) {
			m.Layers[1] = otherDesc
		}), blob{otherDesc, otherLayer}), wantErr: release.ErrInvalid},
		"the named snapshot layer missing": {res: patchedManifest(t, built, func(m *ocispec.Manifest) {
			m.Layers = m.Layers[:1]
		}), wantErr: release.ErrInvalid},
		"an inline bundle carrying a snapshot layer": {res: withBlob(patchedManifest(t, inline, func(m *ocispec.Manifest) {
			m.Layers = append(m.Layers, snapshotDesc)
		}), blob{snapshotDesc, layer}), wantErr: release.ErrInvalid},
		"an extra unknown layer": {res: patchedManifest(t, built, func(m *ocispec.Manifest) {
			m.Layers = append(m.Layers, unknown)
		}), wantErr: ErrNotBundle},
		"an unknown second layer": {res: patchedManifest(t, inline, func(m *ocispec.Manifest) {
			m.Layers = append(m.Layers, unknown)
		}), wantErr: ErrNotBundle},
		"the snapshot layer first": {res: patchedManifest(t, built, func(m *ocispec.Manifest) {
			m.Layers[0], m.Layers[1] = m.Layers[1], m.Layers[0]
		}), wantErr: ErrNotBundle},
		"a named layer whose snapshot the manifests do not hold": {res: restitchedSnapshot(t, built, func(packed *release.Snapshot) {
			packed.Resources[0].Digest = snapDigest("e")
		}), wantErr: release.ErrInvalid},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Fetch(ctx, tc.res, "ref")
			if err == nil {
				t.Fatal("Fetch accepted it")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func withBlob(s *memStore, b blob) *memStore {
	s.blobs[b.desc.Digest] = b
	return s
}

// restitchedSnapshot re-serves b with its snapshot layer rewritten by edit
// and the config's reference, the config descriptor and the manifest all
// re-derived to match, so the artifact is self-consistent and only the
// snapshot's agreement with the manifests layer can refuse it.
func restitchedSnapshot(t *testing.T, b Bundle, edit func(*release.Snapshot)) *memStore {
	t.Helper()
	layer, _ := b.Layer(release.BundleSnapshotLayer)
	packed, err := release.DecodeSnapshotLayer(layer)
	if err != nil {
		t.Fatal(err)
	}
	edit(&packed)
	raw, err := json.Marshal(packed)
	if err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	newLayer := gz.Bytes()
	wire, err := release.DecodeBundleDoc(b.ConfigBlob())
	if err != nil {
		t.Fatal(err)
	}
	wire.SnapshotLayer = &release.BundleLayerRef{MediaType: release.BundleSnapshotLayer, Digest: release.SpecDigest(newLayer), Size: int64(len(newLayer))}
	config, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	configDesc := content.NewDescriptorFromBytes(release.BundleConfigMediaType, config)
	layerDesc := content.NewDescriptorFromBytes(release.BundleSnapshotLayer, newLayer)
	s := patchedManifest(t, b, func(m *ocispec.Manifest) {
		m.Config = configDesc
		m.Layers[1] = layerDesc
	})
	s.blobs[configDesc.Digest] = blob{configDesc, config}
	s.blobs[layerDesc.Digest] = blob{layerDesc, newLayer}
	return s
}

// The machine ledger's local layout and the bundle cache carry a layered
// bundle too: the layout holds every blob, so Fetch reads it back hydrated,
// and the cache keeps a document that decodes on its own on a later hit.
func TestLayeredBundleThroughTheLocalLayoutAndTheCache(t *testing.T) {
	ctx := context.Background()
	in := largeSnapshotInput(t, "x")
	built := mustBuild(t, in)
	layout, err := NewLocalLayout(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := layout.Write(ctx, built); err != nil {
		t.Fatalf("Write: %v", err)
	}
	cache, err := NewCache(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	want, _ := in.Snapshot.Digest()
	for i, wantPulled := range []bool{true, false} {
		got, stats, err := cache.Get(ctx, layout, built.Digest)
		if err != nil {
			t.Fatalf("Get #%d: %v", i, err)
		}
		if stats.Pulled != wantPulled {
			t.Fatalf("Get #%d pulled=%v, want %v", i, stats.Pulled, wantPulled)
		}
		if got.Doc.Snapshot == nil {
			t.Fatalf("Get #%d lost the snapshot", i)
		}
		if d, _ := got.Doc.Snapshot.Digest(); d != want {
			t.Fatalf("Get #%d snapshot %s, sealed %s", i, d, want)
		}
	}
}

// TestProdSizedSnapshotFitsByLayerReference is control-plane prod's shape at
// the time the layered form was designed: ~733 objects holding ~5 MB of
// resource bytes and ~1.4 MB of assets, a snapshot of ~6.8 MB that can never
// ride in a 1 MiB config. Carried by layer reference, the config must stay
// well under the bound.
func TestProdSizedSnapshotFitsByLayerReference(t *testing.T) {
	testkit.Slow(t, "builds and hydrates a prod-sized (~7 MB) snapshot bundle three times")
	const objects = 733
	in, decl := snapshotFixture(t)
	var stream strings.Builder
	stream.WriteString(in.Shape.Manifests)
	// ~7 KB per object, ~5 MB in all: part of it incompressible, so the
	// manifests layer compresses roughly as real YAML does.
	repetitive := strings.Repeat("0123456789abcdef", 340)
	for i := range objects - 2 {
		owner := []string{"api", "worker"}[i%2]
		seed := sha256.Sum256([]byte(fmt.Sprint(i)))
		var noise strings.Builder
		for noise.Len() < 1600 {
			seed = sha256.Sum256(seed[:])
			noise.WriteString(hex.EncodeToString(seed[:]))
		}
		fmt.Fprintf(&stream, "# cluster: cluster\napiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: config-%04d\n  namespace: shop\n"+
			"  annotations:\n    forge.dev/release-owners: '[%q]'\ndata:\n  blob: %s%s\n---\n", i, owner, noise.String(), repetitive)
	}
	in.Shape.Manifests = stream.String()
	for i := range 10 { // ~1.4 MB of dashboards
		dashboard := fmt.Sprintf(`{"id":"dash-%d","panels":%q}`, i, strings.Repeat(fmt.Sprintf("panel-%d;", i), 17500))
		in.Observability = append(in.Observability, ObservabilityFile{Path: fmt.Sprintf("%s/dash-%02d.json", release.BundleDashboardsPath, i), Data: []byte(dashboard)})
	}
	s, err := SnapshotInventory(context.Background(), in, decl)
	if err != nil {
		t.Fatal(err)
	}
	in.Snapshot = &s
	in.Reader = layeredReader()
	built := mustBuild(t, in)

	inline := built.Doc
	inline.SnapshotLayer = nil
	inlineConfig, err := json.Marshal(inline)
	if err != nil {
		t.Fatal(err)
	}
	resourceBytes, assetBytes := 0, 0
	for _, r := range s.Resources {
		resourceBytes += len(r.Spec)
	}
	for _, a := range s.Assets {
		assetBytes += len(a.Data)
	}
	config := built.ConfigBlob()
	snapshotLayer, _ := built.Layer(release.BundleSnapshotLayer)
	manifestsLayer, _ := built.Layer(release.BundleManifestsLayer)
	t.Logf("%d resources (%d bytes), %d assets (%d bytes); inline config would be %d bytes; layered config %d bytes, snapshot layer %d bytes, manifests layer %d bytes",
		len(s.Resources), resourceBytes, len(s.Assets), assetBytes, len(inlineConfig), len(config), len(snapshotLayer), len(manifestsLayer))

	if len(s.Resources) < objects || resourceBytes < 5_000_000 || assetBytes < 1_400_000 {
		t.Fatalf("fixture is not prod-sized: %d resources, %d resource bytes, %d asset bytes", len(s.Resources), resourceBytes, assetBytes)
	}
	if int64(len(inlineConfig)) <= MaxManifestBytes {
		t.Fatalf("the inline config (%d bytes) fits; the fixture does not exercise the bound", len(inlineConfig))
	}
	if int64(len(config)) > MaxManifestBytes/2 {
		t.Fatalf("the layered config is %d bytes; want well under the %d-byte bound", len(config), MaxManifestBytes)
	}
	fetched, err := Fetch(context.Background(), newMemStore(built), built.Digest)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if got, _ := fetched.Doc.Snapshot.Digest(); got != built.Doc.SnapshotDigest {
		t.Fatalf("fetched snapshot %s, sealed %s", got, built.Doc.SnapshotDigest)
	}
}
