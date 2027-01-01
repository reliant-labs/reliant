package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/bundle"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/release"
)

type compositionRun struct {
	Base         *release.Promotion
	BaseSnapshot *release.Snapshot
	Declaration  release.Snapshot
	Ledger       envLedger
	Selected     []release.ConsumerKey
	Entities     *KCLEntities
	PlanDocument []byte
	// Rehearsal is `env build --plan`'s run of the composition over
	// placeholder outputs (release_compose_rehearse.go): its artifacts are
	// resolved without a registry (rehearsalResolver).
	Rehearsal bool
}

// resolveArtifact is resolveCompositionArtifact, or, in a rehearsal, the same
// resolution read from the reference alone (no registry).
func (r *compositionRun) resolveArtifact(ctx context.Context, ref, version string, receipt *release.BuildReceipt, source *release.Source) (release.SnapshotArtifact, error) {
	if r.Rehearsal {
		return resolveCompositionArtifactWith(ctx, rehearsalResolver, ref, version, receipt, source)
	}
	return resolveCompositionArtifact(ctx, ref, version, receipt, source)
}

type compositionSnapshotKey struct{}

func compositionSnapshotFrom(ctx context.Context) *release.Snapshot {
	s, _ := ctx.Value(compositionSnapshotKey{}).(*release.Snapshot)
	return s
}
func withCompositionSnapshot(ctx context.Context, s release.Snapshot) (context.Context, error) {
	ctx, err := kclrender.WithSnapshot(ctx, s)
	if err != nil {
		return nil, err
	}
	return context.WithValue(ctx, compositionSnapshotKey{}, &s), nil
}

func runCompositionBuildPlan(ctx context.Context, cfg *config.ProjectConfig, entities *KCLEntities, opts buildOptions, tag, projectTag string) error {
	run := opts.composition
	var ref *release.SnapshotBase
	if run.BaseSnapshot != nil {
		ref = &release.SnapshotBase{PromotionID: run.Base.ID, SnapshotDigest: run.Base.SnapshotDigest, BundleDigest: run.Base.BundleDigest}
	}
	names := []string{}
	for _, k := range run.Selected {
		names = append(names, k.Workload)
	}
	p, err := planCompositionBuild(ctx, cfg, entities, run.Declaration.Consumers, names, ref, opts, planInputs{projectDir: projectDirForKCL(), resolvedTag: tag, projectTag: projectTag, goPackageName: goListPackageName})
	if err != nil {
		return err
	}
	if bad := p.Build.problems(); len(bad) > 0 {
		return fmt.Errorf("composition preflight has %d failed steps", len(bad))
	}
	if !opts.planJSON {
		printBuildPlan(p.Build, opts)
	}
	if err := preflightCompositionMigrations(ctx, os.Stderr, p.entities, opts); err != nil {
		return fmt.Errorf("composition preflight: %w", err)
	}
	// The binding and seal checks the cut runs after its builds, over the
	// outputs this invocation would produce (release_compose_rehearse.go).
	check, err := rehearseComposition(ctx, cfg, entities, opts, p, tag, projectTag)
	if err != nil {
		return fmt.Errorf("composition preflight: the cut would fail binding or sealing this composition: %w", err)
	}
	if opts.planJSON {
		decisions := []release.CompositionDecision{}
		set := map[release.ConsumerKey]bool{}
		for _, k := range run.Selected {
			set[k] = true
		}
		for _, c := range run.Declaration.Consumers {
			action, reason := "carry", "retain captured base bytes pending final compatibility validation"
			if set[c.Key] {
				action, reason = "build", "explicit selection; output digest pending"
			}
			decisions = append(decisions, release.CompositionDecision{Consumer: c.Key, Action: action, Reason: reason})
		}
		out := struct {
			Schema             string                        `json:"schema"`
			CurrentPromotionID string                        `json:"current_promotion_id"`
			Base               *release.SnapshotBase         `json:"base"`
			Selected           []release.ConsumerKey         `json:"selected"`
			Decisions          []release.CompositionDecision `json:"decisions"`
			Pending            bool                          `json:"pending"`
			Approvable         bool                          `json:"approvable"`
			// CompositionChecked: the composition's binding and seal checks
			// ran over placeholder outputs and passed (a failure exits
			// non-zero). False with CompositionUnchecked naming why they
			// could not run. Absent from a forge that predates it.
			CompositionChecked   bool   `json:"composition_checked"`
			CompositionUnchecked string `json:"composition_unchecked,omitempty"`
		}{"forge.dev/composition-preflight/v1", basePromotionID(run.Base), ref, run.Selected, decisions, true, false, check.Unchecked == "", check.Unchecked}
		data, err := json.Marshal(out)
		run.PlanDocument = data
		return err
	}
	if check.Unchecked != "" {
		fmt.Printf("[composition] composition not checked: %s\n", check.Unchecked)
	} else {
		fmt.Printf("[composition] binding and seal checks passed over placeholder outputs (nothing built, pushed or read from a registry).\n")
	}
	fmt.Printf("[composition] base: %s; %d consumers selected; output digests pending. NOT an approvable promotion plan. Nothing built or recorded.\n", basePromotionID(run.Base), len(run.Selected))
	return nil
}
func basePromotionID(p *release.Promotion) string {
	if p == nil {
		return "unbound"
	}
	return p.ID
}

