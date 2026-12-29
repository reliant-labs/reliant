package deploytarget

// A mobile app's debug files as an OCI artifact in the platform registry.
//
// # THE ARTIFACT FORMAT (the contract the control plane's issue grouping reads)
//
//	repository    <registry host>/<org>/<project>/<app>-symbols
//	              = release.ClientSymbolsRepository(<project push base>, <app>)
//	tag           <build>   (release.ClientSymbolsTag)
//	manifest      OCI image manifest, schemaVersion 2
//	  artifactType  application/vnd.forge.client-symbols.v1          ClientSymbolsArtifactType
//	  config        the OCI empty descriptor
//	  layers[0]     application/vnd.forge.client-symbols.v1.tar+gzip ClientSymbolsLayerMediaType
//	  annotations   dev.forge.client_symbols.app / .build / .project
//
// The single layer is a deterministic tar.gz (packTree: sorted entries, zero
// timestamps and owners) of one build's files as pkg/symbolicate.Assemble
// lays them out:
//
//	manifest.json                 forge.dev/client-symbols/v1 (symbolicate.Manifest)
//	dsym/<uuid>/<binary>          a dSYM's DWARF file (and <binary>.names)
//	mapping/mapping.txt           the R8 / ProGuard mapping
//	sourcemap/<bundle>.map        a bundle's source map
//
// A reader extracts the layer and opens it with symbolicate.OpenBuild; the
// manifest lists every file with its sha256 (symbolicate.CheckBuild).

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/internal/hostedimage"
)

const (
	// ClientSymbolsArtifactType is the OCI artifactType of an app build's
	// debug files.
	ClientSymbolsArtifactType = "application/vnd.forge.client-symbols.v1"
	// ClientSymbolsLayerMediaType is its single layer.
	ClientSymbolsLayerMediaType = "application/vnd.forge.client-symbols.v1.tar+gzip"

	// The manifest annotations repeat the manifest.json identity on the OCI
	// manifest, so a registry listing tells artifacts apart without pulling one.

	// ClientSymbolsAnnotationApp is the app the debug files belong to.
	ClientSymbolsAnnotationApp = "dev.forge.client_symbols.app"
	// ClientSymbolsAnnotationBuild is the build they belong to.
	ClientSymbolsAnnotationBuild = "dev.forge.client_symbols.build"
	// ClientSymbolsAnnotationProject is the forge project the app reports into.
	ClientSymbolsAnnotationProject = "dev.forge.client_symbols.project"
)

// PackClientSymbols packs an assembled build directory into the artifact's
// layer.
func PackClientSymbols(dir string) ([]byte, error) {
	return packTree(dir, "client symbols artifact", "the build holds no debug file to file")
}

// ClientSymbolsAnnotations are the manifest annotations of a build's
// artifact.
func ClientSymbolsAnnotations(project, app, build string) map[string]string {
	return map[string]string{
		ClientSymbolsAnnotationApp:     app,
		ClientSymbolsAnnotationBuild:   build,
		ClientSymbolsAnnotationProject: project,
	}
}

// pushClientSymbols is the transport-agnostic half: it pushes and then tags,
// so a tag never names an incomplete artifact.
func pushClientSymbols(ctx context.Context, target sourcemapsTarget, tag string, annotations map[string]string, layer []byte) (string, error) {
	desc, err := pushArtifact(ctx, target, ClientSymbolsArtifactType, ClientSymbolsLayerMediaType, annotations, layer)
	if err != nil {
		return "", err
	}
	if err := target.Tag(ctx, desc, tag); err != nil {
		return "", fmt.Errorf("tag %s: %w", tag, err)
	}
	return desc.Digest.String(), nil
}

// PushClientSymbolsArtifact pushes a packed build to repository under tag and
// returns the manifest digest. Credentials come from the ambient docker
// credential store; a failed push is a *hostedimage.PushError naming
// repository.
func PushClientSymbolsArtifact(ctx context.Context, repository, tag string, annotations map[string]string, layer []byte) (string, error) {
	repo, err := newRegistryRepository("client symbols", repository)
	if err != nil {
		return "", err
	}
	digest, err := pushClientSymbols(ctx, repo, tag, annotations, layer)
	if err != nil {
		return "", &hostedimage.PushError{Repository: repository, Err: err}
	}
	return digest, nil
}

// ListClientSymbolsTags lists the builds filed in repository.
func ListClientSymbolsTags(ctx context.Context, repository string) ([]string, error) {
	repo, err := newRegistryRepository("client symbols", repository)
	if err != nil {
		return nil, err
	}
	var tags []string
	err = repo.Tags(ctx, "", func(page []string) error {
		tags = append(tags, page...)
		return nil
	})
	return tags, err
}
