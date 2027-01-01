package release

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ErrInvalid is wrapped by every validation failure in this package, so a
// backend can map "the caller sent a malformed release" to one status code
// without string-matching.
var ErrInvalid = errors.New("invalid release ledger entry")

// ErrReleaseConflict is returned when a version label is re-cut with a
// DIFFERENT artifact set. A version that meant two digest sets would void
// every guarantee promotion rests on, so it is refused rather than resolved.
var ErrReleaseConflict = errors.New("release version already names a different artifact set")

// SharedVariant is the sole Digests key of a Mode [ModeShared] artifact: one
// digest serves every environment.
const SharedVariant = "*"

// digestPattern is the canonical OCI content address. A tag is a mutable
// pointer and would silently void "the bytes that passed staging are the
// bytes in prod", so nothing else is admitted where a digest is expected.
var digestPattern = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// ValidDigest reports whether d is a canonical `sha256:<64 hex>` digest.
func ValidDigest(d string) bool { return digestPattern.MatchString(d) }

// ─── Kind ────────────────────────────────────────────────────────────────────

// Kind says WHAT an artifact is, and therefore how it is addressed and
// verified. Closed: see the package doc.
type Kind string

const (
	// KindOCI is a container image, addressed by digest alone.
	KindOCI Kind = "oci"
	// KindNPM is an npm package, addressed by version + integrity.
	KindNPM Kind = "npm"
	// KindGoModule is a Go module, addressed by version + go.sum hash.
	KindGoModule Kind = "gomod"
	// KindFile is a published file, addressed by version/URI + content hash.
	KindFile Kind = "file"
	// KindGit is source built at deploy time (a forge.GitSource frontend),
	// addressed by the commit its declared ref resolved to.
	KindGit Kind = "git"
)

// Kinds is the closed set, in a stable order (for error messages and for
// the hosted schema's CHECK, which must list exactly these).
var Kinds = []Kind{KindOCI, KindNPM, KindGoModule, KindFile, KindGit}

// Valid reports whether k is one of [Kinds].
func (k Kind) Valid() bool {
	for _, known := range Kinds {
		if k == known {
			return true
		}
	}
	return false
}

// UnmarshalJSON refuses an empty or unknown kind.
func (k *Kind) UnmarshalJSON(data []byte) error {
	return decodeClosed(data, "artifact kind", func(s string) bool { return Kind(s).Valid() }, kindNames(), (*string)(k))
}

func kindNames() []string {
	out := make([]string, len(Kinds))
	for i, k := range Kinds {
		out[i] = string(k)
	}
	return out
}

// ─── Mode ────────────────────────────────────────────────────────────────────

// Mode says how an artifact's identity is PINNED — a separate axis from
// [Kind]. Closed.
type Mode string

const (
	// ModeShared is built once, with one identity, and promoted byte-identical
	// to every environment. OCI digests live under [SharedVariant].
	ModeShared Mode = "shared"
	// ModeVariant means genuinely different per-environment builds (a
	// NEXT_PUBLIC_* baked at build time). Digests is keyed by variant name.
	ModeVariant Mode = "variant"
	// ModeSource is built from a pinned commit at deploy time; the identity
	// is [Artifact.Source]. Only [KindGit] uses it.
	ModeSource Mode = "source"
)

// Modes is the closed set.
var Modes = []Mode{ModeShared, ModeVariant, ModeSource}

// Valid reports whether m is one of [Modes].
func (m Mode) Valid() bool {
	for _, known := range Modes {
		if m == known {
			return true
		}
	}
	return false
}

// UnmarshalJSON refuses an empty or unknown mode.
func (m *Mode) UnmarshalJSON(data []byte) error {
	names := make([]string, len(Modes))
	for i, mode := range Modes {
		names[i] = string(mode)
	}
	return decodeClosed(data, "artifact mode", func(s string) bool { return Mode(s).Valid() }, names, (*string)(m))
}