// finishComposition uses only this invocation's successful outputs plus the
// captured verified base. It never lists or globs build state.
func finishComposition(ctx context.Context, cfg *config.ProjectConfig, entities *KCLEntities, opts buildOptions, results []buildResult) error {
	run := opts.composition
	candidate := run.Declaration
	if run.BaseSnapshot != nil {
		candidate.Base = &release.SnapshotBase{PromotionID: run.Base.ID, SnapshotDigest: run.Base.SnapshotDigest, BundleDigest: run.Base.BundleDigest}
	}
	candidate.Selected = run.Selected
	candidate.Closure = run.Selected
	// A selected hosted frontend is built here, after the images: its site
	// release is an output of THIS invocation, bound into the snapshot like
	// any other, and the record the platform applies is rendered from it.
	sites, err := compositionHostedSites(ctx, run, entities, opts)
	if err != nil {
		return err
	}
	results = append(append([]buildResult(nil), results...), sites...)
	if err := populateCompositionBindings(ctx, &candidate, run, entities, opts, results); err != nil {
		return err
	}
	return sealComposition(ctx, cfg, entities, opts, candidate, results)
}

func populateCompositionBindings(ctx context.Context, candidate *release.Snapshot, run *compositionRun, entities *KCLEntities, opts buildOptions, results []buildResult) error {
	selected := map[release.ConsumerKey]bool{}
	for _, k := range run.Selected {
		selected[k] = true
	}
	type pendingBinding struct {
		key  release.ConsumerKey
		slot string
	}
	var pending []pendingBinding
	for _, c := range candidate.Consumers {
		action := "carry"
		if selected[c.Key] {
			action = "build"
		}
		candidate.Decisions = append(candidate.Decisions, release.CompositionDecision{Consumer: c.Key, Action: action, Reason: "explicit native selection"})
		for _, slot := range c.Slots {
			if !selected[c.Key] {
				if err := carryCompositionBinding(candidate, run.BaseSnapshot, c.Key, slot); err != nil {
					return err
				}
				continue
			}
			if !compositionPrimarySlot(entities, c.Key, slot) {
				pending = append(pending, pendingBinding{key: c.Key, slot: slot})
				continue
			}
			if err := addSelectedCompositionBinding(ctx, candidate, run, entities, opts, results, c.Key, slot); err != nil {
				return err
			}
		}
	}
	// Every producer's verified invocation output (or exact carried binding)
	// exists before auxiliary references can bind it, independent of ordering.
	for _, binding := range pending {
		if err := addSelectedCompositionBinding(ctx, candidate, run, entities, opts, results, binding.key, binding.slot); err != nil {
			return err
		}
	}
	return nil
}

