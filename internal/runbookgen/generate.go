// Package runbookgen writes a project's default runbook pages: one per
// built-in alert the project's services enable, one per service and frontend,
// and one per dependency forge knows of (the database, each adapter, each
// declared telemetry system), under docs/runbooks/ as *_gen.md, plus the
// scaffold-once docs/runbooks/README.md. It also splits a legacy
// docs/runbook.md into pages (Adopt).
//
// Ownership is the dashboards rule: forge rewrites a *_gen.md through the
// checksummed writer, so a hand-edit is drift; a file at the same path without
// _gen is the project's, and forge then neither writes nor keeps the
// generated twin. The pages are static text derived from the project's
// metadata, never from telemetry.
//
// The page format is pkg/runbook; the design is docs/proposals/runbooks.md.
package runbookgen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// ReadmeFile is the team's conventions page, scaffolded once.
const ReadmeFile = runbook.Dir + "/README.md"

// generatedDirs are the directories forge writes generated pages into; only
// their *_gen.md files are ever retired.
var generatedDirs = []string{"alerts", "services", "dependencies"}

// Input is what the default set is derived from.
type Input struct {
	// Obs is the same input the dashboards and alert defaults are built from,
	// so the pages cannot disagree with them about what the project has.
	Obs obsdash.Input
	// FrontendServices associates deployment names with their telemetry identities
	// when Obs.FrontendServices is a sorted union rather than a parallel list.
	FrontendServices map[string][]string
	// Dashboards are the project-relative dashboard files forge generate
	// wrote or kept (obsdash.Write's result filtered to the dashboards
	// directory).
	Dashboards []string
	// Adapters are the project's adapter packages (FindAdapters).
	Adapters []string
}

// Generated is one page of the default set and the file it is written to.
type Generated struct {
	Path string
	Page runbook.Page
}