// decodeClosed is the one strict decoder the three closed enums share.
func decodeClosed(data []byte, what string, valid func(string) bool, names []string, out *string) error {
	var s string
	if err := json.Unmarshal(data, &s); err != nil {
		return fmt.Errorf("%w: %s must be a string: %v", ErrInvalid, what, err)
	}
	if !valid(s) {
		return fmt.Errorf("%w: unknown %s %q (expected one of %s) — refusing to decode it as a default",
			ErrInvalid, what, s, strings.Join(names, ", "))
	}
	*out = s
	return nil
}

// ─── Artifact / Release ──────────────────────────────────────────────────────

// Git is a release's source provenance. Best-effort: empty on a non-git tree.
type Git struct {
	Commit string `json:"commit,omitempty"`
	Tag    string `json:"tag,omitempty"`
	// Dirty means the release was cut from a tree with uncommitted changes:
	// its bytes correspond to no reviewable commit.
	Dirty bool `json:"dirty,omitempty"`
}

// Source is the content-addressed identity of a source-built artifact.
type Source struct {
	// Repo is the repository the source is fetched from.
	Repo string `json:"repo"`
	// Ref is the tag/branch/sha as DECLARED (what a human edits).
	Ref string `json:"ref"`
	// Subdir is the path within the repo the component builds from.
	Subdir string `json:"subdir,omitempty"`
	// Commit is what Ref resolved to when the release was cut — the actual
	// content address.
	Commit string `json:"commit,omitempty"`
}

// Artifact is ONE thing a release froze. Which fields carry the identity
// depends on Kind and Mode; [Artifact.Validate] is the rule.
type Artifact struct {
	Kind Kind `json:"kind"`
	Mode Mode `json:"mode"`
	// Digests maps a variant key → canonical digest. OCI only: for
	// [ModeShared] the only key is [SharedVariant].
	Digests map[string]string `json:"digests,omitempty"`
	// Platforms is the OS/arch set the image manifest advertises.
	// Informational, and NOT part of the artifact's identity.
	Platforms []string `json:"platforms,omitempty"`
	// Source is set exactly for [ModeSource].
	Source *Source `json:"source,omitempty"`
	// Version is how a consumer ASKS for a non-OCI artifact. On an image it is
	// informational: a source map's build id, or, for a published image an env
	// that builds nothing declares, the tag or digest it declared.
	Version string `json:"version,omitempty"`
	// Integrity is how a consumer KNOWS they got the right bytes, in the
	// ecosystem's native hash format. Stored verbatim.
	Integrity string `json:"integrity,omitempty"`
	// URI locates the artifact when name+version does not (a download URL,
	// a non-default registry, or the registry an image was pushed to).
	URI string `json:"uri,omitempty"`
	// Size is a file artifact's length in bytes, beside its Integrity.
	// Informational, and NOT part of the identity (the hash names the
	// bytes); 0 when not recorded.
	Size int64 `json:"size,omitempty"`
	// BuiltFrom is the git checkout the artifact's build command ran in, when
	// that is a checkout forge can name — a ShellBuild's cwd. Informational
	// provenance like Platforms, and NOT part of the identity: the digest
	// names the bytes, this says where they were built.
	BuiltFrom *BuildSource `json:"built_from,omitempty"`
	// InputsDigest is the content address of what a ShellBuild that declares
	// `inputs` was built from: the declared files' content plus the step's
	// own declaration (command, cwd, env, built_images, platform, destination
	// repository), with the release tag left out where the declaration
	// composed it in, so the next release can compare it. A later release whose
	// inputs digest is equal reuses this artifact's image instead of running
	// the command again. Informational like BuiltFrom, and NOT part of the
	// identity. Empty for an artifact whose build declares no inputs, and on
	// a release recorded before it existed — either of which means rebuild.
	InputsDigest string `json:"inputs_digest,omitempty"`
	// CarriedFrom is the release whose image this artifact reuses because
	// its declared inputs were unchanged (see InputsDigest); empty when this
	// release's build produced the image. Informational, NOT identity.
	CarriedFrom string `json:"carried_from,omitempty"`
	// SBOM is evidence about the artifact, not part of its identity: a re-cut of
	// the same digests with a newer syft is the same release, never a conflict.
	// Nil on a release cut before forge recorded SBOMs, or with SBOMs off.
	SBOM *SBOMRef `json:"sbom,omitempty"`
	// Signature is evidence too: how the cut signed this image
	// (delivery_policy.signing with a customer key or keyless Sigstore).
	// Nil for an artifact the cut did not sign: signing off, a control
	// plane's env, not an image this project pushed, or a release cut
	// before forge signed images.
	Signature *SignatureRef `json:"signature,omitempty"`
	// Copy is where forge keeps a copy of a file artifact's bytes, so a
	// later deploy of the release gets them back from a checkout that never
	// built them ([FileCopy]). Evidence like SBOM, NOT identity. Nil on a
	// file recorded before forge kept copies, and on every other kind.
	Copy *FileCopy `json:"copy,omitempty"`
}

