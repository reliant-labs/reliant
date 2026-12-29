// File: internal/cli/lint/lint_runbooks.go
//
// runbooks — `forge lint --runbooks`, and `forge runbook lint`, which runs it
// alone (docs/proposals/runbooks.md §7, the static half).
//
// A runbook page goes stale without a sound: the rpc it says to check is
// renamed, the alert it binds is retuned under a new name, the command it
// tells the on-call to run grows a subcommand. Nothing fails until someone
// follows the page during an incident. This lane reads the repo store
// (pkg/runbook.LoadRepo: docs/runbooks/ and the legacy docs/runbook.md) and
// checks what each page names against the project itself, locally, offline
// and with no account.
//
// ── What it reports ───────────────────────────────────────────────────────
//
//	forge-runbook-invalid-page     a page file that cannot be indexed (bad
//	                               frontmatter, a provenance key, a name two
//	                               files claim): readers never see it
//	forge-runbook-unknown-key      a frontmatter key the format lacks
//	                               ("bind:"), which the parser ignores, so
//	                               the page reads as if it were absent
//	forge-runbook-unknown-binding  binds.alerts or binds.services naming no
//	                               alert or service the project has: the page
//	                               never matches
//	forge-runbook-unknown-name     a backticked name in the body that names
//	                               nothing the project has (below)
//	forge-runbook-dangling-link    info: a link to a page no file has
//	forge-runbook-orphan           info: a page with no binding that no other
//	                               page links to
//
// A hand-edited *_gen.md is not reported here: generate's drift check
// already owns it.
//
// ── Keeping false positives low ───────────────────────────────────────────
//
// The body is read only where a name's kind is certain, and a name is judged
// only against a universe the project really has (no tables are judged in a
// project with no migrations):
//
//   - a forge command line, in a code span or a line of a shell code block
//     (`forge env statuz prod`), against the running command tree;
//   - an rpc of a service the project declares (`TasksService.Frob`,
//     `/tasks.v1.TasksService/Frob`), against `forge project shapes`;
//   - a dashboard file (`deploy/observability/dashboards/x.json`);
//   - a code span a noun says the kind of ("the `ordrs` table", "alert
//     `CheckoutSlw`", "rpc `CreatTask`"), but only when it is a near miss of
//     a name the project has: a noun alone does not say the name is this
//     project's ("the `kubernetes` service" is a cluster's).
//
// Any other code span is left alone. Generated pages are not judged at all:
// they are forge's own derivation of the project, rewritten by generate.
// Alert names are the built-in catalog (internal/obsdash) plus every env's
// forge.AlertRule names; when an env does not render, a name that is not
// built in is left unjudged and a note says so.
//
// ── Gating ────────────────────────────────────────────────────────────────
//
// The four page rules are errors and the two link rules info. Every rule is
// new in this release, so its errors warn first (lint_rollout_table.go).

package lint

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/internal/runbookgen"
	"github.com/reliant-labs/forge/pkg/runbook"
)

// The runbooks lane's rules.
const (
	ruleRunbookInvalidPage    = "forge-runbook-invalid-page"
	ruleRunbookUnknownKey     = "forge-runbook-unknown-key"
	ruleRunbookUnknownBinding = "forge-runbook-unknown-binding"
	ruleRunbookUnknownName    = "forge-runbook-unknown-name"
	ruleRunbookDanglingLink   = "forge-runbook-dangling-link"
	ruleRunbookOrphan         = "forge-runbook-orphan"
)

// runbookRuleIDs are every rule the lane emits.
func runbookRuleIDs() []string {
	return []string{
		ruleRunbookInvalidPage, ruleRunbookUnknownKey, ruleRunbookUnknownBinding,
		ruleRunbookUnknownName, ruleRunbookDanglingLink, ruleRunbookOrphan,
	}
}

// ProjectSymbol is one row of `forge project shapes`: its kind ("rpc",
// "table", "workload", ...) and name ("TasksService.CreateTask", "orders").
type ProjectSymbol struct {
	Kind string
	Name string
}

// projectSymbols lists a project's symbols. The CLI package owns `forge
// project shapes` and installs it; nil (this package tested alone) leaves
// rpcs, tables and workloads unjudged.
var projectSymbols func(projectDir string) []ProjectSymbol

// SetProjectSymbols installs the project symbol index. Called once, from the
// CLI package.
func SetProjectSymbols(f func(projectDir string) []ProjectSymbol) { projectSymbols = f }

