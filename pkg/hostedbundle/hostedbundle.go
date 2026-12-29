// Package hostedbundle builds, in memory, what a hosted static site is
// delivered as, for a program that is not the forge CLI: a control plane
// publishing a site it owns for an org (a hosted blog), with no checkout, no
// KCL and no registry credential store.
//
// Two artifacts, both exactly the bytes `forge env deploy` produces for the
// same site, so the control plane's existing path (RecordBundle → Promote →
// hub Flux → StaticSite operator) takes them unchanged:
//
//   - the SITE RELEASE ([PackSite], [SiteArtifact]): the site's files as one
//     deterministic tar.gz layer in a one-layer OCI artifact of type
//     application/vnd.forge.staticsite.v1, pushed to `<image>/static.v1`;
//   - the BUNDLE ([BuildStatic]): the env's render, one forge.dev/v1alpha1
//     StaticSite per site in the hosted tree, pinned to the site release, as
//     a forge bundle (application/vnd.forge.bundle.v1) pushed to
//     `<push base>/bundle.v1/<env>` ([Repository]).
//
// Nothing here pushes: the caller pushes [Artifact.Blobs] with its own
// registry client, config and layers before the manifest. Nothing reads a
// clock either: every time is the caller's input.
//
// This package is a facade over forge's own builders (internal/bundle, and
// the site packer the CLI uses), never a second implementation of them, so
// the two paths cannot drift.
package hostedbundle

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/opencontainers/go-digest"
	"github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	// SiteArtifactType is the OCI artifactType of a site release.
	SiteArtifactType = "application/vnd.forge.staticsite.v1"
	// SiteLayerMediaType is a site release's single layer: the tree.
	SiteLayerMediaType = "application/vnd.forge.staticsite.layer.v1.tar+gzip"
	// SiteRepositorySegment is appended to a site's image reference to name
	// the repository its releases live in. The dot keeps it from colliding
	// with any build name.
	SiteRepositorySegment = "static.v1"
)

// fixedCreated pins the OCI manifest's created annotation, so a manifest's
// digest depends on its content alone.
const fixedCreated = "1970-01-01T00:00:00Z"

// SiteRepository is the repository a site's releases are pushed to: its
// image reference plus [SiteRepositorySegment].
func SiteRepository(image string) string {
	return strings.TrimSuffix(strings.TrimSpace(image), "/") + "/" + SiteRepositorySegment
}

// Repository is where an env's bundles are pushed: `<push base>/bundle.v1/<env>`.
func Repository(pushBase, env string) string { return bundle.Repository(pushBase, env) }

// Blob is one blob of an OCI artifact: its descriptor and its bytes.
type Blob struct {
	Descriptor ocispec.Descriptor
	Data       []byte
}

// Artifact is an OCI artifact in memory: the manifest (the bytes Digest is
// over) and the blobs it references.
type Artifact struct {
	// Digest is the manifest's digest ("sha256:…"): the artifact's identity.
	Digest string
	// Manifest is the OCI image manifest, as raw JSON.
	Manifest []byte
	// Blobs are the config and layer blobs, in push order. The manifest is
	// pushed after them, by digest.
	Blobs []Blob
}