// selectedFrontendArtifact is the artifact a selected frontend consumer binds:
// its resolved source commit, or, for a platform-published frontend, the site
// this invocation pushed (the platform serves those bytes, not the source).
func selectedFrontendArtifact(candidate *release.Snapshot, entities *KCLEntities, opts buildOptions, results []buildResult, key release.ConsumerKey) (release.SnapshotArtifact, error) {
	var artifact release.SnapshotArtifact
	found := false
	for _, fe := range entities.Frontends {
		if fe.Name != key.Workload {
			continue
		}
		s := candidate.Source
		if fe.Source != nil {
			if fe.SourceOverridden || !release.ValidObjectID(fe.SourceCommit) {
				return artifact, fmt.Errorf("frontend %s source is unresolved or overridden", fe.Name)
			}
			s = release.Source{Repo: fe.Source.Repo, Ref: fe.Source.Ref, Subdir: fe.Source.Subdir, Commit: fe.SourceCommit}
		}
		artifact = release.SnapshotArtifact{Kind: release.KindGit, Location: s.Repo, Content: s.Commit, Origin: release.ArtifactOrigin{Release: opts.release, Source: &s}}
		if platformPublishedFrontend(key) {
			var err error
			if artifact, err = hostedSiteArtifact(fe.Name, results, s, opts.release); err != nil {
				return artifact, err
			}
		}
		found = true
	}
	if !found {
		return artifact, fmt.Errorf("selected frontend %s has no resolved source output", key.Workload)
	}
	return artifact, nil
}

func addSelectedCompositionBinding(ctx context.Context, candidate *release.Snapshot, run *compositionRun, entities *KCLEntities, opts buildOptions, results []buildResult, key release.ConsumerKey, slot string) error {
	c := release.Consumer{Key: key}
	var ref string
	var receipt *release.BuildReceipt
	var source *release.Source
	var requiredPlatform string
	for _, w := range runWorkloads(run, entities) {
		if w.Name != c.Key.Workload {
			continue
		}
		if w.Runtime.Type == RuntimeHosted {
			requiredPlatform = "linux/" + w.Runtime.HostedPlatform()
		} else if w.Runtime.Cluster != nil && w.Runtime.Cluster.Platform != "" {
			requiredPlatform = "linux/" + w.Runtime.Cluster.Platform
		} else if w.Runtime.External != nil {
			requiredPlatform = "linux/" + w.Runtime.External.ImagePlatform()
		}
		if slot == "build-only" || slot == "container:"+w.Name {
			var err error
			ref, receipt, source, err = compositionPrimaryOutput(ctx, w, slot, opts, results, candidate.Source)
			if err != nil {
				return err
			}
		}
		for _, sidecar := range w.Spec.Sidecars {
			prefix := "container:"
			if sidecar.Native {
				prefix = "init:"
			}
			if slot == prefix+sidecar.Name {
				ref = sidecar.Image
			}
		}
		if strings.HasPrefix(slot, "input:") {
			ref = w.ReleaseInputs[strings.TrimPrefix(slot, "input:")]
		}
	}
	if slot == "frontend" {
		artifact, err := selectedFrontendArtifact(candidate, entities, opts, results, c.Key)
		if err != nil {
			return err
		}
		id, err := release.ArtifactIdentity(artifact)
		if err != nil {
			return err
		}
		candidate.Artifacts[id] = artifact
		candidate.Bindings = append(candidate.Bindings, release.ConsumerBinding{Consumer: c.Key, Slot: slot, Artifact: id})
		return nil
	}
	for _, m := range run.Entities.ReleaseManifestConsumers {
		if m.Name == c.Key.Workload && m.Cluster == c.Key.Cluster {
			ref = m.ReleaseInputs[slot]
		}
	}
	if provider := run.Entities.OpenBao; provider != nil && provider.ReleaseOwner == c.Key.Workload && provider.Cluster == c.Key.Cluster {
		ref = provider.ReleaseInputs[slot]
	}
	if ref == "" {
		return fmt.Errorf("selected slot %v/%s has no build output", c.Key, slot)
	}
	artifact, bound, err := compositionInputArtifact(candidate, entities, c.Key, slot, ref)
	if err != nil {
		return err
	}
	if !bound {
		artifact, err = run.resolveArtifact(ctx, ref, opts.release, receipt, source)
	}
	if err != nil {
		return err
	}
	if requiredPlatform != "" {
		found := false
		for _, platform := range artifact.Platforms {
			found = found || platform == requiredPlatform
		}
		if !found {
			return fmt.Errorf("artifact for %s/%s does not provide required platform %s", c.Key.Workload, slot, requiredPlatform)
		}
	}
	id, err := release.ArtifactIdentity(artifact)
	if err != nil {
		return fmt.Errorf("binding %s/%s artifact location=%q digest=%q: %w", c.Key.Workload, slot, artifact.Location, artifact.Content, err)
	}
	recordCompositionBuildEvent(candidate, c.Key, id, artifact.Origin)
	candidate.Artifacts[id] = artifact
	b := release.ConsumerBinding{Consumer: c.Key, Slot: slot, Artifact: id}
	// An external image keeps the tag its consumer declared, so sealing a
	// reference that is already pinned renders it byte-for-byte as before and
	// rolls nothing. A built image (receipt or source provenance) has no
	// declared tag to keep: it renders as the bare `repo@sha256:X`.
	if artifact.Origin.Receipt == nil && artifact.Origin.Source == nil {
		b.Tag = declaredImageTag(ref)
	}
	candidate.Bindings = append(candidate.Bindings, b)
	return nil
}

