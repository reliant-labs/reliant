// Copyright (c) 2025 Reliant Labs

package workflowcatalog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// orgOf is a fake org resolver: each user acts in one org, and naming
// another is refused, as an app key's would be.
type orgOf map[string]string

func (o orgOf) ActingOrg(_ context.Context, userID, requested string) (string, error) {
	org := o[userID]
	if requested != "" && requested != org {
		return "", svcerr.PermissionDenied("not a member of " + requested)
	}
	return org, nil
}

const (
	userA = "user-a"
	userB = "user-b"
	orgA  = "org-a"
	orgB  = "org-b"
	root  = "name: triage\nentry: [classify]\nnodes:\n  - {id: classify, type: workflow, ref: classify}\n"
)

func child(title string) string {
	return "name: classify\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: \"" + title + "\"}\n"
}

func bundle(title string) workflowcatalog.Bundle {
	return workflowcatalog.Bundle{Workflows: []workflowcatalog.File{
		{Path: "triage.yaml", Content: []byte(root)},
		{Path: "classify.yaml", Content: []byte(child(title))},
	}}
}

type fixture struct {
	env *storetest.Env
	svc workflowcatalog.Service
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	env := storetest.New(t)
	svc, err := workflowcatalog.New(workflowcatalog.Deps{
		Workflows: store.NewPublishedWorkflowExtStore(env.ORM),
		Versions:  store.NewPublishedWorkflowVersionExtStore(env.ORM),
		Labels:    store.NewPublishedWorkflowLabelExtStore(env.ORM),
		Tx:        env.ORM,
		Orgs:      orgOf{userA: orgA, userB: orgB},
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{env: env, svc: svc}
}

func (f *fixture) publish(t *testing.T, user string, req workflowcatalog.PublishRequest) *workflowcatalog.PublishResult {
	t.Helper()
	res, err := f.svc.Publish(context.Background(), user, req)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	return res
}

func TestPublishAllocatesImmutableVersions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	v1 := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one")})
	if !v1.Created || v1.Version.Version != 1 || v1.Version.OrgID != orgA {
		t.Fatalf("first publish = %+v, want created v1 in org-a", v1.Version)
	}

	// The same content again is the newest version, not a new one.
	again := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one")})
	if again.Created || again.Version.ID != v1.Version.ID {
		t.Fatalf("republishing the same bundle created %+v", again.Version)
	}

	v2 := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("two")})
	if !v2.Created || v2.Version.Version != 2 {
		t.Fatalf("second bundle = %+v, want created v2", v2.Version)
	}

	// Re-publishing an existing version with another body is refused...
	_, err := f.svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("three"), Version: 1})
	if !svcerr.IsAlreadyExists(err) {
		t.Fatalf("publishing v1 with another body = %v, want AlreadyExists", err)
	}
	if reason, _ := svcerr.ReasonOf(err); reason != workflowcatalog.ReasonVersionExists {
		t.Errorf("reason %q, want %q", reason, workflowcatalog.ReasonVersionExists)
	}
	// ...and with the same body is idempotent.
	same := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one"), Version: 1})
	if same.Created || same.Version.ID != v1.Version.ID {
		t.Fatalf("publishing v1 with its own body = %+v, want v1 unchanged", same.Version)
	}
	// A version that skips ahead is refused.
	if _, err := f.svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("three"), Version: 9}); !svcerr.IsFailedPrecondition(err) {
		t.Fatalf("publishing v9 after v2 = %v, want FailedPrecondition", err)
	}

	// v1's content is what it was.
	got, err := f.svc.Get(ctx, userA, "", "triage@v1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version.BundleHash != v1.Version.BundleHash || !bundleHolds(got.Bundle, `title: "one"`) {
		t.Fatalf("v1 changed: %+v", got.Version)
	}
	if got.LatestVersion != 2 {
		t.Errorf("latest version %d, want 2", got.LatestVersion)
	}
}

func bundleHolds(b workflowcatalog.Bundle, s string) bool {
	for _, w := range b.Workflows {
		if strings.Contains(string(w.Content), s) {
			return true
		}
	}
	return false
}

