package deploytarget

// A HOSTED StaticSite release is an OCI artifact.
//
// forge assembles the site exactly as the self-hosted executor does (the
// shared StagePlan), packs the tree into ONE deterministic tar.gz layer, and
// pushes it to the frontend's own declared image reference under the reserved
// `static.v1` segment. The manifest digest IS the release: the ledger records
// it like any image, keyed by that full repository, and promotion binds it.
//
// The StaticSite spec then carries BOTH halves of the address —
// releaseRepository and liveDigest — because the repository is a fact only
// this push knows. The control plane's operator pulls exactly the recorded
// reference and writes it into sites/<org>/<env>/<site>/releases/<digest>/
// before syncing live/. It does not recompose a path from a registry base and
// an org label: that was an independent second derivation of where the bytes
// are, and when it disagreed with this push the operator 404'd on an artifact
// that existed. Whether a caller may push where it claims to have pushed is
// a platform policy, enforced as ADMISSION on the recorded reference instead.
//
// Why this and not a signed upload URL into the platform bucket: the org
// then never holds any bucket credential at all (the bucket's only writer
// stays the operator), there is no second credential type or RPC, and a
// release is content-addressed and immutable by construction instead of "a
// prefix someone wrote to". See .forge/scratch/unify/reports/STATIC.md.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"

	"github.com/reliant-labs/forge/internal/dockercred"
	"github.com/reliant-labs/forge/internal/hostedimage"
	"github.com/reliant-labs/forge/internal/ocirepo"
	"github.com/reliant-labs/forge/pkg/hostedbundle"
)

const (
	// StaticSiteArtifactType is the OCI artifactType of a site release.
	StaticSiteArtifactType = "application/vnd.forge.staticsite.v1"
	// StaticSiteLayerMediaType is its single layer: the assembled tree.
	StaticSiteLayerMediaType = "application/vnd.forge.staticsite.layer.v1.tar+gzip"
	// StaticSiteRepositorySegment is the path segment site releases live
	// under inside an org's registry subtree. THE DOT IS LOAD-BEARING: an
	// RFC-1123 build name cannot contain one, so no backend image an org
	// builds can collide with a site release (the control plane's
	// ociregistry.ConfigNamespace uses the same property).
	StaticSiteRepositorySegment = "static.v1"
)

// HostedStaticRepository is the repository a site's releases are pushed to:
// the frontend's OWN declared image reference plus the platform's layout
// segment (`ghcr.io/acme/web` → `ghcr.io/acme/web/static.v1`).
//
// The segment is APPENDED rather than asked for. It exists so the control
// plane can tell a site release from a backend image, which is forge's
// business and not something an author should have to encode — so the
// reference they wrote stays theirs and static.v1 never appears in their KCL.
func HostedStaticRepository(image string) string {
	return strings.TrimSuffix(strings.TrimSpace(image), "/") + "/" + StaticSiteRepositorySegment
}

// BuildStaticSiteTree builds and assembles one frontend with the shared
// StagePlan and returns the assembled directory — the exact tree the
// self-hosted executor would upload.
//
// The tree holds no source map. The StageResult says what the build id was and
// where the extracted maps went, so a caller can file them under it.
func BuildStaticSiteTree(ctx context.Context, projectDir string, fe StaticSiteFrontend) (string, StageResult, error) {
	p := StaticSiteProvider{ProjectDir: projectDir}
	plan, err := p.buildPlan(fe)
	if err != nil {
		return "", StageResult{}, err
	}
	res, err := runSiteStage(ctx, p, plan.Stage, fe)
	if err != nil {
		return "", StageResult{}, err
	}
	return plan.Stage.StagingDir, res, nil
}

// runSiteStage runs a site's stage plan and writes its release marker.
func runSiteStage(ctx context.Context, p StaticSiteProvider, stage StagePlan, fe StaticSiteFrontend) (StageResult, error) {
	res, err := runStagePlan(ctx, p.runner(), stage)
	if err != nil {
		return StageResult{}, err
	}
	if fe.Release != "" {
		marker := StaticSiteReleaseMarker{Project: fe.Project, Frontend: fe.Name, Release: fe.Release}
		if err := WriteStaticSiteReleaseMarker(stage.StagingDir, marker); err != nil {
			return StageResult{}, fmt.Errorf("static-site %s: %w", fe.Name, err)
		}
	}
	return res, nil
}