// BuildSource is the checkout an artifact was built in: its repository, HEAD
// and dirty flag at build time. Like [Provenance.Dirty] it is a claim the
// building machine makes, recorded as evidence.
//
// It is distinct from [Source], which PINS a source-mode artifact (the commit
// IS its identity). A BuildSource rides beside an image's digest and explains
// it; changing it does not change what the release ships.
type BuildSource struct {
	// Repo is the canonical remote ("github.com/org/repo"); "" when the
	// checkout had none.
	Repo string `json:"repo,omitempty"`
	// Commit is HEAD, full hex.
	Commit string `json:"commit"`
	// Dirty: the checkout had uncommitted changes when the build started.
	Dirty bool `json:"dirty,omitempty"`
}

// Validate enforces the per-kind addressing rules. name is used only in the
// error.
func (a Artifact) Validate(name string) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: artifact %q: %s", ErrInvalid, name, fmt.Sprintf(format, args...))
	}
	if name == "" {
		return fmt.Errorf("%w: artifact name is required", ErrInvalid)
	}
	if !a.Kind.Valid() {
		return bad("unknown kind %q (expected one of %s)", a.Kind, strings.Join(kindNames(), ", "))
	}
	if !a.Mode.Valid() {
		return bad("unknown mode %q", a.Mode)
	}
	switch a.Kind {
	case KindOCI:
		switch a.Mode {
		case ModeShared:
			if len(a.Digests) != 1 || a.Digests[SharedVariant] == "" {
				return bad("a shared image carries exactly one digest, under %q", SharedVariant)
			}
		case ModeVariant:
			if len(a.Digests) == 0 {
				return bad("a variant image carries at least one digest")
			}
			if _, ok := a.Digests[SharedVariant]; ok {
				return bad("a variant image may not use the shared key %q", SharedVariant)
			}
		default:
			return bad("an image is mode shared or variant, not %q", a.Mode)
		}
		for variant, d := range a.Digests {
			if variant == "" {
				return bad("empty variant key")
			}
			if !ValidDigest(d) {
				return bad("digest %q for variant %q is not a canonical sha256 digest", d, variant)
			}
		}
		if a.Source != nil {
			return bad("an image carries no source pin")
		}
	case KindGit:
		if a.Mode != ModeSource {
			return bad("a git artifact is mode source, not %q", a.Mode)
		}
		if a.Source == nil || a.Source.Repo == "" || a.Source.Ref == "" {
			return bad("a git artifact needs a source repo and ref")
		}
		if len(a.Digests) != 0 {
			return bad("a git artifact carries no digest")
		}
	default: // npm, gomod, file
		if a.Mode != ModeShared {
			return bad("a %s artifact is mode shared, not %q", a.Kind, a.Mode)
		}
		if len(a.Digests) != 0 {
			return bad("a %s artifact carries no image digest", a.Kind)
		}
		if a.Source != nil {
			return bad("a %s artifact carries no source pin", a.Kind)
		}
		if a.Version == "" && a.URI == "" {
			return bad("a %s artifact must be addressable: version or uri is required", a.Kind)
		}
	}
	if a.Mode == ModeSource && a.Kind != KindGit {
		return bad("mode source is only for kind git")
	}
	if a.BuiltFrom != nil {
		if a.Kind == KindGit {
			return bad("a git artifact's commit is its source pin; it carries no built_from")
		}
		if !ValidObjectID(a.BuiltFrom.Commit) {
			return bad("built_from commit %q is not a full git object id", a.BuiltFrom.Commit)
		}
	}
	if (a.InputsDigest != "" || a.CarriedFrom != "") && a.Kind != KindOCI {
		return bad("only an image records the inputs it was built from (inputs_digest, carried_from)")
	}
	if a.InputsDigest != "" && !ValidDigest(a.InputsDigest) {
		return bad("inputs_digest %q is not a canonical sha256 digest", a.InputsDigest)
	}
	if a.Size < 0 {
		return bad("size %d is negative", a.Size)
	}
	if err := a.SBOM.validate(); err != nil {
		return bad("%v", err)
	}
	if a.Signature != nil && a.Kind != KindOCI {
		return bad("only an image is signed (signature)")
	}
	if err := a.Signature.validate(); err != nil {
		return bad("%v", err)
	}
	if a.Copy != nil && a.Kind != KindFile {
		return bad("only a file artifact records a copy of its bytes (copy)")
	}
	if err := a.Copy.Validate(); err != nil {
		return bad("%v", err)
	}
	return nil
}

