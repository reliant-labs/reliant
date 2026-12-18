package storage

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// ---- unused images (unusedimages.go) ----

// runUnusedImages runs the layer against f and returns its output.
func runUnusedImages(t *testing.T, f *fakeObjectDaemon, apply bool) (string, error) {
	t.Helper()
	var out strings.Builder
	err := objectRunner(t, f, &out).UnusedImages(context.Background(), apply)
	return out.String(), err
}

// Positive control for every refusal below: a tagged image no container uses,
// built and tagged longer than image_unused (48h) ago, is removed by ID — and
// printed. One with several tags is retained on Docker's refusal, never forced.
func TestUnusedImagesRemovesAnOldTaggedImageNoContainerUses(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{
		{id: "sha256:old", tags: []string{"local/apkkey:test"}, created: ago(5 * day), lastTagged: ago(4 * day), size: 700 << 20},
		{id: "sha256:multi", tags: []string{"otelcol:test-1", "otelcol:test-2"}, created: ago(6 * day), lastTagged: ago(6 * day), size: 90 << 20},
	}}
	out, err := runUnusedImages(t, f, true)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.removedImages, []string{"sha256:old"}) || f.image("sha256:multi") == nil {
		t.Fatalf("removed %v, want only the single-tag image\n%s", f.removedImages, out)
	}
	if !slices.Contains(f.ran, "rmi sha256:old") || !slices.Contains(f.ran, "rmi sha256:multi") {
		t.Fatalf("want every removal bound to its image ID: %v", f.ran)
	}
	for _, c := range f.ran {
		if strings.HasPrefix(c, "rmi ") && (strings.Contains(c, " -f") || strings.Contains(c, "--force")) {
			t.Fatalf("removal was forced: %q", c)
		}
	}
	if !strings.Contains(out, "removed unused image sha256:old (local/apkkey:test, 700.0 MiB") ||
		!strings.Contains(out, "unused images: removed 1 of 2") {
		t.Fatalf("each removal and the total must be printed:\n%s", out)
	}
}

// An image a container — running or stopped — was created from is kept, by
// image ID or by any of its tags (a container created from the tag before it
// moved to a newer build), even by a daemon that would not have refused.
func TestUnusedImagesKeepsAnImageAContainerUses(t *testing.T) {
	f := &fakeObjectDaemon{
		images: []fakeImage{
			{id: "sha256:byid", tags: []string{"vllm:cpu"}, created: ago(30 * day), lastTagged: ago(30 * day)},
			{id: "sha256:bytag", tags: []string{"postgres:latest"}, created: ago(30 * day), lastTagged: ago(30 * day)},
			{id: "sha256:free", tags: []string{"playwright:old"}, created: ago(30 * day), lastTagged: ago(30 * day)},
		},
		containers: []fakeObjectContainer{
			{imageID: "sha256:byid"},
			{imageID: "sha256:superseded", ref: "docker.io/library/postgres"},
		},
	}
	out, err := runUnusedImages(t, f, true)
	if err != nil {
		t.Fatal(err)
	}
	if f.ranRemoval("sha256:byid") || f.ranRemoval("sha256:bytag") {
		t.Fatalf("removed an image a stopped container uses: %v\n%s", f.removedImages, out)
	}
	if !slices.Equal(f.removedImages, []string{"sha256:free"}) {
		t.Fatalf("removed %v, want only sha256:free", f.removedImages)
	}
	if !strings.Contains(out, "retained 2 in use by a container") {
		t.Fatalf("in-use images must be counted as retained:\n%s", out)
	}
}

// An image that arrived within image_unused is kept: built recently, or built
// long ago by its publisher but pulled or tagged here recently. One whose
// creation time cannot be read is kept too.
func TestUnusedImagesKeepsAnImageBuiltOrTaggedWithinTheWindow(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{
		{id: "sha256:built", tags: []string{"app:dev"}, created: ago(2 * time.Hour)},
		{id: "sha256:pulled", tags: []string{"curl:latest"}, created: ago(90 * day), lastTagged: ago(time.Hour)},
		{id: "sha256:edge", tags: []string{"app:edge"}, created: ago(47 * time.Hour)},
	}}
	out, err := runUnusedImages(t, f, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.removedImages) != 0 {
		t.Fatalf("removed %v, all arrived in the last 48h\n%s", f.removedImages, out)
	}
	if !strings.Contains(out, "3 built or tagged in the last 48h0m0s (image_unused)") {
		t.Fatalf("recent images must be counted as retained:\n%s", out)
	}

	// The window is the policy's, not a constant.
	f = &fakeObjectDaemon{images: []fakeImage{{id: "sha256:a", tags: []string{"app:a"}, created: ago(3 * time.Hour), lastTagged: ago(3 * time.Hour)}}}
	r := objectRunner(t, f, &strings.Builder{})
	r.Policy.ImageUnused = "2h"
	if err := r.UnusedImages(context.Background(), true); err != nil || !slices.Equal(f.removedImages, []string{"sha256:a"}) {
		t.Fatalf("image_unused 2h: removed %v, err %v", f.removedImages, err)
	}
}

