package release

import (
	"fmt"
	"strings"
)

// FileCopy records where forge keeps a copy of a [KindFile] artifact's bytes,
// so that ANY later deploy of the release — a rollback from a checkout that
// never built it included — hands its hook exactly the bytes the release
// names, instead of whatever the checkout's build left on disk.
//
// It is EVIDENCE about the artifact, never part of its identity, exactly like
// [SBOMRef]: the Integrity hash names the bytes, and a re-cut of the same
// bytes that kept (or failed to keep) a copy somewhere else is the same
// release. Every reader re-hashes what it fetched against Integrity, so a
// copy can never stand in for different bytes.
//
// Where the copy lives follows the env's ledger, because that is who can
// deploy the release later:
//
//   - [FileCopyRegistry]: a control-plane env's platform registry, as a
//     one-layer OCI artifact (Ref) whose layer IS the file, so the layer's
//     digest is the file's Integrity. Any machine the control plane lets
//     deploy can fetch it.
//   - [FileCopyMachine]: this machine's ledger (content-addressed by
//     Integrity), for an env whose ledger is this machine's: the only
//     machine that can deploy it.
//   - [FileCopyNone]: no copy was kept, and Reason says why (the output
//     declared keep_copy = False, the workload's platform never takes a
//     build back, or every store refused it).
//
// Store is an OPEN vocabulary on read, like [SBOMRef.Status]: a reader
// tolerates a value a newer forge adds, and treats it as no copy it can use.
type FileCopy struct {
	Store string `json:"store"`
	// Ref is the registry copy, `<repository>@sha256:<manifest digest>`.
	// Set exactly for [FileCopyRegistry].
	Ref string `json:"ref,omitempty"`
	// Reason says why there is no copy, for [FileCopyNone], or why the
	// copy is not where the env's ledger would put it (a registry that
	// refused it, so it was kept on this machine instead).
	Reason string `json:"reason,omitempty"`
}

// FileCopy.Store values.
const (
	// FileCopyRegistry is a copy pushed to a registry as an OCI artifact.
	FileCopyRegistry = "registry"
	// FileCopyMachine is a copy in the machine ledger's file store.
	FileCopyMachine = "machine"
	// FileCopyNone records that no copy was kept, and Reason why.
	FileCopyNone = "none"
)

// Media types of a file copy in a registry (FileCopyRegistry). The manifest
// is a plain OCI 1.1 artifact: artifactType [FileCopyArtifactType], the empty
// config, and ONE layer of type [FileCopyLayerMediaType] holding the file's
// bytes unchanged — not a tarball — so the layer's digest is the file's
// Integrity and `oras pull` writes the file under its title annotation.
const (
	FileCopyArtifactType   = "application/vnd.forge.file.v1"
	FileCopyLayerMediaType = "application/vnd.forge.file.layer.v1"
)

// FileCopyRepositorySuffix ends the repository a workload's file copies are
// pushed to under a project's registry base:
// `<registry host>/<org>/<project>/<workload>-files`. A dash, not a dot, for
// the reason [SourcemapsRepositorySuffix] gives: the platform registry admits
// only RFC-1123 labels below the project, so the segment is an ordinary
// image-shaped name.
const FileCopyRepositorySuffix = "-files"

// FileCopyRepository is the repository a workload's file copies are pushed to
// under registryBase (`<registry host>/<org>/<project>`). The workload must be
// a lower-case RFC-1123 label short enough that the suffixed segment still is
// one.
func FileCopyRepository(registryBase, workload string) (string, error) {
	base := strings.TrimSuffix(strings.TrimSpace(registryBase), "/")
	if base == "" {
		return "", fmt.Errorf("a file copy needs a registry base (<host>/<org>/<project>) to be pushed under")
	}
	segment := workload + FileCopyRepositorySuffix
	if !labelPattern.MatchString(workload) || len(segment) > maxRepositoryLabel {
		return "", fmt.Errorf("workload %q cannot name a file copy repository: it must be a lower-case RFC-1123 label of at most %d characters (%q is the segment)",
			workload, maxRepositoryLabel-len(FileCopyRepositorySuffix), segment)
	}
	return base + "/" + segment, nil
}

// Kept reports whether the copy names bytes a reader can fetch: a registry
// copy with a ref, or a copy on the machine that kept it.
func (c *FileCopy) Kept() bool {
	if c == nil {
		return false
	}
	switch c.Store {
	case FileCopyRegistry:
		return c.Ref != ""
	case FileCopyMachine:
		return true
	}
	return false
}

// SplitRef splits a registry copy's Ref into its repository and manifest
// digest; ok is false when Ref is not `<repository>@sha256:<hex>`.
func (c *FileCopy) SplitRef() (repository, digest string, ok bool) {
	if c == nil {
		return "", "", false
	}
	repo, d, found := strings.Cut(c.Ref, "@")
	if !found || repo == "" || !ValidDigest(d) {
		return "", "", false
	}
	return repo, d, true
}

// Validate checks the invariants every value shares. Silent on a Store value
// it does not know (see the type doc). A nil copy is valid: none recorded.
func (c *FileCopy) Validate() error {
	if c == nil {
		return nil
	}
	if strings.TrimSpace(c.Store) == "" {
		return fmt.Errorf("file copy names no store")
	}
	if c.Ref != "" {
		if _, _, ok := c.SplitRef(); !ok {
			return fmt.Errorf("file copy ref %q is not <repository>@sha256:<hex>", c.Ref)
		}
	}
	switch c.Store {
	case FileCopyRegistry:
		if c.Ref == "" {
			return fmt.Errorf("a registry file copy names its ref")
		}
	case FileCopyMachine:
		if c.Ref != "" {
			return fmt.Errorf("a machine file copy carries no registry ref")
		}
	case FileCopyNone:
		if c.Ref != "" {
			return fmt.Errorf("a file copy that was not kept carries no ref")
		}
		if strings.TrimSpace(c.Reason) == "" {
			return fmt.Errorf("a file copy that was not kept says why (reason)")
		}
	}
	return nil
}