// SharedDigest returns the digest of a shared OCI artifact. Every other
// artifact answers ("", false) — that is the guard that keeps packages and
// source pins out of a pod spec without every caller remembering to check.
func (a Artifact) SharedDigest() (string, bool) {
	if a.Kind != KindOCI || a.Mode != ModeShared {
		return "", false
	}
	d, ok := a.Digests[SharedVariant]
	return d, ok && d != ""
}

// sameIdentity compares the fields that name the bytes. Platforms, Size,
// BuiltFrom, InputsDigest, CarriedFrom, SBOM, Signature and Copy are
// informational and deliberately excluded: re-stating a release with a
// different platform list, a file whose size a ledger did not keep, the same
// digests built in another checkout or carried from an earlier release, an
// SBOM a newer generator wrote, a signature a re-cut wrote, or a copy of the
// same file kept somewhere else, has not claimed different bytes.
func (a Artifact) sameIdentity(b Artifact) bool {
	if a.Kind != b.Kind || a.Mode != b.Mode || a.Version != b.Version ||
		a.Integrity != b.Integrity || a.URI != b.URI {
		return false
	}
	if len(a.Digests) != len(b.Digests) {
		return false
	}
	for k, v := range a.Digests {
		if b.Digests[k] != v {
			return false
		}
	}
	switch {
	case a.Source == nil && b.Source == nil:
		return true
	case a.Source == nil || b.Source == nil:
		return false
	default:
		return *a.Source == *b.Source
	}
}