// Pages is the default set for in, sorted by path. Each page's Body carries
// the generated banner.
func Pages(in Input) ([]Generated, error) {
	project := in.Obs.Project
	alertIn := obsdash.AlertInputOf(in.Obs)
	catalog := obsdash.AlertDefaults(alertIn).Defaults

	services := serviceNames(in.Obs)
	frontends := frontendPages(in, services)
	deps := dependencies(in, alertIn)

	// A service page links the dependencies its rpcs can reach: the database
	// and the adapters. A telemetry system is its own thing.
	var depNames []string
	for _, d := range deps {
		if !d.telemetry {
			depNames = append(depNames, d.page)
		}
	}

	var out []Generated
	add := func(p runbook.Page) error {
		p.Body = banner(p.Name) + "\n" + p.Body
		if err := p.Validate(); err != nil {
			return fmt.Errorf("generated runbook page: %w", err)
		}
		out = append(out, Generated{Path: runbook.GeneratedPathForName(p.Name), Page: p})
		return nil
	}

	// Which alerts watch which pages, for both directions of the links.
	alertsFor := map[alertScope][]string{}
	for _, d := range catalog {
		if t, ok := alertTexts[d.ID]; ok {
			alertsFor[t.scope] = append(alertsFor[t.scope], d.ID)
		}
	}

	for _, d := range catalog {
		t, ok := alertTexts[d.ID]
		if !ok {
			// A built-in with no text yet still gets a page: its title is
			// what the catalog knows (TestEveryBuiltInAlertHasText keeps
			// this from shipping).
			t = alertText{scope: scopeProject, meaning: d.Title + ".", diagnose: "`forge env status <env>`, then the alert's labels and summary."}
		}
		// An alert page links the dependency pages its alert fires for. A
		// built-in rule never narrows to some services: it watches every
		// service (or frontend) of its scope, so linking each would put the
		// whole service list on every alert page and rewrite them all when a
		// service is added. The page names the pattern instead (watchesLine),
		// and each service page links back to its alerts.
		var links []string
		if t.scope == scopeTelemetry {
			for _, dep := range deps {
				if dep.telemetry {
					links = append(links, dep.page)
				}
			}
		}
		if err := add(alertPage(project, d, t, links, watchesLine(t.scope, len(services) > 0, len(frontends) > 0), alertIn, in.Dashboards)); err != nil {
			return nil, err
		}
	}

	serviceAlerts := append(append([]string{}, alertsFor[scopeServices]...), alertsFor[scopeIssues]...)
	for _, s := range in.Obs.Services {
		if err := add(servicePage(project, s, slug(s.Name), serviceAlerts, depNames, in.Dashboards)); err != nil {
			return nil, err
		}
	}
	frontendAlerts := append(append([]string{}, alertsFor[scopeFrontends]...), alertsFor[scopeIssues]...)
	for _, f := range frontends {
		if err := add(frontendPage(project, f, frontendAlerts, in.Dashboards)); err != nil {
			return nil, err
		}
	}
	for _, dep := range deps {
		if err := add(dep.render(project, pageNames("services/", services), alertsFor[scopeTelemetry])); err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	for i := 1; i < len(out); i++ {
		if out[i].Page.Name == out[i-1].Page.Name {
			return nil, fmt.Errorf("two generated runbook pages are named %s", out[i].Page.Name)
		}
	}
	return out, nil
}

// Write writes the default set under projectDir through the checksummed
// writer and scaffolds ReadmeFile once. A page whose hand-written twin
// (the same path without _gen) exists is not written, and a pristine
// generated page the project no longer has (or has taken over) is removed;
// an edited one is never touched. It returns the project-relative paths
// written or kept, and notices for the person running generate: a
// hand-written twin that still carries forge's hash line (copied from the
// generated page and not cleaned), which the next edit would make look like
// a hand-edited generated file.
func Write(projectDir string, in Input, cs *checksums.FileChecksums) (written, notices []string, err error) {
	pages, err := Pages(in)
	if err != nil {
		return nil, nil, err
	}
	readme, err := templates.ProjectTemplates().Render("runbooks-README.md.tmpl", struct{ Name string }{in.Obs.Project})
	if err != nil {
		return nil, nil, fmt.Errorf("render runbooks-README.md.tmpl: %w", err)
	}
	if _, err := checksums.WriteScaffoldIfMissing(projectDir, ReadmeFile, readme); err != nil {
		return nil, nil, fmt.Errorf("write %s: %w", ReadmeFile, err)
	}
	wrote := map[string]bool{}
	for _, g := range pages {
		owned := runbook.PathForName(g.Page.Name)
		if content, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(owned))); err == nil {
			// The project's own copy; retireStale removes a pristine twin.
			if _, marked := checksums.ExtractMarkerFor(owned, content); marked {
				notices = append(notices, owned+" is your copy of a generated runbook page but still carries forge's forge:hash line: delete that line and the \"Code generated\" line above it, so an edit is not taken for a hand-edited generated file")
			}
			continue
		}
		content, err := runbook.Marshal(g.Page)
		if err != nil {
			return nil, nil, err
		}
		if _, err := checksums.WriteGeneratedFile(projectDir, g.Path, content, cs, true); err != nil {
			return nil, nil, fmt.Errorf("write %s: %w", g.Path, err)
		}
		wrote[g.Path] = true
		written = append(written, g.Path)
	}
	if _, _, err := retireStale(projectDir, wrote); err != nil {
		return nil, nil, err
	}
	sort.Strings(written)
	return written, notices, nil
}

// Retire is what generate does with the default set when features.runbooks is
// off: it writes nothing (no page, no README) and removes the pristine *_gen.md
// pages an earlier run wrote, the way Write retires a page whose alert or
// service went away. A hand-edited one is never touched; it is returned in
// edited so the caller can say so. README.md and every page without the _gen
// suffix are the project's and are left alone.
func Retire(projectDir string) (removed, edited []string, err error) {
	removed, edited, err = retireStale(projectDir, nil)
	for _, sub := range generatedDirs {
		// Best-effort: a directory emptied of pages goes with them.
		_ = os.Remove(filepath.Join(projectDir, filepath.FromSlash(runbook.Dir+"/"+sub)))
	}
	return removed, edited, err
}