func TestPublishIdempotencyKey(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one"), IdempotencyKey: "k1"})
	f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("two")})

	// A retry returns the first result, even though v2 is now newest.
	retry := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one"), IdempotencyKey: "k1"})
	if retry.Created || retry.Version.ID != first.Version.ID {
		t.Fatalf("retry = %+v, want the first publish's v1", retry.Version)
	}
	_, err := f.svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("three"), IdempotencyKey: "k1"})
	if !svcerr.IsAlreadyExists(err) {
		t.Fatalf("reusing the key for another bundle = %v, want AlreadyExists", err)
	}
	if reason, _ := svcerr.ReasonOf(err); reason != workflowcatalog.ReasonIdempotencyKeyReused {
		t.Errorf("reason %q, want %q", reason, workflowcatalog.ReasonIdempotencyKeyReused)
	}
	// The key is the org's: another org may use it.
	if other := f.publish(t, userB, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("three"), IdempotencyKey: "k1"}); !other.Created {
		t.Fatal("another org's use of the key was treated as a replay")
	}

	// A keyed publish of content the newest version already holds returns
	// that version and stores its key: retried after a newer version, it
	// still returns that version rather than publishing the content again.
	same := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("two"), IdempotencyKey: "k2"})
	if same.Created || same.Version.Version != 2 {
		t.Fatalf("publish of v2's content = %+v (created %v), want v2", same.Version, same.Created)
	}
	f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("four")})
	again := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("two"), IdempotencyKey: "k2"})
	if again.Created || again.Version.ID != same.Version.ID {
		t.Fatalf("retry of the identical-content publish = %+v (created %v), want v2 again", again.Version, again.Created)
	}
	_, err = f.svc.Publish(ctx, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("four"), IdempotencyKey: "k2"})
	if reason, _ := svcerr.ReasonOf(err); reason != workflowcatalog.ReasonIdempotencyKeyReused {
		t.Fatalf("reusing k2 for other content = %v, want %q", err, workflowcatalog.ReasonIdempotencyKeyReused)
	}
}

func TestPublishRefusesAnInvalidBundle(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.Publish(context.Background(), userA, workflowcatalog.PublishRequest{
		Name:   "triage",
		Bundle: workflowcatalog.Bundle{Workflows: []workflowcatalog.File{{Path: "triage.yaml", Content: []byte(root)}}},
	})
	if !svcerr.IsInvalidArgument(err) {
		t.Fatalf("publishing a root whose child is missing = %v, want InvalidArgument", err)
	}
	if reason, _ := svcerr.ReasonOf(err); reason != workflowcatalog.ReasonInvalidWorkflow {
		t.Errorf("reason %q, want %q", reason, workflowcatalog.ReasonInvalidWorkflow)
	}
	if _, err := f.svc.Get(context.Background(), userA, "", "triage"); !svcerr.IsNotFound(err) {
		t.Fatalf("a refused publish left a workflow behind: %v", err)
	}

	v, err := f.svc.Validate(context.Background(), userA, "", "triage", workflowcatalog.Bundle{Workflows: []workflowcatalog.File{{Path: "triage.yaml", Content: []byte(root)}}})
	if err != nil || len(v.Problems) == 0 {
		t.Fatalf("Validate = %+v, %v; want problems and no error", v, err)
	}
	ok, err := f.svc.Validate(context.Background(), userA, "", "triage", bundle("one"))
	if err != nil || len(ok.Problems) != 0 || ok.Name != "triage" || ok.BundleHash == "" {
		t.Fatalf("Validate of a good bundle = %+v, %v", ok, err)
	}
}