// Release is an immutable, content-addressed set of artifacts under a
// version label.
type Release struct {
	// Version is the label ("v1.4.0"). Releases are ADDRESSED by it, in
	// every backend.
	Version string `json:"release"`
	// Project is the forge project (forge.yaml `name`) the version belongs
	// to. A version label is unique within a project, not across an org:
	// two projects may both cut v1.0.0. "" is a release recorded before
	// releases carried a project.
	Project string `json:"project,omitempty"`
	// Git is the legacy provenance view, kept filled from Provenance (see
	// SetProvenance) so readers that predate Provenance keep working.
	Git Git `json:"git"`
	// Provenance is where the release's images were built from. Nil on a
	// release recorded before it existed.
	Provenance *Provenance `json:"provenance,omitempty"`
	// Commits is the source history this release adds over the release it
	// was cut after ([CaptureCommitRange]). Nil when none was recorded: a
	// non-git tree, a forge that predates it, or a capture that failed. Like
	// Provenance it is evidence about the release and not part of its
	// identity — [Release.SameContent] ignores it.
	Commits *CommitRange `json:"commits,omitempty"`
	// Migrations is every migrations directory the release's artifacts
	// embed, as the files each held at the cut ([MigrationManifest]) — what
	// lets a cut and a deploy refuse a release an environment's schema has
	// already passed ([PassedMigrations]). Nil when none was recorded: a
	// release cut before it existed (until backfilled), or a project with no
	// migrations. Evidence like Commits: [Release.SameContent] ignores it.
	Migrations *MigrationManifest `json:"migrations,omitempty"`
	// Tests is the test report of the release's commit ([TestsRef]). Nil
	// on a release cut before forge recorded it, or cut by a ledger that
	// does not fill it at the cut. Evidence like Migrations, backfilled and
	// never replaced ([BackfillTests]): [Release.SameContent] ignores it.
	Tests *TestsRef `json:"tests,omitempty"`
	// CreatedAt is when the release was cut.
	CreatedAt time.Time `json:"created_at"`
	// CreatedBy is who cut it, when the backend knows (a hosted ledger
	// does; a file does not).
	CreatedBy string `json:"created_by,omitempty"`
	// Artifacts maps the bare artifact name (an image name, a package name,
	// a frontend name) → its identity.
	Artifacts map[string]Artifact `json:"artifacts"`
	// Catalog and SnapshotIntents freeze complete composition intent. Absent on
	// historical releases, which remain readable but are not snapshot candidates.
	Catalog         map[ArtifactID]SnapshotArtifact `json:"catalog,omitempty"`
	SnapshotIntents map[string]string               `json:"snapshot_intents,omitempty"`
	// Run is the pipeline attempt that cut the release, or the zero Run
	// when a human cut it. It is NOT part of the release's identity:
	// [Release.SameContent] ignores it, so a CI retry that re-cuts the
	// same bytes under a new run id is still an idempotent re-cut.
	Run Run `json:"run,omitempty"`
	// RecordOnly marks a release forge RECORDED rather than built: a
	// pipeline forge does not run built and deployed it, and `forge release
	// record` wrote down what it shipped. Such a release may name no
	// artifacts at all — a version (and usually a commit) is then its whole
	// content — and never carries forge composition (Catalog,
	// SnapshotIntents). Nothing forge applies may be bound to one: there is
	// no bundle to converge. Like Run it is evidence about the release, not
	// part of its identity; see [Release.SameContent] for what identifies a
	// version-only release.
	RecordOnly bool `json:"record_only,omitempty"`
	// SourceSBOM is the SBOM of the source tree the release was recorded
	// from, for a release whose artifacts carry none of their own: a
	// version-only record's lockfiles (`forge release record
	// --sbom-source`). Evidence like each Artifact.SBOM, NOT identity:
	// [Release.SameContent] ignores it, and [BackfillSBOMs] fills it but
	// never replaces it. A snapshot release refuses it, as it refuses
	// artifact SBOMs.
	SourceSBOM *SBOMRef `json:"source_sbom,omitempty"`
	// ComponentVersions are the versions of the separately versioned
	// products the release ships, name → version ({"reliant": "v1.60.0"}),
	// set by `forge env build <env> --release <v> --component-version
	// NAME=VERSION` (component_versions.go). Evidence, NOT identity:
	// [Release.SameContent] ignores them, and a ledger records them on a
	// release that has none and never replaces them
	// ([BackfillComponentVersions]). A snapshot release's document never
	// carries them: a hosted cut sends them beside it, as it does Migrations.
	ComponentVersions map[string]string `json:"component_versions,omitempty"`
	// PGO is which committed CPU profile each Go binary of the release's
	// images was compiled with, keyed by the image's artifact name: what a
	// deploy to an env that opts in to PGO reads to say the release was
	// built without it. Nil when none of its binaries had a profile, on a
	// release cut before it existed, and from a ledger that does not store
	// it. Evidence, NOT identity: [Release.SameContent] ignores it. A
	// snapshot release's document never carries it, like ComponentVersions.
	PGO map[string]ImagePGO `json:"pgo,omitempty"`
}

// VersionOnly reports whether the release names no artifacts at all: a
// record-only release whose identity is its version and commit.
func (r Release) VersionOnly() bool {
	return len(r.Artifacts) == 0 && len(r.Catalog) == 0
}

