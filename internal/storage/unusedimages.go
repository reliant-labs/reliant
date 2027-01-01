package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// Unused images: tagged host images that no container, running or stopped,
// was created from, and that have not arrived on this host for image_unused
// (default 48h).
//
// image_unused once reached only the kubelet inside k3d's nodes
// (Policy.KubeletConfig). Nothing aged the HOST's images: the dangling layer
// takes only untagged ones and the local-image layer only tags of a dead
// registry. On a build host on 2026-12-10 that left 47 GB of images, 35.7 GB
// of them tagged images no container used (test tags, a CPU model server, a
// workspace base per daemon). This layer enforces the same window on the host.
//
// It runs in the full pass (`forge storage gc`, explicit or the installed
// schedule), never in the non-disruptive background pass: a tagged image can
// be selected by name, so a stack coming up may be about to create a
// container from it. Being wrong costs a re-pull or a rebuild, never data. An
// image is kept when ANY of these holds:
//
//   - a container, running or stopped, was created from it: by image ID, or by
//     any of its tags or digest references;
//   - it is pinned (policy pins: a release's digests, or an image ID or
//     reference);
//   - it is the newest image of a repository in a local registry that is
//     still backed (localimages.go's notion of a live alias): the image a
//     deploy or `docker run` of that repository's current tag pulls;
//   - it arrived on this host within image_unused (imageArrival).
//
// Removal is never forced, so the daemon's in-use check is the last guard
// after forge's, and a refusal is retained and reported, not a failure.

// unusedImageFactsFormat is imageFactsFormat plus the time a tag last moved.
const unusedImageFactsFormat = `{"Id":{{json .Id}},"Created":{{json .Created}},"RepoTags":{{json .RepoTags}},"RepoDigests":{{json .RepoDigests}},"Size":{{.Size}},"LastTagTime":{{json .Metadata.LastTagTime}}}`

// UnusedImage is one tagged image a pass may remove.
type UnusedImage struct {
	ID   string
	Tags []string
	// Arrived is imageArrival's answer: the latest time docker can show the
	// image was built, pulled or tagged here.
	Arrived time.Time
	Size    uint64
}

func (img UnusedImage) describe() string {
	return fmt.Sprintf("%s (%s, %s, last built or tagged %s)", img.ID, strings.Join(img.Tags, ", "), formatBytes(img.Size), img.Arrived.UTC().Format(time.RFC3339))
}

// unusedImagePlan is a pass's unused images: the removable ones, longest idle
// first, and how many were retained for each reason.
type unusedImagePlan struct {
	targets                               []UnusedImage
	inUse, pinned, registryCurrent, young int
}

// imageArrival is how recently an image can be shown to have been wanted on
// this host. Docker records no last-use time for an image, and the containers
// that used one leave no trace once removed, so the most conservative signal
// it exposes is the later of:
//
//   - Created: when the image was built. For a pulled image that is when its
//     publisher built it, possibly months ago, so alone it would age a fresh
//     pull at once.
//   - Metadata.LastTagTime: when a tag last pointed at it on this host — a
//     build or `docker tag`, and, under the containerd image store, a pull or
//     `docker load`. The classic store leaves it zero for a pull, so the
//     planner supplies a persisted first-observed timestamp instead.
//
// An image used only as a build's base, or by a container since removed, is
// therefore aged from its arrival, not its last use: the next build or run
// re-pulls it. ok is false when Created cannot be read or no host-local
// timestamp is available; such an image is retained.
func imageArrival(img imageFacts) (arrived time.Time, ok bool) {
	created, err := time.Parse(time.RFC3339Nano, img.Created)
	if err != nil {
		return time.Time{}, false
	}
	tagged, err := time.Parse(time.RFC3339Nano, img.LastTagTime)
	if err != nil || tagged.IsZero() {
		return time.Time{}, false
	}
	if tagged.After(created) {
		return tagged, true
	}
	return created, true
}

// observeUnusedImages supplies a host-local age for classic-store pulls.
// Forget absent IDs so an image observed again after removal gets a fresh window.
// Without a state path, unknown arrivals remain unknown and are retained.
func (r Runner) observeUnusedImages(facts []imageFacts, now time.Time) error {
	if r.PolicyPath == "" {
		return nil
	}
	path := filepath.Join(filepath.Dir(r.PolicyPath), "unused-image-arrivals.json")
	previous := map[string]time.Time{}
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(b, &previous); err != nil {
			return fmt.Errorf("read unused image arrivals: %w", err)
		}
	}
	next := map[string]time.Time{}
	for i := range facts {
		img := &facts[i]
		tagged, err := time.Parse(time.RFC3339Nano, img.LastTagTime)
		if err == nil && !tagged.IsZero() {
			continue
		}
		observed := previous[img.ID]
		if observed.IsZero() {
			observed = now
		}
		next[img.ID] = observed
		img.LastTagTime = observed.Format(time.RFC3339Nano)
	}
	b, err = json.Marshal(next)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, append(b, '\n'), 0o600)
}

