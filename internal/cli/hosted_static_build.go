package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/phasehook"
)

// hostedStaticPusher builds, packs and pushes one hosted frontend's site and
// returns the release digest. A var so the CLI tests state the registry's
// answer (an in-memory push) instead of needing a registry.
var hostedStaticPusher = func(ctx context.Context, projectDir, repository string, fe deploytarget.StaticSiteFrontend) (string, error) {
	tree, res, err := deploytarget.BuildStaticSiteTree(ctx, projectDir, fe)
	if err != nil {
		return "", err
	}
	_, pack := startUpSpan(ctx, "pack")
	pack.Target(fe.Name)
	layer, err := deploytarget.PackStaticSiteTree(tree)
	pack.Add(phasehook.BytesPacked, int64(len(layer)))
	pack.end(err)
	if err != nil {
		return "", err
	}
	if res.SourcemapsDir != "" && !cloud.ClaimableActive() {
		fmt.Printf("[build] %s: %d source map(s) extracted (build id %s) to %s, not part of the site\n",
			fe.Name, res.Sourcemaps, res.BuildID, res.SourcemapsDir)
	}
	// The maps are filed BEFORE the site is pushed: a site that reaches the
	// registry without its maps filed could be promoted unsymbolicatable.
	fileCtx, file := startUpSpan(ctx, "sourcemaps-file")
	file.Target(fe.Name)
	file.Add(phasehook.Maps, int64(res.Sourcemaps))
	err = deploytarget.FileStageSourcemaps(fileCtx, fe.SourcemapPublisher, "build", fe.Project, fe.Name, res)
	file.end(err)
	if err != nil {
		return "", err
	}
	pushCtx, push := startUpSpan(ctx, "push")
	push.Target(fe.Name)
	digest, err := deploytarget.PushStaticSiteArtifact(pushCtx, repository, layer)
	if err == nil {
		push.Add(phasehook.BytesPushed, int64(len(layer)))
	}
	push.end(err)
	return digest, err
}

// buildHostedStaticSites is the BUILD half of a hosted frontend: every
// frontend bound to forge.OnHosted is built, assembled, and pushed as an OCI
// release artifact to
// `<push>/static.v1/<frontend>` — where `<push>` is the org's image push base,
// the one registry subtree the control plane admits this org's artifacts from.
//
// The digest is recorded as ordinary build state under the frontend's name,
// with the registry set to `<push>/static.v1`, so the existing harvest turns
// it into a shared OCI release artifact whose URI + name is the real
// repository (and `forge release verify` can fetch its manifest).
//
// It runs only with --push: a site release that is not registry-addressable
// cannot be pinned, promoted or pulled by the platform.
//
// # The artifact carries NO runtime config
//
// A hosted release is promoted between environments by digest. A config.js
// baked in here would carry the BUILD env's values into every env the
// release is promoted to — staging's API origin, served to production users.
// So no document is written into the tree (and the dev copy `forge generate`
// keeps in the frontend's public/ is stripped from it). The environment's
// document is spec instead: the StaticSite's runtimeConfig, which the
// control plane resolves and writes after each sync (hostedStaticSpec).
//
// It is the push (pushHostedStaticSites) and then the record
// (recordHostedStaticSites). A parallel build runs the push beside the image
// stages instead (startHostedStaticSites) and records at the cut.
func buildHostedStaticSites(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions) error {
	pushes, err := pushHostedStaticSites(ctx, projectDir, entities, opts)
	return errors.Join(err, recordHostedStaticSites(projectDir, opts.env, pushes))
}

// finishHostedStaticSites is the cut's hosted-site step: the push runBuild
// started beside the image stages, joined, or (none started) the push in line;
// then the record.
func finishHostedStaticSites(ctx context.Context, opts buildOptions, entities *KCLEntities) error {
	if opts.hostedSites == nil {
		return buildHostedStaticSites(ctx, projectDirForKCL(), entities, opts)
	}
	pushes, err := opts.hostedSites.wait(ctx)
	opts.hostedSites.joined = true
	return errors.Join(err, recordHostedStaticSites(projectDirForKCL(), opts.env, pushes))
}

