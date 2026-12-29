package cli

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/cutjournal"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	cutSiteRepo = "reg.example/p/web/static.v1"
	staleDigest = "sha256:3333333333333333333333333333333333333333333333333333333333333333"
)

// siteCut is a cutFixture whose env also publishes one hosted static site,
// with the record an earlier build left for it.
func siteCut(t *testing.T) (*cutFixture, *KCLEntities) {
	t.Helper()
	f := newCutFixture(t)
	f.opts.pushPlan.destinations = append(f.opts.pushPlan.destinations, imageDestination{repository: cutSiteRepo})
	mustNoErr(t, buildtarget.WriteState(f.dir, "prod", buildtarget.State{Service: "web", Image: cutSiteRepo, Tag: staleDigest, Digest: staleDigest}))
	mustNoErr(t, deploytarget.WriteSourcemapsState(f.dir, "prod", deploytarget.SourcemapsRecord{Frontend: "web", BuildID: "stale"}))
	return f, &KCLEntities{Frontends: []FrontendEntity{{
		Name: "web", Path: "frontends/web", Image: "reg.example/p/web",
		Runtime: FrontendRuntime{Type: FrontendRuntimeHosted},
	}}}
}

// stubSitePush answers every site push with digest and err, and counts them.
func stubSitePush(t *testing.T, digest string, err error) *int {
	t.Helper()
	prev := hostedStaticPusher
	t.Cleanup(func() { hostedStaticPusher = prev })
	n := 0
	hostedStaticPusher = func(context.Context, string, string, deploytarget.StaticSiteFrontend) (string, error) {
		n++
		return digest, err
	}
	return &n
}

// The site push fails after every image is pushed. A retry from the same
// commit pushes the site and records the release over the same images.
func TestCutWhoseSiteFailedIsResumed(t *testing.T) {
	f, entities := siteCut(t)
	ctx := context.Background()

	stubSitePush(t, "", errors.New("registry unavailable"))
	if err := finishReleaseArtifacts(ctx, f.opts, entities, f.pushed); err == nil || !strings.Contains(err.Error(), "registry unavailable") {
		t.Fatalf("the cut with a failed site = %v, want the push error", err)
	}
	if len(f.cuts) != 0 {
		t.Fatal("a cut without its site was recorded")
	}
	// A forge that predates pending sites reads only this tag, and would
	// record the release without them.
	if _, err := f.registry[cutAPI].Resolve(ctx, cutVersion+cutjournal.TagSuffix); err == nil {
		t.Fatal("the incomplete cut left a journal under the complete cut's tag")
	}
	f.reboot(t)

	found, err := findInterruptedCut(ctx, f.dir, entities, f.opts)
	if err != nil || !found.resumable() || !slices.Equal(found.Journal.Pending, []string{"web"}) {
		t.Fatalf("findInterruptedCut = %+v, %v; want resumable with web pending", found, err)
	}
	for _, file := range found.Journal.State {
		if strings.Contains(string(file.Data), staleDigest) || strings.HasPrefix(file.Name, "sourcemaps-") {
			t.Errorf("the journal carries an earlier build's record of the pending site: %s", file.Name)
		}
	}

	// The site fails again: still nothing recorded, still resumable.
	if resumed, err := resumeInterruptedCut(ctx, entities, f.opts); resumed || err == nil || len(f.cuts) != 0 {
		t.Fatalf("resume with a failing site = %v, %v, %d cut(s); want the push error and no record", resumed, err, len(f.cuts))
	}

	siteDigest := pushTestImage(t, f.registry[cutAPI], "site", "site")
	pushes := stubSitePush(t, siteDigest, nil)
	resumed, err := resumeInterruptedCut(ctx, entities, f.opts)
	if err != nil || !resumed || *pushes != 1 || len(f.cuts) != 1 {
		t.Fatalf("resume = %v, %v with %d site push(es) and %d cut(s); want one of each", resumed, err, *pushes, len(f.cuts))
	}
	want := map[string]string{cutAPI: f.digests[cutAPI], cutWorker: f.digests[cutWorker], cutSiteRepo: siteDigest}
	for repo, digest := range want {
		if got := f.cuts[0][repo].Digests[release.SharedVariant]; got != digest {
			t.Errorf("the release records %s as %q, want %s", repo, got, digest)
		}
	}
	// Interrupted again before its record, the cut is now complete.
	j, _, err := cutjournal.Fetch(ctx, f.registry[cutAPI], cutVersion+cutjournal.TagSuffix)
	if err != nil || len(j.Pending) != 0 {
		t.Fatalf("journal after the resume: pending %v, %v; want a complete one", j.Pending, err)
	}
}

// The site may have failed on a bug the next commit fixes. A checkout that
// cannot resume the cut builds it again, and never adopts its images.
func TestCutWhoseSiteFailedIsRebuiltFromAnotherCheckout(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func(*cutFixture, *KCLEntities)
		want string
	}{
		"another commit":    {func(f *cutFixture, _ *KCLEntities) { f.prov.Commit = strings.Repeat("2", 40) }, "this checkout is at 222222222222"},
		"site not declared": {func(_ *cutFixture, e *KCLEntities) { e.Frontends = nil }, "hosted static site web was not pushed"},
	} {
		t.Run(name, func(t *testing.T) {
			f, entities := siteCut(t)
			ctx := context.Background()
			writeImagesCutJournal(ctx, f.opts, entities, f.pushed)
			f.reboot(t)
			tc.edit(f, entities)
			pushes := stubSitePush(t, staleDigest, nil)
			found, err := findInterruptedCut(ctx, f.dir, entities, f.opts)
			if err != nil || found.resumable() || !strings.Contains(strings.Join(found.Problems, ";"), tc.want) {
				t.Fatalf("findInterruptedCut = %+v, %v; want a problem containing %q", found, err, tc.want)
			}
			if resumed, err := resumeInterruptedCut(ctx, entities, f.opts); resumed || err != nil {
				t.Fatalf("resumeInterruptedCut = %v, %v; want an ordinary build", resumed, err)
			}
			if *pushes != 0 || len(f.cuts) != 0 {
				t.Fatal("a cut that cannot be resumed pushed a site or recorded a release")
			}
		})
	}
}

// A cut with no hosted site writes the one journal it always did.
func TestCutWithoutSitesWritesNoImagesJournal(t *testing.T) {
	f := newCutFixture(t)
	writeImagesCutJournal(context.Background(), f.opts, &KCLEntities{}, f.pushed)
	if _, err := f.registry[cutAPI].Resolve(context.Background(), cutVersion+cutjournal.ImagesTagSuffix); err == nil {
		t.Fatal("a cut with no hosted site wrote an images journal")
	}
}
