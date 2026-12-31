package lint

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/config"
)

// runbookTestRoot is a forge command tree small enough to read: env (a group
// of runnable commands), obs traces, runbook lint, and lint (runnable, with
// a subcommand).
func runbookTestRoot() *cobra.Command {
	run := func(*cobra.Command, []string) error { return nil }
	root := &cobra.Command{Use: "forge"}
	env := &cobra.Command{Use: "env"}
	env.AddCommand(&cobra.Command{Use: "status", RunE: run}, &cobra.Command{Use: "deploy", RunE: run})
	obs := &cobra.Command{Use: "obs"}
	obs.AddCommand(&cobra.Command{Use: "traces", RunE: run})
	rb := &cobra.Command{Use: "runbook"}
	rb.AddCommand(&cobra.Command{Use: "lint", RunE: run})
	lint := &cobra.Command{Use: "lint", RunE: run}
	lint.AddCommand(&cobra.Command{Use: "fix", RunE: run})
	root.AddCommand(env, obs, rb, lint)
	return root
}

func runbookTestSeams(custom map[string]bool, unrendered []string) runbookSeams {
	return runbookSeams{
		symbols: func(string) []ProjectSymbol {
			return []ProjectSymbol{
				{Kind: "rpc", Name: "TasksService.CreateTask"},
				{Kind: "rpc", Name: "TasksService.ListTasks"},
				{Kind: "table", Name: "orders"},
				{Kind: "workload", Name: "api"},
			}
		},
		root: runbookTestRoot(),
		customAlerts: func(context.Context, string, *config.ProjectConfig) (map[string]bool, []string) {
			return custom, unrendered
		},
	}
}

const runbookCheckoutPage = `---
name: alerts/checkout
description: Checkout is slow or failing.
kind: alert
binds:
  alerts: [error-rate, CheckoutSlow, CheckoutSlw]
  services: [api, tasks, ghost]
links: [services/api]
---

# Checkout

1. ` + "`forge env status prod`" + ` first, then ` + "`forge env statuz prod`" + `.
2. ` + "`TasksService.CreateTask`" + ` and ` + "`TasksService.CreateTsk`" + `; ` + "`BillingService.Charge`" + ` is another team's.
3. The ` + "`orders`" + ` table, and the ` + "`ordrs`" + ` table.
4. The ` + "`severity`" + ` alert label, alert ` + "`CheckoutSlowe`" + `, the ` + "`CheckoutSlow`" + ` alert.
5. The ` + "`taks`" + ` service, the ` + "`tasks`" + ` service, the ` + "`deployer`" + ` service account, the ` + "`kubernetes`" + ` service, JSON-RPC ` + "`result`" + ` rpc.
6. ` + "`deploy/observability/dashboards/service_gen.json`" + ` and ` + "`deploy/observability/dashboards/gone.json`" + `.
7. See [[services/api]] and [[playbooks/missing]].
8. ` + "`forge lint ./...`" + `, ` + "`forge lint fix`" + `, ` + "`reliant forge runbok lint`" + `, ` + "`forge.Observability`" + `.

` + "```bash" + `
$ forge obs trcs prod
forge env deploy prod
` + "```" + `

` + "```go" + `
forge frobnicate() // not a shell block
` + "```" + `
`

// runbookTestProject writes a project with one page of every finding, a
// typo'd and orphaned team page, a page that cannot be indexed, a generated
// page full of wrong names (never judged) and the legacy docs/runbook.md.
func runbookTestProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"docs/runbooks/alerts/checkout.md":                 runbookCheckoutPage,
		"docs/runbooks/notes.md":                           "---\nname: notes\ndescription: Loose notes.\nbind:\n  alerts: [error-rate]\n---\n\nThe `apii` service, the `ghost` service.\n",
		"docs/runbooks/broken.md":                          "---\nname: broken\ndescription: x\nauthor: me\n---\n",
		"docs/runbooks/services/api_gen.md":                "---\nname: services/api\ndescription: The api service.\nkind: service\nbinds:\n  services: [api, shop-web]\n---\n\n`forge nosuch verb` and the `nope` table and [[nowhere]].\n",
		"docs/runbook.md":                                  "# Runbook — shop\n\nRun `forge env status prod`.\n",
		"deploy/observability/dashboards/service_gen.json": `{"title": "Service overview", "uid": "svc"}`,
	})
	return root
}

