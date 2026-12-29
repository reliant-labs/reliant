package runbookgen

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// Every built-in alert gets a page that says what it means and how to
// diagnose it: a new default without text here fails, and so does text for a
// default that no longer exists.
func TestEveryBuiltInAlertHasText(t *testing.T) {
	ids := obsdash.AlertDefaultIDs()
	for _, id := range ids {
		if _, ok := alertTexts[id]; !ok {
			t.Errorf("built-in alert %q has no runbook text in alertTexts", id)
		}
	}
	for id := range alertTexts {
		if !slices.Contains(ids, id) {
			t.Errorf("alertTexts has %q, which is not a built-in alert", id)
		}
	}
	if got := len(AlertIDsByName()); got < len(ids) {
		t.Errorf("AlertIDsByName covers %d names, fewer than the %d built-ins", got, len(ids))
	}
	for _, id := range ids {
		if AlertIDsByName()[id] != id {
			t.Errorf("AlertIDsByName misses %q", id)
		}
	}
}

func shopInput() Input {
	return Input{
		Obs: obsdash.Input{
			Project: "shop",
			Services: []obsdash.Service{
				{Name: "orders", Package: "orders.v1", ProtoService: "OrdersService", Methods: []obsdash.Method{{Name: "GetOrder"}, {Name: "ListOrders"}}},
				{Name: "admin", Package: "admin.v1", ProtoService: "AdminService"},
			},
			Frontends:   []string{"web"},
			HasDatabase: true,
			Telemetry:   []obsdash.TelemetrySystem{{Service: "redis", DefaultAlerts: true, SystemDashboard: true, Scrapes: []obsdash.TelemetryScrape{{}}}},
		},
		Dashboards: []string{"deploy/observability/dashboards/shop-overview.json"},
		Adapters:   []string{"stripe"},
	}
}