// declaredImageTag is the tag of an image reference (`repo:tag` or
// `repo:tag@sha256:…`), or "" when it has none or the tag is not a valid OCI
// tag. A registry port (`host:5000/repo`) is never a tag.
func declaredImageTag(ref string) string {
	if at := strings.Index(ref, "@"); at >= 0 {
		ref = ref[:at]
	}
	colon := strings.LastIndex(ref, ":")
	if colon <= strings.LastIndex(ref, "/") {
		return ""
	}
	if tag := ref[colon+1:]; release.ValidImageTag(tag) {
		return tag
	}
	return ""
}

func sealComposition(ctx context.Context, cfg *config.ProjectConfig, entities *KCLEntities, opts buildOptions, candidate release.Snapshot, results []buildResult) error {
	run := opts.composition
	now := time.Now().UTC()
	if prior, err := run.Ledger.Releases.Get(ctx, opts.release); err != nil {
		return err
	} else if prior != nil {
		now = prior.CreatedAt
	}
	seal, err := composeSeal(ctx, cfg, entities, opts, candidate, now)
	if err != nil {
		return err
	}
	composed, built, doc, digest := seal.composed, seal.built, seal.doc, seal.digest
	models, err := sealedModelArtifacts(ctx, entities, opts, now)
	if err != nil {
		return err
	}
	migrations, err := compositionMigrations(ctx, os.Stderr, entities, opts, doc.Provenance, results)
	if err != nil {
		return err
	}
	rel := release.Release{Version: opts.release, Project: cfg.Name, CreatedAt: now, Catalog: composed.Artifacts, SnapshotIntents: map[string]string{opts.env: digest},
		ComponentVersions: opts.componentVersions.versions(), PGO: resultsPGO(results), Migrations: migrations}
	if len(models) > 0 {
		rel.Artifacts = models
	}
	rel.SetProvenance(doc.Provenance)
	if _, err := run.Ledger.Releases.Cut(ctx, rel); err != nil {
		return err
	}
	if len(models) > 0 {
		writeReleaseSBOMIndex(projectDirForKCL(), rel, os.Stderr)
	}
	placed, err := placeBundleBytes(ctx, projectDirForKCL(), opts.env, built, run.Ledger, bundleBuildInputs{Release: opts.release, Pushed: true, Now: now})
	if err != nil {
		return err
	}
	if run.Ledger.Hosted && placed.repository == "" {
		return fmt.Errorf("snapshot bundle was not pushed; no seal recorded")
	}
	recorder, err := bundleRecorderFor(ctx, projectDirForKCL(), opts.env, run.Ledger)
	if err != nil {
		return err
	}
	layer, _ := built.Layer(release.BundleManifestsLayer)
	snapshotLayer, _ := built.Layer(release.BundleSnapshotLayer)
	record := release.BundleRecord{Env: opts.env, Release: opts.release, Digest: built.Digest, Reference: placed.Reference, ConfigDigest: built.Doc.ConfigDigest, Shape: built.Doc.Shape, Provenance: doc.Provenance, CreatedAt: now, Snapshot: &composed, SnapshotDigest: digest}
	if _, _, err := recorder.RecordBundle(ctx, record, bundleBlobs{Repository: placed.repository, Manifest: built.Manifest, Config: built.ConfigBlob(), ManifestsLayer: layer, SnapshotLayer: snapshotLayer}); err != nil {
		return err
	}
	fmt.Printf("[composition] sealed %s snapshot %s; captured base %s. Promotion requires that exact expected-current basis.\n", opts.release, digest, basePromotionID(run.Base))
	return nil
}