func runbookFindingKeys(fs []lintJSONFinding) []string {
	var out []string
	for _, f := range fs {
		if f.Rule != ruleRanNote {
			out = append(out, f.Severity+" "+f.Rule+" "+f.File+":"+strconv.Itoa(f.Line))
		}
	}
	return out
}

func TestRunbookFindings(t *testing.T) {
	root := runbookTestProject(t)
	cfg := &config.ProjectConfig{Name: "shop"}
	fs, err := runbookFindings(context.Background(), root, cfg, runbookTestSeams(map[string]bool{"CheckoutSlow": true}, nil))
	if err != nil {
		t.Fatal(err)
	}
	const page = "docs/runbooks/alerts/checkout.md"
	want := []string{
		"error forge-runbook-unknown-binding " + page + ":6", // CheckoutSlw
		"error forge-runbook-unknown-binding " + page + ":7", // ghost
		"error forge-runbook-unknown-name " + page + ":13",   // forge env statuz
		"error forge-runbook-unknown-name " + page + ":14",   // TasksService.CreateTsk
		"error forge-runbook-unknown-name " + page + ":15",   // ordrs
		"error forge-runbook-unknown-name " + page + ":16",   // alert CheckoutSlowe
		"error forge-runbook-unknown-name " + page + ":17",   // taks service
		"error forge-runbook-unknown-name " + page + ":18",   // gone.json
		"info forge-runbook-dangling-link " + page + ":0",    // playbooks/missing
		"error forge-runbook-unknown-name " + page + ":20",   // reliant forge runbok
		"error forge-runbook-unknown-name " + page + ":23",   // forge obs trcs
		"error forge-runbook-invalid-page docs/runbooks/broken.md:0",
		"error forge-runbook-unknown-key docs/runbooks/notes.md:4",
		"error forge-runbook-unknown-name docs/runbooks/notes.md:8",
		"info forge-runbook-orphan docs/runbooks/notes.md:0",
		"info forge-runbook-orphan docs/runbook.md:0",
	}
	got := runbookFindingKeys(fs)
	slices.Sort(got)
	slices.Sort(want)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("findings:\n%s\nwant:\n%s\n\nall:\n%+v", strings.Join(got, "\n"), strings.Join(want, "\n"), fs)
	}
	byLine := map[int]lintJSONFinding{}
	for _, f := range fs {
		if f.File == page {
			byLine[f.Line] = f
		}
	}
	for line, wantMsg := range map[int]string{
		6:  `binds.alerts names "CheckoutSlw"`,
		13: "`forge env` has no command \"statuz\"",
		14: "which TasksService does not declare",
		20: "`forge` has no command \"runbok\"",
		23: "`forge obs` has no command \"trcs\"",
	} {
		if !strings.Contains(byLine[line].Message, wantMsg) {
			t.Errorf("line %d: message %q, want it to contain %q", line, byLine[line].Message, wantMsg)
		}
	}
	for line, wantFix := range map[int]string{
		6:  `did you mean "CheckoutSlow"?`,
		13: "did you mean `forge env status`?",
		14: "did you mean TasksService.CreateTask?",
	} {
		if !strings.Contains(byLine[line].FixHint, wantFix) {
			t.Errorf("line %d: fix %q, want it to contain %q", line, byLine[line].FixHint, wantFix)
		}
	}
	for _, f := range fs {
		if f.File == "docs/runbooks/notes.md" && f.Rule == ruleRunbookUnknownKey && !strings.Contains(f.FixHint, `did you mean "binds"?`) {
			t.Errorf("unknown key fix = %q, want a suggestion of binds", f.FixHint)
		}
	}
}