func TestPages(t *testing.T) {
	gen, err := Pages(shopInput())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]runbook.Page{}
	for _, g := range gen {
		if g.Path != runbook.GeneratedPathForName(g.Page.Name) {
			t.Errorf("%s is written to %s", g.Page.Name, g.Path)
		}
		content, err := runbook.Marshal(g.Page)
		if err != nil {
			t.Fatalf("%s: %v", g.Page.Name, err)
		}
		back, err := runbook.ParseRepoFile(g.Path, content)
		if err != nil {
			t.Fatalf("%s does not parse back: %v\n%s", g.Path, err, content)
		}
		if !back.Generated {
			t.Errorf("%s is not marked generated", g.Path)
		}
		for _, stale := range []string{"Grafana", "Prometheus", "Loki", "Jaeger", "Tempo", "CloudWatch", "PagerDuty", "TODO"} {
			if strings.Contains(string(content), stale) {
				t.Errorf("%s names %q, which forge does not ship", g.Path, stale)
			}
		}
		byName[g.Page.Name] = g.Page
	}

	for _, want := range []string{
		"alerts/error-rate", "alerts/p95-latency", "alerts/frontend-js-errors", "alerts/telemetry-target-down", "alerts/deploy-failed",
		"services/orders", "services/admin", "services/web",
		"dependencies/postgres", "dependencies/stripe", "dependencies/redis",
	} {
		if _, ok := byName[want]; !ok {
			t.Errorf("no generated page %s", want)
		}
	}
	if _, ok := byName["alerts/cron-run-failed"]; ok {
		t.Error("a project with no cron jobs got the cron alert's page")
	}

	errRate := byName["alerts/error-rate"]
	if want := []string{"error-rate", "ServiceErrorRateHigh"}; !reflect.DeepEqual(errRate.Binds.Alerts, want) {
		t.Errorf("alerts/error-rate binds %v, want %v", errRate.Binds.Alerts, want)
	}
	// A built-in watches every service, so its page links none of them (a
	// project with 60 services would get 60 links on every alert page): it
	// names where each service's page is, and the service pages link back.
	if len(errRate.Links) != 0 {
		t.Errorf("alerts/error-rate links %v, want none", errRate.Links)
	}
	if !strings.Contains(errRate.Body, "- **Watches:** every service; each service's page is `services/<name>`.\n") {
		t.Errorf("alerts/error-rate does not say where each service's page is:\n%s", errRate.Body)
	}
	for _, scoped := range []struct{ page, says string }{
		{"alerts/frontend-js-errors", "every web frontend;"},
		{"alerts/new-issue", "every service and web frontend;"},
	} {
		p := byName[scoped.page]
		if len(p.Links) != 0 || !strings.Contains(p.Body, "- **Watches:** "+scoped.says) {
			t.Errorf("%s links %v, body:\n%s", scoped.page, p.Links, p.Body)
		}
	}
	if got := byName["alerts/telemetry-target-down"].Links; !reflect.DeepEqual(got, []string{"dependencies/redis"}) {
		t.Errorf("alerts/telemetry-target-down links %v, want its telemetry system's page", got)
	}
	if strings.Contains(byName["alerts/deploy-failed"].Body, "**Watches:**") {
		t.Error("a project-wide alert's page says it watches services")
	}
	for _, want := range []string{
		"ServiceErrorRateHigh", "server error", "forge obs traces <env>", "forge env status <env>",
		"forge.Alerts", obsdash.AlertDefaultsFile, "`threshold` | 0.05", "deploy/observability/dashboards/shop-overview.json",
		"forge env shape <env>",
	} {
		if !strings.Contains(errRate.Body, want) {
			t.Errorf("alerts/error-rate does not mention %q:\n%s", want, errRate.Body)
		}
	}
	if !strings.HasPrefix(errRate.Body, "<!-- Code generated by forge generate. DO NOT EDIT.") || !strings.Contains(errRate.Body, "copy it to error-rate.md") {
		t.Errorf("alerts/error-rate has no generated banner:\n%s", errRate.Body)
	}

	if got := byName["alerts/telemetry-target-down"].Binds.Alerts; !reflect.DeepEqual(got, []string{"telemetry-target-down", "RedisTargetDown"}) {
		t.Errorf("telemetry-target-down binds %v", got)
	}
	orders := byName["services/orders"]
	if !reflect.DeepEqual(orders.Binds.Services, []string{"orders"}) || orders.Kind != runbook.KindService {
		t.Errorf("services/orders = %+v", orders)
	}
	for _, want := range []string{"orders.v1.OrdersService", "`GetOrder`", "[[alerts/error-rate]]", "[[dependencies/postgres]]", "[[dependencies/stripe]]"} {
		if !strings.Contains(orders.Body, want) {
			t.Errorf("services/orders does not mention %q:\n%s", want, orders.Body)
		}
	}
	if strings.Contains(orders.Body, "dependencies/redis") {
		t.Error("a service page links a telemetry system it does not depend on")
	}
	if strings.Contains(byName["services/admin"].Body, "## Alerts") {
		t.Error("a service with no rpcs lists alerts that cannot fire for it")
	}
	if got := byName["services/web"].Binds.Services; !reflect.DeepEqual(got, []string{"web", "shop-web"}) {
		t.Errorf("services/web binds %v", got)
	}
	if got := byName["dependencies/redis"].Binds.Services; !reflect.DeepEqual(got, []string{"redis"}) {
		t.Errorf("dependencies/redis binds %v", got)
	}

	// Every page is reachable: bound, or linked from a page that is.
	linked := map[string]bool{}
	for _, p := range byName {
		for _, l := range p.AllLinks() {
			linked[l] = true
		}
	}
	for name, p := range byName {
		if !p.Binds.Bound() && !linked[name] {
			t.Errorf("%s is neither bound nor linked", name)
		}
	}
}

func TestPagesFrontendTelemetryIdentities(t *testing.T) {
	for _, associated := range []bool{false, true} {
		in := Input{Obs: obsdash.Input{
			Project: "shop", Frontends: []string{"web", "admin"},
			FrontendServices: []string{"external-web", "external-admin"},
		}}
		want := map[string][]string{"web": {"external-web"}, "admin": {"external-admin"}}
		if associated {
			// The pipeline supplies a sorted union, not a parallel list; a
			// deployment name may report different identities across envs.
			in.Obs.FrontendServices = []string{"external-admin", "external-web", "preview-web"}
			want["web"] = append(want["web"], "preview-web")
			in.FrontendServices = want
		}
		gen, err := Pages(in)
		if err != nil {
			t.Fatal(err)
		}
		var pages []runbook.Page
		for _, g := range gen {
			pages = append(pages, g.Page)
		}
		for name, identities := range want {
			p, ok := runbook.Find(pages, "services/"+name)
			if !ok {
				t.Fatalf("no page for %s", name)
			}
			if got := p.Binds.Services; !reflect.DeepEqual(got, uniq(append([]string{name}, identities...))) {
				t.Errorf("%s binds %v", name, got)
			}
			for _, identity := range identities {
				if !strings.Contains(p.Body, "forge obs issues <env> --service "+identity+"`") {
					t.Errorf("%s lacks diagnostic command for %s", name, identity)
				}
				matches := runbook.Resolve(pages, runbook.Query{Service: identity})
				if len(matches) != 1 || matches[0].Page.Name != p.Name {
					t.Errorf("resolve %s = %+v", identity, matches)
				}
			}
		}
	}
}