// SetProvenance records where the release was built from, and keeps the
// legacy Git view in step with it. A release is shared — promoted between
// envs, imported, shown to every member — so it never carries the build
// machine's checkout path ([Provenance.ForHosted]).
func (r *Release) SetProvenance(p Provenance) {
	p = p.ForHosted()
	r.Provenance = &p
	r.Git = p.Git()
}

// Validate checks the release and every artifact in it.
func (r Release) Validate() error {
	if strings.TrimSpace(r.Version) == "" {
		return fmt.Errorf("%w: release version is required", ErrInvalid)
	}
	if r.Provenance != nil {
		if err := r.Provenance.Validate(); err != nil {
			return fmt.Errorf("release %q: %w", r.Version, err)
		}
	}
	if r.Commits != nil {
		if err := r.Commits.Validate(); err != nil {
			return fmt.Errorf("release %q: %w", r.Version, err)
		}
		if r.Commits.BaseRelease == r.Version {
			return fmt.Errorf("%w: release %q names itself as the base of its commit range", ErrInvalid, r.Version)
		}
	}
	if r.Migrations != nil {
		if err := r.Migrations.Validate(); err != nil {
			return fmt.Errorf("release %q: %w", r.Version, err)
		}
	}
	if err := r.Tests.validate(); err != nil {
		return fmt.Errorf("%w: release %q: %v", ErrInvalid, r.Version, err)
	}
	if r.Tests != nil && r.Tests.Commit != "" && r.Git.Commit != "" && r.Tests.Commit != r.Git.Commit {
		return fmt.Errorf("%w: release %q is of commit %s and its test evidence of commit %s", ErrInvalid, r.Version, r.Git.Commit, r.Tests.Commit)
	}
	if err := r.Run.Validate(); err != nil {
		return fmt.Errorf("release %q: %w", r.Version, err)
	}
	if err := ValidatePGO(r.PGO); err != nil {
		return fmt.Errorf("release %q: %w", r.Version, err)
	}
	if err := ValidateComponentVersions(r.ComponentVersions); err != nil {
		return fmt.Errorf("release %q: %w", r.Version, err)
	}
	if len(r.SnapshotIntents) > 0 || len(r.Catalog) > 0 {
		if len(r.SnapshotIntents) == 0 || len(r.Catalog) == 0 {
			return fmt.Errorf("%w: snapshot intents and catalog must both be complete", ErrInvalid)
		}
		for env, d := range r.SnapshotIntents {
			if env == "" || !ValidDigest(d) {
				return fmt.Errorf("%w: invalid snapshot intent", ErrInvalid)
			}
		}
		for id, a := range r.Catalog {
			actual, err := ArtifactIdentity(a)
			if err != nil {
				return err
			}
			if actual != id {
				return fmt.Errorf("%w: catalog identity mismatch", ErrInvalid)
			}
		}
	}
	// A snapshot release travels to the control plane as a document the
	// server decodes STRICTLY into its pinned forge's Release, and forge
	// reads it back the same way (snapshotReleaseFromJSON), so a field an
	// older decoder predates refuses the whole document there. SBOMs ride
	// beside that document, never in it.
	if len(r.Catalog) > 0 || len(r.SnapshotIntents) > 0 {
		if r.SourceSBOM != nil {
			return fmt.Errorf("%w: release %q is a snapshot release and cannot carry a source SBOM: a snapshot release's SBOMs are recorded beside its document", ErrInvalid, r.Version)
		}
		for _, name := range r.ArtifactNames() {
			if r.Artifacts[name].SBOM != nil {
				return fmt.Errorf("%w: release %q is a snapshot release and cannot carry an SBOM on artifact %q: a snapshot release's SBOMs are recorded beside its document", ErrInvalid, r.Version, name)
			}
			// The same for a signature record, which a snapshot cut
			// never writes.
			if r.Artifacts[name].Signature != nil {
				return fmt.Errorf("%w: release %q is a snapshot release and cannot carry a signature record on artifact %q", ErrInvalid, r.Version, name)
			}
		}
	}
	if r.RecordOnly && (len(r.Catalog) > 0 || len(r.SnapshotIntents) > 0) {
		return fmt.Errorf("%w: release %q is record-only and cannot carry forge composition (catalog, snapshot intents)", ErrInvalid, r.Version)
	}
	// A FORGE-BUILT release that names nothing is a build that lost its
	// outputs, and stays refused. Only a release explicitly recorded from an
	// outside pipeline may be version-only.
	if err := r.SourceSBOM.validate(); err != nil {
		return fmt.Errorf("%w: release %q: source %v", ErrInvalid, r.Version, err)
	}
	if r.VersionOnly() && !r.RecordOnly {
		return fmt.Errorf("%w: release %q names no artifacts — a release that names nothing cannot be promoted", ErrInvalid, r.Version)
	}
	for _, name := range r.ArtifactNames() {
		if err := r.Artifacts[name].Validate(name); err != nil {
			return fmt.Errorf("release %q: %w", r.Version, err)
		}
		if err := validateVariantArtifact(name, r.Artifacts[name]); err != nil {
			return fmt.Errorf("release %q: %w", r.Version, err)
		}
	}
	return nil
}