func TestCatalogIsolatesOrgs(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("a"), Promote: []string{"prod"}})

	// Org B sees nothing of org A's.
	for _, ref := range []string{"triage", "triage@v1", "triage@prod"} {
		if _, err := f.svc.Get(ctx, userB, "", ref); !svcerr.IsNotFound(err) {
			t.Errorf("org b Get(%s) = %v, want NotFound", ref, err)
		}
		if _, err := f.svc.Resolve(ctx, userB, "", ref); !svcerr.IsNotFound(err) {
			t.Errorf("org b Resolve(%s) = %v, want NotFound", ref, err)
		}
	}
	if list, _, err := f.svc.List(ctx, userB, "", "", 0); err != nil || len(list) != 0 {
		t.Errorf("org b lists %d workflows, %v; want none", len(list), err)
	}
	if _, err := f.svc.Promote(ctx, userB, "", "triage", 1, "prod"); !svcerr.IsNotFound(err) {
		t.Errorf("org b Promote = %v, want NotFound", err)
	}
	if _, err := f.svc.Deprecate(ctx, userB, "", "triage", 1, ""); !svcerr.IsNotFound(err) {
		t.Errorf("org b Deprecate = %v, want NotFound", err)
	}
	// Naming org A is refused for user B.
	if _, err := f.svc.Get(ctx, userB, orgA, "triage"); !svcerr.IsPermissionDenied(err) {
		t.Errorf("user b naming org a = %v, want PermissionDenied", err)
	}

	// Org B's own "triage" is its own v1, and A's is untouched.
	b := f.publish(t, userB, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("b")})
	if b.Version.Version != 1 || b.Version.ID == a.Version.ID {
		t.Fatalf("org b's triage = %+v", b.Version)
	}
	got, err := f.svc.Resolve(ctx, userA, "", "triage")
	if err != nil || got.VersionID != a.Version.ID {
		t.Fatalf("org a resolves %+v, %v; want its own v1", got, err)
	}
	if v, err := f.svc.Deprecate(ctx, userA, "", "triage", 1, ""); err != nil || !v.Deprecated() {
		t.Fatalf("org a Deprecate = %+v, %v", v, err)
	}
	if got, err := f.svc.Resolve(ctx, userB, "", "triage"); err != nil || got.VersionID != b.Version.ID {
		t.Fatalf("org a's deprecation reached org b: %+v, %v", got, err)
	}
}

func TestResolveLabelsAndDeprecation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	v1 := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one"), Promote: []string{"prod"}})
	v2 := f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("two")})

	resolve := func(ref string) *workflowcatalog.Resolved {
		t.Helper()
		r, err := f.svc.Resolve(ctx, userA, "", ref)
		if err != nil {
			t.Fatalf("Resolve(%s): %v", ref, err)
		}
		return r
	}
	if r := resolve("triage"); r.VersionID != v2.Version.ID || r.RootRef != "triage" || r.CatalogPin != db.PublishedCatalogPin(v2.Version.ID) {
		t.Fatalf("bare name = %+v, want v2", r)
	}
	if r := resolve("triage@prod"); r.VersionID != v1.Version.ID || r.Label != "prod" {
		t.Fatalf("triage@prod = %+v, want v1", r)
	}
	if r := resolve("triage@v1"); r.VersionID != v1.Version.ID {
		t.Fatalf("triage@v1 = %+v", r)
	}

	prev, err := f.svc.Promote(ctx, userA, "", "triage", 2, "prod")
	if err != nil || prev != 1 {
		t.Fatalf("Promote = %d, %v; want previous 1", prev, err)
	}
	if r := resolve("triage@prod"); r.VersionID != v2.Version.ID {
		t.Fatalf("after promote, triage@prod = %+v", r)
	}

	// Deprecating v2 sends a bare name back to v1; the label still runs v2.
	if _, err := f.svc.Deprecate(ctx, userA, "", "triage", 2, "bad prompt"); err != nil {
		t.Fatal(err)
	}
	if r := resolve("triage"); r.VersionID != v1.Version.ID {
		t.Fatalf("after deprecating v2, bare name = %+v, want v1", r)
	}
	if r := resolve("triage@prod"); r.VersionID != v2.Version.ID || !r.Deprecated {
		t.Fatalf("after deprecating v2, triage@prod = %+v, want deprecated v2", r)
	}
	// A deprecated version cannot be labelled.
	if _, err := f.svc.Promote(ctx, userA, "", "triage", 2, "canary"); !svcerr.IsFailedPrecondition(err) {
		t.Fatalf("labelling a deprecated version = %v, want FailedPrecondition", err)
	}
	// Every version deprecated: a bare name runs nothing, and says why.
	if _, err := f.svc.Deprecate(ctx, userA, "", "triage", 1, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Resolve(ctx, userA, "", "triage"); !svcerr.IsFailedPrecondition(err) {
		t.Fatalf("bare name with every version deprecated = %v, want FailedPrecondition", err)
	}

	list, _, err := f.svc.List(ctx, userA, "", "", 0)
	if err != nil || len(list) != 1 || list[0].Workflow.LatestVersion != 2 || list[0].Newest != nil {
		t.Fatalf("List = %+v, %v", list, err)
	}
}