func TestImageArrivalIsTheLaterOfCreatedAndLastTagTime(t *testing.T) {
	created, tagged := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	for name, tc := range map[string]struct {
		img  imageFacts
		want time.Time
		ok   bool
	}{
		"tagged after build":   {imageFacts{Created: created.Format(time.RFC3339Nano), LastTagTime: tagged.Format(time.RFC3339Nano)}, tagged, true},
		"zero last tag time":   {imageFacts{Created: tagged.Format(time.RFC3339Nano), LastTagTime: "0001-01-01T00:00:00Z"}, time.Time{}, false},
		"no last tag time":     {imageFacts{Created: created.Format(time.RFC3339Nano)}, time.Time{}, false},
		"unreadable creation":  {imageFacts{Created: "", LastTagTime: tagged.Format(time.RFC3339Nano)}, time.Time{}, false},
		"tag older than build": {imageFacts{Created: tagged.Format(time.RFC3339Nano), LastTagTime: created.Format(time.RFC3339Nano)}, tagged, true},
	} {
		got, ok := imageArrival(tc.img)
		if ok != tc.ok || !got.Equal(tc.want) {
			t.Errorf("%s: imageArrival = %v, %v; want %v, %v", name, got, ok, tc.want, tc.ok)
		}
	}
}

// A pinned image is kept: by the digest of one of its digest references (a
// release's pin), by a full reference, or by its ID.
func TestUnusedImagesKeepsPinnedImages(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{
		{id: "sha256:rel", tags: []string{"localhost:5999/app:v1"}, digests: []string{"localhost:5999/app@sha256:feed"}, created: ago(30 * day), lastTagged: ago(30 * day)},
		{id: "sha256:byid", tags: []string{"tool:1"}, created: ago(30 * day), lastTagged: ago(30 * day)},
		{id: "sha256:byref", tags: []string{"tool:2"}, created: ago(30 * day), lastTagged: ago(30 * day)},
		{id: "sha256:free", tags: []string{"tool:3"}, created: ago(30 * day), lastTagged: ago(30 * day)},
	}}
	var out strings.Builder
	r := objectRunner(t, f, &out)
	r.Policy.Pins = []string{"sha256:feed", "sha256:byid", "tool:2"}
	if err := r.UnusedImages(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.removedImages, []string{"sha256:free"}) {
		t.Fatalf("removed %v, want only the unpinned image\n%s", f.removedImages, out.String())
	}
	if !strings.Contains(out.String(), "3 pinned") {
		t.Fatalf("pinned images must be counted as retained:\n%s", out.String())
	}
}

// The newest image of each repository of a backed local registry is kept: it
// is what a deploy of that repository's current tag pulls. Older images of
// the same repository, and repositories of a registry nothing backs, are aged
// like any other.
func TestUnusedImagesKeepsTheCurrentImageOfALiveLocalRegistry(t *testing.T) {
	f := &fakeObjectDaemon{
		images: []fakeImage{
			{id: "sha256:v1", tags: []string{"localhost:5051/app:v1"}, created: ago(10 * day), lastTagged: ago(10 * day)},
			{id: "sha256:v2", tags: []string{"localhost:5051/app:v2"}, created: ago(5 * day), lastTagged: ago(5 * day)},
			{id: "sha256:k3d", tags: []string{"k3d-reg:5052/api:dev"}, created: ago(9 * day), lastTagged: ago(9 * day)},
			{id: "sha256:dead", tags: []string{"localhost:5999/app:v9"}, created: ago(4 * day), lastTagged: ago(4 * day)},
		},
		containers: []fakeObjectContainer{
			{imageID: "sha256:registry", name: "k3d-dev-registry", hostPorts: []string{"5051"}},
			{imageID: "sha256:registry", name: "k3d-reg"},
		},
	}
	out, err := runUnusedImages(t, f, true)
	if err != nil {
		t.Fatal(err)
	}
	if f.ranRemoval("sha256:v2") || f.ranRemoval("sha256:k3d") {
		t.Fatalf("removed a live local registry's current image: %v\n%s", f.removedImages, out)
	}
	if !slices.Equal(f.removedImages, []string{"sha256:v1", "sha256:dead"}) {
		t.Fatalf("removed %v, want the superseded v1 and the dead registry's image\n%s", f.removedImages, out)
	}
	if !strings.Contains(out, "2 current in a local registry") {
		t.Fatalf("current local-registry images must be counted as retained:\n%s", out)
	}
}

