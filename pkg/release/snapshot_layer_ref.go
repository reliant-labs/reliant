package release

// A SNAPSHOT CARRIED BY LAYER REFERENCE.
//
// A v2 bundle's snapshot used to ride inline in the config blob, which both
// forge and a control plane bound at 1 MiB. A complete snapshot of a large env
// does not fit: control-plane prod's composed 6.8 MB, 6.5 MB of it the frozen
// resource bytes and assets. Those bytes are ALREADY in the bundle:
// [ValidateSnapshotLayer] holds every Snapshot.Resources[i].Spec equal to one
// manifests-layer file and every Snapshot.Assets[i].Data equal to one of its
// artifacts. So the layered form carries the snapshot once, without them:
//
//	manifest   artifactType application/vnd.forge.bundle.v1
//	 ├─ config  BundleDoc, snapshot_layer = {media_type, digest, size}
//	 ├─ layer   manifests (first, and still the one Flux selects)
//	 └─ layer   BundleSnapshotLayer: the snapshot JSON, specs and asset data elided
//
// A reader re-attaches each spec and asset from the manifests layer, checks
// every one against the digest the packed snapshot names, and then checks the
// whole against BundleDoc.SnapshotDigest — the digest of the LOGICAL snapshot,
// which is the same whichever form carried it. Seals, promotion bases and
// --expect-current name that digest, so none of them changes.
//
// The form is written only to a backend that names [CapabilitySnapshotLayer]
// (a nil reader, this forge's own machine ledger, does). An older reader's
// strict decode refuses the unknown snapshot_layer field, so it can never
// half-read one.

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// BundleSnapshotLayer is the media type of a bundle's snapshot layer: gzipped
// JSON of a [Snapshot] whose resource specs and asset data are elided.
const BundleSnapshotLayer = "application/vnd.forge.bundle.snapshot.v1+json+gzip"

// Bounds on a snapshot layer. The layer holds no resource or asset bytes, so
// it is small (control-plane prod: about 0.5 MB of JSON); the bounds are far
// above that and exist to make hostile input fail early.
const (
	// SnapshotLayerMaxBytes bounds the compressed layer.
	SnapshotLayerMaxBytes = 8 << 20
	// SnapshotLayerMaxJSONBytes bounds the decompressed JSON.
	SnapshotLayerMaxJSONBytes = 32 << 20
)

// CapabilitySnapshotLayer is advertised beside the bundle features
// (GetDeployCapabilitiesResponse.bundle_document_features) by a control plane
// whose RecordBundle reads a snapshot carried by layer reference: it takes the
// snapshot layer (RecordDeployBundleRequest.snapshot_layer), verifies it
// against the config's reference, rebuilds the snapshot from the manifests
// layer ([BundleDoc.HydrateSnapshot]) and seals THAT.
//
// Decoding BundleDoc.SnapshotLayer is not recording what it points at: a
// control plane that only bumped its forge pin would record a v2 bundle with
// no snapshot. So it is deliberately not in [BundleDocFeatures]; a control
// plane adds it by hand, in the change that hydrates. Until it does, forge
// writes the inline form, and an env whose snapshot does not fit is refused at
// build, before anything is pushed ([bundle.ConfigTooLargeError]).
const CapabilitySnapshotLayer = "snapshot-layer"