// sealedModelArtifacts is the env's models as a seal records them, with their
// SBOM evidence. A modelcar is an image that ships: its SBOM, read back from
// its registry, is what provenance_sbom and vuln_gate judge it by, as at a
// legacy cut (build_sbom.go). The ModelPack records not applicable.
func sealedModelArtifacts(ctx context.Context, entities *KCLEntities, opts buildOptions, now time.Time) (map[string]release.Artifact, error) {
	models, err := harvestModelArtifacts(ctx, entities)
	if err != nil || len(models) == 0 {
		return models, err
	}
	generateReleaseSBOMs(ctx, sbomCut{
		ProjectDir: projectDirForKCL(), Env: opts.env, Version: opts.release,
		Entities: entities, CreatedAt: now, NoSBOM: opts.noSBOM,
	}, models, os.Stderr)
	return models, nil
}

// composedSeal is a composition's complete snapshot and the bundle that seals
// it, built and checked but not yet cut, pushed or recorded.
type composedSeal struct {
	composed release.Snapshot
	built    bundle.Bundle
	doc      envShapeDoc
	digest   string
}

// composeSeal is everything a seal checks before it writes: the hosted
// records rendered from the candidate's bindings, the source unchanged, the
// snapshot inventory and frontends, the composition over the base, and the
// bundle built from it. It reads no ledger beyond the bundle reader the run's
// ledger offers (none for a machine ledger), and writes nothing, so the cut
// (sealComposition) and `env build --plan`'s rehearsal run the same checks.
// renderSealShape is the render a composition seals: the env's own, fresh.
//
// A credential-free --plan rehearsal (scopePlanPlaceholderOrg) is the one
// exception. Its build composed every bare hosted address under a placeholder
// org, and a fresh render learns no org without a credential, so its hosted
// records named bare artifact keys that matched none of the rehearsed sites:
// the rehearsal refused itself ("names no registry host") before it built the
// bundle, and so could never show a refusal the real cut would hit there
// (control-plane#5145's "unbound broadcast prerequisite"). The rehearsal's
// render takes the build's placeholder-scoped control-plane declaration
// instead, so both sides compose the same addresses. A real cut has no
// placeholder and always renders fresh.
func renderSealShape(ctx context.Context, entities *KCLEntities, opts buildOptions) (envShapeDoc, error) {
	if opts.composition == nil || !opts.composition.Rehearsal || entities == nil || entities.ControlPlane == nil || !entities.ControlPlane.placeholderOrg {
		return renderEnvShape(ctx, os.Stderr, projectDirForKCL(), opts.env)
	}
	probed, err := RenderKCL(ctx, projectDirForKCL(), opts.env)
	if err != nil {
		return envShapeDoc{}, fmt.Errorf("render deploy/kcl/%s/: %w", opts.env, err)
	}
	probed.ControlPlane = entities.ControlPlane
	return renderEnvShapeFrom(ctx, os.Stderr, projectDirForKCL(), opts.env, probed)
}