// hostedSitePush is one hosted site built and pushed, not yet recorded as
// build state.
type hostedSitePush struct {
	name, repository, digest, pushedAt string
}

// pushHostedStaticSites builds and pushes every hosted site, one after
// another (sites built from one source checkout share its output directory),
// and records nothing.
func pushHostedStaticSites(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions) ([]hostedSitePush, error) {
	sites, err := resolveHostedStaticSites(ctx, projectDir, entities, opts)
	if err != nil || len(sites) == 0 {
		return nil, err
	}
	return pushResolvedHostedSites(ctx, projectDir, entities, opts, sites)
}

// resolveHostedStaticSites is the selection and the source resolution every
// hosted-site push starts with: the sites the build publishes, refused
// without --push, with each cross-repo source on disk.
func resolveHostedStaticSites(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions) ([]FrontendEntity, error) {
	sites := hostedStaticSites(entities, opts)
	if len(sites) == 0 {
		return nil, nil
	}
	if !opts.pushPlan.push {
		names := make([]string, 0, len(sites))
		for _, f := range sites {
			names = append(names, f.Name)
		}
		return nil, errHostedSiteMustPush(opts.env, names)
	}
	if err := resolveFrontendEntitySources(ctx, projectDir, entities); err != nil {
		return nil, err
	}
	return sites, nil
}

func pushResolvedHostedSites(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions, sites []FrontendEntity) ([]hostedSitePush, error) {
	pushes := make([]hostedSitePush, 0, len(sites))
	for _, f := range sites {
		repository, digest, err := pushHostedStaticSite(ctx, projectDir, entities, opts, f)
		if err != nil {
			return pushes, err
		}
		pushes = append(pushes, hostedSitePush{name: f.Name, repository: repository, digest: digest, pushedAt: nowRFC3339()})
	}
	return pushes, nil
}

// recordHostedStaticSites writes each pushed site's build state, the record
// the release harvest reads.
func recordHostedStaticSites(projectDir, env string, pushes []hostedSitePush) error {
	for _, p := range pushes {
		state := buildtarget.State{
			Service: p.name,
			// Image is the repository this release was actually PUSHED to —
			// the declared reference plus the platform's layout segment, not
			// the reference alone. It is the release ledger's key, so recording
			// the bare reference here would leave the coverage gate looking up
			// an entry that does not exist and refusing a complete build.
			Image:    p.repository,
			Tag:      p.digest,
			PushedAt: p.pushedAt,
			Digest:   p.digest,
		}
		if err := buildtarget.WriteState(projectDir, env, state); err != nil {
			return fmt.Errorf("hosted static site %s: record build state: %w", p.name, err)
		}
		fmt.Printf("[build]   %s release %s\n", p.name, p.digest)
	}
	return nil
}

// hostedSiteBuild is a push of the hosted sites started beside the image
// stages (startHostedStaticSites) and joined at the cut (wait).
//
// The sites build from their own sources (a cross-repo pin, or a frontend
// directory) and depend on no image, so a release no longer pays for them
// after every image is pushed: prod's three sites of one reliant checkout ran
// 8-12 minutes behind the images on every control-plane cut, and 29 on a
// loaded host (2026-11-27/28). Every exit joins the push and records any
// successful artifacts, even if another stage failed, so none are orphaned.
type hostedSiteBuild struct {
	cancel context.CancelFunc
	done   chan struct{}
	pushes []hostedSitePush
	err    error
	joined bool // owned by the build goroutine, not the background push
}

// finishOnReturn accounts for a push when an earlier stage bypassed the cut.
// Let the push complete unless the build context was canceled, and preserve
// its error even when the cut already joined it.
func (b *hostedSiteBuild) finishOnReturn(ctx context.Context, projectDir, env string, stageErr error) error {
	if b == nil {
		return stageErr
	}
	defer b.stop()
	if b.joined {
		return errors.Join(stageErr, b.err)
	}
	pushes, err := b.wait(ctx)
	b.joined = true
	return errors.Join(stageErr, err, recordHostedStaticSites(projectDir, env, pushes))
}

