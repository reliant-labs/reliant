package activity

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"
)

// listIDs lists f and returns the matched events' target ids, sorted.
func listIDs(t *testing.T, store *Store, f Filter) []string {
	t.Helper()
	page, err := store.List(context.Background(), f)
	if err != nil {
		t.Fatalf("List(%+v): %v", f, err)
	}
	out := []string{}
	for _, ev := range page.Events {
		out = append(out, ev.Target.ID)
	}
	sort.Strings(out)
	return out
}

// Filter.Query matches case-insensitively across the actor, verb, target,
// via, procedure and detail values, takes LIKE's wildcards literally, and
// never reaches past the scope or the time bounds.
func TestStore_Query(t *testing.T) {
	store, _ := newPGStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	evs := []Event{
		{Scope: "org_1/web", Actor: User("u_1", "Sean Murphy"), Verb: "promote", Target: Target{Kind: "release", ID: "e1", Label: "v1.7.44"}, Via: "cli", Detail: map[string]string{"from_env": "staging"}},
		{Scope: "org_1/web", Actor: Machine("ci", "GitHub CI"), Verb: "check", Target: Target{Kind: "commit", ID: "e2", Label: "100% green"}, Via: "ci", Procedure: "/ci.v1.Checks/Run"},
		{Scope: "org_1/web", Actor: System("converger"), Verb: "observe", Target: Target{Kind: "deploy_tree", ID: "e3", Label: "abc"}, Via: "reliant"},
		{Scope: "org_1/web", Actor: User("u_2", "Ana"), Verb: "query_database", Target: Target{Kind: "database", ID: "e4", Label: `C:\data`}, Via: "console", Detail: map[string]string{"reason": `it's "urgent"`}},
		// The same text in another org and outside the time window.
		{Scope: "org_2/web", Actor: User("u_1", "Sean Murphy"), Verb: "promote", Target: Target{Kind: "release", ID: "other-org", Label: "v1.7.44"}, Via: "cli"},
		{Scope: "org_1/web", Actor: User("u_1", "Sean Murphy"), Verb: "promote", Target: Target{Kind: "release", ID: "too-old", Label: "v1.7.44"}, Via: "cli", OccurredAt: base.Add(-48 * time.Hour)},
		{Scope: "org_1/web", Actor: User("u_1", "Sean Murphy"), Verb: "promote", Target: Target{Kind: "release", ID: "too-new", Label: "v1.7.44"}, Via: "cli", OccurredAt: base.Add(48 * time.Hour)},
	}
	for i, ev := range evs {
		if ev.OccurredAt.IsZero() {
			ev.OccurredAt = base.Add(time.Duration(i) * time.Minute)
		}
		if err := store.Write(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	window := func(q string) Filter {
		return Filter{Scope: "org_1/web", Since: base.Add(-time.Hour), Until: base.Add(time.Hour), Query: q}
	}
	for _, tc := range []struct {
		name string
		f    Filter
		want []string
	}{
		{"actor name, any case", window("sEaN mur"), []string{"e1"}},
		{"actor id", window("u_2"), []string{"e4"}},
		{"verb substring", window("PROMO"), []string{"e1"}},
		{"target kind", window("deploy_tr"), []string{"e3"}},
		{"target id", window("e2"), []string{"e2"}},
		{"target label", window("1.7.4"), []string{"e1"}},
		{"via", window("reliant"), []string{"e3"}},
		{"procedure", window("checks/run"), []string{"e2"}},
		{"detail value", window("staging"), []string{"e1"}},
		{"detail value with quotes", window(`"urgent"`), []string{"e4"}},
		{"detail keys are not searched", window("from_env"), []string{}},
		{"percent is literal", window("%"), []string{"e2"}},
		{"underscore is literal", window("a_c"), []string{}},
		{"underscore matches itself", window("query_"), []string{"e4"}},
		{"backslash is literal", window(`:\d`), []string{"e4"}},
		{"surrounding space is trimmed", window("  green "), []string{"e2"}},
		{"blank does not filter", window("   "), []string{"e1", "e2", "e3", "e4"}},
		{"no match", window("nothing like it"), []string{}},
		{"ANDed with other filters", Filter{Scope: "org_1/web", Since: base.Add(-time.Hour), Query: "e", Verb: "check"}, []string{"e2"}},
		{"bounded by scope", Filter{Scope: "org_2/web", Query: "sean"}, []string{"other-org"}},
		{"scope with descendants", Filter{Scope: "org_1", IncludeDescendants: true, Since: base.Add(-time.Hour), Until: base.Add(time.Hour), Query: "1.7.44"}, []string{"e1"}},
		{"bounded by since", Filter{Scope: "org_1/web", Since: base.Add(-time.Hour), Query: "1.7.44"}, []string{"e1", "too-new"}},
		{"bounded by until", Filter{Scope: "org_1/web", Until: base.Add(time.Hour), Query: "1.7.44"}, []string{"e1", "too-old"}},
	} {
		if got := listIDs(t, store, tc.f); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	// Keyset paging walks a search's matches once each.
	var seen []string
	f := Filter{Scope: "org_1/web", Query: "1.7.44", PageSize: 1}
	for {
		page, err := store.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range page.Events {
			seen = append(seen, ev.Target.ID)
		}
		if page.NextPageToken == "" {
			break
		}
		f.PageToken = page.NextPageToken
	}
	if want := []string{"too-new", "e1", "too-old"}; !slices.Equal(seen, want) {
		t.Errorf("paged = %v, want %v", seen, want)
	}
}

// Verbs and TargetKinds match any listed value, AND-combined with the
// single-value fields.
func TestStore_VerbsAndTargetKinds(t *testing.T) {
	store, _ := newPGStore(t)
	ctx := context.Background()
	for _, ev := range []Event{
		{Scope: "p", Actor: User("u", "u"), Verb: "promote", Target: Target{Kind: "release", ID: "promote-release"}},
		{Scope: "p", Actor: User("u", "u"), Verb: "rollback", Target: Target{Kind: "release", ID: "rollback-release"}},
		{Scope: "p", Actor: User("u", "u"), Verb: "rotate", Target: Target{Kind: "secret", ID: "rotate-secret"}},
		{Scope: "p", Actor: User("u", "u"), Verb: "promote", Target: Target{Kind: "environment", ID: "promote-environment"}},
		{Scope: "q", Actor: User("u", "u"), Verb: "promote", Target: Target{Kind: "release", ID: "other-scope"}},
	} {
		if err := store.Write(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		f    Filter
		want []string
	}{
		{"verbs any-of", Filter{Scope: "p", Verbs: []string{"promote", "rollback"}}, []string{"promote-environment", "promote-release", "rollback-release"}},
		{"target kinds any-of", Filter{Scope: "p", TargetKinds: []string{"secret", "environment"}}, []string{"promote-environment", "rotate-secret"}},
		{"both", Filter{Scope: "p", Verbs: []string{"promote", "rotate"}, TargetKinds: []string{"release", "secret"}}, []string{"promote-release", "rotate-secret"}},
		{"ANDed with Verb", Filter{Scope: "p", Verb: "rotate", Verbs: []string{"promote"}}, []string{}},
		{"empty does not filter", Filter{Scope: "p", Verbs: []string{}, TargetKinds: []string{}}, []string{"promote-environment", "promote-release", "rollback-release", "rotate-secret"}},
	} {
		if got := listIDs(t, store, tc.f); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

// Facets counts the actors, verbs, target kinds and vias in a scope and
// window, most frequent first, and honours every filter List does.
func TestStore_Facets(t *testing.T) {
	store, _ := newPGStore(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	write := func(at time.Time, scope string, a Actor, verb, kind, via string) {
		t.Helper()
		ev := Event{OccurredAt: at, Scope: scope, Actor: a, Verb: verb, Target: Target{Kind: kind, ID: "x"}, Via: via}
		if err := store.Write(ctx, ev); err != nil {
			t.Fatal(err)
		}
	}
	write(base, "org_1", User("u_1", "Sean"), "promote", "release", "cli")
	write(base.Add(time.Minute), "org_1", User("u_1", "Sean M."), "promote", "release", "console")
	write(base.Add(2*time.Minute), "org_1", User("u_2", "Ana"), "rotate", "secret", "console")
	write(base.Add(3*time.Minute), "org_1", System("converger"), "observe", "deploy_tree", "")
	// Outside the scope and the window: never counted.
	write(base, "org_2", User("u_9", "Eve"), "delete", "project", "api")
	write(base.Add(-48*time.Hour), "org_1", User("u_8", "Old"), "archive", "project", "api")

	f := Filter{Scope: "org_1", Since: base.Add(-time.Hour), Until: base.Add(time.Hour)}
	got, err := store.Facets(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	want := Facets{
		Actors: []ActorCount{
			{Actor{ID: "u_1", Name: "Sean M.", Kind: ActorUser}, 2},
			{Actor{ID: "converger", Name: "converger", Kind: ActorSystem}, 1},
			{Actor{ID: "u_2", Name: "Ana", Kind: ActorUser}, 1},
		},
		Verbs:       []ValueCount{{"promote", 2}, {"observe", 1}, {"rotate", 1}},
		TargetKinds: []ValueCount{{"release", 2}, {"deploy_tree", 1}, {"secret", 1}},
		Vias:        []ValueCount{{"console", 2}, {"cli", 1}},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("facets =\n %+v\nwant\n %+v", got, want)
	}

	// Every List filter narrows the facets too.
	f.Query = "sean"
	got, err = store.Facets(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Actors) != 1 || got.Actors[0].Actor.ID != "u_1" || len(got.Verbs) != 1 || got.Verbs[0] != (ValueCount{"promote", 2}) {
		t.Errorf("facets of a search = %+v, want only u_1's promotions", got)
	}

	// An empty window has no facets.
	if got, err := store.Facets(ctx, Filter{Scope: "org_none"}); err != nil || fmt.Sprint(got) != fmt.Sprint(Facets{}) {
		t.Errorf("empty scope: %+v, %v", got, err)
	}
}

// Each facet list is capped at MaxFacetValues, keeping the most frequent.
func TestStore_FacetsCap(t *testing.T) {
	store, _ := newPGStore(t)
	ctx := context.Background()
	for i := range MaxFacetValues + 1 {
		if err := store.Write(ctx, Event{Scope: "p", Actor: User("u", "u"), Verb: fmt.Sprintf("v%03d", i), Target: Target{Kind: "k", ID: "x"}}); err != nil {
			t.Fatal(err)
		}
	}
	// v100 is the most frequent, so it survives the cut.
	if err := store.Write(ctx, Event{Scope: "p", Actor: User("u", "u"), Verb: "v100", Target: Target{Kind: "k", ID: "x"}}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Facets(ctx, Filter{Scope: "p"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || len(got.Verbs) != MaxFacetValues || got.Verbs[0] != (ValueCount{"v100", 2}) || got.Verbs[1].Value != "v000" {
		t.Errorf("truncated=%v, %d verbs, first %v, second %v; want a cut list led by v100 then v000",
			got.Truncated, len(got.Verbs), got.Verbs[0], got.Verbs[1])
	}
	if len(got.Actors) != 1 || len(got.TargetKinds) != 1 {
		t.Errorf("actors %v, kinds %v; want one each", got.Actors, got.TargetKinds)
	}
}