// retireStale removes every pristine *_gen.md under the generated
// directories that this run did not write, and reports the edited ones it
// kept.
func retireStale(projectDir string, written map[string]bool) (removed, edited []string, err error) {
	for _, sub := range generatedDirs {
		dir := runbook.Dir + "/" + sub
		entries, err := os.ReadDir(filepath.Join(projectDir, filepath.FromSlash(dir)))
		if err != nil {
			continue
		}
		for _, e := range entries {
			rel := dir + "/" + e.Name()
			if e.IsDir() || written[rel] || !strings.HasSuffix(rel, runbook.GeneratedSuffix) {
				continue
			}
			abs := filepath.Join(projectDir, filepath.FromSlash(rel))
			content, err := os.ReadFile(abs)
			if err != nil {
				continue
			}
			switch checksums.Verify(content) {
			case checksums.Pristine:
			case checksums.Modified:
				edited = append(edited, rel)
				continue
			default:
				continue
			}
			if err := checksums.RemoveJournaled(abs); err != nil {
				return removed, edited, err
			}
			removed = append(removed, rel)
		}
	}
	return removed, edited, nil
}

// FindAdapters lists the project's adapter packages, sorted: each internal/<name>/
// with the adapter.go and the `//forge:outbound-io` marker that `forge scaffold
// adapter` writes (adapter.go and contract.go). A file name alone is not
// evidence: a local server process or a metrics package can have an
// adapter.go too. A package opted out as `//forge:not-a-component` or
// `//forge:exclude-contract` is not a third-party boundary and is skipped.
func FindAdapters(projectDir string) []string {
	matches, _ := filepath.Glob(filepath.Join(projectDir, "internal", "*", "adapter.go"))
	var out []string
	for _, m := range matches {
		dir := filepath.Dir(m)
		if !codegen.HasOutboundIODirective(dir) ||
			codegen.HasNotAComponentDirective(dir) ||
			codegen.HasExcludeContractDirective(dir) {
			continue
		}
		out = append(out, filepath.Base(dir))
	}
	sort.Strings(out)
	return out
}

// banner is the generated page's do-not-edit line. checksums.Stamp puts the
// forge:hash marker right after it.
func banner(name string) string {
	base := name[strings.LastIndex(name, "/")+1:]
	return "<!-- Code generated by forge generate. DO NOT EDIT. To change this page, copy it to " + base +
		".md beside it, delete this line and the forge:hash line below from the copy, and edit the copy: forge then stops writing this file (see docs/runbooks/README.md). -->\n"
}

// watchesLine is what an alert page says it watches when its alert fires
// for every service or frontend of the project: where each one's page is,
// rather than a link to every one. "" when the scope is not services or
// frontends, or the project has none of them.
func watchesLine(scope alertScope, hasServices, hasFrontends bool) string {
	switch {
	case scope == scopeServices && hasServices,
		scope == scopeIssues && hasServices && !hasFrontends:
		return "every service; each service's page is `services/<name>`"
	case scope == scopeFrontends && hasFrontends,
		scope == scopeIssues && !hasServices && hasFrontends:
		return "every web frontend; each frontend's page is `services/<name>` (`services/<name>-frontend` when a service has its name)"
	case scope == scopeIssues && hasServices && hasFrontends:
		return "every service and web frontend; each one's page is `services/<name>` (a frontend's is `services/<name>-frontend` when a service has its name)"
	}
	return ""
}