// startHostedStaticSites starts the push of the hosted sites in the
// background and returns its handle, or nil when the sites should build in
// line at the cut as before: a serial build (--no-parallel, or a memory budget
// that serializes; the sites' bundlers would double the peak), a snapshot
// composition (its own site path), a build that does not push (the cut refuses
// it, unchanged), or no hosted site at all. Regular frontend builds also keep
// the hosted push at the cut: even differently named frontends can share a
// source directory, and both bundlers and image builds consume its outputs.
//
// The source resolution, the one step that writes the entities, runs here in
// line, so the background push and the image stages only read them.
func startHostedStaticSites(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions, targets buildTargetSet) *hostedSiteBuild {
	if !opts.parallel || opts.composition != nil || !opts.pushPlan.push || len(hostedStaticSites(entities, opts)) == 0 {
		return nil
	}
	if len(targets.frontends) > 0 || len(targets.dockerFrontends) > 0 {
		return nil
	}
	b := &hostedSiteBuild{done: make(chan struct{})}
	sites, err := resolveHostedStaticSites(ctx, projectDir, entities, opts)
	if err != nil {
		b.err = err
		b.cancel = func() {}
		close(b.done)
		return b
	}
	ctx, b.cancel = context.WithCancel(ctx)
	fmt.Printf("[build] hosted static sites: building %d beside the images\n", len(sites))
	go func() {
		defer close(b.done)
		b.pushes, b.err = pushResolvedHostedSites(ctx, projectDir, entities, opts, sites)
	}()
	return b
}

// wait returns what the started push pushed, once it finished.
func (b *hostedSiteBuild) wait(ctx context.Context) ([]hostedSitePush, error) {
	select {
	case <-b.done:
	case <-ctx.Done():
		b.stop()
		return b.pushes, errors.Join(ctx.Err(), b.err)
	}
	return b.pushes, b.err
}

// stop cancels a started push and waits for it to end. Used on context
// cancellation and to release resources after joining; nothing is left running.
// Safe on nil, and after wait.
func (b *hostedSiteBuild) stop() {
	if b == nil {
		return
	}
	b.cancel()
	<-b.done
}

// pushHostedStaticSite builds, packs and pushes ONE hosted frontend as an
// environment-agnostic site release and returns the repository it was pushed
// to and the release digest. It is the push half both a release build
// (buildHostedStaticSites, which records build state) and a snapshot
// composition (compositionHostedSites, which binds the output into the
// snapshot and never reads build state) share.
func pushHostedStaticSite(ctx context.Context, projectDir string, entities *KCLEntities, opts buildOptions, f FrontendEntity) (repository, digest string, err error) {
	if err := checkDeployableFrontendMock(f); err != nil {
		return "", "", err
	}
	// The preparation every frontend build shares: its forge.FrontendURL
	// references are facts of the env this release is built for.
	f = frontendForBuild(ctx, os.Stdout, opts.env, entities, f)
	fe := hostedSiteRelease(f, opts.env, opts.release)
	// A record left by an earlier build must not be mistaken for this one's.
	if err := deploytarget.ClearSourcemapsState(projectDir, opts.env, f.Name); err != nil {
		return "", "", fmt.Errorf("hosted static site %s: %w", f.Name, err)
	}
	fe.SourcemapPublisher = sourcemapPublisherFor(projectDir, opts.env, entities)
	// THE REPOSITORY COMES FROM THE RESOLVED PUSH PLAN, not from the
	// declaration. They agree for a host-bearing reference and differ for
	// a bare one, which ADR-0003 F1 now permits: a bare hosted image
	// resolves to `<image_push_base>/<name>`, and the layout segment is
	// appended to the RESULT.
	//
	// Recomposing it from f.Image here is exactly the "two independent
	// derivations of one address" defect the release-ref rule exists to
	// prevent (see internal/deploytarget's
	// hosted_static_release_ref_test.go): it pushed `web/static.v1`, with
	// no registry at all, while the release and the published spec named
	// the resolved address. Reading the plan means the build pushes to
	// the one place every other half already looks.
	//
	// ONE rule, called here and by the push plan, rather than a lookup
	// into the plan: the plan is resolved from the FULL render and this
	// loop runs over the --target-narrowed set, so a lookup would also
	// have to answer "absent because narrowed" — which is not a
	// question the push needs to ask.
	repository = hostedSiteRepository(opts, f)
	fmt.Printf("[build] %s: hosted static site → %s\n", f.Name, repository)
	digest, err = hostedStaticPusher(ctx, projectDir, repository, fe)
	if err != nil {
		return "", "", fmt.Errorf("hosted static site %s: %w%s", f.Name, err, deniedPushHint(err, "", repository))
	}
	return repository, digest, nil
}