// SameContent reports whether two releases name the same bytes: the same
// artifact set with the same identities. Provenance, timestamps and the
// evidence fields (Commits, Migrations, Tests, SBOMs, ComponentVersions, PGO) are
// not compared — a re-cut from CI's retry carries a fresh CreatedAt and is
// still the same release.
func (r Release) SameContent(other Release) bool {
	// Snapshot intent includes binding/spec/policy changes, even with identical
	// repository pins. Freeze full catalog attestations for snapshot recuts.
	a, _ := semanticDigest("forge.release-intent/v1", struct {
		Catalog map[ArtifactID]SnapshotArtifact
		Intents map[string]string
	}{canonicalSnapshot(Snapshot{Artifacts: r.Catalog}).Artifacts, r.SnapshotIntents})
	b, _ := semanticDigest("forge.release-intent/v1", struct {
		Catalog map[ArtifactID]SnapshotArtifact
		Intents map[string]string
	}{canonicalSnapshot(Snapshot{Artifacts: other.Catalog}).Artifacts, other.SnapshotIntents})
	if a != b {
		return false
	}
	if len(r.Artifacts) != len(other.Artifacts) {
		return false
	}
	// A VERSION-ONLY release names no bytes, so the commit it was recorded
	// at is its content: re-recording v1.4.0 at the same commit is a retry,
	// at another commit a conflict.
	if r.VersionOnly() && other.VersionOnly() {
		return r.Git.Commit == other.Git.Commit
	}
	for name, a := range r.Artifacts {
		b, ok := other.Artifacts[name]
		if !ok || !a.sameIdentity(b) {
			return false
		}
	}
	return true
}

// ArtifactNames returns the artifact names, sorted.
func (r Release) ArtifactNames() []string {
	names := make([]string, 0, len(r.Artifacts))
	for name := range r.Artifacts {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SharedDigests is the image-name → digest pin set a promotion freezes:
// every shared OCI artifact, and nothing else.
func (r Release) SharedDigests() map[string]string {
	out := map[string]string{}
	for name, a := range r.Artifacts {
		if d, ok := a.SharedDigest(); ok {
			out[name] = d
		}
	}
	return out
}

// Sources is the frontend-name → source pin set a promotion freezes.
func (r Release) Sources() map[string]Source {
	out := map[string]Source{}
	for name, a := range r.Artifacts {
		if a.Mode == ModeSource && a.Source != nil {
			out[name] = *a.Source
		}
	}
	return out
}

// CheckRecut decides what re-cutting `existing` as `requested` means:
// nil when the two name the same bytes (an idempotent retry), and
// [ErrReleaseConflict] when they do not. Both backends call this, so "a
// version label names exactly one artifact set" is one rule.
func CheckRecut(existing, requested Release) error {
	if existing.SameContent(requested) {
		return nil
	}
	return fmt.Errorf("release %q: %w", requested.Version, ErrReleaseConflict)
}