// PackSite packs a site's files into the deterministic tar.gz a site release
// carries: regular files only, sorted, paths relative to the root with no
// "./", mode 0644, zero times and owners, PAX format, best compression. The
// same tree always packs to the same bytes, so republishing an unchanged
// site is the same release.
//
// Only regular files are packed; a symlink, a device or a pipe is refused,
// and so is an empty tree.
func PackSite(fsys fs.FS) ([]byte, error) {
	type entry struct{ name string }
	var files []entry
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file (mode %s); a static site release carries only files", p, d.Type())
		}
		files = append(files, entry{name: p})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pack site: %w", err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("pack site: the site is empty; refusing to publish a release that would serve nothing")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		data, err := fs.ReadFile(fsys, f.name)
		if err != nil {
			return nil, fmt.Errorf("pack site %s: %w", f.name, err)
		}
		hdr := &tar.Header{Name: f.name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// SiteArtifact is the site release for a layer [PackSite] made: the layer,
// the OCI empty config and a manifest whose bytes are a pure function of the
// layer. Its Digest is what a StaticSite's liveDigest names.
func SiteArtifact(layer []byte) (Artifact, error) {
	return OneLayerArtifact(SiteArtifactType, SiteLayerMediaType, nil, layer)
}

// OneLayerArtifact is a one-layer OCI artifact: the layer, the OCI empty
// config, and a manifest whose bytes are a pure function of (artifactType,
// layerMediaType, annotations, layer): nothing time- or host-dependent, so
// the same inputs always make the same digest.
func OneLayerArtifact(artifactType, layerMediaType string, annotations map[string]string, layer []byte) (Artifact, error) {
	if len(layer) == 0 {
		return Artifact{}, fmt.Errorf("%w: an artifact needs a layer", release.ErrInvalid)
	}
	layerDesc := descriptorOf(layerMediaType, layer)
	raw, err := OneLayerManifest(artifactType, layerDesc, annotations)
	if err != nil {
		return Artifact{}, err
	}
	return Artifact{
		Digest:   digest.FromBytes(raw).String(),
		Manifest: raw,
		Blobs: []Blob{
			{Descriptor: layerDesc, Data: layer},
			{Descriptor: ocispec.DescriptorEmptyJSON, Data: ocispec.DescriptorEmptyJSON.Data},
		},
	}, nil
}

// OneLayerManifest is the manifest [OneLayerArtifact] composes, from the
// layer's descriptor alone, for a caller that streams a layer too large to
// hold in memory (a release's file copy): the same bytes OneLayerArtifact
// writes for the same layer, so the two paths cannot drift. The layer and the
// OCI empty config are the caller's to push before it.
func OneLayerManifest(artifactType string, layer ocispec.Descriptor, annotations map[string]string) ([]byte, error) {
	if layer.Size <= 0 || layer.Digest == "" || layer.MediaType == "" {
		return nil, fmt.Errorf("%w: an artifact needs a layer with a media type, digest and size", release.ErrInvalid)
	}
	all := map[string]string{ocispec.AnnotationCreated: fixedCreated}
	for k, v := range annotations {
		all[k] = v
	}
	manifest := ocispec.Manifest{
		Versioned:    specs.Versioned{SchemaVersion: 2},
		MediaType:    ocispec.MediaTypeImageManifest,
		ArtifactType: artifactType,
		Config:       ocispec.DescriptorEmptyJSON,
		Layers:       []ocispec.Descriptor{layer},
		Annotations:  all,
	}
	return json.Marshal(manifest)
}

func descriptorOf(mediaType string, data []byte) ocispec.Descriptor {
	return ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
}

// Site is one hosted static site an env's bundle declares.
type Site struct {
	// Name is the StaticSite's name: DNS-1123, unique in the env.
	Name string
	// ReleaseRepository is the repository its release was pushed to
	// ([SiteRepository]); it must name a registry host.
	ReleaseRepository string
	// LiveDigest is the release's manifest digest ([SiteArtifact]).
	LiveDigest string
	// Entrypoints are the paths served for a request no file answers
	// (["/index.html"] for a single-page app); empty for none.
	Entrypoints []string
	// BasePath, when set, is the path the site is served under ("/blog").
	BasePath string
	// RuntimeConfig is the site's config.js values; nil for none.
	RuntimeConfig map[string]v1alpha1.RuntimeConfigValue
}

// StaticInput is one env whose whole render is hosted static sites.
type StaticInput struct {
	// Project and Env name the bundle; they must be the env's own names in
	// the ledger it is recorded in.
	Project string
	Env     string
	// Kind is the env's kind (release.EnvPersistent for a long-lived site).
	Kind release.EnvKind
	// Release is the version the bundle pins, cut in the ledger before the
	// bundle is recorded; a promotion names it.
	Release string
	// Sites are the env's sites; at least one.
	Sites []Site
	// CreatedAt is the bundle's creation time.
	CreatedAt time.Time
	// Reader is what the recording backend decodes (see
	// release.BundleReader); nil writes every part, which is right when the
	// backend decodes with this same forge.
	Reader *release.BundleReader
}

// Built is a built bundle: the [Artifact] to push and its decoded document.
type Built struct {
	Artifact
	// Doc is the config blob, decoded.
	Doc release.BundleDoc
	// Config is the config blob (the BundleDoc's canonical bytes), what a
	// RecordBundle call carries beside Manifest.
	Config []byte
	// ManifestsLayer is the bundle's manifests layer.
	ManifestsLayer []byte
}

// BuildStatic builds the bundle of an env that hosts exactly in.Sites: one
// forge.dev/v1alpha1 StaticSite per site in the hosted tree, pinned to its
// release, through forge's own bundle builder, as `forge env deploy` would
// for the same declaration. It is reconciled (a hub Flux applies it).
func BuildStatic(ctx context.Context, in StaticInput) (Built, error) {
	switch {
	case strings.TrimSpace(in.Release) == "":
		return Built{}, fmt.Errorf("%w: a hosted static bundle pins a release: cut one first, a promotion names it", release.ErrInvalid)
	case len(in.Sites) == 0:
		return Built{}, fmt.Errorf("%w: a hosted static bundle declares at least one site", release.ErrInvalid)
	}
	stream, pins, err := staticStream(in.Sites)
	if err != nil {
		return Built{}, err
	}
	b, err := bundle.Build(ctx, bundle.BuildInput{
		Project:    in.Project,
		Env:        in.Env,
		Release:    in.Release,
		Pins:       release.BundlePins{Images: pins},
		Reader:     in.Reader,
		CreatedAt:  in.CreatedAt,
		Reconciled: true,
		Shape: bundle.ShapeInput{
			Kind:      in.Kind,
			Clusters:  []string{release.BundleHostedCluster},
			Manifests: stream,
			Images:    pins,
		},
	})
	if err != nil {
		return Built{}, err
	}
	config := b.ConfigBlob()
	layer, ok := b.Layer(release.BundleManifestsLayer)
	if config == nil || !ok {
		return Built{}, fmt.Errorf("hostedbundle: the built bundle lacks its config or manifests layer")
	}
	var m ocispec.Manifest
	if err := json.Unmarshal(b.Manifest, &m); err != nil {
		return Built{}, fmt.Errorf("hostedbundle: decode the built manifest: %w", err)
	}
	blobs := []Blob{{Descriptor: m.Config, Data: config}}
	for _, l := range m.Layers {
		data, ok := b.Layer(l.MediaType)
		if !ok {
			return Built{}, fmt.Errorf("hostedbundle: the built bundle lacks its %s layer", l.MediaType)
		}
		blobs = append(blobs, Blob{Descriptor: l, Data: data})
	}
	return Built{
		Artifact:       Artifact{Digest: b.Digest, Manifest: b.Manifest, Blobs: blobs},
		Doc:            b.Doc,
		Config:         config,
		ManifestsLayer: layer,
	}, nil
}

// staticStream renders the sites as the CLI's hosted records are rendered
// (a StaticSite with the app.kubernetes.io/name label and no status), each
// under the `# cluster: hosted` comment, and their pins.
func staticStream(sites []Site) (string, map[string]string, error) {
	var b strings.Builder
	pins := map[string]string{}
	seen := map[string]bool{}
	for _, s := range sites {
		if seen[s.Name] {
			return "", nil, fmt.Errorf("%w: site %q appears twice", release.ErrInvalid, s.Name)
		}
		seen[s.Name] = true
		if !namesRegistryHost(s.ReleaseRepository) {
			return "", nil, fmt.Errorf("%w: site %q: release repository %q names no registry host", release.ErrInvalid, s.Name, s.ReleaseRepository)
		}
		if bp := s.BasePath; bp != "" && path.Clean(bp) != bp {
			return "", nil, fmt.Errorf("%w: site %q: base path %q is not clean", release.ErrInvalid, s.Name, bp)
		}
		spec := v1alpha1.StaticSiteSpec{
			ReleaseRepository: s.ReleaseRepository,
			LiveDigest:        s.LiveDigest,
			Entrypoints:       s.Entrypoints,
			BasePath:          s.BasePath,
			RuntimeConfig:     s.RuntimeConfig,
		}
		if err := spec.Validate(); err != nil {
			return "", nil, fmt.Errorf("%w: site %q: %v", release.ErrInvalid, s.Name, err)
		}
		doc := v1alpha1.StaticSite{
			TypeMeta: metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "StaticSite"},
			Spec:     spec,
		}
		doc.Name = s.Name
		doc.Labels = map[string]string{"app.kubernetes.io/name": s.Name}
		raw, err := json.Marshal(doc)
		if err != nil {
			return "", nil, err
		}
		var generic map[string]any
		if err := json.Unmarshal(raw, &generic); err != nil {
			return "", nil, err
		}
		delete(generic, "status")
		if raw, err = json.Marshal(generic); err != nil {
			return "", nil, err
		}
		y, err := yaml.JSONToYAML(raw)
		if err != nil {
			return "", nil, err
		}
		fmt.Fprintf(&b, "---\n# cluster: %s\n%s", release.BundleHostedCluster, y)
		pins[s.ReleaseRepository] = s.LiveDigest
	}
	return b.String(), pins, nil
}

// namesRegistryHost reports whether a repository reference starts with a
// registry host (a name with a dot or a port, or localhost), the only kind of
// reference anyone can pull.
func namesRegistryHost(repository string) bool {
	host, rest, ok := strings.Cut(repository, "/")
	return ok && rest != "" && (strings.ContainsAny(host, ".:") || host == "localhost")
}