func composeSeal(ctx context.Context, cfg *config.ProjectConfig, entities *KCLEntities, opts buildOptions, candidate release.Snapshot, now time.Time) (composedSeal, error) {
	run := opts.composition
	pinned, err := withCompositionSnapshot(ctx, candidate)
	if err != nil {
		return composedSeal{}, err
	}
	// The hosted records are rendered from the snapshot's bindings under
	// THIS release; nothing is read from the ledger in snapshot mode.
	doc, err := renderSealShape(withHostedPinRelease(pinned, opts.release), entities, opts)
	if err != nil {
		return composedSeal{}, err
	}
	if doc.hostedPlaceholder {
		return composedSeal{}, fmt.Errorf("composition rendered hosted records over placeholder digests; no seal recorded")
	}
	assets, err := bundleObservabilityFiles(projectDirForKCL(), bundleBuildInputs{Release: opts.release, OutputDir: opts.outputDir, StrictObservability: true}, doc.entities)
	if err != nil {
		return composedSeal{}, err
	}
	// A snapshot carries its assets inline, base64, in the bundle's config
	// blob, which both ends bound at bundle.MaxManifestBytes (1 MiB): a
	// catalog grows with its project and does not belong there. Until it
	// travels by layer reference, a composition bundle ships without it.
	var withheld bool
	if assets, withheld = dropServiceCatalog(assets); withheld {
		fmt.Fprintf(os.Stderr, "[bundle] Note: the service catalog was not uploaded: a composition bundle does not carry it yet, "+
			"so the RPC explorer will lack env %s's declared routes. The deploy is unaffected.\n", opts.env)
	}
	if doc.Provenance.Commit != candidate.Source.Commit || doc.Provenance.Dirty {
		return composedSeal{}, fmt.Errorf("composition source changed during build")
	}
	placements, err := bundlePlacementDeclarations(doc.entities)
	if err != nil {
		return composedSeal{}, err
	}
	reader, err := bundleReaderFor(ctx, projectDirForKCL(), opts.env, run.Ledger)
	if err != nil {
		return composedSeal{}, err
	}
	assets, _ = withholdUnservedDashboards(assets, reader)
	if assets, withheld = withholdRunbooks(assets, reader); withheld && reader != nil {
		noteRunbooksWithheld(os.Stderr, opts.env)
	}
	fillRunbookURLs(doc.Shape.Alerts, runbookConsole(projectDirForKCL(), doc.entities), opts.env, reader)
	input := bundle.BuildInput{Project: cfg.Name, Env: opts.env, Release: opts.release, Provenance: doc.Provenance, Shape: bundleShapeInputOf(doc), CreatedAt: now, Units: doc.units, Reconciled: doc.reconciled(), ReconciledUnits: doc.reconciledUnits(), Observability: assets, Placements: placements, Reader: reader}
	if sealsDeclaredEnvs(opts.release, run.Ledger, reader) {
		input.DeclaredEnvs = declaredEnvCatalogFn(ctx, projectDirForKCL(), os.Stderr)
	}
	var ref *release.SnapshotBase
	if run.BaseSnapshot != nil {
		ref = &release.SnapshotBase{PromotionID: run.Base.ID, SnapshotDigest: run.Base.SnapshotDigest, BundleDigest: run.Base.BundleDigest}
	}
	composed, built, err := buildFullSnapshot(pinned, fullSnapshotInput{
		Candidate: candidate, Bundle: input, Base: run.BaseSnapshot, BaseRef: ref, Selected: run.Selected,
		Frontends: compositionFrontendEntities(run, entities), ProjectDir: projectDirForKCL(), Env: opts.env,
	})
	if err != nil {
		return composedSeal{}, err
	}
	digest, err := composed.Digest()
	if err != nil {
		return composedSeal{}, err
	}
	return composedSeal{composed: composed, built: built, doc: doc, digest: digest}, nil
}
func recordCompositionBuildEvent(s *release.Snapshot, c release.ConsumerKey, id release.ArtifactID, origin release.ArtifactOrigin) {
	// Several slots may use the same verified artifact (for example a Job's
	// init and main containers). Build events attest consumer+artifact, not slot.
	for _, event := range s.BuildEvents {
		if event.Consumer == c && event.Artifact == id && reflect.DeepEqual(event.Origin, origin) {
			return
		}
	}
	s.BuildEvents = append(s.BuildEvents, release.ArtifactBuildEvent{Consumer: c, Artifact: id, Origin: origin})
}

func compositionFrontendEntities(run *compositionRun, built *KCLEntities) *KCLEntities {
	out := *run.Entities
	out.Frontends = append([]FrontendEntity(nil), out.Frontends...)
	for i, f := range out.Frontends {
		for _, resolved := range built.Frontends {
			if f.Name == resolved.Name {
				out.Frontends[i] = resolved
			}
		}
	}
	return &out
}
func runWorkloads(run *compositionRun, e *KCLEntities) []WorkloadEntity {
	return run.Entities.Workloads
}
