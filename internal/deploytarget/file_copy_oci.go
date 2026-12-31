package deploytarget

// A release's FILE artifact, kept as an OCI artifact (release.FileCopy).
//
// A file a build declares as an output (a Supabase functions bundle, a
// Vercel prebuilt archive, a CLI tarball) is recorded in the release by hash.
// The bytes stay wherever the build left them, which is only the checkout
// that built the release: a deploy of an earlier release from a newer
// checkout — a rollback — had nothing to hand its hook. So the cut keeps a
// copy, and for an env whose ledger is a control plane the copy goes to its
// platform registry, beside the project's images and source maps:
//
//	repository    <registry host>/<org>/<project>/<workload>-files
//	              = release.FileCopyRepository(<project push base>, <workload>)
//	tag           the release version, when it is a valid OCI tag (a
//	              convenience for `oras pull`; the digest is the identity)
//	manifest      OCI image manifest, schemaVersion 2
//	  artifactType  application/vnd.forge.file.v1        release.FileCopyArtifactType
//	  config        the OCI empty descriptor
//	  layers[0]     application/vnd.forge.file.layer.v1  release.FileCopyLayerMediaType
//	                THE FILE ITSELF, unchanged, so its digest is the
//	                release's Integrity for the file; annotated
//	                org.opencontainers.image.title = the file's base name,
//	                which is where `oras pull` reads the name to write
//	  annotations   org.opencontainers.image.created = 1970-01-01T00:00:00Z (pinned)
//
// The manifest is a pure function of the file's digest, size and name (the
// composer is hostedbundle.OneLayerManifest, shared with site releases), so
// re-cutting a release over the same bytes pushes nothing new. The layer is
// STREAMED from disk, never read whole: an installer or an app bundle can be
// gigabytes.
//
// Because the layer's digest IS the file's Integrity, a reader needs only the
// repository and the release's Integrity to fetch the bytes: the recorded ref
// (repository@manifest digest) says where, and the blob is fetched by the
// hash the release already names, then verified against it again.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"

	"github.com/reliant-labs/forge/internal/hostedimage"
	"github.com/reliant-labs/forge/pkg/hostedbundle"
	"github.com/reliant-labs/forge/pkg/release"
)

// FileCopySource is one file a cut keeps a copy of.
type FileCopySource struct {
	// Path is the file on disk.
	Path string
	// Integrity is the release's hash of it ("sha256:<hex>"), and so the
	// layer's digest; Size is its length.
	Integrity string
	Size      int64
	// Tag, when a valid OCI tag, is set on the manifest too (the release
	// version); "" or an invalid tag sets none.
	Tag string
}

// fileCopyTarget is what pushing a copy needs of a registry.
type fileCopyTarget interface {
	content.Pusher
	content.Tagger
}

// tagPattern is the OCI distribution tag grammar.
var tagPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)

// PushFileCopy pushes f to repository as a file copy and returns its
// reference, `repository@sha256:<manifest digest>`. Credentials come from the
// ambient docker credential store, as for a static site, and a failed push is
// a *hostedimage.PushError naming repository.
func PushFileCopy(ctx context.Context, repository string, f FileCopySource) (string, error) {
	repo, err := newRegistryRepository("file copy", repository)
	if err != nil {
		return "", err
	}
	manifest, err := pushFileCopy(ctx, repo, f)
	if err != nil {
		return "", &hostedimage.PushError{Repository: repository, Err: err}
	}
	return repository + "@" + manifest, nil
}

// pushFileCopy is the transport-agnostic half: the layer streamed from disk,
// the empty config, the manifest, then the tag.
func pushFileCopy(ctx context.Context, target fileCopyTarget, f FileCopySource) (string, error) {
	d, err := digest.Parse(f.Integrity)
	if err != nil || d.Algorithm() != digest.SHA256 {
		return "", fmt.Errorf("%w: file %s: integrity %q is not a sha256 digest", release.ErrInvalid, f.Path, f.Integrity)
	}
	if f.Size <= 0 {
		return "", fmt.Errorf("%w: file %s: size %d (an empty file has nothing to keep)", release.ErrInvalid, f.Path, f.Size)
	}
	// The title rides the LAYER, where `oras pull` reads a file's name.
	layer := ocispec.Descriptor{MediaType: release.FileCopyLayerMediaType, Digest: d, Size: f.Size,
		Annotations: map[string]string{ocispec.AnnotationTitle: filepath.Base(f.Path)}}
	src, err := os.Open(f.Path) //nolint:gosec // a file the project's own build outputs declared
	if err != nil {
		return "", err
	}
	// The registry verifies the uploaded bytes against the digest, so a
	// file rebuilt since the cut hashed it is refused, never filed under
	// the release's digest.
	err = target.Push(ctx, layer, src)
	_ = src.Close()
	if err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return "", fmt.Errorf("push %s: %w", layer.MediaType, err)
	}
	if err := target.Push(ctx, ocispec.DescriptorEmptyJSON, bytes.NewReader(ocispec.DescriptorEmptyJSON.Data)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return "", fmt.Errorf("push %s: %w", ocispec.DescriptorEmptyJSON.MediaType, err)
	}
	raw, err := hostedbundle.OneLayerManifest(release.FileCopyArtifactType, layer, nil)
	if err != nil {
		return "", err
	}
	manifestDesc := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, raw)
	manifestDesc.ArtifactType = release.FileCopyArtifactType
	if err := target.Push(ctx, manifestDesc, bytes.NewReader(raw)); err != nil && !errors.Is(err, errdef.ErrAlreadyExists) {
		return "", fmt.Errorf("push %s: %w", manifestDesc.MediaType, err)
	}
	if tagPattern.MatchString(f.Tag) {
		if err := target.Tag(ctx, manifestDesc, f.Tag); err != nil {
			return "", fmt.Errorf("tag %s: %w", f.Tag, err)
		}
	}
	return manifestDesc.Digest.String(), nil
}

// FetchFileCopy writes the bytes of the file whose hash is integrity, from
// repository, to w, verified against integrity as they are read. size is the
// file's length when the release recorded it, else 0 (the registry is asked).
func FetchFileCopy(ctx context.Context, repository, integrity string, size int64, w io.Writer) error {
	repo, err := newRegistryRepository("file copy", repository)
	if err != nil {
		return err
	}
	if err := fetchFileCopy(ctx, repo.Blobs(), integrity, size, w); err != nil {
		return fmt.Errorf("fetch %s@%s: %w", repository, integrity, err)
	}
	return nil
}

// fileCopyBlobs is what fetching a copy needs of a registry: its blobs.
type fileCopyBlobs interface {
	content.Fetcher
	content.Resolver
}

func fetchFileCopy(ctx context.Context, blobs fileCopyBlobs, integrity string, size int64, w io.Writer) error {
	d, err := digest.Parse(integrity)
	if err != nil || d.Algorithm() != digest.SHA256 {
		return fmt.Errorf("%w: integrity %q is not a sha256 digest", release.ErrInvalid, integrity)
	}
	desc := ocispec.Descriptor{MediaType: release.FileCopyLayerMediaType, Digest: d, Size: size}
	if size <= 0 {
		// A hosted ledger may not return the size (it is sent ahead of the
		// control plane storing it): ask the registry.
		if desc, err = blobs.Resolve(ctx, d.String()); err != nil {
			return err
		}
	}
	rc, err := blobs.Fetch(ctx, desc)
	if err != nil {
		return err
	}
	defer func() { _ = rc.Close() }()
	vr := content.NewVerifyReader(rc, desc)
	if _, err := io.Copy(w, vr); err != nil {
		return err
	}
	return vr.Verify()
}