type commandRootKey struct{}

// forgeCommandRoot selects the forge subtree even when another CLI embeds it.
func forgeCommandRoot(cmd *cobra.Command) *cobra.Command {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Name() == "forge" {
			return c
		}
	}
	return cmd.Root()
}

// withCommandRoot carries the running command tree to the lanes, so the
// runbooks lane judges a page's forge commands against the binary that runs
// it.
func withCommandRoot(ctx context.Context, root *cobra.Command) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, commandRootKey{}, root)
}

func commandRootFrom(ctx context.Context) *cobra.Command {
	if ctx == nil {
		return nil
	}
	root, _ := ctx.Value(commandRootKey{}).(*cobra.Command)
	return root
}

type runbookRootKey struct{}

// RunRunbookLint runs the runbooks lane alone, as `forge lint --runbooks`
// would (`forge runbook lint`), over the pages of projectDir (the project
// the other runbook verbs read, so -C means the same to all of them). It
// takes no heavy slot: it reads files, and renders the envs only to learn
// their forge.AlertRule names when a page names an alert that is not built in.
func RunRunbookLint(cmd *cobra.Command, projectDir string, jsonOut bool) error {
	flags := lintFlags{runbooks: true, jsonOut: jsonOut}
	ctx := withCommandRoot(cmd.Context(), forgeCommandRoot(cmd))
	ctx = context.WithValue(ctx, runbookRootKey{}, projectDir)
	if jsonOut {
		return runLintJSON(ctx, flags, []string{"./..."})
	}
	return runLintStructured(ctx, flags, []string{"./..."})
}

// hasRunbooks reports whether the project has a runbook page to judge.
func hasRunbooks(projectDir string) bool {
	if dirExists(filepath.Join(projectDir, filepath.FromSlash(runbook.Dir))) {
		return true
	}
	_, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(runbook.LegacyFile)))
	return err == nil
}

// runbookSeams are the lane's inputs from outside the page files, a seam so
// tests need not build a command tree or render KCL.
type runbookSeams struct {
	symbols func(projectDir string) []ProjectSymbol
	root    *cobra.Command
	// customAlerts returns the forge.AlertRule names every env declares,
	// and the envs that did not render.
	customAlerts func(ctx context.Context, projectDir string, cfg *config.ProjectConfig) (map[string]bool, []string)
}

// collectRunbooksJSON is the lane. Error findings gate.
func collectRunbooksJSON(rc *lintRunCtx) ([]lintJSONFinding, bool, error) {
	dir := rc.cwd
	if rc.ctx != nil {
		if d, ok := rc.ctx.Value(runbookRootKey{}).(string); ok && d != "" {
			dir = d
		}
	}
	out, err := runbookFindings(rc.ctx, dir, rc.cfg, runbookSeams{
		symbols:      projectSymbols,
		root:         commandRootFrom(rc.ctx),
		customAlerts: renderCustomAlertNames,
	})
	if err != nil {
		return nil, false, err
	}
	return out, anyErrorFinding(out), nil
}

// runbookFindings judges every repo page and returns its findings, then the
// lane's notes.
func runbookFindings(ctx context.Context, projectDir string, cfg *config.ProjectConfig, seams runbookSeams) ([]lintJSONFinding, error) {
	pages, problems, err := runbook.LoadRepo(projectDir)
	if err != nil {
		return nil, fmt.Errorf("runbooks lint: %w", err)
	}
	if len(pages) == 0 && len(problems) == 0 {
		return []lintJSONFinding{ranNote("no runbook pages (" + runbook.Dir + "/, " + runbook.LegacyFile + ") — nothing to judge")}, nil
	}
	var out []lintJSONFinding
	for _, p := range problems {
		out = append(out, lintJSONFinding{
			File: p.Path, Severity: lintSevError, Rule: ruleRunbookInvalidPage,
			Message: "runbook page is not indexed, so no reader sees it: " + p.Message,
			FixHint: "fix the frontmatter (forge skill load observability/runbooks shows the format), then `forge runbook list` lists the page",
		})
	}
	k := newRunbookKnown(ctx, projectDir, cfg, pages, seams)
	judged, generated := 0, 0
	for _, p := range pages {
		if p.Generated {
			generated++
			continue
		}
		judged++
		content, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(p.Path)))
		if err != nil {
			return nil, fmt.Errorf("runbooks lint: %w", err)
		}
		src := runbookSource{path: p.Path, content: strings.ReplaceAll(string(content), "\r\n", "\n")}
		out = append(out, runbookKeyFindings(src)...)
		out = append(out, k.bindingFindings(p, src)...)
		out = append(out, k.bodyFindings(p, src)...)
	}
	out = append(out, runbookLinkFindings(pages)...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].File != out[j].File {
			return out[i].File < out[j].File
		}
		return out[i].Line < out[j].Line
	})
	note := fmt.Sprintf("%d runbook page(s) judged", judged)
	if generated > 0 {
		note += fmt.Sprintf("; %d generated page(s) (*%s) are forge's own and not judged", generated, runbook.GeneratedSuffix)
	}
	out = append(out, ranNote(note))
	if k.unjudgedAlerts > 0 {
		out = append(out, ranNote(fmt.Sprintf("%d alert name(s) that are not built in were not judged: env(s) %s did not render, so their forge.AlertRule names are unknown",
			k.unjudgedAlerts, strings.Join(k.unrendered, ", "))))
	}
	return out, nil
}