// A daemon refusal (a container created from the image after the plan) is
// retained and reported, never forced, and does not fail the layer; an image
// tagged since the plan is retained before the daemon is asked.
func TestUnusedImagesRetainsARefusalWithoutForcing(t *testing.T) {
	f := &fakeObjectDaemon{
		images: []fakeImage{
			{id: "sha256:a", tags: []string{"app:a"}, created: ago(30 * day), lastTagged: ago(30 * day)},
			{id: "sha256:raced", tags: []string{"app:r"}, created: ago(25 * day), lastTagged: ago(25 * day)},
			{id: "sha256:b", tags: []string{"app:b"}, created: ago(20 * day), lastTagged: ago(20 * day)},
		},
		removeErr: map[string]error{"sha256:a": errors.New(
			"Error response from daemon: conflict: unable to delete sha256:a (must be forced) - image is being used by stopped container 1")},
		tagBeforeRemove: map[string]string{"sha256:raced": "app:keep"},
	}
	out, err := runUnusedImages(t, f, true)
	if err != nil {
		t.Fatalf("a refusal must not fail the layer: %v", err)
	}
	if !slices.Equal(f.removedImages, []string{"sha256:b"}) {
		t.Fatalf("removed %v, want only sha256:b\n%s", f.removedImages, out)
	}
	if !strings.Contains(out, "kept unused image sha256:a: ") || !strings.Contains(out, "kept unused image sha256:raced: tagged app:keep since the plan") {
		t.Fatalf("each refusal must be reported:\n%s", out)
	}
	if f.ranRemoval("sha256:raced") {
		t.Fatalf("asked the daemon to remove an image tagged since the plan: %v", f.ran)
	}
	for _, c := range f.ran {
		if strings.HasPrefix(c, "rmi ") && (strings.Contains(c, " -f") || strings.Contains(c, "--force")) {
			t.Fatalf("removal was forced: %q", c)
		}
	}
}

// A preview prints every target and removes nothing.
func TestUnusedImagesPreviewRemovesNothing(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{
		{id: "sha256:a", tags: []string{"app:a"}, created: ago(3 * day), lastTagged: ago(3 * day)},
		{id: "sha256:b", tags: []string{"app:b"}, created: ago(4 * day), lastTagged: ago(4 * day)},
	}}
	out, err := runUnusedImages(t, f, false)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.ran, func(c string) bool { return strings.HasPrefix(c, "rmi ") }) {
		t.Fatalf("a preview removed something: %v", f.ran)
	}
	for _, id := range []string{"sha256:a", "sha256:b"} {
		if !strings.Contains(out, "remove unused image "+id) {
			t.Fatalf("the preview does not list %s:\n%s", id, out)
		}
	}
	if !strings.Contains(out, "unused images: 2 removable") {
		t.Fatalf("the preview must total its targets:\n%s", out)
	}
}

// One pass asks the daemon for at most max_docker_removals_per_pass objects,
// longest idle first, and says it was cut off; the next pass continues.
func TestUnusedImagesHonourThePassCap(t *testing.T) {
	f := &fakeObjectDaemon{}
	for i := range 5 {
		f.images = append(f.images, fakeImage{id: fmt.Sprintf("sha256:%d", i), tags: []string{fmt.Sprintf("app:%d", i)}, created: ago(time.Duration(10-i) * day), lastTagged: ago(time.Duration(10-i) * day)})
	}
	r := objectRunner(t, f, &strings.Builder{})
	r.Policy.MaxDockerRemovalsPerPass = 2
	err := r.UnusedImages(context.Background(), true)
	var cut *CutOffError
	if !errors.As(err, &cut) || !errors.Is(err, errDockerCap) {
		t.Fatalf("a capped layer must be cut off: %v", err)
	}
	if !slices.Equal(f.removedImages, []string{"sha256:0", "sha256:1"}) {
		t.Fatalf("removed %v, want the two longest idle", f.removedImages)
	}
	if err := objectRunner(t, f, &strings.Builder{}).UnusedImages(context.Background(), true); err != nil || len(f.images) != 0 {
		t.Fatalf("the next passes must finish the job: %v, left %v", err, f.images)
	}
}

