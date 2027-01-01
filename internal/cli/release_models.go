package cli

// The models a release records (docs/proposals/ml-mvp.md §2.1–2.2): every
// forge.Model the env declares becomes ledger entries at the cut, in the
// shape pkg/release/model.go documents — the ModelPack digest (the model's
// identity) and, when declared, the modelcar image digest, each an oci
// variant artifact. Both cut paths call it: a legacy `forge env build
// --release` and a snapshot composition seal.
//
// Fail closed: a reference that is not digest-pinned, or whose digest its
// registry does not hold, refuses the cut. Never a tag, and never the
// ModelPack digest standing in for the modelcar image.
//
// The cut also proves the pairing (ml-mvp §2.2): the modelcar image holds
// exactly the ModelPack's files under /models, by path, size and SHA-256
// (modelpack.VerifyModelcar), so a release never pairs a modelcar of other
// weights with the ModelPack it records. The first differing file refuses the
// cut, as a missing digest does.
//
// Not provable at a cut: that the KServe serving the release keeps the
// modelcar's immutable image reference. That is the cluster's controller, not
// the registry; TestE2EMLServingKServeCPU proves it against the pinned KServe
// chart (the predictor's modelcar container runs repository@sha256:…).

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/modelpack"
	"github.com/reliant-labs/forge/pkg/release"
)

// modelDigestResolver resolves a digest-pinned ModelPack reference in its
// registry. A seam: tests answer without a network.
var modelDigestResolver = modelpack.ResolveDigest

// modelcarVerifier proves a modelcar image holds its ModelPack's files. A
// seam: tests answer without a network.
var modelcarVerifier = modelpack.VerifyModelcarRef

// splitPinnedRef splits `repository@sha256:…` with no tag; anything else is
// refused, naming what.
func splitPinnedRef(what, ref string) (repository, digest string, err error) {
	at := strings.LastIndex(ref, "@")
	if at <= 0 || !release.ValidDigest(ref[at+1:]) {
		return "", "", fmt.Errorf("%s %q is not digest-pinned (repository@sha256:<64 hex>): a release never records a tag", what, ref)
	}
	repository = ref[:at]
	if strings.Contains(repository[strings.LastIndex(repository, "/")+1:], ":") {
		return "", "", fmt.Errorf("%s %q carries a tag beside its digest: declare the bare repository@sha256:… so the record cannot be read as the tag", what, ref)
	}
	return repository, ref[at+1:], nil
}

// harvestModelArtifacts is the ledger entries for the env's declared models,
// each digest verified in its registry. Empty when the env declares none.
func harvestModelArtifacts(ctx context.Context, entities *KCLEntities) (map[string]release.Artifact, error) {
	out := map[string]release.Artifact{}
	if entities == nil {
		return out, nil
	}
	for _, m := range entities.Models {
		repo, digest, err := splitPinnedRef("model "+m.Name+" ref", m.Ref)
		if err != nil {
			return nil, err
		}
		got, err := modelDigestResolver(ctx, m.Ref)
		if err != nil {
			return nil, fmt.Errorf("model %s: verify ModelPack %s: %w", m.Name, m.Ref, err)
		}
		if got != digest {
			return nil, fmt.Errorf("model %s: registry holds %s for %s, not the declared digest", m.Name, got, m.Ref)
		}
		name, a := release.ModelArtifact(repo, release.ModelVariant(m.Name), digest, nil)
		out[name] = a
		if m.Modelcar == "" {
			continue
		}
		carRepo, carDigest, err := splitPinnedRef("model "+m.Name+" modelcar", m.Modelcar)
		if err != nil {
			return nil, err
		}
		if carRepo == repo && carDigest == digest {
			return nil, fmt.Errorf("model %s: modelcar is the ModelPack itself; the modelcar is the runnable image built from the model's files, recorded separately", m.Name)
		}
		got, platforms, err := externalImageDigestResolver(ctx, m.Modelcar)
		if err != nil {
			return nil, fmt.Errorf("model %s: verify modelcar %s: %w", m.Name, m.Modelcar, err)
		}
		if got != carDigest {
			return nil, fmt.Errorf("model %s: registry holds %s for modelcar %s, not the declared digest", m.Name, got, m.Modelcar)
		}
		if err := modelcarVerifier(ctx, m.Ref, m.Modelcar); err != nil {
			return nil, fmt.Errorf("model %s: modelcar %s does not hold the files of ModelPack %s: %w", m.Name, m.Modelcar, m.Ref, err)
		}
		name, a = release.ModelArtifact(carRepo, release.ModelcarVariant(m.Name), carDigest, platforms)
		out[name] = a
	}
	return out, nil
}

