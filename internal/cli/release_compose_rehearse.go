package cli

// `forge env build <env> --release <v> --plan` with a snapshot composition
// (--snapshot-bootstrap, or --base-promotion) promises what every --plan
// promises: it exits non-zero on anything the real build would fail on, so a
// PR can gate on the cut's exact arguments. A composition fails AFTER its
// builds, when it binds each selected consumer to an output this invocation
// built and seals the snapshot. A plan that stopped at the build set never
// ran those checks, and a composition defect only a real cut reached (#1380:
// the project image's trimmed Go recipes against an untrimmed expectation,
// fixed by #3304) broke every release-train cut of control-plane for hours.
//
// So the plan REHEARSES the composition: it hands the real binding
// (populateCompositionBindings) and seal (composeSeal) the outputs this
// invocation would produce, shaped by the same functions the build shapes its
// results with (projectImageResult + projectImageGoTargets, namedImageResult,
// dockerUnitResults, externalBuiltResult + externalUnitResults,
// hostedSiteResult), with placeholder digests in place of pushes. Nothing is
// built, pushed, cut or recorded, and no registry is read: an artifact
// resolves from its reference alone (rehearsalResolver).
//
// What a rehearsal cannot know without building is not checked, and the plan
// says so rather than failing: a pushed image's real digest and platforms,
// what a ShellBuild's builder attests beyond its checkout, and a frontend
// source whose ref is not a commit (resolving it fetches). A rehearsal that
// cannot run reports why on a "composition not checked" line (and
// composition_checked=false in --json); it never turns a plan that passed
// red.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/pkg/release"
)

// rehearsalSchema prefixes every placeholder a rehearsal invents, so none can
// collide with a real digest or commit of the same inputs.
const rehearsalSchema = "forge.dev/plan-rehearsal/v1"