// AssembleUnbuiltSite assembles into tree the files BuildStaticSiteTree
// publishes for a frontend forge neither installs nor builds, and returns the
// digest PushStaticSiteArtifact gives them. A caller that reads the tree
// compares it with a release's to know it reads what that release published.
// It pushes nothing, and refuses a frontend it would have to build.
func AssembleUnbuiltSite(ctx context.Context, projectDir string, fe StaticSiteFrontend, tree string) (digest string, err error) {
	p := StaticSiteProvider{ProjectDir: projectDir}
	plan, err := p.buildPlan(fe)
	if err != nil {
		return "", err
	}
	if len(plan.Stage.InstallCmd) > 0 || len(plan.Stage.BuildCmd) > 0 {
		return "", fmt.Errorf("static-site %s: it is built, not published as it is", fe.Name)
	}
	plan.Stage.StagingDir = tree
	if _, err := runSiteStage(ctx, p, plan.Stage, fe); err != nil {
		return "", err
	}
	layer, err := PackStaticSiteTree(tree)
	if err != nil {
		return "", err
	}
	art, err := hostedbundle.OneLayerArtifact(StaticSiteArtifactType, StaticSiteLayerMediaType, nil, layer)
	if err != nil {
		return "", err
	}
	return art.Digest, nil
}

// PackStaticSiteTree packs an assembled tree into a DETERMINISTIC tar.gz:
// entries sorted, zero timestamps and owners, fixed modes, no gzip header
// time. Identical trees therefore produce identical bytes, so re-pushing
// unchanged content yields the same digest and an idempotent release cut.
//
// Only regular files and directories are packed. A symlink is REFUSED rather
// than followed or preserved: followed, it would ship whatever it points at on
// the build machine; preserved, it would ask the platform to materialize a
// link it must never write into a shared bucket.
func PackStaticSiteTree(dir string) ([]byte, error) {
	return packTree(dir, "static site release", "the assembled site is empty; refusing to publish a release that would serve nothing")
}

// packTree is the deterministic tar.gz both the site and the source map
// artifacts are packed with. what names the artifact in the symlink refusal;
// emptyMsg is the whole refusal for an empty tree.
func packTree(dir, what, emptyMsg string) ([]byte, error) {
	type entry struct{ rel, path string }
	var files []entry
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if path == dir || info.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(dir, path)
		if rerr != nil {
			return rerr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file (mode %s); a %s carries only files", filepath.ToSlash(rel), info.Mode(), what)
		}
		files = append(files, entry{rel: filepath.ToSlash(rel), path: path})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("pack %s: %w", dir, err)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("pack %s: %s", dir, emptyMsg)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })

	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		data, rerr := os.ReadFile(f.path)
		if rerr != nil {
			return nil, fmt.Errorf("pack %s: %w", f.rel, rerr)
		}
		hdr := &tar.Header{Name: f.rel, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, Format: tar.FormatPAX}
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

// PushStaticSiteArtifact pushes a packed site to repository and returns the
// manifest digest. Credentials come from the ambient docker credential store
// — the same one `docker push` of a backend image to the same push base uses.
//
// A failed push is a *hostedimage.PushError naming repository, so a message
// built further out names the repository that refused rather than guessing.
func PushStaticSiteArtifact(ctx context.Context, repository string, layer []byte) (string, error) {
	repo, err := newRegistryRepository("static site", repository)
	if err != nil {
		return "", err
	}
	digest, err := pushStaticSite(ctx, repo, layer)
	if err != nil {
		return "", &hostedimage.PushError{Repository: repository, Err: err}
	}
	return digest, nil
}