// renderModelRecords prints one line per model: its name, the ModelPack
// reference (the model's identity) and the modelcar image, when recorded.
func renderModelRecords(w io.Writer, indent string, models []release.ModelRecord) {
	for _, m := range models {
		line := fmt.Sprintf("%s%s  %s@%s", indent, m.Name, m.Repository, m.Digest)
		if m.ModelcarDigest != "" {
			line += fmt.Sprintf("  modelcar %s@%s", m.ModelcarRepository, m.ModelcarDigest)
		}
		fmt.Fprintln(w, line)
	}
}

// statusReleaseModelsTimeout bounds the ledger read `forge obs status` adds
// for the release in force: a slow ledger costs the models line, never the status.
const statusReleaseModelsTimeout = 10 * time.Second

// statusReleaseModels fills the models the release in force records. Best
// effort and silent: the models are an annotation on the release line, and a
// ledger that cannot be read must not turn a status partial.
func statusReleaseModels(ctx context.Context, d obsDeps, env string, doc *obsStatusDoc) {
	r := doc.CurrentRelease
	if r == nil || r.Version == "" || d.ReleaseModels == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, statusReleaseModelsTimeout)
	defer cancel()
	if models, err := d.ReleaseModels(ctx, env, r.Version); err == nil && len(models) > 0 {
		r.Models = models
	}
}

// releaseModelsOf reads the models release version of env records, from
// env's ledger: a local timeline holds every release whole, a control plane
// answers for one release (releasesBackend.Release).
func releaseModelsOf(ctx context.Context, env, version string) ([]release.ModelRecord, error) {
	b, err := openReleasesBackend(ctx, env)
	if err != nil {
		return nil, err
	}
	if b.Release != nil {
		r, err := b.Release(ctx, version)
		if err != nil || r == nil {
			return nil, err
		}
		return r.Models(), nil
	}
	data, err := b.Source.Load(ctx, env, time.Time{})
	if err != nil {
		return nil, err
	}
	for _, r := range data.Releases {
		if r.Version == version {
			return r.Models(), nil
		}
	}
	return nil, nil
}

// envReleasesOnlyModels reports whether the env's release content is its
// declared models alone: no workload or frontend, at least one forge.Model.
// Such an env builds and pushes nothing, and its cut records the models.
func envReleasesOnlyModels(e *KCLEntities) bool {
	return e != nil && len(e.Models) > 0 && len(e.Workloads) == 0 && len(e.Frontends) == 0
}

// allArtifactsNotApplicable reports whether rel names at least one artifact
// and every one is something no SBOM describes (release.SBOMNotApplicable):
// a release of ModelPacks with no modelcar. A release naming nothing is not
// one.
func allArtifactsNotApplicable(rel *release.Release) bool {
	if rel == nil || len(rel.Artifacts) == 0 {
		return false
	}
	for name, a := range rel.Artifacts {
		if _, na := release.SBOMNotApplicable(name, a); !na {
			return false
		}
	}
	return true
}

// releaseOnlyModels reports whether every artifact r names is a model's
// ledger entry (and it names at least one).
func releaseOnlyModels(r release.Release) bool {
	if len(r.Artifacts) == 0 {
		return false
	}
	for name := range r.Artifacts {
		if !release.IsModelArtifactName(name) {
			return false
		}
	}
	return true
}

// releaseArtifactSummary names what a release holds, counting model entries
// apart from other artifacts of their kind ("npm", "oci model").
func releaseArtifactSummary(r release.Release) []string {
	seen := map[string]bool{}
	for name, a := range r.Artifacts {
		k := string(a.Kind)
		if release.IsModelArtifactName(name) {
			k = "model"
		} else if _, maps := release.SourcemapsFrontend(name); maps {
			k = "source maps"
		}
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
