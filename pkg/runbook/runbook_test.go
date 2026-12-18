package runbook

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const errorRatePage = `---
name: alerts/error-rate
description: ServiceErrorRateHigh — over 5% of a service's requests failed.
kind: alert
binds:
  alerts: [error-rate, ServiceErrorRateHigh]
  envs: [prod]
links: [services/orders]
---

# ServiceErrorRateHigh

Check [[dependencies/postgres]] first, then [[services/orders]]. [[Not A Name]] is text.
`

func TestParse(t *testing.T) {
	p, err := Parse([]byte(errorRatePage))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "alerts/error-rate" || p.Kind != KindAlert {
		t.Errorf("name/kind = %q/%q", p.Name, p.Kind)
	}
	if want := (Binds{Alerts: []string{"error-rate", "ServiceErrorRateHigh"}, Envs: []string{"prod"}}); !reflect.DeepEqual(p.Binds, want) {
		t.Errorf("binds = %+v, want %+v", p.Binds, want)
	}
	if !strings.HasPrefix(p.Body, "# ServiceErrorRateHigh") {
		t.Errorf("body = %q", p.Body)
	}
	if got, want := p.AllLinks(), []string{"services/orders", "dependencies/postgres"}; !reflect.DeepEqual(got, want) {
		t.Errorf("links = %v, want %v", got, want)
	}
}

func TestParseDefaultsKindToPage(t *testing.T) {
	p, err := Parse([]byte("---\nname: deploys/rollback\ndescription: How to roll back.\n---\nbody\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != KindPage || p.Binds.Bound() {
		t.Errorf("kind = %q, bound = %v", p.Kind, p.Binds.Bound())
	}
}

func TestParseRefuses(t *testing.T) {
	for name, content := range map[string]string{
		"no frontmatter":   "# Title\n",
		"unclosed":         "---\nname: a\n",
		"no name":          "---\ndescription: d\n---\n",
		"bad name":         "---\nname: Alerts/Error Rate\ndescription: d\n---\n",
		"no description":   "---\nname: a\n---\n",
		"two lines":        "---\nname: a\ndescription: |\n  one\n  two\n---\n",
		"bad kind":         "---\nname: a\ndescription: d\nkind: wiki\n---\n",
		"bad link":         "---\nname: a\ndescription: d\nlinks: [Not A Name]\n---\n",
		"empty bind":       "---\nname: a\ndescription: d\nbinds:\n  alerts: [\"\"]\n---\n",
		"trust in fm":      "---\nname: a\ndescription: d\nreviewed: true\n---\n",
		"author in fm":     "---\nname: a\ndescription: d\nAuthor: me\n---\n",
		"sources in fm":    "---\nname: a\ndescription: d\nsources: [issue/1]\n---\n",
		"binds not a map":  "---\nname: a\ndescription: d\nbinds: [x]\n---\n",
		"description long": "---\nname: a\ndescription: " + strings.Repeat("x", MaxDescription+1) + "\n---\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(content)); err == nil {
				t.Errorf("Parse accepted:\n%s", content)
			}
		})
	}
}

// A key a later format adds reads in an older forge, as everything but that
// key; UnknownKeys names it for a lint.
func TestParseIgnoresUnknownKeysAndUnknownKeysNamesThem(t *testing.T) {
	content := []byte("---\nname: a\ndescription: d\nworkflow: restart\nbinds:\n  alert: [x]\n  services: [orders]\n---\n")
	p, err := Parse(content)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Binds.Services, []string{"orders"}) {
		t.Errorf("binds = %+v", p.Binds)
	}
	got, err := UnknownKeys(content)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"workflow", "binds.alert"}; !reflect.DeepEqual(got, want) {
		t.Errorf("UnknownKeys = %v, want %v", got, want)
	}
}

func TestMarshalRoundTrips(t *testing.T) {
	p, err := Parse([]byte(errorRatePage))
	if err != nil {
		t.Fatal(err)
	}
	out, err := Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "  alerts: [error-rate, ServiceErrorRateHigh]\n") {
		t.Errorf("lists are not flow style:\n%s", out)
	}
	back, err := Parse(out)
	if err != nil {
		t.Fatalf("Parse(Marshal(p)): %v\n%s", err, out)
	}
	if !reflect.DeepEqual(back, p) {
		t.Errorf("round trip:\n got %+v\nwant %+v", back, p)
	}
	// A description YAML would read as something else is quoted.
	q := Page{Name: "a", Description: "yes: no # not a comment", Kind: KindPage}
	out, err = Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	if back, err := Parse(out); err != nil || back.Description != q.Description {
		t.Errorf("description %q came back %q (%v)\n%s", q.Description, back.Description, err, out)
	}
}