// runbookSource is one page file, CRLF-normalised, for line numbers.
type runbookSource struct {
	path, content string
}

// bodyOffset is the number of lines before the page's body in the file.
func (s runbookSource) bodyOffset(body string) int {
	if !strings.HasSuffix(s.content, body) {
		return 0
	}
	return strings.Count(s.content[:len(s.content)-len(body)], "\n")
}

// frontmatterLine is the first line of the file's frontmatter that matches
// re, or 1.
func (s runbookSource) frontmatterLine(re *regexp.Regexp) int {
	lines := strings.Split(s.content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return 1
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			break
		}
		if re.MatchString(lines[i]) {
			return i + 1
		}
	}
	return 1
}

// The page format's keys, for a typo's suggestion (pkg/runbook owns them).
var (
	runbookTopKeys   = []string{"name", "description", "kind", "binds", "links"}
	runbookBindsKeys = []string{"alerts", "services", "issues", "envs"}
)

// runbookKeyFindings reports the frontmatter keys the format does not have.
func runbookKeyFindings(src runbookSource) []lintJSONFinding {
	keys, err := runbook.UnknownKeys([]byte(src.content))
	if err != nil {
		return nil // an unparseable page is LoadRepo's problem, reported as invalid
	}
	var out []lintJSONFinding
	for _, key := range keys {
		vocab, bare := runbookTopKeys, key
		if b, ok := strings.CutPrefix(key, "binds."); ok {
			vocab, bare = runbookBindsKeys, b
		}
		fix := "the keys are " + strings.Join(runbookTopKeys, ", ") + ", and under binds " + strings.Join(runbookBindsKeys, ", ")
		if near := closestKey(bare, vocab); near != "" {
			fix = fmt.Sprintf("did you mean %q? ", near) + fix
		}
		out = append(out, lintJSONFinding{
			File: src.path, Line: src.frontmatterLine(regexp.MustCompile(`^\s*` + regexp.QuoteMeta(bare) + `\s*:`)),
			Severity: lintSevError, Rule: ruleRunbookUnknownKey,
			Message: fmt.Sprintf("frontmatter key %q is not part of the page format, so it is ignored and the page reads as if it were not there", key),
			FixHint: fix,
		})
	}
	return out
}

// closestKey is the format key a typo most likely meant: one it is the
// singular or plural of ("bind" for binds, "link" for links) before the
// nearest by edit distance.
func closestKey(key string, vocab []string) string {
	for _, v := range vocab {
		if v == key+"s" || key == v+"s" {
			return v
		}
	}
	return codegen.ClosestFrom(key, vocab)
}

// runbookKnown is what a page's names are judged against.
type runbookKnown struct {
	ctx        context.Context
	projectDir string
	cfg        *config.ProjectConfig
	seams      runbookSeams

	alerts        map[string]bool
	alertSuffixes []string // "<Service>TargetDown" defaults: any "<x>TargetDown"
	custom        map[string]bool
	customLoaded  bool
	unrendered    []string
	// unjudgedAlerts counts the alert names left unjudged because an env
	// did not render.
	unjudgedAlerts int

	services   map[string]bool // lowercased
	rpcs       map[string]map[string]bool
	bareRPCs   map[string]bool
	tables     map[string]bool // lowercased
	dashboards map[string]bool
	hasDashDir bool
}