// alertPage is a built-in alert's page. watches, when set, says what the
// alert watches in place of links to each page (watchesLine).
func alertPage(project string, d obsdash.AlertDefaultInfo, t alertText, links []string, watches string, alertIn obsdash.AlertInput, dashboards []string) runbook.Page {
	ruleNames := alertRuleNames(d, alertIn)
	var b strings.Builder
	heading := displayAlert(d)
	if strings.Contains(heading, "<") {
		heading = "`" + heading + "`" // a placeholder, not an HTML tag
	}
	fmt.Fprintf(&b, "# %s (`%s`)\n\n", heading, d.ID)
	fmt.Fprintf(&b, "%s. **Severity:** %s. **Fires after:** %s, evaluated every %s. **Reads:** %s.\n\n", strings.TrimSuffix(d.Title, "."), d.Severity, d.For, d.Interval, d.Signal)
	fmt.Fprintf(&b, "## Meaning\n\n%s\n\n## Diagnose\n\n%s\n\n", strings.TrimSpace(t.meaning), strings.TrimSpace(t.diagnose))
	fmt.Fprintf(&b, "## In %s\n\n", project)
	if len(ruleNames) > 0 {
		fmt.Fprintf(&b, "- **Rule names:** %s\n", codeList(ruleNames))
	}
	if len(links) > 0 {
		label := "Watches"
		if t.scope == scopeTelemetry {
			label = "Systems"
		}
		fmt.Fprintf(&b, "- **%s:** %s\n", label, wikiList(links))
	}
	if watches != "" {
		fmt.Fprintf(&b, "- **Watches:** %s.\n", watches)
	}
	fmt.Fprintf(&b, "- **Dashboards:** %s\n", dashboardList(dashboards))
	b.WriteString("- **Catalog:** `" + obsdash.AlertDefaultsFile + "` lists every built-in alert this project has.\n\n")
	b.WriteString("## Tuning\n\n")
	if len(d.Params) > 0 {
		b.WriteString("| Param | Default | What it sets |\n| --- | --- | --- |\n")
		for _, p := range d.Params {
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", p.Name, strconv.FormatFloat(p.Default, 'g', -1, 64), strings.ReplaceAll(p.Doc, "|", "\\|"))
		}
		b.WriteString("\n")
	}
	b.WriteString("Tune or disable it per env, by its id, on the env's `forge.Observability` in `deploy/kcl/<env>/main.k`:\n\n")
	b.WriteString("```python\nalerts = forge.Alerts {\n    defaults = {\n")
	if len(d.Params) > 0 {
		fmt.Fprintf(&b, "        %q: forge.AlertDefault {params = {%s = %s}}\n", d.ID, d.Params[0].Name, strconv.FormatFloat(d.Params[0].Default, 'g', -1, 64))
	} else {
		fmt.Fprintf(&b, "        %q: forge.AlertDefault {enabled = False}\n", d.ID)
	}
	b.WriteString("    }\n}\n```\n\n")
	b.WriteString("`forge env shape <env>` prints the rules an env resolves, with its tuning; `forge obs alerts check --env <env>` evaluates them against the local ClickStack.\n")

	return runbook.Page{
		Name:        "alerts/" + d.ID,
		Description: truncate(displayAlert(d) + " — " + strings.TrimSuffix(d.Title, ".") + "."),
		Kind:        runbook.KindAlert,
		Binds:       runbook.Binds{Alerts: append([]string{d.ID}, ruleNames...)},
		Links:       links,
		Body:        b.String(),
	}
}

// displayAlert is the name an alert is known by: its rule names, or for a
// telemetry default the placeholder form ("<Service>TargetDown").
func displayAlert(d obsdash.AlertDefaultInfo) string {
	return strings.Join(append([]string{d.Alert}, d.AlertNames...), ", ")
}