// A frontend named like a service gets its own page name.
func TestPagesFrontendNamedLikeAService(t *testing.T) {
	in := Input{Obs: obsdash.Input{Project: "shop", Services: []obsdash.Service{{Name: "web", Package: "web.v1", ProtoService: "WebService", Methods: []obsdash.Method{{Name: "Get"}}}}, Frontends: []string{"web"}}}
	gen, err := Pages(in)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, g := range gen {
		names = append(names, g.Page.Name)
	}
	if !slices.Contains(names, "services/web") || !slices.Contains(names, "services/web-frontend") {
		t.Errorf("pages = %v", names)
	}
}

func TestWrite(t *testing.T) {
	dir := t.TempDir()
	cs := &checksums.FileChecksums{}
	written, notices, err := Write(dir, shopInput(), cs)
	if err != nil || len(notices) != 0 {
		t.Fatal(err, notices)
	}
	if !slices.Contains(written, "docs/runbooks/alerts/error-rate_gen.md") {
		t.Fatalf("written = %v", written)
	}
	errRate := filepath.Join(dir, "docs/runbooks/alerts/error-rate_gen.md")
	content, err := os.ReadFile(errRate)
	if err != nil {
		t.Fatal(err)
	}
	if checksums.Verify(content) != checksums.Pristine {
		t.Errorf("a generated page is not stamped:\n%s", content)
	}
	readme, err := os.ReadFile(filepath.Join(dir, ReadmeFile))
	if err != nil {
		t.Fatalf("no %s: %v", ReadmeFile, err)
	}
	for _, want := range []string{"Runbooks — shop", "Apps →\n  shop", "HyperDX", "_gen", "forge runbook index"} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("README does not mention %q", want)
		}
	}

	pages, problems, err := runbook.LoadRepo(dir)
	if err != nil || len(problems) != 0 {
		t.Fatalf("LoadRepo: %v %+v", err, problems)
	}
	if len(pages) != len(written) {
		t.Errorf("LoadRepo found %d pages, Write wrote %d", len(pages), len(written))
	}
	if m := runbook.Resolve(pages, runbook.Query{Alert: "ServiceErrorRateHigh"}); len(m) != 1 || m[0].Page.Name != "alerts/error-rate" {
		t.Errorf("resolve ServiceErrorRateHigh = %+v", m)
	}

	// The team edits its README and takes over the error-rate page.
	if err := os.WriteFile(filepath.Join(dir, ReadmeFile), []byte("# ours\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	owned := filepath.Join(dir, "docs/runbooks/alerts/error-rate.md")
	if err := os.WriteFile(owned, content, 0o644); err != nil {
		t.Fatal(err)
	}
	// The project drops its database; its page was hand-edited, so it stays.
	in := shopInput()
	in.Obs.HasDatabase = false
	in.Adapters = nil
	pg := filepath.Join(dir, "docs/runbooks/dependencies/postgres_gen.md")
	pgContent, _ := os.ReadFile(pg)
	if err := os.WriteFile(pg, append(pgContent, "Our notes.\n"...), 0o644); err != nil {
		t.Fatal(err)
	}

	written, notices, err = Write(dir, in, cs)
	if err != nil {
		t.Fatal(err)
	}
	// The copy still carries forge's hash line: say so, and how to clean it.
	if len(notices) != 1 || !strings.Contains(notices[0], "docs/runbooks/alerts/error-rate.md") || !strings.Contains(notices[0], "forge:hash") {
		t.Errorf("notices = %q", notices)
	}
	if slices.Contains(written, "docs/runbooks/alerts/error-rate_gen.md") {
		t.Error("forge wrote a page the project took over")
	}
	if _, err := os.Stat(errRate); !os.IsNotExist(err) {
		t.Errorf("the pristine generated twin of an owned page was kept: %v", err)
	}
	if got, _ := os.ReadFile(owned); !reflect.DeepEqual(got, content) {
		t.Error("forge changed the project's own page")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, ReadmeFile)); string(got) != "# ours\n" {
		t.Errorf("README was rewritten: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs/runbooks/dependencies/stripe_gen.md")); !os.IsNotExist(err) {
		t.Errorf("the pristine page of a removed adapter was kept: %v", err)
	}
	if _, err := os.Stat(pg); err != nil {
		t.Errorf("a hand-edited generated page was removed: %v", err)
	}
}