// hostedSiteRelease is hosted frontend f as the site release of version holds
// it: what decides the published files, for the push and for the
// SBOM that describes them (planPublishedSiteSBOM).
func hostedSiteRelease(f FrontendEntity, env, version string) deploytarget.StaticSiteFrontend {
	fe := frontendToStaticSite(f)
	// Environment-agnostic by construction: no document written, and
	// any travelling in the built bundle removed.
	fe.RuntimeConfigJS = ""
	fe.StripRuntimeConfig = true
	// The same for the association files: they are this env's spec
	// (StaticSite.spec.wellKnown), never part of an artifact that is promoted.
	fe.WellKnown = nil
	// The release marker `forge env status` reads back from the live site
	// (deploytarget.StaticSiteReleaseMarkerPath). It names the release, which
	// every env this artifact is promoted to shares, so the artifact stays
	// environment-agnostic.
	fe.Release = version
	fe.Env = env
	return fe
}

// hostedSiteRepository is where a build pushes hosted frontend f's site
// release: the resolved push plan's rule (above), read by the push and by
// `env build --plan`'s composition rehearsal alike.
func hostedSiteRepository(opts buildOptions, f FrontendEntity) string {
	return hostedStaticDestination(opts.pushPlan.pushBase, f.Image)
}

// hostedStaticSites is the set of frontends a build publishes as hosted
// static sites: every frontend bound to forge.OnHosted that --target does not
// narrow away. The ONE selection both the build (buildHostedStaticSites) and
// the plan (planHostedStaticSites) read, so `forge build --plan` lists exactly
// the sites the cut would push.
func hostedStaticSites(entities *KCLEntities, opts buildOptions) []FrontendEntity {
	if entities == nil {
		return nil
	}
	var sites []FrontendEntity
	for _, f := range entities.Frontends {
		if !frontendIsHosted(f) {
			continue
		}
		if opts.buildTarget != "" && opts.buildTarget != "all" && opts.buildTarget != f.Name {
			continue
		}
		sites = append(sites, f)
	}
	return sites
}

// hostedSitesNeedPush is the build's refusal of a hosted static site it would
// not push (errHostedSiteMustPush), as a check on the rendered env, so
// `forge env build` can make it before it records anything on the control
// plane. --release implies --push, and the caller has already folded it in.
func hostedSitesNeedPush(entities *KCLEntities, opts buildOptions) error {
	if opts.push || opts.pushIfDeclared {
		return nil
	}
	sites := hostedStaticSites(entities, opts)
	if len(sites) == 0 {
		return nil
	}
	names := make([]string, 0, len(sites))
	for _, f := range sites {
		names = append(names, f.Name)
	}
	return errHostedSiteMustPush(opts.env, names)
}

// errHostedSiteMustPush is the refusal a build without --push hits when the
// env binds a frontend to forge.OnHosted. Shared with the plan so the two
// report the same remedy.
func errHostedSiteMustPush(env string, names []string) error {
	return fmt.Errorf("env %q binds frontend(s) %s to forge.OnHosted: a hosted site ships as an OCI release artifact, "+
		"so the build must push — run `forge env build %s --push`, which pushes to each frontend's own `image` reference "+
		"(plus the platform's static.v1 layout)",
		env, strings.Join(names, ", "), env)
}