// alertRuleNames are the rule names an alert's firings carry, so a page binds
// both its ID and what an alertname label says. A telemetry default's are its
// per-system names.
func alertRuleNames(d obsdash.AlertDefaultInfo, in obsdash.AlertInput) []string {
	if suffix, ok := strings.CutPrefix(d.Alert, "<Service>"); ok {
		var out []string
		for _, t := range in.TelemetryTargets {
			out = appendUnique(out, obsdash.TelemetryAlertName(t.Service, suffix))
		}
		return out
	}
	return append([]string{d.Alert}, d.AlertNames...)
}

// servicePage is a Connect service's page.
func servicePage(project string, s obsdash.Service, name string, alerts, deps, dashboards []string) runbook.Page {
	proc := s.Package + "." + s.ProtoService
	var b strings.Builder
	fmt.Fprintf(&b, "# %s service\n\n", name)
	fmt.Fprintf(&b, "The `%s` Connect service of %s. Its rpcs are the procedures under `/%s/`.\n\n", proc, project, proc)
	b.WriteString("## RPCs\n\n")
	if len(s.Methods) == 0 {
		b.WriteString("None yet.\n\n")
	}
	for _, m := range s.Methods {
		fmt.Fprintf(&b, "- `%s`\n", m.Name)
	}
	if len(s.Methods) > 0 {
		b.WriteString("\n")
	}
	var links []string
	if len(s.Methods) > 0 && len(alerts) > 0 {
		b.WriteString("## Alerts\n\n")
		for _, a := range alerts {
			links = append(links, "alerts/"+a)
			fmt.Fprintf(&b, "- [[alerts/%s]]\n", a)
		}
		b.WriteString("\n")
	}
	if len(deps) > 0 {
		b.WriteString("## Dependencies\n\n")
		for _, d := range deps {
			links = append(links, d)
			fmt.Fprintf(&b, "- [[%s]]\n", d)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Dashboards\n\n%s\n\n", dashboardList(dashboards))
	b.WriteString("## Check its health\n\n")
	b.WriteString("- `forge env status <env>`: is it running and healthy, and on which release?\n")
	b.WriteString("- `forge obs status <env>`: traffic, errors and latency now, per service.\n")
	fmt.Fprintf(&b, "- `forge obs traces <env> --errors` and `--slow`: the failing and slow requests; its own are the procedures under `/%s/`.\n", proc)
	b.WriteString("- `forge obs issues <env>`: the error groups it raised, and which release introduced each.\n")
	return runbook.Page{
		Name:        "services/" + name,
		Description: truncate(fmt.Sprintf("The %s service (%s): its rpcs, alerts, dependencies and how to check its health.", name, proc)),
		Kind:        runbook.KindService,
		Binds:       runbook.Binds{Services: []string{name}},
		Links:       links,
		Body:        b.String(),
	}
}

// frontend is one web frontend's page identity.
type frontend struct {
	name, page string
	services   []string
}

// frontendPages names a page per observed web frontend. A frontend that
// shares a service's name gets "<name>-frontend".
func frontendPages(in Input, services []string) []frontend {
	var out []frontend
	for i, fe := range in.Obs.Frontends {
		page := "services/" + slug(fe)
		for _, s := range services {
			if slug(s) == slug(fe) {
				page += "-frontend"
			}
		}
		identities := in.FrontendServices[fe]
		if len(identities) == 0 && in.FrontendServices == nil && i < len(in.Obs.FrontendServices) {
			identities = []string{in.Obs.FrontendServices[i]}
		}
		if len(identities) == 0 {
			identities = []string{naming.FrontendServiceName(in.Obs.Project, fe)}
		}
		out = append(out, frontend{name: fe, services: uniq(identities), page: page})
	}
	return out
}

// frontendPage is a web frontend's page.
func frontendPage(project string, f frontend, alerts, dashboards []string) runbook.Page {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s frontend\n\n", f.name)
	fmt.Fprintf(&b, "The `%s` web frontend of %s. Its browser telemetry reports `service.name` `%s`.\n\n", f.name, project, strings.Join(f.services, "`, `"))
	var links []string
	if len(alerts) > 0 {
		b.WriteString("## Alerts\n\n")
		for _, a := range alerts {
			links = append(links, "alerts/"+a)
			fmt.Fprintf(&b, "- [[alerts/%s]]\n", a)
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Dashboards\n\n%s\n\n", dashboardList(dashboards))
	b.WriteString("## Check its health\n\n")
	for _, service := range f.services {
		fmt.Fprintf(&b, "- `forge obs issues <env> --service %s`: its JS errors, grouped, with the release that introduced each.\n", service)
	}
	fmt.Fprintf(&b, "- `forge obs sessions <env>` and the frontend dashboard: page loads, web vitals and errors by route.\n")
	b.WriteString("- `forge env status <env>`: which release it serves.\n")
	return runbook.Page{
		Name:        f.page,
		Description: truncate(fmt.Sprintf("The %s web frontend (service.name %s): its alerts, dashboards and how to check its health.", f.name, strings.Join(f.services, "`, `"))),
		Kind:        runbook.KindService,
		Binds:       runbook.Binds{Services: uniq(append([]string{f.name}, f.services...))},
		Links:       links,
		Body:        b.String(),
	}
}

// dependency is one dependency page to write.
type dependency struct {
	page      string
	telemetry bool
	render    func(project string, services, telemetryAlerts []string) runbook.Page
}

// dependencies are what forge knows the project depends on: its database,
// its adapters' third-party systems and its declared telemetry systems.
func dependencies(in Input, alertIn obsdash.AlertInput) []dependency {
	var out []dependency
	seen := map[string]bool{}
	addDep := func(d dependency) {
		if !seen[d.page] {
			seen[d.page] = true
			out = append(out, d)
		}
	}
	if in.Obs.HasDatabase {
		addDep(dependency{page: "dependencies/postgres", render: postgresPage})
	}
	for _, a := range in.Adapters {
		name := slug(a)
		addDep(dependency{page: "dependencies/" + name, render: func(project string, services, _ []string) runbook.Page {
			return adapterPage(project, a, name, services)
		}})
	}
	armed := map[string]bool{}
	for _, t := range alertIn.TelemetryTargets {
		armed[t.Service] = true
	}
	for _, sys := range in.Obs.Telemetry {
		name := slug(sys.Service)
		if name == "" {
			continue
		}
		addDep(dependency{page: "dependencies/" + name, telemetry: true, render: func(project string, _, telemetryAlerts []string) runbook.Page {
			if !armed[sys.Service] {
				telemetryAlerts = nil
			}
			return telemetryPage(project, sys, name, telemetryAlerts)
		}})
	}
	return out
}

func postgresPage(project string, _, _ []string) runbook.Page {
	body := `# Postgres

` + project + `'s database. Its schema is ` + "`db/migrations/`" + `, the single source of truth;
the ORM is projected from the applied migrations, and every SQL statement is
a span named by its operation and table.

## How it fails

- **Connections run out:** requests wait on the pool, latency climbs, then
  rpcs fail. Look for long transactions and for a release that raised the
  replica count.
- **A slow query or a lock:** one operation's latency rises while the rest
  stay flat.
- **A migration that did not apply,** or applied on one env only: rpcs fail
  with errors naming a missing column or table.

## What to check

- The database panel on the service dashboards: queries, errors and latency
  by operation and table.
- A slow trace (` + "`forge obs traces <env> --slow`" + `): its SQL spans name the
  statement.
- ` + "`forge db migrate status`" + ` for the migrations applied, and
  ` + "`forge env status <env>`" + ` for the database's health.
`
	return runbook.Page{
		Name:        "dependencies/postgres",
		Description: "Postgres, " + project + "'s database: how the project uses it, how it fails, what to check.",
		Kind:        runbook.KindDependency,
		Body:        body,
	}
}

func adapterPage(project, pkg, name string, services []string) runbook.Page {
	body := fmt.Sprintf(`# %s adapter

`+"`internal/%s/`"+` is %s's adapter to a third-party system: the outbound boundary
its services call through. Its calls run through the generated middleware
(`+"`observe_chain.go`"+`), so each is a span with its outcome.

## How it fails

- **Timeouts and slow answers:** the callers' latency rises with it.
- **Errors from the system:** credentials that expired, a rate limit, an API
  change, or an outage on their side.

## What to check

- `+"`forge obs traces <env> --errors`"+`: the failing spans of its calls, and what
  the system answered.
- The system's own status page, and the credentials and base URL the adapter
  is configured with.
`, name, pkg, project)
	return runbook.Page{
		Name:        "dependencies/" + name,
		Description: truncate(fmt.Sprintf("The %s adapter (internal/%s/): the third-party system it calls, how it fails, what to check.", name, pkg)),
		Kind:        runbook.KindDependency,
		Links:       nil,
		Body:        body,
	}
}

func telemetryPage(project string, sys obsdash.TelemetrySystem, name string, alerts []string) runbook.Page {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", sys.Service)
	fmt.Fprintf(&b, "A system %s runs but forge does not build, declared with `forge.Telemetry` in the env's KCL. Its signals carry `service.name` `%s`.\n\n", project, sys.Service)
	var links []string
	if len(alerts) > 0 {
		b.WriteString("## Alerts\n\n")
		for _, a := range alerts {
			links = append(links, "alerts/"+a)
			fmt.Fprintf(&b, "- [[alerts/%s]]\n", a)
		}
		b.WriteString("\n")
	}
	b.WriteString("## What to check\n\n")
	if sys.SystemDashboard {
		b.WriteString("- Its system dashboard, generated from the declaration.\n")
	}
	fmt.Fprintf(&b, "- `forge obs status <env> --service %s`: what it sends now.\n", sys.Service)
	fmt.Fprintf(&b, "- `forge obs logs <env> --service %s --severity error`.\n", sys.Service)
	return runbook.Page{
		Name:        "dependencies/" + name,
		Description: truncate(fmt.Sprintf("%s, a system declared with forge.Telemetry: its alerts and what to check.", sys.Service)),
		Kind:        runbook.KindDependency,
		Binds:       runbook.Binds{Services: []string{sys.Service}},
		Links:       links,
		Body:        b.String(),
	}
}

// serviceNames are the page names of the project's services, in input
// order.
func serviceNames(in obsdash.Input) []string {
	var out []string
	for _, s := range in.Services {
		out = append(out, slug(s.Name))
	}
	return out
}

func pageNames(prefix string, names []string) []string {
	var out []string
	for _, n := range names {
		out = appendUnique(out, prefix+n)
	}
	return out
}

func dashboardList(dashboards []string) string {
	if len(dashboards) == 0 {
		return "`" + obsdash.DashboardsDir + "/`"
	}
	return codeList(dashboards)
}

func codeList(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = "`" + v + "`"
	}
	return strings.Join(q, ", ")
}

func wikiList(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = "[[" + n + "]]"
	}
	return strings.Join(q, ", ")
}

// slug makes s a page-name segment: lowercase, anything but letters, digits,
// '.', '_' and '-' turned into '-'.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-._")
}

// truncate bounds a description to runbook.MaxDescription bytes, on a rune
// boundary.
func truncate(s string) string {
	if len(s) <= runbook.MaxDescription {
		return s
	}
	cut := runbook.MaxDescription - 3
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut]) + "..."
}

func uniq(vals []string) []string {
	var out []string
	for _, v := range vals {
		out = appendUnique(out, v)
	}
	return out
}

func appendUnique(vals []string, v string) []string {
	for _, x := range vals {
		if x == v {
			return vals
		}
	}
	return append(vals, v)
}