// An env that did not render hides its forge.AlertRule names, so an alert
// name that is not built in is left unjudged, and a note says why.
func TestRunbookFindingsUnrenderedEnvLeavesCustomAlertsUnjudged(t *testing.T) {
	root := runbookTestProject(t)
	fs, err := runbookFindings(context.Background(), root, &config.ProjectConfig{Name: "shop"}, runbookTestSeams(nil, []string{"prod"}))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if strings.Contains(f.Message, "CheckoutSlw") || strings.Contains(f.Message, "CheckoutSlowe") {
			t.Errorf("an alert name was judged with an env unrendered: %+v", f)
		}
	}
	var note string
	for _, f := range fs {
		if f.Rule == ruleRanNote && strings.Contains(f.Message, "alert name") {
			note = f.Message
		}
	}
	if !strings.Contains(note, "prod did not render") {
		t.Errorf("no note naming the unrendered env; findings: %+v", fs)
	}
}

// Without a project symbol index or a command tree (this package alone), the
// lane judges what it still can and flags none of what it cannot know.
func TestRunbookFindingsWithoutIntrospection(t *testing.T) {
	root := runbookTestProject(t)
	fs, err := runbookFindings(context.Background(), root, &config.ProjectConfig{Name: "shop"}, runbookSeams{})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		for _, never := range []string{"statuz", "CreateTsk", "ordrs", "trcs"} {
			if strings.Contains(f.Message, never) {
				t.Errorf("judged %s with no introspection: %+v", never, f)
			}
		}
	}
}

func TestRunbookFindingsNoPages(t *testing.T) {
	fs, err := runbookFindings(context.Background(), t.TempDir(), nil, runbookSeams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(fs) != 1 || fs[0].Rule != ruleRanNote || anyErrorFinding(fs) {
		t.Errorf("findings = %+v, want one note", fs)
	}
}

func TestBodySpans(t *testing.T) {
	body := "Run `forge x` now.\n\n````md\n`not a span`\n````\n\n~~~sh\n$ forge y\n~~~\nthe `orders` table column, alert `a` and ``b``\n"
	spans := bodySpans(body, 10)
	var got []string
	for _, s := range spans {
		got = append(got, strconv.Itoa(s.line)+" "+s.text+" ["+s.before+"|"+s.after+"|"+s.afterNext+"] "+strconv.FormatBool(s.cliOnly))
	}
	want := []string{
		"11 forge x [run|now|] false",
		"18 forge y [||] true",
		"20 orders [the|table|column] false",
		"20 a [alert|and|] false",
		"20 b [and||] false",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("spans:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestRenderedAlertRuleNames(t *testing.T) {
	got, err := renderedAlertRuleNames([]byte(`{"output":{"observability":{"alerts":{"rules":[{"alert":"OrdersBacklog"},{"alert":"CheckoutSlow"}]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "OrdersBacklog,CheckoutSlow" {
		t.Errorf("rules = %v", got)
	}
	if got, err := renderedAlertRuleNames([]byte(`{"output":{}}`)); err != nil || len(got) != 0 {
		t.Errorf("no observability: %v, %v", got, err)
	}
}

// The lane runs in the full forge lint pipeline only where there are pages.
func TestRunbooksLaneRunsOnlyWithPages(t *testing.T) {
	var step *linterStep
	for _, s := range lintPipeline() {
		if s.name == "runbooks lint" {
			step = &s
		}
	}
	if step == nil {
		t.Fatal("no runbooks lint step in the pipeline")
	}
	if ok, _ := step.shouldRun(&lintRunCtx{cwd: t.TempDir()}); ok {
		t.Error("runs in a project with no runbook pages")
	}
	if ok, _ := step.shouldRun(&lintRunCtx{cwd: runbookTestProject(t)}); !ok {
		t.Error("does not run in a project with pages")
	}
}