// newRegistryRepository opens repository with the ambient docker credential
// store, over plain HTTP for the loopback registries a local k3d publishes.
//
// The store is read the way the docker CLI reads it (dockercred), so a push
// here presents the credential `docker push` would. oras's own reading differs
// for a host pinned to config.json, which is how an anonymous deploy's login
// is kept out of the user's keychain: the image pushed, and every site and
// source-map push after it presented the keychain's stale entry and got 401.
func newRegistryRepository(what, repository string) (*ocirepo.Repository, error) {
	repo, err := remote.NewRepository(repository)
	if err != nil {
		return nil, fmt.Errorf("%s repository %q: %w", what, repository, err)
	}
	repo.PlainHTTP = plainHTTPRegistry(repo.Reference.Registry)
	credential, err := dockercred.Credential()
	if err != nil {
		return nil, fmt.Errorf("read docker credentials: %w", err)
	}
	return ocirepo.New(repo, credential), nil
}

// pushStaticSite is the transport-agnostic half, so it runs against any
// oras target (an in-memory store in tests). The manifest is composed here
// rather than by oras.PackManifest so its digest is a pure function of the
// layer: a re-push of an unchanged site returns the same release digest even
// when the target answers "already exists".
func pushStaticSite(ctx context.Context, target content.Pusher, layer []byte) (string, error) {
	desc, err := pushArtifact(ctx, target, StaticSiteArtifactType, StaticSiteLayerMediaType, nil, layer)
	if err != nil {
		return "", err
	}
	return desc.Digest.String(), nil
}

// pushArtifact pushes a one-layer OCI artifact: the layer blob, the empty
// config, and a manifest whose bytes are a pure function of (artifactType,
// layer media type, annotations, layer). Nothing time- or host-dependent is
// in it, so the same inputs always produce the same manifest digest. The
// manifest descriptor is returned so a caller can tag it.
func pushArtifact(ctx context.Context, target content.Pusher, artifactType, layerMediaType string, annotations map[string]string, layer []byte) (ocispec.Descriptor, error) {
	// The bytes are hostedbundle's, the one composer every producer of a
	// site release shares (a control plane publishing a site it owns
	// included), so their digests cannot drift.
	art, err := hostedbundle.OneLayerArtifact(artifactType, layerMediaType, annotations, layer)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	manifestDesc := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, art.Manifest)
	manifestDesc.ArtifactType = artifactType
	// The blobs go up together: each is two registry round trips (~0.6-1.4s
	// on the hosted registry, the empty config's as long as the layer's), and
	// nothing orders them. The manifest goes last, once every blob it names
	// is in, so no tag or digest ever resolves to an incomplete artifact.
	if err := pushBlobsConcurrently(ctx, target, art.Blobs); err != nil {
		return ocispec.Descriptor{}, err
	}
	if err := pushBlob(ctx, target, hostedbundle.Blob{Descriptor: manifestDesc, Data: art.Manifest}); err != nil {
		return ocispec.Descriptor{}, err
	}
	return manifestDesc, nil
}

// pushBlobsConcurrently pushes blobs at once and returns the first failure in
// blobs' order, after every push has returned.
func pushBlobsConcurrently(ctx context.Context, target content.Pusher, blobs []hostedbundle.Blob) error {
	errs := make([]error, len(blobs))
	var wg sync.WaitGroup
	for i, blob := range blobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = pushBlob(ctx, target, blob)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// pushBlob pushes one blob; one the target already holds is pushed.
func pushBlob(ctx context.Context, target content.Pusher, blob hostedbundle.Blob) error {
	if err := target.Push(ctx, blob.Descriptor, bytes.NewReader(blob.Data)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return fmt.Errorf("push %s: %w", blob.Descriptor.MediaType, err)
	}
	return nil
}

// plainHTTPRegistry reports the registries reached over plain HTTP: the
// loopback and *.localhost names a local k3d registry is published under.
func plainHTTPRegistry(host string) bool {
	h := host
	if i := strings.LastIndex(h, ":"); i >= 0 {
		h = h[:i]
	}
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasPrefix(h, "127.") || h == "host.k3d.internal"
}