func newRunbookKnown(ctx context.Context, projectDir string, cfg *config.ProjectConfig, pages []runbook.Page, seams runbookSeams) *runbookKnown {
	k := &runbookKnown{
		ctx: ctx, projectDir: projectDir, cfg: cfg, seams: seams,
		alerts: map[string]bool{}, services: map[string]bool{}, rpcs: map[string]map[string]bool{},
		bareRPCs: map[string]bool{}, tables: map[string]bool{}, dashboards: map[string]bool{},
	}
	for name := range runbookgen.AlertIDsByName() {
		if suffix, ok := strings.CutPrefix(name, "<Service>"); ok {
			k.alertSuffixes = append(k.alertSuffixes, suffix)
			continue
		}
		k.alerts[name] = true
	}
	addService := func(s string) {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			k.services[s] = true
		}
	}
	if cfg != nil {
		addService(cfg.Name)
		for _, fe := range cfg.Frontends {
			addService(fe.Name)
			addService(naming.FrontendServiceName(cfg.Name, fe.Name))
		}
	}
	// Pages are evidence too: a generated page binds what forge derived
	// (frontends' service.names, telemetry alert names), and a services/ or
	// dependencies/ page is named for the thing it covers.
	for _, p := range pages {
		if p.Generated {
			for _, a := range p.Binds.Alerts {
				k.alerts[a] = true
			}
			for _, s := range p.Binds.Services {
				addService(s)
			}
		}
		if dir, base, ok := strings.Cut(p.Name, "/"); ok && (dir == "services" || dir == "dependencies") && !strings.Contains(base, "/") {
			addService(strings.TrimSuffix(base, "-frontend"))
		}
	}
	if seams.symbols != nil {
		for _, s := range seams.symbols(projectDir) {
			switch s.Kind {
			case "rpc":
				svc, rpc, ok := strings.Cut(s.Name, ".")
				if !ok {
					k.bareRPCs[s.Name] = true
					continue
				}
				if k.rpcs[svc] == nil {
					k.rpcs[svc] = map[string]bool{}
				}
				k.rpcs[svc][rpc] = true
				k.bareRPCs[rpc] = true
				addService(svc)
				addService(naming.ServicePackage(svc))
			case "table":
				k.tables[strings.ToLower(s.Name)] = true
			case "workload", "root":
				addService(s.Name)
			}
		}
	}
	k.loadDashboards()
	return k
}

