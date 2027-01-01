package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// hostedSiteEntities is one hosted site with a host-bearing image, so the push
// plan needs no push base.
func hostedSiteEntities() *KCLEntities {
	return &KCLEntities{Frontends: []FrontendEntity{{
		Name: "web", Image: "ghcr.io/acme/web", Path: ".", Type: "vite", PublicDir: "dist",
		Runtime: FrontendRuntime{Type: FrontendRuntimeHosted},
	}}}
}

// blockingSitePusher stands in for the site push: it says when it started and
// returns only when release closes, or its context ends.
func blockingSitePusher(t *testing.T) (entered <-chan string, release chan<- struct{}) {
	t.Helper()
	in := make(chan string, 4)
	rel := make(chan struct{})
	prev := hostedStaticPusher
	hostedStaticPusher = func(ctx context.Context, _, repository string, _ deploytarget.StaticSiteFrontend) (string, error) {
		in <- repository
		select {
		case <-rel:
			return hostedStaticDigest, nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	t.Cleanup(func() { hostedStaticPusher = prev })
	return in, rel
}

// TestHostedSitesBuildBesideTheImages: a parallel, pushing build starts the
// hosted sites' push before the image stages and records nothing until the
// cut joins it; the record is then what a build in line would write.
func TestHostedSitesBuildBesideTheImages(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir) // the cut records under the project the build runs in (projectDirForKCL)
	entered, release := blockingSitePusher(t)
	opts := buildOptions{env: "prod", release: "v1", parallel: true, pushPlan: pushPlan{push: true, env: "prod"}}
	entities := hostedSiteEntities()

	b := startHostedStaticSites(context.Background(), dir, entities, opts, buildTargetSet{})
	if b == nil {
		t.Fatal("a parallel pushing build with a hosted site started no background push")
	}
	defer b.stop()
	if repo := testkit.Receive(t, "the site push, started before the stages", entered); repo != "ghcr.io/acme/web/static.v1" {
		t.Fatalf("pushed to %q, want the declared reference plus static.v1", repo)
	}
	// The image stages run here. Nothing is recorded while they do.
	if st, _ := buildtarget.ReadState(dir, "prod", "web"); st != nil {
		t.Fatalf("site build state written before the cut joined the push: %+v", st)
	}
	close(release)

	opts.hostedSites = b
	if err := finishHostedStaticSites(context.Background(), opts, entities); err != nil {
		t.Fatal(err)
	}
	st, err := buildtarget.ReadState(".", "prod", "web")
	if err != nil || st == nil {
		t.Fatalf("site build state after the cut: %v, %v", st, err)
	}
	if st.Image != "ghcr.io/acme/web/static.v1" || st.Digest != hostedStaticDigest || st.Tag != hostedStaticDigest || st.PushedAt == "" {
		t.Fatalf("recorded state = %+v", st)
	}
}

// TestHostedSitesStopWithTheBuild: a build that ends before its cut (an image
// failed) cancels the background push and waits for it, and records nothing.
func TestHostedSitesStopWithTheBuild(t *testing.T) {
	dir := t.TempDir()
	entered, _ := blockingSitePusher(t)
	opts := buildOptions{env: "prod", release: "v1", parallel: true, pushPlan: pushPlan{push: true, env: "prod"}}
	b := startHostedStaticSites(context.Background(), dir, hostedSiteEntities(), opts, buildTargetSet{})
	if b == nil {
		t.Fatal("no background push started")
	}
	testkit.Receive(t, "the site push to start", entered)
	b.stop()
	if !errors.Is(b.err, context.Canceled) {
		t.Fatalf("stopped push ended with %v, want context.Canceled", b.err)
	}
	if st, _ := buildtarget.ReadState(dir, "prod", "web"); st != nil {
		t.Fatalf("a stopped build recorded its site: %+v", st)
	}
	b.stop() // and again, as runBuild's defer does after a join
}

func TestHostedSitesEarlyReturnAccountsForPartialPush(t *testing.T) {
	dir := t.TempDir()
	entities := hostedSiteEntities()
	second := entities.Frontends[0]
	second.Name = "docs"
	entities.Frontends = append(entities.Frontends, second)
	siteErr := errors.New("site push failed")
	stageErr := errors.New("shell stage failed")
	prev := hostedStaticPusher
	calls := 0
	hostedStaticPusher = func(context.Context, string, string, deploytarget.StaticSiteFrontend) (string, error) {
		calls++
		if calls == 2 {
			return "", siteErr
		}
		return hostedStaticDigest, nil
	}
	t.Cleanup(func() { hostedStaticPusher = prev })
	opts := buildOptions{env: "prod", parallel: true, pushPlan: pushPlan{push: true}}
	b := startHostedStaticSites(context.Background(), dir, entities, opts, buildTargetSet{})
	if b == nil {
		t.Fatal("no background push started")
	}
	defer b.stop()
	testkit.Receive(t, "both site pushes to finish", b.done)
	err := b.finishOnReturn(context.Background(), dir, opts.env, stageErr)
	if !errors.Is(err, stageErr) || !errors.Is(err, siteErr) {
		t.Fatalf("early return = %v, want both stage and site errors", err)
	}
	st, err := buildtarget.ReadState(dir, opts.env, "web")
	if err != nil || st == nil || st.Digest != hostedStaticDigest {
		t.Fatalf("successful push not accounted for: %+v, %v", st, err)
	}
	if st, err := buildtarget.ReadState(dir, opts.env, "docs"); err != nil || st != nil {
		t.Fatalf("failed push recorded: %+v, %v", st, err)
	}
}

func TestHostedSitesCanceledReturnSurfacesPushError(t *testing.T) {
	dir := t.TempDir()
	entered, _ := blockingSitePusher(t)
	opts := buildOptions{env: "prod", parallel: true, pushPlan: pushPlan{push: true}}
	b := startHostedStaticSites(context.Background(), dir, hostedSiteEntities(), opts, buildTargetSet{})
	if b == nil {
		t.Fatal("no background push started")
	}
	defer b.stop()
	testkit.Receive(t, "site push to start", entered)
	stageErr := errors.New("shell stage failed")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := b.finishOnReturn(ctx, dir, opts.env, stageErr)
	if !errors.Is(err, stageErr) || !errors.Is(err, context.Canceled) {
		t.Fatalf("early return = %v, want stage and cancellation errors", err)
	}
}

func TestHostedSitesReturnRecordsBeforeCanceling(t *testing.T) {
	dir := t.TempDir()
	b := &hostedSiteBuild{
		done: make(chan struct{}),
		pushes: []hostedSitePush{{
			name: "web", repository: "ghcr.io/acme/web/static.v1", digest: hostedStaticDigest,
		}},
		cancel: func() {
			st, err := buildtarget.ReadState(dir, "prod", "web")
			if err != nil || st == nil || st.Digest != hostedStaticDigest {
				t.Errorf("push canceled before accounting for its result: %+v, %v", st, err)
			}
		},
	}
	close(b.done)
	stageErr := errors.New("image stage failed")
	if err := b.finishOnReturn(context.Background(), dir, "prod", stageErr); !errors.Is(err, stageErr) {
		t.Fatalf("return = %v, want stage error", err)
	}
}

func TestHostedSitesReturnPreservesJoinedPushError(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	siteErr := errors.New("site push failed")
	b := &hostedSiteBuild{done: make(chan struct{}), cancel: func() {}, err: siteErr}
	close(b.done)
	opts := buildOptions{env: "prod", hostedSites: b}
	if err := finishHostedStaticSites(context.Background(), opts, hostedSiteEntities()); !errors.Is(err, siteErr) {
		t.Fatalf("cut = %v, want push error", err)
	}
	stageErr := errors.New("later stage failed")
	if err := b.finishOnReturn(context.Background(), dir, opts.env, stageErr); !errors.Is(err, stageErr) || !errors.Is(err, siteErr) {
		t.Fatalf("return after cut = %v, want stage and push errors", err)
	}
}

// TestHostedSitesBuildInLineWhenNotStarted: the cases that keep the sites at
// the cut, in line, as before: a serial build, a build that does not push
// (whose cut then refuses, unchanged), and a build with no hosted site.
func TestHostedSitesBuildInLineWhenNotStarted(t *testing.T) {
	push := pushPlan{push: true, env: "prod"}
	for name, c := range map[string]struct {
		opts     buildOptions
		entities *KCLEntities
		targets  buildTargetSet
	}{
		"serial":         {buildOptions{env: "prod", parallel: false, pushPlan: push}, hostedSiteEntities(), buildTargetSet{}},
		"no push":        {buildOptions{env: "prod", parallel: true}, hostedSiteEntities(), buildTargetSet{}},
		"no hosted site": {buildOptions{env: "prod", parallel: true, pushPlan: push}, &KCLEntities{}, buildTargetSet{}},
		"composition":    {buildOptions{env: "prod", parallel: true, pushPlan: push, composition: &compositionRun{}}, hostedSiteEntities(), buildTargetSet{}},
		"hosted frontend also built as image": {
			buildOptions{env: "prod", parallel: true, pushPlan: push}, hostedSiteEntities(),
			buildTargetSet{frontends: []config.FrontendConfig{{Name: "web"}}, dockerFrontends: []config.FrontendConfig{{Name: "web"}}},
		},
		"image consumes existing frontend output": {
			buildOptions{env: "prod", parallel: true, pushPlan: push}, hostedSiteEntities(),
			buildTargetSet{dockerFrontends: []config.FrontendConfig{{Name: "web"}}},
		},
		"another frontend may share source": {
			buildOptions{env: "prod", parallel: true, pushPlan: push}, hostedSiteEntities(),
			buildTargetSet{frontends: []config.FrontendConfig{{Name: "docs"}}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if b := startHostedStaticSites(context.Background(), t.TempDir(), c.entities, c.opts, c.targets); b != nil {
				b.stop()
				t.Fatal("started a background push")
			}
		})
	}
	// Not started and not pushing: the cut's refusal is the in-line one.
	err := finishHostedStaticSites(context.Background(), buildOptions{env: "prod"}, hostedSiteEntities())
	if err == nil || err.Error() != errHostedSiteMustPush("prod", []string{"web"}).Error() {
		t.Fatalf("finish without push = %v, want the must-push refusal", err)
	}
}