// forgetUnusedImage invalidates an observation before removal so a re-pull of
// the same ID gets a fresh window even without an intervening scan. Persist
// first: if this fails, keep the image rather than leave a stale age on disk.
// A Docker refusal may reset its window too, which is conservative.
func (r Runner) forgetUnusedImage(id string) error {
	if r.PolicyPath == "" {
		return nil
	}
	path := filepath.Join(filepath.Dir(r.PolicyPath), "unused-image-arrivals.json")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var arrivals map[string]time.Time
	if err := json.Unmarshal(b, &arrivals); err != nil {
		return fmt.Errorf("read unused image arrivals: %w", err)
	}
	delete(arrivals, id)
	b, err = json.Marshal(arrivals)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(path, append(b, '\n'), 0o600)
}

// planUnusedImages lists every tagged image and keeps as targets only those
// the rules above do not retain. A failed docker call fails the plan: nothing
// is removed on a guess.
func (r Runner) planUnusedImages(ctx context.Context, now time.Time, window time.Duration) (unusedImagePlan, error) {
	var plan unusedImagePlan
	b, err := r.docker(ctx, "image", "ls", "--filter", "dangling=false", "--no-trunc", "--quiet")
	if err != nil {
		return plan, err
	}
	ids := uniqueFields(b)
	if len(ids) == 0 {
		return plan, r.observeUnusedImages(nil, now)
	}
	used, err := r.containerImageUse(ctx)
	if err != nil {
		return plan, err
	}
	live, err := r.liveLocalRegistries(ctx)
	if err != nil {
		return plan, err
	}
	facts, err := r.inspectImages(ctx, unusedImageFactsFormat, ids)
	if err != nil {
		return plan, err
	}
	if err := r.observeUnusedImages(facts, now); err != nil {
		return plan, err
	}
	usedRefs := map[string]bool{}
	for ref := range used {
		usedRefs[familiarRef(ref)] = true
	}
	pins := map[string]bool{}
	for _, pin := range r.Policy.Pins {
		pins[pin] = true
	}
	// The newest arrival of each repository of a backed local registry.
	newest := map[string]time.Time{}
	for _, img := range facts {
		arrived, ok := imageArrival(img)
		if !ok {
			continue
		}
		for _, repo := range backedLocalRepositories(img, live) {
			if arrived.After(newest[repo]) {
				newest[repo] = arrived
			}
		}
	}
	for _, img := range facts {
		arrived, ok := imageArrival(img)
		switch {
		case len(img.RepoTags) == 0:
			// Untagged since the listing: the dangling layer's, not counted.
		case used[img.ID] || referencedBy(img, usedRefs):
			plan.inUse++
		case imagePinned(img, pins):
			plan.pinned++
		case ok && currentLocalImage(img, arrived, newest, live):
			plan.registryCurrent++
		case !ok || now.Sub(arrived) < window:
			plan.young++
		default:
			plan.targets = append(plan.targets, UnusedImage{ID: img.ID, Tags: img.RepoTags, Arrived: arrived, Size: img.Size})
		}
	}
	sort.SliceStable(plan.targets, func(i, j int) bool { return plan.targets[i].Arrived.Before(plan.targets[j].Arrived) })
	return plan, nil
}

// referencedBy reports whether a container was created from any of img's
// tags or digest references (refs holds familiarRef forms).
func referencedBy(img imageFacts, refs map[string]bool) bool {
	for _, ref := range append(append([]string{}, img.RepoTags...), img.RepoDigests...) {
		if refs[familiarRef(ref)] {
			return true
		}
	}
	return false
}

// familiarRef is the short form of an image reference, so `postgres`,
// `postgres:latest` and `docker.io/library/postgres:latest` match.
func familiarRef(ref string) string {
	ref = strings.TrimPrefix(ref, "docker.io/")
	ref = strings.TrimPrefix(ref, "library/")
	if !strings.Contains(ref, "@") {
		ref = strings.TrimSuffix(ref, ":latest")
	}
	return ref
}

// imagePinned reports whether a policy pin names img: its ID, one of its
// references, or the digest of one of its digest references.
func imagePinned(img imageFacts, pins map[string]bool) bool {
	if len(pins) == 0 {
		return false
	}
	if pins[img.ID] {
		return true
	}
	for _, ref := range append(append([]string{}, img.RepoTags...), img.RepoDigests...) {
		if pins[ref] {
			return true
		}
		if _, digest, ok := strings.Cut(ref, "@"); ok && pins[digest] {
			return true
		}
	}
	return false
}