// A project whose docs/runbook.md is still what forge scaffolded adopts
// nothing: the generated pages already say all of it.
func TestAdoptUnchangedScaffold(t *testing.T) {
	dir := t.TempDir()
	scaffold, err := templates.ProjectTemplates().Render("runbook.md.tmpl", struct{ Name string }{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(scaffold), "# Runbook — shop\n") {
		t.Fatalf("the baseline render starts %q", string(scaffold)[:40])
	}
	writeFile(t, dir, runbook.LegacyFile, string(scaffold))
	res, err := Adopt(dir, "shop", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Written) != 0 {
		t.Errorf("adopted an unchanged scaffold: %+v", res.Written)
	}
	if len(res.Skipped) == 0 {
		t.Error("reported no skipped sections")
	}
}

func TestAdopt(t *testing.T) {
	dir := t.TempDir()
	scaffold, err := templates.ProjectTemplates().Render("runbook.md.tmpl", struct{ Name string }{"shop"})
	if err != nil {
		t.Fatal(err)
	}
	legacy := strings.Replace(string(scaffold),
		"whatever routes traffic to it.",
		"whatever routes traffic to it. Twice this was the load balancer's health check.", 1)
	legacy = strings.Replace(legacy,
		"## Ownership\n\nWho owns shop, who is on call and how to reach them: only your team\nknows, so write it here.\n",
		"## Ownership\n\nThe payments team; page #payments-oncall.\n\n## Deploy freeze\n\nNo deploys on Fridays.\n\n```sh\n## not a heading\n```\n", 1)
	writeFile(t, dir, runbook.LegacyFile, legacy)
	writeFile(t, dir, "docs/runbooks/deploy-freeze.md", "---\nname: deploy-freeze\ndescription: ours already\n---\n")

	dry, err := Adopt(dir, "shop", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs/runbooks/ownership.md")); !os.IsNotExist(err) {
		t.Error("--dry-run wrote a page")
	}
	res, err := Adopt(dir, "shop", false)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(dry.Written, res.Written) {
		t.Errorf("dry run %+v != run %+v", dry.Written, res.Written)
	}
	var names []string
	for _, w := range res.Written {
		names = append(names, w.Name)
	}
	if want := []string{"alerts/service-silent-notes", "ownership"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("written = %v, want %v (skipped %+v)", names, want, res.Skipped)
	}
	if got := res.Written[0].Binds.Alerts; !reflect.DeepEqual(got, []string{"service-silent"}) {
		t.Errorf("service-silent notes bind %v", got)
	}
	var freezeSkipped bool
	for _, s := range res.Skipped {
		if s.Section == "Deploy freeze" && strings.Contains(s.Reason, "already exists") {
			freezeSkipped = true
		}
	}
	if !freezeSkipped {
		t.Errorf("a section whose page exists was not skipped: %+v", res.Skipped)
	}

	pages, problems, err := runbook.LoadRepo(dir)
	if err != nil || len(problems) != 0 {
		t.Fatalf("LoadRepo: %v %+v", err, problems)
	}
	own, ok := runbook.Find(pages, "ownership")
	if !ok || !strings.Contains(own.Body, "#payments-oncall") {
		t.Errorf("ownership page = %+v", own)
	}
	if notes, _ := runbook.Find(pages, "alerts/service-silent-notes"); !strings.Contains(notes.Body, "load balancer") {
		t.Errorf("notes = %q", notes.Body)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, runbook.LegacyFile)); string(got) != legacy {
		t.Error("adopt changed docs/runbook.md")
	}

	// Again: every page exists now, so nothing is written.
	again, err := Adopt(dir, "shop", false)
	if err != nil || len(again.Written) != 0 {
		t.Errorf("second adopt wrote %+v (%v)", again.Written, err)
	}
}