// A run pinned to a version reads that version's root, children and presets
// for its whole life, whatever is published after it starts: the pin is read
// with no machine, no project catalog and no snapshot.
func TestPinnedRunKeepsItsVersion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("one")})
	pinned, err := f.svc.Resolve(ctx, userA, "", "triage")
	if err != nil {
		t.Fatal(err)
	}
	f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: bundle("two")})
	if now, _ := f.svc.Resolve(ctx, userA, "", "triage"); now.Version != 2 {
		t.Fatalf("a new start resolves v%d, want v2", now.Version)
	}

	// The catalog the pin names is v1's bundle, and says so.
	catalog, found, err := catalogpintest.Repo(t, f.env.Repo).GetPinnedProjectCatalog(ctx, pinned.CatalogPin)
	if err != nil || !found {
		t.Fatalf("GetPinnedProjectCatalog = %v, %v", found, err)
	}
	if catalog.Published == nil || catalog.Published.Version != 1 || catalog.Published.OrgID != orgA || catalog.DaemonID != "" {
		t.Fatalf("pinned catalog = %+v", catalog.Published)
	}

	// Run start's admission: the root and the child it runs resolve and
	// validate against v1, with no project catalog and no account workflows.
	scope := launch.Scope{UserID: userA, ProjectID: storetest.SeedProjectID, CatalogPin: pinned.CatalogPin}
	if _, err := launch.ResolveValidatedRunWorkflowOn(ctx, catalogpintest.Repo(t, f.env.Repo), scope, pinned.RootRef); err != nil {
		t.Fatalf("admission of the pinned version: %v", err)
	}
	childWf, err := workflowsource.Resolve(ctx, catalogpintest.Repo(t, f.env.Repo), workflowsource.Options{UserID: userA, ProjectID: storetest.SeedProjectID, CatalogPin: pinned.CatalogPin}, "classify")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(childWf.YAML), `"one"`) {
		t.Fatalf("the pinned run's child is %s, want v1's", childWf.YAML)
	}

	// The run's root load: v1, recorded as a published source.
	load := handlers.NewLoadWorkflowActivity(catalogpintest.Repo(t, f.env.Repo), nil)
	out, err := load.Execute(ctx, handlers.LoadWorkflowInput{WorkflowName: pinned.RootRef, CatalogPin: pinned.CatalogPin, Root: true})
	if err != nil {
		t.Fatalf("root load: %v", err)
	}
	if out.CatalogPin != pinned.CatalogPin {
		t.Fatalf("root load pinned %q, want %q", out.CatalogPin, pinned.CatalogPin)
	}
	src := out.WorkflowSource
	if src == nil || src.Kind != db.RunSourcePublished || src.Published == nil ||
		src.Published.Version != 1 || src.Published.VersionID != pinned.VersionID || src.Published.BundleHash != pinned.BundleHash {
		t.Fatalf("recorded source = %+v", src)
	}
	child, err := load.Execute(ctx, handlers.LoadWorkflowInput{WorkflowName: "classify", CatalogPin: pinned.CatalogPin})
	if err != nil || !strings.Contains(string(child.YAML), "one") {
		t.Fatalf("the run's child load = %s, %v; want v1's", child.YAML, err)
	}
}

// A published run's presets come from its bundle, never its owner's own.
func TestPinnedRunReadsItsBundlesPresets(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	b := bundle("one")
	b.Presets = []workflowcatalog.File{{Path: "triager.yaml", Content: []byte("name: triager\ndescription: published\nparams:\n  model:\n    tags: [fast]\n")}}
	f.publish(t, userA, workflowcatalog.PublishRequest{Name: "triage", Bundle: b})
	pinned, err := f.svc.Resolve(ctx, userA, "", "triage")
	if err != nil {
		t.Fatal(err)
	}
	presets, err := workflowsource.PinnedPresets(ctx, catalogpintest.Repo(t, f.env.Repo), pinned.CatalogPin)
	if err != nil {
		t.Fatal(err)
	}
	if sp := projectconfig.FindStoredPresetByName(presets, "triager"); sp == nil || !strings.Contains(sp.YAMLContent, "published") {
		t.Fatalf("pinned presets = %+v", presets)
	}
}