// backedLocalRepositories is every repository img is tagged in whose host is
// a backed local registry alias.
func backedLocalRepositories(img imageFacts, live localRegistries) []string {
	var repos []string
	for _, tag := range img.RepoTags {
		repo := refRepository(tag)
		host, _, ok := strings.Cut(repo, "/")
		if !ok {
			continue
		}
		if local, backed := live.backs(host); local && backed {
			repos = append(repos, repo)
		}
	}
	return repos
}

// currentLocalImage reports whether img is the newest image of any backed
// local-registry repository it is tagged in. Ties all count as newest.
func currentLocalImage(img imageFacts, arrived time.Time, newest map[string]time.Time, live localRegistries) bool {
	for _, repo := range backedLocalRepositories(img, live) {
		if !arrived.Before(newest[repo]) {
			return true
		}
	}
	return false
}

// refRepository is the repository of an image reference: the reference
// without its tag or digest.
func refRepository(ref string) string {
	if repo, _, ok := strings.Cut(ref, "@"); ok {
		return repo
	}
	if i := strings.LastIndex(ref, ":"); i > strings.LastIndex(ref, "/") {
		return ref[:i]
	}
	return ref
}

// UnusedImages removes every planned unused image, or only lists them when
// apply is false. Longest idle go first, so a pass stopped by its caps or
// deadline has reclaimed the oldest.
func (r Runner) UnusedImages(ctx context.Context, apply bool) error {
	window, err := time.ParseDuration(r.Policy.ImageUnused)
	if err != nil {
		return fmt.Errorf("storage: invalid image_unused %q: %w", r.Policy.ImageUnused, err)
	}
	d := r.deletes()
	plan, err := r.planUnusedImages(ctx, time.Now(), window)
	if err != nil {
		return dockerLayerErr(d, err)
	}
	var (
		removed int
		freed   uint64
		failed  []string
		stop    error
	)
	for _, img := range plan.targets {
		if !apply {
			r.print("remove unused image %s\n", img.describe())
			continue
		}
		outcome, err := r.removeUnusedImage(ctx, d, img)
		if stopsPass(err) {
			stop = err
			break
		}
		switch outcome {
		case dockerRemoved:
			removed++
			freed += img.Size
			r.print("removed unused image %s\n", img.describe())
		case dockerRefused:
			r.print("kept unused image %s: %v\n", img.ID, err)
		case dockerFailed:
			failed = append(failed, fmt.Sprintf("%s: %v", img.ID, err))
		}
	}
	retained := fmt.Sprintf("retained %d in use by a container, %d pinned, %d current in a local registry, %d built or tagged in the last %s (image_unused)",
		plan.inUse, plan.pinned, plan.registryCurrent, plan.young, window)
	if apply {
		r.print("unused images: removed %d of %d (up to %s; shared layers free less); %s\n", removed, len(plan.targets), formatBytes(freed), retained)
	} else {
		r.print("unused images: %d removable; %s\n", len(plan.targets), retained)
	}
	if stop != nil {
		return stop
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not remove %d unused image(s): %s", len(failed), strings.Join(failed, "; "))
	}
	return nil
}

// removeUnusedImage re-reads the image's tags right before removing it, and
// retains an image tagged since the plan: somebody just named it.
//
// Removal always names the immutable ID: a tag may move after inspection.
// Docker refuses multi-tag images without force; retain and report those
// rather than risk deleting a replacement image or bypassing in-use checks.
func (r Runner) removeUnusedImage(ctx context.Context, d deleter, img UnusedImage) (dockerRemoval, error) {
	if err := d.grantObject(ctx); err != nil {
		return dockerFailed, err
	}
	what := "docker rmi " + img.ID
	b, err := r.docker(ctx, "image", "inspect", "--format", "{{json .RepoTags}}", img.ID)
	if err != nil {
		return classifyDockerRemoval(d, what, err)
	}
	var tags []string
	if err := json.Unmarshal(b, &tags); err != nil {
		return dockerFailed, fmt.Errorf("parse docker image inspect: %w", err)
	}
	planned := map[string]bool{}
	for _, tag := range img.Tags {
		planned[tag] = true
	}
	var added []string
	for _, tag := range tags {
		if !planned[tag] {
			added = append(added, tag)
		}
	}
	if len(added) > 0 {
		return dockerRefused, fmt.Errorf("tagged %s since the plan", strings.Join(added, ", "))
	}
	if err := r.forgetUnusedImage(img.ID); err != nil {
		return dockerFailed, fmt.Errorf("forget unused image arrival: %w", err)
	}
	_, err = r.docker(ctx, "rmi", img.ID)
	return classifyDockerRemoval(d, what, err)
}
