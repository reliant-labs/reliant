package cli

// The release of an env that builds no image.
//
// Such an env runs published images only (`image = "docker.io/library/nginx:1.27"`
// with no build). Without this its cut captured nothing and was refused, so the
// env could not be deployed at all.
//
// THE RULE. The cut records every declared image: a digest pin as declared, a
// tag resolved to its digest NOW, as a hosted workload's published image already
// is (harvestHostedBackendArtifacts). The release then pins the bytes, and a
// later re-push of the tag changes nothing until a new release is cut.
//
// The artifact's Version keeps WHAT WAS DECLARED (the tag, or the digest), so a
// render can pin exactly that reference and nothing else: an env that declares
// another tag is refused, never given the old tag's bytes under the new name.
//
// A reference with neither is refused: forge gives it the env's tag, which at
// a release is the release version, so no two releases would mean the same.
//
// Only a release that could not be promoted without them records them. An env
// that builds an image, or whose release already pins one (a hosted workload's)
// or carries only models, is untouched: it cuts the release it always did.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// publishedImagesDArg asks a render for each workload's published images.
const publishedImagesDArg = "forge_published_images=true"

// publishedImage is one image reference an env pulls that forge does not build.
type publishedImage struct{ workload, ref string }

// envBuildsNoImage reports an env none of whose workloads or frontends has an
// image forge builds for a release.
func envBuildsNoImage(entities *KCLEntities) bool {
	if entities == nil {
		return false
	}
	for _, w := range entities.Workloads {
		if w.Image != "" && w.Build.Type != "" && !w.OnRuntime(RuntimeHost) && !w.OnRuntime(RuntimeCompose) {
			return false
		}
	}
	for _, fe := range entities.Frontends {
		if frontendIsHosted(fe) {
			return false
		}
	}
	return true
}

// envReleasesOnlyPublishedImages reports an env that builds no image and runs
// at least one published one, on a runtime that pulls it.
func envReleasesOnlyPublishedImages(entities *KCLEntities) bool {
	if !envBuildsNoImage(entities) {
		return false
	}
	for _, w := range entities.WorkloadsOn(RuntimeHosted) {
		if w.Build.Type == "" && w.Spec.Image != "" {
			return true
		}
	}
	return len(publishedImages(entities)) > 0
}

// publishedImages is the images forge does not build that entities' cluster and
// external workloads pull, sidecars included, as declared. Hosted workloads are
// recorded by harvestHostedBackendArtifacts, and host and compose ones are in no
// release.
func publishedImages(entities *KCLEntities) []publishedImage {
	var out []publishedImage
	if entities == nil {
		return out
	}
	for _, w := range entities.Workloads {
		if !w.OnRuntime(RuntimeCluster) && !w.OnRuntime(RuntimeExternal) {
			continue
		}
		for _, ref := range w.PublishedImages {
			out = append(out, publishedImage{workload: w.Name, ref: ref})
		}
	}
	return out
}

// declaredPin is what a reference pins: its digest, else its tag, else "".
func declaredPin(ref string) string {
	if at := strings.LastIndex(ref, "@"); at >= 0 {
		return ref[at+1:]
	}
	return declaredImageTag(ref)
}

// declaredPins is the repository → declared tag or digest of every image a
// release recorded from a declaration rather than a build.
func declaredPins(artifacts map[string]release.Artifact) map[string]string {
	out := map[string]string{}
	for name, a := range artifacts {
		// A hosted site and its source maps keep a build id in Version.
		_, maps := release.SourcemapsFrontend(name)
		if maps || strings.HasSuffix(name, "/"+deploytarget.StaticSiteRepositorySegment) || a.Kind != release.KindOCI || a.Version == "" {
			continue
		}
		out[name] = a.Version
	}
	return out
}

// pinDeclaredRef is ref by the digest rel recorded for that declaration, else
// ref as it is. For a reader no render pins: an external hook is handed the
// reference itself.
func pinDeclaredRef(rel *release.Release, ref string) string {
	pin := declaredPin(ref)
	if rel == nil || pin == "" || strings.Contains(ref, "@") {
		return ref
	}
	repo := imageRepository(ref)
	if declaredPins(rel.Artifacts)[repo] != pin {
		return ref
	}
	artifact := rel.Artifacts[repo]
	if digest, ok := artifact.SharedDigest(); ok {
		return ref + "@" + digest
	}
	return ref
}