// rehearsalDigest is a placeholder output digest, stable for its parts.
func rehearsalDigest(parts ...string) string {
	sum := sha256.Sum256([]byte(rehearsalSchema + "\x00" + strings.Join(parts, "\x00")))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// rehearsalPlatforms are the platforms a rehearsed artifact claims: every one
// a consumer can require. A plan reads no registry, so platform coverage is
// the build's to prove, not the plan's.
var rehearsalPlatforms = []string{"linux/amd64", "linux/arm64"}

// rehearsalResolver resolves an artifact from its reference alone: a pinned
// reference to its pin, any other to a placeholder digest.
func rehearsalResolver(_ context.Context, ref string) (string, []string, error) {
	if at := strings.LastIndex(ref, "@"); at >= 0 {
		return ref[at+1:], rehearsalPlatforms, nil
	}
	return rehearsalDigest("image", ref), rehearsalPlatforms, nil
}

// compositionRehearsal is a rehearsal's outcome: Unchecked names why the
// composition could not be rehearsed ("" when it was).
type compositionRehearsal struct {
	Unchecked string
}

// rehearseComposition binds and seals the composition opts carries over the
// outputs this invocation would produce (p is its build plan). A returned
// error is a failure the real cut would hit at the same check.
func rehearseComposition(ctx context.Context, cfg *config.ProjectConfig, entities *KCLEntities, opts buildOptions, p compositionBuildPlan, tag, projectTag string) (compositionRehearsal, error) {
	results, unchecked, err := rehearsedResults(ctx, cfg, p, opts, tag, projectTag)
	if err != nil || unchecked != "" {
		return compositionRehearsal{Unchecked: unchecked}, err
	}
	resolved, unchecked := rehearsalFrontendSources(entities)
	if unchecked != "" {
		return compositionRehearsal{Unchecked: unchecked}, nil
	}
	run := *opts.composition
	run.Rehearsal = true
	opts.composition = &run
	candidate := run.Declaration
	candidate.Artifacts = maps.Clone(run.Declaration.Artifacts)
	if run.BaseSnapshot != nil {
		candidate.Base = &release.SnapshotBase{PromotionID: run.Base.ID, SnapshotDigest: run.Base.SnapshotDigest, BundleDigest: run.Base.BundleDigest}
	}
	candidate.Selected = run.Selected
	candidate.Closure = run.Selected
	sites, err := rehearsedHostedSites(&run, resolved, opts)
	if err != nil {
		return compositionRehearsal{}, err
	}
	results = append(results, sites...)
	if err := populateCompositionBindings(ctx, &candidate, &run, resolved, opts, results); err != nil {
		return compositionRehearsal{}, err
	}
	if _, err := composeSeal(ctx, cfg, resolved, opts, candidate, time.Now().UTC()); err != nil {
		return compositionRehearsal{}, err
	}
	return compositionRehearsal{}, nil
}

// rehearsedResults is every image output this invocation would hand the
// composition (runBuild: buildParallel/buildSequential's project and frontend
// images, buildKCLDockerShell's DockerBuilds, the external stage's
// ShellBuilds), each shaped by the function the build shapes it with, over a
// placeholder digest. A non-empty unchecked is why it cannot be rehearsed.
func rehearsedResults(ctx context.Context, cfg *config.ProjectConfig, p compositionBuildPlan, opts buildOptions, tag, projectTag string) ([]buildResult, string, error) {
	t, e := p.targets, p.entities
	var out []buildResult
	if projectImageConsumesGoTargets(opts, t.goTargets, t.skipProjectDocker) {
		r := projectImageResult(cfg, opts.imageTags(cfg.Name, projectTag), rehearsalDigest("project-image", cfg.Name), nil)
		r.goTargets = projectImageGoTargets(opts, t.goTargets, t.skipProjectDocker)
		out = append(out, r)
	}
	if opts.buildDocker {
		for _, f := range t.dockerFrontends {
			out = append(out, namedImageResult(f.Name, opts.imageTags(f.Name, tag), rehearsalDigest("frontend-image", f.Name), nil))
		}
	}
	if e == nil {
		return out, "", nil
	}
	workloads, aliases, err := imageBuildUnits(e, opts)
	if err != nil {
		return nil, "", err
	}
	for _, w := range workloads {
		switch w.Build.Type {
		case "docker":
			if hostBoundUnit(w, aliases[w.Name]) {
				continue
			}
			repository, imageTag := serviceDockerImage(w, tag, opts)
			r := namedImageResult(w.Name, dockerImageTags{repository: repository, tag: imageTag}, rehearsalDigest("docker", w.Name), nil)
			out = append(out, dockerUnitResults(r, w, aliases[w.Name])...)
		case "remote":
			return nil, fmt.Sprintf("workload %s is a remote build, whose output a plan cannot shape", w.Name), nil
		}
	}
	services := externalBuildServices(e)
	if len(services) == 0 {
		return out, "", nil
	}
	graph, shellAliases, err := externalBuildSchedule(services, opts, tag, projectDirForKCL())
	if err != nil {
		return nil, "", err
	}
	for _, svc := range graph.order {
		digest := rehearsalDigest("shell", svc.Name)
		receipt, unchecked := rehearsalReceipt(ctx, svc, digest, opts.composition.Declaration.Source)
		if unchecked != "" {
			return nil, unchecked, nil
		}
		out = append(out, externalUnitResults(externalBuiltResult(svc, opts, receipt, digest, nil), shellAliases)...)
	}
	return out, "", nil
}

// rehearsalReceipt is the receipt a ShellBuild unit's builder would attest,
// as far as a plan can know it: its output, and the checkout it runs in as
// its source, so the composition's receipt check (pins against the actual
// exported source) judges what the cut will. Anything else the builder
// attests (tools, context, recipe) is a placeholder.
func rehearsalReceipt(ctx context.Context, svc WorkloadEntity, digest string, project release.Source) (*release.BuildReceipt, string) {
	if svc.Build.Shell != nil && svc.Build.Shell.Source != nil {
		return nil, fmt.Sprintf("ShellBuild %s builds from a GitSource checkout, which a plan does not fetch", svc.Name)
	}
	root := projectDirForKCL()
	cwd, err := buildtarget.ResolveCwd(buildtarget.Spec{ProjectDir: root, BuildCwd: svc.EffectiveBuildCwd(), Service: svc.Name})
	if err != nil {
		return nil, fmt.Sprintf("ShellBuild %s: %v", svc.Name, err)
	}
	source := release.Source{Repo: project.Repo, Commit: project.Commit}
	if actual, err := buildtarget.CaptureSource(ctx, cwd, root); err != nil {
		return nil, fmt.Sprintf("ShellBuild %s: %v", svc.Name, err)
	} else if actual != nil {
		source = release.Source{Repo: actual.Repo, Commit: actual.Commit}
	}
	in := release.BuildInputs{
		Recipe: rehearsalSchema, Sources: []release.Source{source},
		ContextDigest: rehearsalDigest("context", svc.Name), RecipeDigest: rehearsalDigest("recipe", svc.Name), ConfigDigest: rehearsalDigest("config", svc.Name),
		Tools: map[string]string{rehearsalSchema: rehearsalDigest("tool")}, Platforms: rehearsalPlatforms[:1], Outputs: []string{svc.Name},
	}
	inputDigest, err := release.BuildInputDigest(in)
	if err != nil {
		return nil, fmt.Sprintf("ShellBuild %s: %v", svc.Name, err)
	}
	return &release.BuildReceipt{Inputs: in, InputDigest: inputDigest, Outputs: map[string]string{svc.Name: digest}}, ""
}

// rehearsedHostedSites is compositionHostedSites without the push: each
// selected hosted frontend's site release at the repository the push would
// use (hostedSiteRepository).
func rehearsedHostedSites(run *compositionRun, entities *KCLEntities, opts buildOptions) ([]buildResult, error) {
	sites, err := compositionSelectedHostedSites(run, entities, opts)
	if err != nil {
		return nil, err
	}
	out := make([]buildResult, 0, len(sites))
	for _, f := range sites {
		out = append(out, hostedSiteResult(f.Name, hostedSiteRepository(opts, f), rehearsalDigest("site", f.Name)))
	}
	return out, nil
}

// rehearsalFrontendSources is entities with every cross-repo frontend's
// source commit resolved as far as a plan can without fetching: a ref that is
// a commit is its own resolution. A ref that is not (a branch, a tag) leaves
// the composition unchecked.
func rehearsalFrontendSources(entities *KCLEntities) (*KCLEntities, string) {
	if entities == nil {
		return nil, ""
	}
	out := *entities
	out.Frontends = append([]FrontendEntity(nil), entities.Frontends...)
	for i := range out.Frontends {
		f := &out.Frontends[i]
		if f.Source == nil || f.Source.Repo == "" || release.ValidObjectID(f.SourceCommit) {
			continue
		}
		if !release.ValidObjectID(f.Source.Ref) {
			return nil, fmt.Sprintf("frontend %s's source ref %q is not a commit, and a plan does not fetch to resolve it", f.Name, f.Source.Ref)
		}
		f.SourceCommit = f.Source.Ref
	}
	return &out, ""
}
