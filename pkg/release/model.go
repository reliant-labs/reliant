package release

// Models in the release ledger (docs/proposals/ml-mvp.md §2.1–2.2).
//
// A model is recorded with the shapes the ledger already has, so no reader —
// a control plane decoding release documents strictly with an older forge
// included — meets a field or a kind it predates. Each declared model is a
// variant artifact (cover.go) of kind oci:
//
//	<ModelPack repository>#model:<name>     digest under "model:<name>"     the model's identity
//	<modelcar repository>#modelcar:<name>   digest under "modelcar:<name>"  the image KServe runs
//
// Variant mode keeps both out of [Release.SharedDigests]: a model digest is
// never pinned onto a workload. ModelPack data is exempt from SBOM and
// vulnerability gates; runnable modelcar images are scanned and gated. A control
// plane tells a model from any other OCI artifact by the variant key alone
// (`kind = 'oci' AND mode = 'variant' AND variant LIKE 'model:%'`), a column
// it already stores.

import (
	"sort"
	"strings"
)

// ModelVariantPrefix and ModelcarVariantPrefix prefix the variant key of a
// model's ModelPack and modelcar artifacts.
const (
	ModelVariantPrefix    = "model:"
	ModelcarVariantPrefix = "modelcar:"
)

// ModelVariant is the variant key of model name's ModelPack artifact.
func ModelVariant(name string) string { return ModelVariantPrefix + name }

// ModelcarVariant is the variant key of model name's modelcar image artifact.
func ModelcarVariant(name string) string { return ModelcarVariantPrefix + name }

// ModelArtifact is the ledger entry recording one digest of a model: the
// variant artifact `repository#variant` with digest under variant.
func ModelArtifact(repository, variant, digest string, platforms []string) (string, Artifact) {
	return VariantArtifactName(repository, variant), Artifact{
		Kind: KindOCI, Mode: ModeVariant, Digests: map[string]string{variant: digest}, Platforms: platforms,
	}
}

// ModelRecord is one model a release carries, read back from its artifacts.
type ModelRecord struct {
	Name       string `json:"name"`
	Repository string `json:"repository"`
	// Digest is the ModelPack manifest digest: the model's identity.
	Digest string `json:"digest"`
	// The modelcar image built from the same files, when the model declares one.
	ModelcarRepository string `json:"modelcar_repository,omitempty"`
	ModelcarDigest     string `json:"modelcar_digest,omitempty"`
}

// Models is every model the release records, sorted by name. A modelcar
// artifact whose model has no ModelPack entry is not a model and is skipped.
func (r Release) Models() []ModelRecord {
	byName := map[string]*ModelRecord{}
	cars := map[string][2]string{}
	for name, a := range r.Artifacts {
		repo, variant, ok := SplitVariantArtifactName(name)
		if !ok || a.Kind != KindOCI || a.Mode != ModeVariant || a.Digests[variant] == "" {
			continue
		}
		switch {
		case strings.HasPrefix(variant, ModelVariantPrefix):
			model := strings.TrimPrefix(variant, ModelVariantPrefix)
			byName[model] = &ModelRecord{Name: model, Repository: repo, Digest: a.Digests[variant]}
		case strings.HasPrefix(variant, ModelcarVariantPrefix):
			cars[strings.TrimPrefix(variant, ModelcarVariantPrefix)] = [2]string{repo, a.Digests[variant]}
		}
	}
	out := make([]ModelRecord, 0, len(byName))
	for name, m := range byName {
		if c, ok := cars[name]; ok {
			m.ModelcarRepository, m.ModelcarDigest = c[0], c[1]
		}
		out = append(out, *m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// IsModelArtifactName reports whether name is a model's ledger entry (its
// ModelPack or its modelcar image), which is not a workload image.
func IsModelArtifactName(name string) bool {
	_, variant, ok := SplitVariantArtifactName(name)
	return ok && (strings.HasPrefix(variant, ModelVariantPrefix) || strings.HasPrefix(variant, ModelcarVariantPrefix))
}