// loadDashboards records every dashboard file, by path, file name, stem and
// its title and uid.
func (k *runbookKnown) loadDashboards() {
	dir := filepath.Join(k.projectDir, filepath.FromSlash(obsdash.DashboardsDir))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	k.hasDashDir = true
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		stem := strings.TrimSuffix(e.Name(), ".json")
		for _, n := range []string{obsdash.DashboardsDir + "/" + e.Name(), e.Name(), stem, strings.TrimSuffix(stem, "_gen")} {
			k.dashboards[n] = true
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var doc struct {
			Title string `json:"title"`
			UID   string `json:"uid"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			k.dashboards[doc.Title] = true
			k.dashboards[doc.UID] = true
		}
	}
}

// alertKnown reports whether name is an alert the project has; judged is
// false when it is not built in and an env did not render, so it cannot be
// told apart from a forge.AlertRule.
func (k *runbookKnown) alertKnown(name string) (known, judged bool) {
	if k.alerts[name] {
		return true, true
	}
	for _, s := range k.alertSuffixes {
		if len(name) > len(s) && strings.HasSuffix(name, s) {
			return true, true
		}
	}
	if !k.customLoaded {
		k.customLoaded = true
		if k.seams.customAlerts == nil {
			k.unrendered = []string{"(not rendered)"}
		} else {
			k.custom, k.unrendered = k.seams.customAlerts(k.ctx, k.projectDir, k.cfg)
		}
	}
	if k.custom[name] {
		return true, true
	}
	if len(k.unrendered) > 0 {
		k.unjudgedAlerts++
		return false, false
	}
	return false, true
}

// serviceKnown reports whether name is a service, frontend, workload or
// dependency of the project, and whether there is anything to judge against.
func (k *runbookKnown) serviceKnown(name string) (known, judged bool) {
	if len(k.services) == 0 {
		return false, false
	}
	n := strings.ToLower(name)
	if k.services[n] {
		return true, true
	}
	// A fully qualified proto service (tasks.v1.TasksService).
	if i := strings.LastIndex(n, "."); i >= 0 && k.services[n[i+1:]] {
		return true, true
	}
	return false, true
}

func (k *runbookKnown) knownAlertNames() []string {
	out := make([]string, 0, len(k.alerts)+len(k.custom))
	for a := range k.alerts {
		out = append(out, a)
	}
	for a := range k.custom {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

func (k *runbookKnown) knownServiceNames() []string {
	out := make([]string, 0, len(k.services))
	for s := range k.services {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// bindingFindings reports binds.alerts and binds.services values that name
// nothing the project has.
func (k *runbookKnown) bindingFindings(p runbook.Page, src runbookSource) []lintJSONFinding {
	var out []lintJSONFinding
	add := func(key, value, what, fix string, vocab []string) {
		if near := codegen.ClosestFrom(value, vocab); near != "" {
			fix = fmt.Sprintf("did you mean %q? ", near) + fix
		}
		out = append(out, lintJSONFinding{
			File: src.path, Line: src.frontmatterLine(regexp.MustCompile(regexp.QuoteMeta(value))),
			Severity: lintSevError, Rule: ruleRunbookUnknownBinding,
			Message: fmt.Sprintf("binds.%s names %q, which is %s, so the page never matches", key, value, what),
			FixHint: fix,
		})
	}
	for _, a := range p.Binds.Alerts {
		if known, judged := k.alertKnown(a); judged && !known {
			add("alerts", a, "neither a built-in alert (its ID or rule name) nor a forge.AlertRule any env declares",
				"bind the alert's ID or rule name: deploy/observability/alert-defaults_gen.json lists the built-ins, `forge env shape <env>` an env's rules", k.knownAlertNames())
		}
	}
	for _, s := range p.Binds.Services {
		if known, judged := k.serviceKnown(s); judged && !known {
			add("services", s, "no service, frontend, workload or dependency of this project",
				"bind the service.name its telemetry reports, or a frontend's name: `forge project shapes --kind rpc,workload` lists them", k.knownServiceNames())
		}
	}
	return out
}

// codeSpan is one inline code span of a page body, or one command line of a
// shell code block (cliOnly).
type codeSpan struct {
	text          string
	line          int
	before, after string // the word right before and after the span
	afterNext     string // the word after that
	cliOnly       bool
}

var (
	reInlineCode = regexp.MustCompile("(`+)([^`\n]+?)(`+)")
	reTrailWord  = regexp.MustCompile(`([A-Za-z]+)\s*$`)
	reLeadWords  = regexp.MustCompile(`^\s*([A-Za-z]+)(?:\s+([A-Za-z]+))?`)
	// shellFences are the fenced-block info strings read as shell.
	shellFences = []string{"", "sh", "bash", "shell", "console", "zsh", "terminal"}
)

// bodySpans lists the body's code spans with their file line numbers: inline
// spans outside fenced blocks, and the forge command lines of shell blocks.
func bodySpans(body string, lineOffset int) []codeSpan {
	var out []codeSpan
	fence, shell := "", false
	for i, line := range strings.Split(body, "\n") {
		n := lineOffset + i + 1
		trimmed := strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
				continue
			}
			if shell {
				cmd := strings.TrimSpace(strings.TrimPrefix(trimmed, "$ "))
				out = append(out, codeSpan{text: cmd, line: n, cliOnly: true})
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			fence = strings.Repeat(marker[:1], len(trimmed)-len(strings.TrimLeft(trimmed, marker[:1])))
			info := strings.ToLower(strings.TrimSpace(strings.TrimLeft(trimmed, marker[:1])))
			if f := strings.Fields(info); len(f) > 0 {
				info = f[0]
			}
			shell = slices.Contains(shellFences, info)
			continue
		}
		for _, m := range reInlineCode.FindAllStringSubmatchIndex(line, -1) {
			if line[m[2]:m[3]] != line[m[6]:m[7]] {
				continue // unbalanced backtick runs: not a span we can read
			}
			s := codeSpan{text: strings.TrimSpace(line[m[4]:m[5]]), line: n}
			if w := reTrailWord.FindStringSubmatch(line[:m[0]]); w != nil {
				s.before = strings.ToLower(w[1])
			}
			if w := reLeadWords.FindStringSubmatch(line[m[1]:]); w != nil {
				s.after, s.afterNext = strings.ToLower(w[1]), strings.ToLower(w[2])
			}
			out = append(out, s)
		}
	}
	return out
}

// runbookNouns are the words that say what kind of thing a code span next to
// them names.
var runbookNouns = map[string]string{
	"alert": "alert", "alerts": "alert",
	"service": "service", "services": "service",
	"table": "table", "tables": "table",
	"dashboard": "dashboard", "dashboards": "dashboard",
	"rpc": "rpc", "rpcs": "rpc", "procedure": "rpc",
}

// runbookCompoundNouns follow a noun to make it name something else: "the
// `severity` alert label", "the `deployer` service account".
var runbookCompoundNouns = []string{
	"label", "labels", "field", "fields", "key", "keys", "column", "columns", "param", "params",
	"parameter", "parameters", "annotation", "annotations", "flag", "flags", "option", "options",
	"account", "accounts", "type", "types", "port", "ports", "url", "urls", "file", "files",
	"mesh", "rule", "rules", "id", "ids", "level", "levels", "policy", "policies",
}

var (
	reProcedure     = regexp.MustCompile(`^/?(?:[a-z_][a-z0-9_]*\.)+([A-Z]\w*)/([A-Z]\w*)$`)
	reServiceMethod = regexp.MustCompile(`^([A-Z]\w*Service)\.([A-Z]\w*)$`)
	reSpanIdent     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.\-/]*$`)
	reCLIWord       = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	reRPCName       = regexp.MustCompile(`^(?:[A-Z]\w*\.)?[A-Z]\w*$`)
)

// bodyFindings reports the body's code spans that name nothing the project
// has.
func (k *runbookKnown) bodyFindings(p runbook.Page, src runbookSource) []lintJSONFinding {
	var out []lintJSONFinding
	for _, s := range bodySpans(p.Body, src.bodyOffset(p.Body)) {
		msg, fix := k.judgeSpan(s)
		if msg == "" {
			continue
		}
		out = append(out, lintJSONFinding{
			File: src.path, Line: s.line, Severity: lintSevError, Rule: ruleRunbookUnknownName,
			Message: msg, FixHint: fix,
		})
	}
	return out
}

// judgeSpan returns what is wrong with a span, or "" when it names something
// the project has or its kind is not certain.
func (k *runbookKnown) judgeSpan(s codeSpan) (msg, fix string) {
	if msg, fix := k.judgeCommand(s.text); msg != "" || s.cliOnly {
		return msg, fix
	}
	if msg, fix := k.judgeRPCPath(s.text); msg != "" {
		return msg, fix
	}
	if rel, ok := strings.CutPrefix(s.text, obsdash.DashboardsDir+"/"); ok && strings.HasSuffix(rel, ".json") && reSpanIdent.MatchString(s.text) && !strings.Contains(rel, "/") {
		if k.hasDashDir && !k.dashboards[s.text] {
			return fmt.Sprintf("%#q names a dashboard file that does not exist", s.text),
				"name a file under " + obsdash.DashboardsDir + "/ (forge generate writes the *_gen.json ones)"
		}
		return "", ""
	}
	if !reSpanIdent.MatchString(s.text) {
		return "", ""
	}
	if slices.Contains(runbookCompoundNouns, s.after) {
		return "", "" // "the `severity` alert label": names the label
	}
	kind := ""
	if n, ok := runbookNouns[s.before]; ok {
		kind = n
	} else if n, ok := runbookNouns[s.after]; ok && !slices.Contains(runbookCompoundNouns, s.afterNext) {
		kind = n
	}
	// A noun alone is weak evidence that a name is this project's: "the
	// `kubernetes` service", "the `openbao_ha_locks` table", "alert
	// `reliant-flux-source-token-minted`" are other systems'. So a span the
	// noun types is reported only when it is a near miss of a name the
	// project has: a typo, or a rename the page did not follow.
	var (
		known bool
		vocab []string
		what  string
	)
	switch kind {
	case "alert":
		var judged bool
		if known, judged = k.alertKnown(s.text); !judged {
			return "", ""
		}
		vocab, what = k.knownAlertNames(), "an alert"
		fix = "deploy/observability/alert-defaults_gen.json lists the built-in alerts, `forge env shape <env>` an env's rules"
	case "service":
		known, _ = k.serviceKnown(s.text)
		vocab, what = k.knownServiceNames(), "a service"
		fix = "`forge project shapes --kind rpc,workload` lists the services and workloads"
		s.text = strings.ToLower(s.text)
	case "table":
		name := strings.ToLower(s.text)
		if i := strings.LastIndex(name, "."); i >= 0 {
			name = name[i+1:]
		}
		known, vocab, what = k.tables[name], mapKeys(k.tables), "a table"
		fix = "`forge project shapes --kind table` lists the tables db/migrations creates"
		s.text = name
	case "dashboard":
		known = k.dashboards[s.text] || k.dashboards[s.text+".json"]
		vocab, what = mapKeys(k.dashboards), "a dashboard"
		fix = "the files under " + obsdash.DashboardsDir + "/ are the dashboards"
	case "rpc":
		if !reRPCName.MatchString(s.text) {
			return "", "" // rpc names are UpperCamelCase: "JSON-RPC `result`" is not one
		}
		known, vocab, what = k.bareRPCs[s.text] || k.rpcSpanKnown(s.text), mapKeys(k.bareRPCs), "an rpc"
		fix = "`forge project shapes --kind rpc` lists every rpc"
	default:
		return "", ""
	}
	if known {
		return "", ""
	}
	near := codegen.ClosestFrom(s.text, vocab)
	if near == "" || near == s.text || separatorStyle(near) != separatorStyle(s.text) {
		return "", "" // a name in another naming scheme (static-sites, static_site) is another system's
	}
	return fmt.Sprintf("%#q is named as %s, but the project has none called that; it has %q", s.text, what, near),
		fmt.Sprintf("did you mean %q? ", near) + fix
}

// separatorStyle is which of '-' and '_' a name separates its words with.
func separatorStyle(name string) [2]bool {
	return [2]bool{strings.Contains(name, "-"), strings.Contains(name, "_")}
}

// mapKeys are m's keys, sorted.
func mapKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// rpcSpanKnown reports whether s names a declared rpc as Service.Method.
func (k *runbookKnown) rpcSpanKnown(s string) bool {
	svc, rpc, ok := strings.Cut(s, ".")
	return ok && k.rpcs[svc][rpc]
}

// judgeRPCPath judges `TasksService.Frob` and `/tasks.v1.TasksService/Frob`:
// an rpc of a service the project declares that the service does not
// declare. A service the project does not declare may be another project's,
// so it is left alone.
func (k *runbookKnown) judgeRPCPath(s string) (msg, fix string) {
	var svc, method string
	if m := reProcedure.FindStringSubmatch(s); m != nil {
		svc, method = m[1], m[2]
	} else if m := reServiceMethod.FindStringSubmatch(s); m != nil {
		svc, method = m[1], m[2]
	} else {
		return "", ""
	}
	rpcs, ok := k.rpcs[svc]
	if !ok || rpcs[method] {
		return "", ""
	}
	fix = fmt.Sprintf("`forge project shapes --service %s` lists its rpcs", svc)
	names := make([]string, 0, len(rpcs))
	for r := range rpcs {
		names = append(names, r)
	}
	if near := codegen.ClosestFrom(method, names); near != "" {
		fix = fmt.Sprintf("did you mean %s.%s? ", svc, near) + fix
	}
	return fmt.Sprintf("%#q names rpc %s, which %s does not declare", s, method, svc), fix
}

// judgeCommand judges a forge command line against the running command
// tree: it walks the words that name commands, and at the first that names
// none asks that command, through its own argument validator, whether the
// word is an unknown command (what cobra answers "unknown command" to) or an
// argument.
func (k *runbookKnown) judgeCommand(s string) (msg, fix string) {
	root := k.seams.root
	words := commandWords(s)
	if len(words) > 1 && words[0] == "reliant" {
		words = words[1:]
	}
	if root == nil || len(words) < 2 || words[0] != "forge" {
		return "", ""
	}
	cmd, path := root, []string{"forge"}
	for i, w := range words[1:] {
		if strings.HasPrefix(w, "-") || !reCLIWord.MatchString(w) {
			return "", ""
		}
		if c := childCommand(cmd, w); c != nil {
			cmd, path = c, append(path, w)
			continue
		}
		if !cmd.HasSubCommands() || (cmd == root && slices.Contains([]string{"help", "completion"}, w)) {
			return "", ""
		}
		if cmd.Runnable() {
			var args []string
			for _, a := range words[1+i:] {
				if !strings.HasPrefix(a, "-") {
					args = append(args, a)
				}
			}
			if err := cmd.ValidateArgs(args); err == nil || !strings.Contains(err.Error(), "unknown command") {
				return "", "" // an argument
			}
		}
		names := make([]string, 0, len(cmd.Commands()))
		for _, c := range cmd.Commands() {
			if !c.Hidden {
				names = append(names, c.Name())
			}
		}
		fix = fmt.Sprintf("`%s --help` lists its commands", strings.Join(path, " "))
		if near := codegen.ClosestFrom(w, names); near != "" {
			fix = fmt.Sprintf("did you mean `%s %s`? ", strings.Join(path, " "), near) + fix
		}
		return fmt.Sprintf("%#q names a forge command that does not exist: %#q has no command %q", s, strings.Join(path, " "), w), fix
	}
	return "", ""
}

// commandWords are the words of a command line up to its first shell
// operator (a pipe, &&, ;, a redirect).
func commandWords(s string) []string {
	var out []string
	for _, w := range strings.Fields(s) {
		if strings.ContainsAny(w[:1], "|&;<>#") {
			break
		}
		out = append(out, w)
	}
	return out
}

// childCommand is cmd's subcommand called w, by name or alias.
func childCommand(cmd *cobra.Command, w string) *cobra.Command {
	for _, c := range cmd.Commands() {
		if c.Name() == w || c.HasAlias(w) {
			return c
		}
	}
	return nil
}

// runbookLinkFindings lists links to pages no file has and pages nothing
// selects or links to. Both are info: a link to a missing page marks one
// worth writing (or a hosted page this lane cannot see), and an orphan can
// still be found in the index. Generated pages are forge's and not reported.
func runbookLinkFindings(pages []runbook.Page) []lintJSONFinding {
	names := map[string]bool{}
	inbound := map[string]bool{}
	for _, p := range pages {
		names[p.Name] = true
		for _, l := range p.AllLinks() {
			if l != p.Name {
				inbound[l] = true
			}
		}
	}
	var out []lintJSONFinding
	for _, p := range pages {
		if p.Generated {
			continue
		}
		for _, l := range p.AllLinks() {
			if !names[l] {
				out = append(out, lintJSONFinding{
					File: p.Path, Severity: lintSevInfo, Rule: ruleRunbookDanglingLink,
					Message: fmt.Sprintf("page %s links to [[%s]], which no repo page has", p.Name, l),
					FixHint: fmt.Sprintf("write %s, or correct the link (`forge runbook list` names every page)", runbook.PathForName(l)),
				})
			}
		}
		if !p.Binds.Bound() && !inbound[p.Name] {
			fix := "bind it (binds.alerts, binds.services or binds.issues) so it resolves when that fires, or link to it from a page that is bound"
			if p.Legacy {
				fix = "`forge runbook adopt` splits it into bound pages"
			}
			out = append(out, lintJSONFinding{
				File: p.Path, Severity: lintSevInfo, Rule: ruleRunbookOrphan,
				Message: fmt.Sprintf("page %s binds nothing and no page links to it, so only the index leads to it", p.Name),
				FixHint: fix,
			})
		}
	}
	return out
}

// renderCustomAlertNames renders every env under the deploy tree (through
// the run's KCL memo) and collects its forge.AlertRule names. An env that
// does not render is returned, so its rules are known to be unknown.
func renderCustomAlertNames(ctx context.Context, projectDir string, cfg *config.ProjectConfig) (map[string]bool, []string) {
	names := map[string]bool{}
	kclDir := filepath.Join(projectDir, deployKCLDirFor(cfg))
	entries, err := os.ReadDir(kclDir)
	if err != nil {
		return names, nil
	}
	var failed []string
	for _, e := range entries {
		envDir := filepath.Join(kclDir, e.Name())
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(envDir, "main.k")); err != nil {
			continue
		}
		raw, err := lintKCLRun(ctx, projectDir, envDir, []string{"env=" + strconv.Quote(e.Name())})
		if err != nil {
			failed = append(failed, e.Name())
			continue
		}
		rules, err := renderedAlertRuleNames(raw)
		if err != nil {
			failed = append(failed, e.Name())
			continue
		}
		for _, r := range rules {
			names[r] = true
		}
	}
	return names, failed
}

// renderedAlertRuleNames reads output.observability.alerts.rules[].alert out
// of a render's JSON.
func renderedAlertRuleNames(raw []byte) ([]string, error) {
	var doc struct {
		Output struct {
			Observability *struct {
				Alerts *struct {
					Rules []struct {
						Alert string `json:"alert"`
					} `json:"rules"`
				} `json:"alerts"`
			} `json:"observability"`
		} `json:"output"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	var out []string
	if o := doc.Output.Observability; o != nil && o.Alerts != nil {
		for _, r := range o.Alerts.Rules {
			out = append(out, r.Alert)
		}
	}
	return out, nil
}
