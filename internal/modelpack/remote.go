package modelpack

import (
	"context"
	"fmt"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/retry"

	"github.com/reliant-labs/forge/internal/dockercred"
)

// NewRepository opens repository (`host/path`, no tag or digest) with the
// credential `docker push` would present (internal/dockercred). Loopback and
// *.localhost registries are reached over plain HTTP, as a local k3d
// registry is published.
func NewRepository(repository string) (*remote.Repository, error) {
	if strings.ContainsAny(repository, "@") || strings.Contains(repository[strings.LastIndex(repository, "/")+1:], ":") {
		return nil, fmt.Errorf("repository %q must name a repository with no tag or digest", repository)
	}
	repo, err := remote.NewRepository(repository)
	if err != nil {
		return nil, fmt.Errorf("model repository %q: %w", repository, err)
	}
	repo.PlainHTTP = plainHTTP(repo.Reference.Registry)
	credential, err := dockercred.Credential()
	if err != nil {
		return nil, fmt.Errorf("read docker credentials: %w", err)
	}
	repo.Client = &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache(), Credential: credential}
	return repo, nil
}

// ResolveDigest resolves a digest-pinned reference (`repo@sha256:…`) in its
// registry and returns the manifest digest the registry holds. A tag is
// refused: a release never records one.
func ResolveDigest(ctx context.Context, ref string) (string, error) {
	at := strings.LastIndex(ref, "@")
	if at < 0 {
		return "", fmt.Errorf("%s is not digest-pinned: a model is recorded by digest, never by tag", ref)
	}
	repo, err := NewRepository(ref[:at])
	if err != nil {
		return "", err
	}
	desc, err := repo.Resolve(ctx, ref[at+1:])
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", ref, err)
	}
	return desc.Digest.String(), nil
}

// VerifyModelcarRef proves the modelcar image carRef holds the files of the
// ModelPack packRef under /models (VerifyModelcar), both digest-pinned and
// read from their registries with docker's credentials. Layers already read
// on this machine are not streamed again (DefaultLayerCache).
func VerifyModelcarRef(ctx context.Context, packRef, carRef string) error {
	packRepo, packDesc, err := resolvePinned(ctx, "ModelPack", packRef)
	if err != nil {
		return err
	}
	want, err := ManifestFiles(ctx, packRepo, packDesc)
	if err != nil {
		return fmt.Errorf("ModelPack %s: %w", packRef, err)
	}
	carRepo, carDesc, err := resolvePinned(ctx, "modelcar", carRef)
	if err != nil {
		return err
	}
	return VerifyModelcar(ctx, carRepo, carDesc, want, DefaultLayerCache())
}

// resolvePinned opens ref's repository and resolves its digest there.
func resolvePinned(ctx context.Context, what, ref string) (*remote.Repository, ocispec.Descriptor, error) {
	at := strings.LastIndex(ref, "@")
	if at < 0 {
		return nil, ocispec.Descriptor{}, fmt.Errorf("%s %s is not digest-pinned", what, ref)
	}
	repo, err := NewRepository(ref[:at])
	if err != nil {
		return nil, ocispec.Descriptor{}, err
	}
	desc, err := repo.Resolve(ctx, ref[at+1:])
	if err != nil {
		return nil, ocispec.Descriptor{}, fmt.Errorf("resolve %s %s: %w", what, ref, err)
	}
	if desc.Digest.String() != ref[at+1:] {
		return nil, ocispec.Descriptor{}, fmt.Errorf("registry holds %s for %s %s", desc.Digest, what, ref)
	}
	return repo, desc, nil
}

func plainHTTP(host string) bool {
	h := host
	if i := strings.LastIndex(h, ":"); i >= 0 {
		h = h[:i]
	}
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasPrefix(h, "127.") || h == "host.k3d.internal"
}