// recordDeclaredImages adds env's published images to artifacts when the env
// builds no image and the release could not be promoted without them: it pins
// no image and is not a model release.
func recordDeclaredImages(ctx context.Context, entities *KCLEntities, artifacts map[string]release.Artifact) error {
	held := release.Release{Artifacts: artifacts}
	if !envBuildsNoImage(entities) || len(held.SharedDigests()) > 0 || releaseOnlyModels(held) {
		return nil
	}
	first := map[string]publishedImage{}
	var errs []string
	for _, image := range publishedImages(entities) {
		repo, pin := imageRepository(image.ref), declaredPin(image.ref)
		if prev, ok := first[repo]; ok {
			if declaredPin(prev.ref) != pin {
				errs = append(errs, fmt.Sprintf("%s declares %s and %s declares %s: a release pins one image per repository, so give both the same reference",
					prev.workload, prev.ref, image.workload, image.ref))
			}
			continue
		}
		first[repo] = image
		if pin == "" {
			errs = append(errs, fmt.Sprintf("%s: image %s names no tag or digest, so forge would give it a different tag at every release. "+
				"This env builds nothing, so say which published image it runs", image.workload, image.ref))
			continue
		}
		digest, platforms := pin, []string(nil)
		if !strings.Contains(image.ref, "@") {
			var err error
			if digest, platforms, err = externalImageDigestResolver(ctx, image.ref); err != nil {
				errs = append(errs, fmt.Sprintf("%s: resolve %s to a digest: %v (this env builds nothing, so its release pins each declared image: "+
					"the reference must exist in its registry)", image.workload, image.ref, err))
				continue
			}
		}
		artifacts[repo] = release.Artifact{
			Kind:      release.KindOCI,
			Mode:      release.ModeShared,
			Digests:   map[string]string{release.SharedVariant: digest},
			Version:   pin,
			Platforms: platforms,
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return fmt.Errorf("the declared images could not be recorded:\n  %s", strings.Join(errs, "\n  "))
	}
	return nil
}

// declaredImageGaps is, for a release that recorded declarations, every
// published image of entities it holds under another one or lacks.
func declaredImageGaps(entities *KCLEntities, artifacts map[string]release.Artifact) []string {
	pins := declaredPins(artifacts)
	if len(pins) == 0 {
		return nil
	}
	var gaps []string
	seen := map[string]bool{}
	for _, image := range publishedImages(entities) {
		if seen[image.ref] {
			continue
		}
		seen[image.ref] = true
		repo := imageRepository(image.ref)
		recorded, declared := pins[repo]
		switch _, held := artifacts[repo]; {
		case declared && recorded != declaredPin(image.ref):
			gaps = append(gaps, fmt.Sprintf("%s (image, used by %s: the release recorded %q and the env declares %s)",
				repo, image.workload, recorded, image.ref))
		case !held && envBuildsNoImage(entities):
			gaps = append(gaps, fmt.Sprintf("%s (image, used by %s)", repo, image.workload))
		}
	}
	return gaps
}

// checkDeclaredImagesMatchRelease refuses to render an env that builds no image
// against a release that recorded other declarations: the references it has no
// pin for would deploy on their mutable tags while the ledger said the release
// was running.
func checkDeclaredImagesMatchRelease(ctx context.Context, releases releaseLedger, entities *KCLEntities, boundRelease, envName string) error {
	if boundRelease == "" || !envBuildsNoImage(entities) || len(publishedImages(entities)) == 0 {
		return nil
	}
	rel, err := releases.Get(ctx, boundRelease)
	if err != nil {
		return fmt.Errorf("read release %q (%s) to check the images env %q declares against it: %w", boundRelease, releases.Location(), envName, err)
	}
	if rel == nil {
		return nil
	}
	gaps := declaredImageGaps(entities, rel.Artifacts)
	if len(gaps) == 0 {
		return nil
	}
	return fmt.Errorf("environment %q is promoted to release %s, which does not hold what the env declares now:\n  %s\n"+
		"Cut a release of this declaration: forge env build %s --release <version> && forge env deploy %s <version>",
		envName, boundRelease, strings.Join(gaps, "\n  "), envName, envName)
}

// checkReleaseHonoured refuses a release-bound render that would not be the
// release: an image forge builds with no digest (checkReleasePinned), or, in an
// env that builds none, another declaration than the release recorded.
func checkReleaseHonoured(ctx context.Context, releases releaseLedger, entities *KCLEntities, digests map[string]string, boundRelease, envName string) error {
	if err := checkReleasePinned(entities, digests, boundRelease, envName); err != nil {
		return err
	}
	return checkDeclaredImagesMatchRelease(ctx, releases, entities, boundRelease, envName)
}