// When the container list cannot be read, which images are in use is unknown,
// so nothing is removed and the layer fails.
func TestUnusedImagesRetainEverythingWhenContainersCannotBeListed(t *testing.T) {
	f := &fakeObjectDaemon{
		images: []fakeImage{{id: "sha256:old", tags: []string{"app:old"}, created: ago(30 * day), lastTagged: ago(30 * day)}},
		failPS: true,
	}
	if _, err := runUnusedImages(t, f, true); err == nil || len(f.removedImages) != 0 {
		t.Fatalf("an unknown in-use set must retain everything and fail the layer: removed %v, err %v", f.removedImages, err)
	}
}

// The full pass removes unused tagged images, explicit or scheduled; the
// non-disruptive background pass never does (a stack coming up may be about
// to run one by name), though it still removes dangling images.
func TestUnusedTaggedImagesAreRemovedOnlyByTheFullPass(t *testing.T) {
	images := func() []fakeImage {
		return []fakeImage{
			{id: "sha256:tagged", tags: []string{"app:old"}, created: ago(30 * day), lastTagged: ago(30 * day)},
			{id: "sha256:dangling", created: ago(30 * day), lastTagged: ago(30 * day)},
		}
	}
	for _, explicit := range []bool{false, true} {
		f := &fakeObjectDaemon{images: images()}
		var out strings.Builder
		r := quietHostRunner(t, f, &out)
		r.Explicit = explicit
		_ = r.GC(context.Background(), true)
		if !f.ranRemoval("sha256:tagged") {
			t.Fatalf("explicit=%v: the full pass did not remove the unused tagged image: %v\n%s", explicit, f.ran, out.String())
		}
	}

	f := &fakeObjectDaemon{images: images()}
	var out strings.Builder
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_ = quietHostRunner(t, f, &out).NonDisruptiveGC(ctx, true)
	if f.ranRemoval("sha256:tagged") {
		t.Fatalf("the background pass removed a tagged image\n%s", out.String())
	}
	if !f.ranRemoval("sha256:dangling") {
		t.Fatalf("the background pass must still remove dangling images: %v\n%s", f.ran, out.String())
	}
}

func TestUnusedImagesClassicPullGetsPersistedHostLocalWindow(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{{
		id: "sha256:classic", tags: []string{"app:classic"}, created: ago(90 * day),
	}}}
	r := objectRunner(t, f, &strings.Builder{})
	now := time.Now()
	plan, err := r.planUnusedImages(context.Background(), now, 48*time.Hour)
	if err != nil || len(plan.targets) != 0 || plan.young != 1 {
		t.Fatalf("fresh classic-store pull: plan %+v, err %v", plan, err)
	}
	// A new runner reads the same persisted observation rather than the
	// publisher's creation time or the time of this new pass.
	next := objectRunner(t, f, &strings.Builder{})
	next.PolicyPath = r.PolicyPath
	plan, err = next.planUnusedImages(context.Background(), now.Add(47*time.Hour), 48*time.Hour)
	if err != nil || len(plan.targets) != 0 || plan.young != 1 {
		t.Fatalf("within host-local window: plan %+v, err %v", plan, err)
	}
	plan, err = next.planUnusedImages(context.Background(), now.Add(49*time.Hour), 48*time.Hour)
	if err != nil || len(plan.targets) != 1 || !plan.targets[0].Arrived.Equal(now) {
		t.Fatalf("expired host-local window: plan %+v, err %v", plan, err)
	}
	// An absent image loses its observation, including on an empty listing.
	images := f.images
	f.images = nil
	if _, err := next.planUnusedImages(context.Background(), now.Add(50*time.Hour), 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	f.images = images
	plan, err = next.planUnusedImages(context.Background(), now.Add(51*time.Hour), 48*time.Hour)
	if err != nil || len(plan.targets) != 0 || plan.young != 1 {
		t.Fatalf("reappeared image needs a fresh window: plan %+v, err %v", plan, err)
	}
}

