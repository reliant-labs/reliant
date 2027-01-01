package imagesign

import (
	"encoding/json"
	"strings"
	"time"
)

// BuildType is the SLSA buildType of the provenance forge env build --release
// attests: the document that says what each field means.
const BuildType = "https://github.com/reliant-labs/forge/blob/main/docs/slsa/release-cut-v1.md"

// BuilderID names forge as the builder; builder.version carries its release.
// The platform forge ran on (a CI provider and its OIDC subject, when forge
// knew them) is in internalParameters.ci: forge does not vouch for it.
const BuilderID = "https://github.com/reliant-labs/forge"

// BuildInput is what a cut knows about how one image was built, all of it
// already recorded on the release (its provenance, run and the artifact's
// BuiltFrom and InputsDigest).
type BuildInput struct {
	// Project, Env and Release name the cut.
	Project, Env, Release string
	// Repo ("github.com/acme/api") and Commit (full hex) are the source
	// the release was cut from; Tree is its tree hash, Dirty whether the
	// checkout had uncommitted changes.
	Repo, Commit, Tree string
	Dirty              bool
	// BuiltFromRepo and BuiltFromCommit are the checkout the image's own
	// build ran in, when it was not the project's (a ShellBuild's cwd).
	BuiltFromRepo, BuiltFromCommit string
	BuiltFromDirty                 bool
	// InputsDigest is the content address of the build's declared inputs.
	InputsDigest string
	// ForgeVersion is the forge that cut the release.
	ForgeVersion string
	// RunID and RunURL are the pipeline attempt that cut it; CIProvider and
	// CISubject the CI identity forge read (a claim, not a verification).
	RunID, RunURL, CIProvider, CISubject string
	// CutAt is when the release was cut.
	CutAt time.Time
}

// ProvenancePredicate is the SLSA v1 provenance predicate for one image of a
// cut (https://slsa.dev/spec/v1.0/provenance). The statement's subject — the
// image digest — is cosign's to fill. Fields forge does not know are left out
// rather than guessed.
func ProvenancePredicate(in BuildInput) ([]byte, error) {
	external := map[string]any{"project": in.Project, "env": in.Env, "release": in.Release}
	var deps []map[string]any
	if src := gitDependency(in.Repo, in.Commit); src != nil {
		external["source"] = src
		deps = append(deps, src)
	}
	if built := gitDependency(in.BuiltFromRepo, in.BuiltFromCommit); built != nil && in.BuiltFromCommit != in.Commit {
		deps = append(deps, built)
	}
	internal := map[string]any{"dirty": in.Dirty}
	if in.Tree != "" {
		internal["tree"] = in.Tree
	}
	if in.BuiltFromCommit != "" {
		internal["built_from_dirty"] = in.BuiltFromDirty
	}
	if in.InputsDigest != "" {
		internal["inputs_digest"] = in.InputsDigest
	}
	if in.CIProvider != "" || in.CISubject != "" {
		internal["ci"] = map[string]string{"provider": in.CIProvider, "subject": in.CISubject}
	}
	definition := map[string]any{"buildType": BuildType, "externalParameters": external, "internalParameters": internal}
	if len(deps) > 0 {
		definition["resolvedDependencies"] = deps
	}
	builder := map[string]any{"id": BuilderID}
	if in.ForgeVersion != "" {
		builder["version"] = map[string]string{"forge": in.ForgeVersion}
	}
	metadata := map[string]any{}
	if in.RunID != "" {
		metadata["invocationId"] = in.RunID
	}
	if !in.CutAt.IsZero() {
		metadata["startedOn"] = in.CutAt.UTC().Format(time.RFC3339)
	}
	run := map[string]any{"builder": builder}
	if len(metadata) > 0 {
		run["metadata"] = metadata
	}
	if in.RunURL != "" {
		run["byproducts"] = []map[string]string{{"name": "run", "uri": in.RunURL}}
	}
	return json.Marshal(map[string]any{"buildDefinition": definition, "runDetails": run})
}

// gitDependency is a SLSA ResourceDescriptor for a git commit, or nil when
// there is none to name.
func gitDependency(repo, commit string) map[string]any {
	if commit == "" {
		return nil
	}
	d := map[string]any{"digest": map[string]string{"gitCommit": commit}}
	if repo != "" {
		d["uri"] = "git+https://" + strings.TrimPrefix(strings.TrimPrefix(repo, "https://"), "http://")
	}
	return d
}