func TestAdoptWithoutLegacyRunbook(t *testing.T) {
	if _, err := Adopt(t.TempDir(), "shop", false); err != ErrNoLegacyRunbook {
		t.Errorf("err = %v, want ErrNoLegacyRunbook", err)
	}
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An adapter is what `forge scaffold adapter` writes — an adapter.go beside a
// contract.go carrying //forge:outbound-io — not any package with an
// adapter.go.
func TestFindAdapters(t *testing.T) {
	const scaffoldContract = "// Adapter contract.\n// forge:outbound-io\npackage %s\n"
	root := t.TempDir()
	writeFile(t, root, "internal/stripe/adapter.go", "package stripe\n")
	writeFile(t, root, "internal/stripe/contract.go", strings.Replace(scaffoldContract, "%s", "stripe", 1))
	writeFile(t, root, "internal/zeta/adapter.go", "package zeta\n")
	writeFile(t, root, "internal/zeta/contract.go", strings.Replace(scaffoldContract, "%s", "zeta", 1))
	// adapter.go by name only: no outbound signature.
	writeFile(t, root, "internal/metrics/adapter.go", "package metrics\n\n// Metric declarations.\n")
	// A local server process marked not-a-component.
	writeFile(t, root, "internal/adapter/adapter.go", "// forge:not-a-component: the `ranger adapter` gRPC server process\npackage adapter\n")
	// Marked outbound-io yet opted out of being a component / contract.
	writeFile(t, root, "internal/cli/adapter.go", "package cli\n")
	writeFile(t, root, "internal/cli/contract.go", "// forge:outbound-io\n// forge:not-a-component: runs outside the server\npackage cli\n")
	writeFile(t, root, "internal/plain/adapter.go", "package plain\n")
	writeFile(t, root, "internal/plain/contract.go", "// forge:outbound-io\n// forge:exclude-contract: no seam needed\npackage plain\n")
	// outbound-io without an adapter.go is not what the scaffold writes.
	writeFile(t, root, "internal/other/contract.go", "// forge:outbound-io\npackage other\n")

	got := FindAdapters(root)
	if want := []string{"stripe", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FindAdapters = %v, want %v", got, want)
	}
}

// Retire is generate with features.runbooks off: pristine generated pages go,
// and the README, a hand-written page, a taken-over page and a hand-edited
// generated page all stay.
func TestRetire(t *testing.T) {
	dir := t.TempDir()
	cs := &checksums.FileChecksums{}
	if _, _, err := Write(dir, shopInput(), cs); err != nil {
		t.Fatal(err)
	}
	abs := func(rel string) string { return filepath.Join(dir, filepath.FromSlash(rel)) }
	hand := "docs/runbooks/alerts/error-rate-notes.md"
	if err := os.WriteFile(abs(hand), []byte("---\nname: alerts/error-rate-notes\ndescription: ours.\nkind: alert\n---\n\nours\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	edited := "docs/runbooks/dependencies/postgres_gen.md"
	b, _ := os.ReadFile(abs(edited))
	if err := os.WriteFile(abs(edited), append(b, "Our notes.\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	readme, _ := os.ReadFile(abs(ReadmeFile))

	removed, keptEdited, err := Retire(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) == 0 || !slices.Contains(removed, "docs/runbooks/alerts/error-rate_gen.md") {
		t.Fatalf("removed = %v", removed)
	}
	if !reflect.DeepEqual(keptEdited, []string{edited}) {
		t.Errorf("edited = %v, want [%s]", keptEdited, edited)
	}
	var left []string
	_ = filepath.WalkDir(filepath.Join(dir, runbook.Dir), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			left = append(left, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(left)
	if want := []string{ReadmeFile, hand, edited}; !reflect.DeepEqual(left, want) {
		t.Errorf("left = %v, want %v", left, want)
	}
	if got, _ := os.ReadFile(abs(ReadmeFile)); string(got) != string(readme) {
		t.Error("README.md was changed")
	}

	// A project that never had pages gets none, and no README.
	empty := t.TempDir()
	if removed, edited, err := Retire(empty); err != nil || len(removed)+len(edited) != 0 {
		t.Fatalf("Retire on an empty project: %v %v %v", removed, edited, err)
	}
	if _, err := os.Stat(filepath.Join(empty, "docs")); !os.IsNotExist(err) {
		t.Errorf("Retire created docs/: %v", err)
	}
}