func TestUnusedImagesRemovedClassicPullGetsFreshWindow(t *testing.T) {
	img := fakeImage{id: "sha256:classic", tags: []string{"app:classic"}, created: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)}
	f := &fakeObjectDaemon{images: []fakeImage{img}}
	r := objectRunner(t, f, &strings.Builder{})
	ctx := context.Background()
	first := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, err := r.planUnusedImages(ctx, first, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := r.UnusedImages(ctx, true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.removedImages, []string{img.id}) || len(f.images) != 0 {
		t.Fatalf("expired classic-store image was not removed: %v", f.removedImages)
	}
	// Re-pull the identical image before any scan can observe its absence.
	f.images = []fakeImage{img}
	next := objectRunner(t, f, &strings.Builder{})
	next.PolicyPath = r.PolicyPath
	pulled := first.Add(4 * day)
	for _, elapsed := range []time.Duration{0, 47 * time.Hour, 49 * time.Hour} {
		plan, err := next.planUnusedImages(ctx, pulled.Add(elapsed), 48*time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if elapsed < 48*time.Hour {
			if len(plan.targets) != 0 || plan.young != 1 {
				t.Fatalf("re-pull at %s needs a fresh window: %+v", elapsed, plan)
			}
		} else if len(plan.targets) != 1 || !plan.targets[0].Arrived.Equal(pulled) {
			t.Fatalf("re-pull must expire from its new observation: %+v", plan)
		}
	}
}

func TestUnusedImagesArrivalPersistenceFailurePreventsRemoval(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{{id: "sha256:classic", tags: []string{"app:classic"}}}}
	r := objectRunner(t, f, &strings.Builder{})
	path := filepath.Join(filepath.Dir(r.PolicyPath), "unused-image-arrivals.json")
	// A directory at the state path makes persistence fail even as root.
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	outcome, err := r.removeUnusedImage(context.Background(), r.deletes(), UnusedImage{
		ID: "sha256:classic", Tags: []string{"app:classic"},
	})
	if err == nil || outcome != dockerFailed || len(f.removedImages) != 0 {
		t.Fatalf("failed persistence must retain the image: outcome %v, err %v, removed %v", outcome, err, f.removedImages)
	}
}

func TestUnusedImagesTagRetargetedAfterInspectCannotDeleteReplacement(t *testing.T) {
	f := &fakeObjectDaemon{images: []fakeImage{
		{id: "sha256:old", tags: []string{"app:a", "app:b"}, created: ago(30 * day), lastTagged: ago(30 * day)},
		{id: "sha256:fresh", created: ago(time.Hour)},
	}}
	r := objectRunner(t, f, &strings.Builder{})
	retargeted := false
	r.Command = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		// Move the tag only after the final inspect has returned, immediately
		// before Docker resolves rmi's arguments.
		if len(args) > 0 && args[0] == "rmi" {
			f.image("sha256:old").tags = []string{"app:a"}
			f.image("sha256:fresh").tags = []string{"app:b"}
			retargeted = true
		}
		return f.command(ctx, name, args...)
	}
	if err := r.UnusedImages(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if !retargeted || !slices.Equal(f.removedImages, []string{"sha256:old"}) {
		t.Fatalf("race was not exercised safely: retargeted %v, removed %v", retargeted, f.removedImages)
	}
	if img := f.tagged("app:b"); img == nil || img.id != "sha256:fresh" {
		t.Fatalf("replacement image and its tag must survive: %+v", f.images)
	}
	if !slices.Contains(f.ran, "rmi sha256:old") {
		t.Fatalf("removal must name the immutable image ID: %v", f.ran)
	}
}

func TestRefRepository(t *testing.T) {
	for ref, want := range map[string]string{
		"app:dev":                         "app",
		"localhost:5051/app:v1":           "localhost:5051/app",
		"localhost:5051/app":              "localhost:5051/app",
		"localhost:5051/app@sha256:feed":  "localhost:5051/app",
		"registry.localhost:5000/a/b:tag": "registry.localhost:5000/a/b",
		"docker.io/library/postgres:16.4": "docker.io/library/postgres",
	} {
		if got := refRepository(ref); got != want {
			t.Errorf("refRepository(%q) = %q, want %q", ref, got, want)
		}
	}
}