func TestResolve(t *testing.T) {
	pages := []Page{
		{Name: "alerts/error-rate", Kind: KindAlert, Generated: true, Binds: Binds{Alerts: []string{"error-rate", "ServiceErrorRateHigh"}}},
		{Name: "alerts/error-rate-notes", Kind: KindAlert, Binds: Binds{Alerts: []string{"error-rate"}, Envs: []string{"prod"}}},
		{Name: "services/orders", Kind: KindService, Generated: true, Binds: Binds{Services: []string{"orders"}}},
		{Name: "orders-errors", Kind: KindPage, Binds: Binds{Alerts: []string{"error-rate"}, Services: []string{"orders"}}},
		{Name: "issues/payments-timeout", Kind: KindPage, Binds: Binds{Issues: []string{"4f2a91c0ffee"}}},
		{Name: "runbook", Kind: KindPage, Legacy: true},
		{Name: "staging-only", Kind: KindPage, Binds: Binds{Envs: []string{"staging"}}},
	}
	names := func(ms []Match) []string {
		var out []string
		for _, m := range ms {
			out = append(out, m.Page.Name)
		}
		return out
	}
	for _, tc := range []struct {
		q    Query
		want []string
	}{
		{Query{Alert: "error-rate", Service: "orders", Env: "prod"}, []string{"orders-errors", "alerts/error-rate-notes", "alerts/error-rate", "services/orders"}},
		{Query{Alert: "error-rate", Env: "staging"}, []string{"orders-errors", "alerts/error-rate"}},
		{Query{Alert: "ServiceErrorRateHigh"}, []string{"alerts/error-rate"}},
		{Query{Alert: "error-rate"}, []string{"alerts/error-rate-notes", "orders-errors", "alerts/error-rate"}},
		{Query{Issue: "4F2A91"}, []string{"issues/payments-timeout"}},
		{Query{Issue: "4f2a9"}, nil}, // too short a prefix
		{Query{Issue: "4f2a91c0ffee0123456789"}, []string{"issues/payments-timeout"}}, // the full fingerprint
		{Query{Env: "staging"}, nil},
		{Query{}, nil},
		{Query{Service: "billing"}, nil},
	} {
		if got := names(Resolve(pages, tc.q)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Resolve(%+v) = %v, want %v", tc.q, got, tc.want)
		}
	}
	if m := Resolve(pages, Query{Alert: "error-rate", Service: "orders"}); !reflect.DeepEqual(m[0].On, []string{"alert", "service"}) {
		t.Errorf("On = %v", m[0].On)
	}
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadRepo(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docs/runbooks/README.md", "# Conventions\n")
	write(t, root, "docs/runbooks/alerts/error-rate_gen.md", "---\nname: alerts/error-rate\ndescription: generated\nkind: alert\nbinds:\n  alerts: [error-rate]\n---\n")
	write(t, root, "docs/runbooks/alerts/crash-loop_gen.md", "---\nname: alerts/crash-loop\ndescription: generated\nkind: alert\n---\n")
	// The team's copy of a generated page is the page.
	write(t, root, "docs/runbooks/alerts/crash-loop.md", "---\nname: alerts/crash-loop\ndescription: ours\nkind: alert\n---\n")
	write(t, root, "docs/runbooks/services/orders_gen.md", "---\nname: services/orders\ndescription: orders\nkind: service\n---\n")
	write(t, root, "docs/runbooks/notes/Deploy-Freeze.md", "Some text\n\n## Deploy freeze\n")
	write(t, root, "docs/runbooks/broken.md", "---\nname: Broken Name\ndescription: d\n---\n")
	write(t, root, "docs/runbooks/dup.md", "---\nname: services/orders\ndescription: again\nkind: service\n---\n")
	write(t, root, "docs/runbook.md", "# Runbook — shop\n\nWhat to do.\n")

	pages, problems, err := LoadRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		Name, Path, Desc string
		Gen, Legacy      bool
	}
	var got []row
	for _, p := range pages {
		if p.Store != StoreRepo {
			t.Errorf("%s: store %q", p.Name, p.Store)
		}
		got = append(got, row{p.Name, p.Path, p.Description, p.Generated, p.Legacy})
	}
	want := []row{
		{"alerts/crash-loop", "docs/runbooks/alerts/crash-loop.md", "ours", false, false},
		{"alerts/error-rate", "docs/runbooks/alerts/error-rate_gen.md", "generated", true, false},
		{"services/orders", "docs/runbooks/dup.md", "again", false, false},
		{"notes/deploy-freeze", "docs/runbooks/notes/Deploy-Freeze.md", "Deploy freeze", false, false},
		{"runbook", "docs/runbook.md", "Runbook — shop (docs/runbook.md, written before docs/runbooks/)", false, true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("pages:\n got %+v\nwant %+v", got, want)
	}
	var probPaths []string
	for _, p := range problems {
		probPaths = append(probPaths, p.Path)
	}
	// dup.md and services/orders_gen.md share a name: the hand-written one
	// wins silently, as a team's copy of a generated page does.
	if want := []string{"docs/runbooks/broken.md"}; !reflect.DeepEqual(probPaths, want) {
		t.Errorf("problems = %+v, want paths %v", problems, want)
	}
}

func TestLoadRepoDuplicateNamesAreProblems(t *testing.T) {
	root := t.TempDir()
	write(t, root, "docs/runbooks/a.md", "---\nname: same\ndescription: a\n---\n")
	write(t, root, "docs/runbooks/b.md", "---\nname: same\ndescription: b\n---\n")
	write(t, root, "docs/runbooks/runbook.md", "---\nname: runbook\ndescription: ours\n---\n")
	write(t, root, "docs/runbook.md", "# Old\n")
	pages, problems, err := LoadRepo(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].Path != "docs/runbooks/runbook.md" || pages[1].Path != "docs/runbooks/a.md" {
		t.Errorf("pages = %+v", pages)
	}
	if len(problems) != 2 || problems[0].Path != "docs/runbook.md" || problems[1].Path != "docs/runbooks/b.md" {
		t.Errorf("problems = %+v", problems)
	}
}

func TestLoadRepoEmptyProject(t *testing.T) {
	pages, problems, err := LoadRepo(t.TempDir())
	if err != nil || len(pages) != 0 || len(problems) != 0 {
		t.Errorf("LoadRepo(empty) = %v, %v, %v", pages, problems, err)
	}
}

func TestLoadRepoDottedTakeover(t *testing.T) {
	root := t.TempDir()
	generated := "docs/runbooks/dependencies/redis.prod_gen.md"
	owned := "docs/runbooks/dependencies/redis.prod.md"
	for _, rel := range []string{generated, owned} {
		if got := NameForPath(rel); got != "dependencies/redis.prod" {
			t.Errorf("NameForPath(%q) = %q", rel, got)
		}
	}
	write(t, root, generated, "# Generated\n")
	pages, problems, err := LoadRepo(root)
	if err != nil || len(problems) != 0 || len(pages) != 1 || pages[0].Name != "dependencies/redis.prod" || !pages[0].Generated {
		t.Fatalf("generated: %v, %v, %v", pages, problems, err)
	}
	write(t, root, owned, "# Ours\n")
	pages, problems, err = LoadRepo(root)
	if err != nil || len(problems) != 0 || len(pages) != 1 || pages[0].Name != "dependencies/redis.prod" || pages[0].Path != owned || pages[0].Generated {
		t.Fatalf("takeover: %v, %v, %v", pages, problems, err)
	}
}

func TestNameAndPathHelpers(t *testing.T) {
	if got := NameForPath("docs/runbooks/alerts/error-rate_gen.md"); got != "alerts/error-rate" {
		t.Errorf("NameForPath = %q", got)
	}
	if got := PathForName("alerts/error-rate"); got != "docs/runbooks/alerts/error-rate.md" {
		t.Errorf("PathForName = %q", got)
	}
	if got := GeneratedPathForName("alerts/error-rate"); got != "docs/runbooks/alerts/error-rate_gen.md" {
		t.Errorf("GeneratedPathForName = %q", got)
	}
}