// BundleLayerRef names one layer of the bundle from its config: the OCI
// descriptor's media type, digest and size.
type BundleLayerRef struct {
	MediaType string `json:"media_type"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

func (r BundleLayerRef) validate() error {
	switch {
	case r.MediaType != BundleSnapshotLayer:
		return fmt.Errorf("%w: snapshot layer media type %q (expected %s)", ErrInvalid, r.MediaType, BundleSnapshotLayer)
	case !ValidDigest(r.Digest):
		return fmt.Errorf("%w: snapshot layer digest %q is not a canonical sha256 digest", ErrInvalid, r.Digest)
	case r.Size <= 0 || r.Size > SnapshotLayerMaxBytes:
		return fmt.Errorf("%w: snapshot layer size %d is outside (0, %d]", ErrInvalid, r.Size, SnapshotLayerMaxBytes)
	}
	return nil
}

// PackedSnapshot is s with every resource spec and asset datum elided: what
// the snapshot layer holds. Digests, keys, placement and ownership stay, so a
// reader can say what a snapshot is without its bytes, and rebuild the bytes
// from the manifests layer they came from ([HydrateSnapshot]).
//
// A packed snapshot does not pass [Snapshot.Validate] and has no [Snapshot.Digest]
// of its own; check its structure with [ValidatePackedSnapshot].
func PackedSnapshot(s Snapshot) Snapshot {
	s.Resources = append([]SnapshotResource(nil), s.Resources...)
	for i := range s.Resources {
		s.Resources[i].Spec = nil
	}
	s.Assets = append([]SnapshotAsset(nil), s.Assets...)
	for i := range s.Assets {
		s.Assets[i].Data = nil
	}
	return s
}

// ValidatePackedSnapshot checks what a packed snapshot can show without its
// bytes: its scope, and that every resource and asset names a digest and
// carries no bytes. The full check is [HydrateSnapshot]'s.
func ValidatePackedSnapshot(s Snapshot) error {
	if s.Schema != SnapshotSchema || s.Project == "" || s.Environment == "" {
		return snapshotBad("packed snapshot requires schema, project and environment")
	}
	if len(s.Resources) > 50000 {
		return snapshotBad("packed snapshot inventory is oversized")
	}
	for _, r := range s.Resources {
		if len(r.Spec) != 0 || !ValidDigest(r.Digest) {
			return snapshotBad("packed snapshot resource %v must carry a digest and no bytes", r.Key)
		}
	}
	for _, a := range s.Assets {
		if len(a.Data) != 0 || !ValidDigest(a.Digest) {
			return snapshotBad("packed snapshot asset %q must carry a digest and no bytes", a.Path)
		}
	}
	return nil
}

// CheckFrozenSnapshot checks a snapshot a ledger returned against the digest
// it was sealed under. A whole snapshot must hash to digest. A packed one
// (layered: the ledger answered for a bundle that carries its snapshot by
// layer reference) has no digest of its own until it is hydrated, so it is
// checked for what it can show ([ValidatePackedSnapshot]) beside a canonical
// digest; the bundle's own bytes are what prove it.
func CheckFrozenSnapshot(s Snapshot, digest string, layered bool) error {
	if layered {
		if !ValidDigest(digest) {
			return snapshotBad("packed snapshot names no canonical digest")
		}
		return ValidatePackedSnapshot(s)
	}
	d, err := s.Digest()
	if err != nil {
		return err
	}
	if d != digest {
		return snapshotBad("frozen snapshot does not hash to its digest")
	}
	return nil
}

// EncodeSnapshotLayer validates s and writes its snapshot layer: the packed
// snapshot's JSON, gzipped deterministically, so one snapshot always produces
// the same layer digest.
func EncodeSnapshotLayer(s Snapshot) ([]byte, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(PackedSnapshot(s))
	if err != nil {
		return nil, fmt.Errorf("encode snapshot layer: %w", err)
	}
	if len(raw) > SnapshotLayerMaxJSONBytes {
		return nil, snapshotBad("packed snapshot is %d bytes, over the %d-byte bound", len(raw), SnapshotLayerMaxJSONBytes)
	}
	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	// No name and a zero ModTime: the header carries nothing that varies.
	if _, err := gz.Write(raw); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	if buf.Len() > SnapshotLayerMaxBytes {
		return nil, snapshotBad("snapshot layer is %d bytes, over the %d-byte bound", buf.Len(), SnapshotLayerMaxBytes)
	}
	return buf.Bytes(), nil
}

// DecodeSnapshotLayer strictly decodes a snapshot layer into the packed
// snapshot it holds, bounded on both the compressed and the decompressed side.
func DecodeSnapshotLayer(layer []byte) (Snapshot, error) {
	if len(layer) == 0 || len(layer) > SnapshotLayerMaxBytes {
		return Snapshot{}, snapshotBad("snapshot layer is %d bytes, outside (0, %d]", len(layer), SnapshotLayerMaxBytes)
	}
	gz, err := gzip.NewReader(bytes.NewReader(layer))
	if err != nil {
		return Snapshot{}, snapshotBad("snapshot layer is not gzip: %v", err)
	}
	defer gz.Close()
	raw, err := io.ReadAll(io.LimitReader(gz, SnapshotLayerMaxJSONBytes+1))
	if err != nil {
		return Snapshot{}, snapshotBad("read snapshot layer: %v", err)
	}
	if len(raw) > SnapshotLayerMaxJSONBytes {
		return Snapshot{}, snapshotBad("snapshot layer decompresses past %d bytes", SnapshotLayerMaxJSONBytes)
	}
	var s Snapshot
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Snapshot{}, snapshotBad("snapshot layer: %v", err)
	}
	if dec.More() {
		return Snapshot{}, snapshotBad("snapshot layer has trailing data")
	}
	if err := ValidatePackedSnapshot(s); err != nil {
		return Snapshot{}, err
	}
	return s, nil
}

// HydrateSnapshot rebuilds a complete snapshot from its packed form and the
// manifests layer it was sealed with. Every resource spec and asset is taken
// from the layer and checked against the digest the packed snapshot names;
// a resource's tree, phase and apply order must agree as well. Nothing may be
// left over on either side. The result passes [ValidateSnapshotLayer].
func HydrateSnapshot(packed Snapshot, manifestsLayer []byte) (Snapshot, error) {
	if err := ValidatePackedSnapshot(packed); err != nil {
		return Snapshot{}, err
	}
	actual, err := ReadSnapshotResources(manifestsLayer)
	if err != nil {
		return Snapshot{}, err
	}
	// The layer names a destination by its path segment; key the packed
	// resources the same way, refusing two clusters that share one.
	segmentOf := func(cluster string) string {
		return strings.TrimPrefix(BundleClusterPath(cluster), BundleManifestsPrefix+"/")
	}
	clusters := map[string]string{}
	index := map[ResourceKey]int{}
	out := packed
	out.Resources = append([]SnapshotResource(nil), packed.Resources...)
	for i, r := range out.Resources {
		seg := segmentOf(r.Key.Cluster)
		if old, ok := clusters[seg]; ok && old != r.Key.Cluster {
			return Snapshot{}, snapshotBad("ambiguous cluster path")
		}
		clusters[seg] = r.Key.Cluster
		k := r.Key
		k.Cluster = seg
		if _, dup := index[k]; dup {
			return Snapshot{}, snapshotBad("duplicate packed resource %v", r.Key)
		}
		index[k] = i
	}
	if len(actual) != len(out.Resources) {
		return Snapshot{}, snapshotBad("snapshot/layer resource count mismatch")
	}
	for _, a := range actual {
		i, ok := index[a.Key]
		if !ok {
			return Snapshot{}, snapshotBad("layer contains a resource the snapshot does not name: %v", a.Key)
		}
		want := &out.Resources[i]
		if len(want.Spec) != 0 {
			return Snapshot{}, snapshotBad("layer carries resource %v twice", want.Key)
		}
		if SpecDigest(a.Spec) != want.Digest || a.Tree != want.Tree || a.Phase != want.Phase || a.Order != want.Order {
			return Snapshot{}, snapshotBad("snapshot/layer bytes or placement disagree for %v", want.Key)
		}
		want.Spec = a.Spec
	}
	assets, err := ReadSnapshotAssets(manifestsLayer)
	if err != nil {
		return Snapshot{}, err
	}
	if len(assets) != len(packed.Assets) {
		return Snapshot{}, snapshotBad("snapshot/layer asset count mismatch")
	}
	byPath := map[string]SnapshotAsset{}
	for _, a := range assets {
		byPath[a.Path] = a
	}
	out.Assets = append([]SnapshotAsset(nil), packed.Assets...)
	for i := range out.Assets {
		got, ok := byPath[out.Assets[i].Path]
		if !ok || got.Digest != out.Assets[i].Digest {
			return Snapshot{}, snapshotBad("snapshot/layer asset bytes mismatch for %q", out.Assets[i].Path)
		}
		delete(byPath, got.Path)
		out.Assets[i].Data = got.Data
	}
	if err := ValidateSnapshotLayer(out, manifestsLayer); err != nil {
		return Snapshot{}, err
	}
	return out, nil
}

// WithSnapshotLayer is the layered wire form of a v2 document: the snapshot
// replaced by a reference to its layer, and the layer's bytes. d must carry its
// snapshot inline; the returned document carries none, so its config blob is
// what a reader with [CapabilitySnapshotLayer] decodes.
func (d BundleDoc) WithSnapshotLayer() (BundleDoc, []byte, error) {
	if d.Schema != SnapshotBundleSchema || d.Snapshot == nil {
		return BundleDoc{}, nil, fmt.Errorf("%w: only a v2 bundle with its snapshot inline can carry it by layer", ErrInvalid)
	}
	layer, err := EncodeSnapshotLayer(*d.Snapshot)
	if err != nil {
		return BundleDoc{}, nil, err
	}
	d.Snapshot = nil
	d.SnapshotLayer = &BundleLayerRef{MediaType: BundleSnapshotLayer, Digest: SpecDigest(layer), Size: int64(len(layer))}
	return d, layer, nil
}

// HydrateSnapshot rebuilds a layered document's snapshot from the bundle's
// snapshot and manifests layers, after checking the snapshot layer's bytes
// against the reference the document names, and the rebuilt snapshot against
// SnapshotDigest. The returned document carries the snapshot AND its reference:
// the in-memory form every reader acts on. Its config blob is never
// re-encoded from it ([DecodeBundleDoc] refuses a document with both).
//
// A document whose snapshot is inline, or that has none, is returned as it is.
func (d BundleDoc) HydrateSnapshot(snapshotLayer, manifestsLayer []byte) (BundleDoc, error) {
	if d.SnapshotLayer == nil || d.Snapshot != nil {
		return d, nil
	}
	ref := *d.SnapshotLayer
	if err := ref.validate(); err != nil {
		return BundleDoc{}, err
	}
	if int64(len(snapshotLayer)) != ref.Size || SpecDigest(snapshotLayer) != ref.Digest {
		return BundleDoc{}, snapshotBad("snapshot layer bytes differ from the reference the bundle document names")
	}
	packed, err := DecodeSnapshotLayer(snapshotLayer)
	if err != nil {
		return BundleDoc{}, err
	}
	hydrated, err := HydrateSnapshot(packed, manifestsLayer)
	if err != nil {
		return BundleDoc{}, err
	}
	d.Snapshot = &hydrated
	// Validate checks the digest against SnapshotDigest, the scope and the
	// layout, exactly as for an inline snapshot.
	if err := d.Validate(); err != nil {
		return BundleDoc{}, err
	}
	return d, nil
}
