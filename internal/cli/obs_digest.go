package cli

// `forge obs digest [env]` — how did the env do since yesterday, as one
// report an agent reads before it works and a scheduled workflow files.
//
// It composes reads other verbs already make: status's sections (services,
// issues, alerts, workloads, telemetry, the release in force and the last
// changes; obs_status.go) and, on a control plane, the release check of the
// promotion in force (obs_check.go, without --wait). Nothing is judged twice:
// the digest sorts what those reads found into three answers and exits with
// the code `forge obs check` uses for the same answer:
//
//	0  healthy            everything was read and nothing new is wrong
//	1  regressed          an issue first seen or regressed in the range, an
//	                      alert firing, a workload that needs a look, or the
//	                      release in force failed its check
//	2  not_enough_signal  a section could not be read, or no telemetry
//	                      arrived in the range: "nothing wrong" is unproven
//
// regressed wins over not_enough_signal: what was read and found wrong is
// reported whatever else could not be read.
//
// --format md renders the document as markdown (HEALTH.md, a GitHub issue
// body); --format json is --json. --workflow prints the Reliant workflow that
// files the digest on a schedule (obs_renders/obs-digest.yaml).

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

const schemaObsDigest = "forge.obs.digest/v1"

// The digest's answers.
const (
	digestHealthy         = "healthy"
	digestRegressed       = "regressed"
	digestNotEnoughSignal = "not_enough_signal"
)

// digestCheck names the release check's section in unread / not_evaluated.
const digestCheck = "check"

// obsDigestWorkflow is the Reliant workflow `--workflow` prints.
//
//go:embed obs_renders/obs-digest.yaml
var obsDigestWorkflow string

var obsDigestSchema = obsout.Schema{Name: schemaObsDigest, Fields: digestFields()}

// digestFields are the digest's own fields, and the sections it carries from
// status and issues under the same nested names.
func digestFields() []string {
	fs := []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services",
		"scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"health", "reasons",
		"check", "check.verdict", "check.reason", "check.reason_code", "check.release", "check.promotion_id", "check.failing",
		"issues_truncated", "unread", "not_evaluated", "warnings", "suggested",
	}
	for _, f := range obsStatusSchema.Fields {
		top, rest, _ := strings.Cut(f, ".")
		if rest != "" {
			rest = "." + rest
		}
		switch top {
		case "services", "workloads", "telemetry", "current_release", "changes":
			fs = append(fs, f)
		case "alerts":
			fs = append(fs, "firing_alerts"+rest)
		}
	}
	fs = append(fs, "firing_alerts.why.*")
	for _, f := range obsIssuesSchema.Fields {
		if top, rest, _ := strings.Cut(f, "."); top == "issues" {
			if rest != "" {
				rest = "." + rest
			}
			fs = append(fs, "new_issues"+rest, "regressed_issues"+rest, "open_issues"+rest)
		}
	}
	return fs
}

// obsDigestCheck is the verdict on the release in force.
type obsDigestCheck struct {
	Verdict     string `json:"verdict"`
	Reason      string `json:"reason,omitempty"`
	ReasonCode  string `json:"reason_code,omitempty"`
	Release     string `json:"release,omitempty"`
	PromotionID string `json:"promotion_id,omitempty"`
	// Failing are the messages of the findings that failed it.
	Failing []string `json:"failing,omitempty"`
}

// obsDigestDoc is the document. As in status, a section that was read is
// present (an empty list when there is nothing in it) and one that was not is
// absent and named in unread.
type obsDigestDoc struct {
	obsout.Head
	Scope obsout.Scope `json:"scope"`
	// Health is healthy, regressed or not_enough_signal; Reasons say why.
	Health         string            `json:"health"`
	Reasons        []string          `json:"reasons,omitempty"`
	CurrentRelease *obsStatusRelease `json:"current_release,omitempty"`
	Check          *obsDigestCheck   `json:"check,omitempty"`
	// NewIssues were first seen in the range, RegressedIssues regressed in
	// it. OpenIssues are still new or regressed, and fired in the range, but
	// opened before it: untriaged, not news.
	NewIssues       []obsIssueRowDoc             `json:"new_issues,omitzero"`
	RegressedIssues []obsIssueRowDoc             `json:"regressed_issues,omitzero"`
	OpenIssues      []obsIssueRowDoc             `json:"open_issues,omitzero"`
	IssuesTruncated bool                         `json:"issues_truncated,omitempty"`
	FiringAlerts    []obsbackend.Alert           `json:"firing_alerts,omitzero"`
	Workloads       []obsbackend.Workload        `json:"workloads,omitzero"`
	Services        []obsbackend.ServiceOverview `json:"services,omitzero"`
	Telemetry       *obsStatusTelemetry          `json:"telemetry,omitempty"`
	Changes         []obsbackend.Change          `json:"changes,omitzero"`
	Unread          []string                     `json:"unread,omitempty"`
	NotEvaluated    []string                     `json:"not_evaluated,omitempty"`
	Warnings        []string                     `json:"warnings,omitempty"`
	Suggested       []string                     `json:"suggested,omitempty"`
}

type obsDigestOpts struct {
	status   obsStatusOpts
	format   string
	workflow bool
}

func newObsDigestCmd() *cobra.Command { return newObsDigestCmdWith(defaultObsDeps) }

// newObsDigestCmdWith is newObsDigestCmd reading the world through deps: the
// CLI passes defaultObsDeps, the hosted MCP tools their own (mcp_hosted.go).
func newObsDigestCmdWith(deps obsDepsFunc) *cobra.Command {
	var o obsDigestOpts
	cmd := &cobra.Command{
		Use:   "digest [env]",
		Short: "How did the env do? New and regressed issues, alerts, the release check, as markdown or JSON",
		Long: `A report of [env] (default dev) over --since (default 24h), for an agent to read
before it works and for a scheduled job to file:

  health            healthy, regressed or not_enough_signal, and why
  current_release   the promotion in force, and (hosted) its release check
  new_issues        issues first seen in the range
  regressed_issues  issues that regressed in the range
  open_issues       issues still new or regressed that fired in the range but
                    opened before it
  firing_alerts     alerts firing now (hosted)
  workloads         workloads suspended or needing a look (hosted)
  services          requests, error rate and latency per service
  telemetry         when the newest log and span arrived

It reads what ` + "`" + Name() + ` obs status` + "`" + ` reads, plus ` + "`" + Name() + ` obs check` + "`" + ` of the release in
force (hosted envs, without --wait), and prints markdown by default:

  ` + Name() + ` obs digest prod > HEALTH.md
  ` + Name() + ` obs digest prod --since 7d --format md
  ` + Name() + ` obs digest prod --json

Exit status, as ` + "`" + Name() + ` obs check` + "`" + `:
  0  healthy: everything was read, and nothing is new or wrong
  1  regressed: an issue first seen or regressed in the range, an alert
     firing, a workload needing a look, or the release in force failed its
     check (also a wrong request: a bad flag)
  2  not_enough_signal: a section could not be read, or no telemetry arrived
     in the range, so "nothing wrong" is unproven
A regression is reported whatever else could not be read.

--workflow prints a Reliant workflow that runs the digest on a schedule, keeps
one GitHub issue per env holding the markdown, and opens one GitHub issue per
new or regressed obs issue (once: it finds its own by the issue id in the
title). Its input publish: pr keeps the report as a file instead
(health_path, default ops/HEALTH.md), on the branch forge-obs/health-<env>
with one pull request open from it; the default branch is never pushed:

  ` + Name() + ` obs digest --workflow > .reliant/workflows/obs-digest.yaml

` + obsDigestSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d := deps(cmd)
			if o.workflow {
				_, err := io.WriteString(d.Stdout, obsDigestWorkflow)
				return err
			}
			return runObsDigest(cmd.Context(), d, obsEnvArg(args, 0), o)
		},
	}
	f := cmd.Flags()
	o.status.out.Register(f, 25)
	f.StringVar(&o.format, "format", "md", "md | json (json is --json)")
	f.StringVar(&o.status.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	obsDurationVar(f, &o.status.since, "since", 24*time.Hour, "how far back to read (ignored with --from)")
	f.StringVar(&o.status.from, "from", "", "range start, RFC 3339")
	f.StringVar(&o.status.to, "to", "", "range end, RFC 3339 (default now)")
	f.StringArrayVar(&o.status.services, "service", nil, "only this service.name (repeatable)")
	f.BoolVar(&o.workflow, "workflow", false, "print the Reliant workflow that files the digest on a schedule, and read nothing")
	o.status.inst.register(f)
	return cmd
}

func runObsDigest(ctx context.Context, d obsDeps, env string, o obsDigestOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	switch o.format {
	case "md":
	case "json":
		o.status.out.JSON = true
	default:
		return obsFail(d, o.status.out.JSON, schemaObsDigest, obsbackend.Wrong("--format %q is not a format; use md or json", o.format))
	}
	fields, err := o.status.out.Parsed(obsDigestSchema)
	if err != nil {
		return obsFail(d, o.status.out.JSON, schemaObsDigest, err)
	}
	st, c, err := readObsStatus(ctx, d, env, o.status)
	if err != nil {
		return obsFail(d, o.status.out.JSON, schemaObsDigest, err)
	}
	doc := digestFromStatus(st)
	readDigestCheck(ctx, d, env, o.status.backend, st, &doc)
	verdict := judgeDigest(env, &doc)
	doc.Suggested = c.inst.carrySuggested(digestSuggestions(env, doc))
	doc.Stamp(schemaObsDigest, verdict)
	if done, err := o.status.out.Emit(d.Stdout, obsDigestSchema, doc, fields); done || err != nil {
		if err != nil {
			return err
		}
		return verdict
	}
	writeDigestMarkdown(d.Stdout, d.Now(), doc)
	return verdict
}

// digestFromStatus sorts status's sections into the digest's: issues by when
// they opened, alerts to the firing ones.
func digestFromStatus(st obsStatusDoc) obsDigestDoc {
	doc := obsDigestDoc{
		Scope: st.Scope, CurrentRelease: st.CurrentRelease, IssuesTruncated: st.IssuesTruncated,
		Workloads: st.Workloads, Services: st.Services, Telemetry: st.Telemetry, Changes: st.Changes,
		Unread: st.Unread, NotEvaluated: st.NotEvaluated, Warnings: st.Warnings,
	}
	if st.Issues != nil {
		from := st.Scope.From
		doc.NewIssues, doc.RegressedIssues, doc.OpenIssues = []obsIssueRowDoc{}, []obsIssueRowDoc{}, []obsIssueRowDoc{}
		for _, is := range st.Issues {
			switch {
			case is.Status == obsbackend.IssueRegressed && (is.RegressedAt.IsZero() || !is.RegressedAt.Before(from)):
				doc.RegressedIssues = append(doc.RegressedIssues, is)
			case is.Status != obsbackend.IssueRegressed && (is.FirstSeen.IsZero() || !is.FirstSeen.Before(from)):
				doc.NewIssues = append(doc.NewIssues, is)
			default:
				doc.OpenIssues = append(doc.OpenIssues, is)
			}
		}
	}
	if st.Alerts != nil {
		doc.FiringAlerts = []obsbackend.Alert{}
		for _, a := range st.Alerts {
			if a.State == obsbackend.AlertFiring {
				doc.FiringAlerts = append(doc.FiringAlerts, a)
			}
		}
	}
	return doc
}

// obsDigestCheckTimeout is the --timeout of the digest's check. It does not
// wait, so the value bounds only what the check would wait on.
const obsDigestCheckTimeout = 15 * time.Second

// readDigestCheck judges the release in force as `forge obs check <env>`
// would without --wait. A check that cannot judge (no promotion, a backend
// that cannot) is not evaluated, and says why in warnings: the digest
// reports, and an unjudged release is not a hole in what it read.
func readDigestCheck(ctx context.Context, d obsDeps, env, backend string, st obsStatusDoc, doc *obsDigestDoc) {
	if st.Scope.Backend != obsbackend.BackendCloud {
		doc.NotEvaluated = append(doc.NotEvaluated, digestCheck)
		return
	}
	o := obsCheckOpts{backend: backend, timeout: obsDigestCheckTimeout}
	// The digest reports the release in force's health; whether the env
	// serves it is `forge env status`'s, and the deploy's check's.
	d.Serving = nil
	if r := st.CurrentRelease; r != nil && r.PromotionID != "" {
		o.promotion = r.PromotionID
	}
	cd, err := obsCheck(ctx, d, env, o)
	if cd.Verdict == "" {
		doc.NotEvaluated = append(doc.NotEvaluated, digestCheck)
		if err != nil {
			doc.Warnings = append(doc.Warnings, fmt.Sprintf("%s: %v", digestCheck, err))
		}
		return
	}
	c := &obsDigestCheck{Verdict: cd.Verdict, Reason: cd.Reason, ReasonCode: cd.ReasonCode}
	if s := cd.Subject; s != nil {
		c.Release, c.PromotionID = s.Release, s.PromotionID
	}
	for _, f := range cd.Findings {
		if f.Policy == releasehealth.PolicyFail {
			c.Failing = append(c.Failing, f.Message)
		}
	}
	doc.Check = c
}

// judgeDigest sets doc's health and reasons, and returns the error the
// process exits with: nil when healthy.
func judgeDigest(env string, doc *obsDigestDoc) error {
	var wrong, unsure []string
	plural := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	if n := len(doc.NewIssues); n > 0 {
		wrong = append(wrong, plural(n, "new issue"))
	}
	if n := len(doc.RegressedIssues); n > 0 {
		wrong = append(wrong, plural(n, "regressed issue"))
	}
	if n := len(doc.FiringAlerts); n > 0 {
		wrong = append(wrong, plural(n, "firing alert"))
	}
	if _, unhealthy := statusWorkloadCounts(doc.Workloads); unhealthy > 0 {
		wrong = append(wrong, plural(unhealthy, "workload")+" needing a look")
	}
	if c := doc.Check; c != nil && c.Verdict == string(releasehealth.Fail) {
		what := "the release in force"
		if c.Release != "" {
			what = "release " + c.Release
		}
		wrong = append(wrong, what+" failed its check")
	}
	for _, s := range doc.Unread {
		unsure = append(unsure, s+" could not be read")
	}
	if t := doc.Telemetry; t != nil && t.Lookback != "" && t.LastLogAt.IsZero() && t.LastSpanAt.IsZero() {
		unsure = append(unsure, "no telemetry arrived in the last "+t.Lookback)
	}
	switch {
	case len(wrong) > 0:
		doc.Health, doc.Reasons = digestRegressed, slices.Concat(wrong, unsure)
		return exitCodeError{code: exitWrong, verdict: true, msg: fmt.Sprintf("%s regressed: %s", env, strings.Join(wrong, ", "))}
	case len(unsure) > 0:
		doc.Health, doc.Reasons = digestNotEnoughSignal, unsure
		return exitCodeError{code: exitUndetermined, verdict: true, msg: fmt.Sprintf("%s: not enough signal: %s", env, strings.Join(unsure, ", "))}
	}
	doc.Health = digestHealthy
	return nil
}

// digestSuggestions are the next commands: the first new and regressed
// issues, the failed check, and status when something could not be read.
func digestSuggestions(env string, doc obsDigestDoc) []string {
	var cmds []string
	for i, is := range slices.Concat(doc.NewIssues, doc.RegressedIssues) {
		if i == 3 {
			break
		}
		cmds = append(cmds, obsout.Command("forge", "obs", "issue", is.ID, env))
	}
	if c := doc.Check; c != nil {
		switch {
		case c.Verdict == string(releasehealth.Fail) && c.PromotionID != "":
			cmds = append(cmds, obsout.Command("forge", "obs", "check", env, "--promotion", c.PromotionID))
		case c.ReasonCode == releasehealth.ReasonWindowOpen:
			cmds = append(cmds, obsout.Command("forge", "obs", "check", env, "--wait"))
		}
	}
	if len(doc.FiringAlerts) > 0 || len(doc.Workloads) > 0 {
		cmds = append(cmds, obsout.Command("forge", "obs", "workloads", env))
	}
	if len(doc.Unread) > 0 {
		cmds = append(cmds, obsout.Command("forge", "obs", "status", env))
	}
	return obsout.Suggest(cmds...)
}

// ── markdown ────────────────────────────────────────────────────────────

// writeDigestMarkdown renders doc as a markdown report. Times are absolute
// UTC, never "ago", so the report reads the same whenever it is opened.
func writeDigestMarkdown(w io.Writer, now time.Time, doc obsDigestDoc) {
	ts := func(t time.Time) string {
		if t.IsZero() {
			return "-"
		}
		return t.UTC().Format("2006-01-02 15:04")
	}
	fmt.Fprintf(w, "# Health: %s\n\n", doc.Scope.Env)
	fmt.Fprintf(w, "_%s to %s UTC, %s backend. Generated %s UTC by `%s`._\n\n",
		ts(doc.Scope.From), ts(doc.Scope.To), doc.Scope.Backend, ts(now), obsout.Command("forge", "obs", "digest", doc.Scope.Env))
	switch doc.Health {
	case digestHealthy:
		fmt.Fprintln(w, "**Healthy**: nothing new is wrong.")
	case digestRegressed:
		fmt.Fprintf(w, "**Regressed**: %s.\n", strings.Join(doc.Reasons, "; "))
	default:
		fmt.Fprintf(w, "**Not enough signal**: %s.\n", strings.Join(doc.Reasons, "; "))
	}

	writeDigestRelease(w, doc, ts)

	writeDigestIssues(w, "New issues", "first seen in the range", doc.NewIssues, ts)
	writeDigestIssues(w, "Regressed issues", "regressed in the range", doc.RegressedIssues, ts)
	writeDigestIssues(w, "Still open", "untriaged, fired in the range, opened before it", doc.OpenIssues, ts)
	if doc.IssuesTruncated {
		fmt.Fprintf(w, "\nMore issues than --limit: `%s` lists them all.\n", obsout.Command("forge", "obs", "issues", doc.Scope.Env))
	}

	if len(doc.FiringAlerts) > 0 {
		fmt.Fprint(w, "\n## Firing alerts\n\n")
		for _, a := range doc.FiringAlerts {
			line := "- **" + digestText(a.Rule) + "**"
			if a.Summary != "" {
				line += ": " + digestText(a.Summary)
			}
			if !a.FiringAt.IsZero() {
				line += " (since " + ts(a.FiringAt) + " UTC)"
			}
			fmt.Fprintln(w, line)
		}
	}

	if len(doc.Workloads) > 0 {
		fmt.Fprint(w, "\n## Workloads\n\n| Workload | Health | Restarts | Why |\n|---|---|---|---|\n")
		for _, wl := range doc.Workloads {
			fmt.Fprintf(w, "| %s | %s | %d | %s |\n", digestCell(wl.Workload), digestCell(wl.Health), wl.Restarts, digestCell(firstNonEmptyString(wl.Reason, wl.Detail)))
		}
	}

	if len(doc.Services) > 0 {
		fmt.Fprint(w, "\n## Services\n\n| Service | Requests | Error rate | p95 | Error logs |\n|---|---:|---:|---:|---:|\n")
		for _, s := range doc.Services {
			fmt.Fprintf(w, "| %s | %d | %.2f%% | %.0f ms | %d |\n", digestCell(s.Service), s.Requests, s.ErrorRate*100, s.P95Ms, s.ErrorLogs)
		}
	}

	if t := doc.Telemetry; t != nil && t.Lookback != "" {
		fmt.Fprint(w, "\n## Telemetry\n\n")
		if t.LastLogAt.IsZero() && t.LastSpanAt.IsZero() {
			fmt.Fprintf(w, "Nothing received in the last %s.\n", t.Lookback)
		} else {
			fmt.Fprintf(w, "Newest log %s UTC, newest span %s UTC.\n", ts(t.LastLogAt), ts(t.LastSpanAt))
		}
	}

	if len(doc.Unread) > 0 || len(doc.NotEvaluated) > 0 || len(doc.Warnings) > 0 {
		fmt.Fprint(w, "\n## Not read\n\n")
		if len(doc.Unread) > 0 {
			fmt.Fprintf(w, "- Could not be read: %s\n", strings.Join(doc.Unread, ", "))
		}
		if len(doc.NotEvaluated) > 0 {
			fmt.Fprintf(w, "- Not evaluated on this backend: %s\n", strings.Join(doc.NotEvaluated, ", "))
		}
		for _, warn := range doc.Warnings {
			fmt.Fprintf(w, "- %s\n", digestText(warn))
		}
	}

	if len(doc.Suggested) > 0 {
		fmt.Fprint(w, "\n## Next\n\n")
		for _, c := range doc.Suggested {
			fmt.Fprintf(w, "- `%s`\n", c)
		}
	}
}

// writeDigestRelease is the release in force and its check, when either is
// known.
func writeDigestRelease(w io.Writer, doc obsDigestDoc, ts func(time.Time) string) {
	r, c := doc.CurrentRelease, doc.Check
	if r == nil && c == nil {
		return
	}
	fmt.Fprint(w, "\n## Release\n\n")
	if r != nil {
		line := "In force: `" + r.Version + "`, promoted " + ts(r.PromotedAt) + " UTC"
		if r.Actor != "" {
			line += " by " + r.Actor
		}
		if r.Unsettled {
			line += " (rollout not reported finished)"
		}
		fmt.Fprintln(w, line+".")
	}
	if c == nil {
		return
	}
	line := "Release check: **" + c.Verdict + "**"
	switch {
	case len(c.Failing) > 0:
		line += ": " + digestText(strings.Join(c.Failing, "; "))
	case c.Reason != "":
		line += ": " + digestText(c.Reason)
	}
	if r != nil {
		fmt.Fprintln(w)
	}
	fmt.Fprintln(w, line+".")
}

func writeDigestIssues(w io.Writer, title, what string, issues []obsIssueRowDoc, ts func(time.Time) string) {
	if len(issues) == 0 {
		return
	}
	fmt.Fprintf(w, "\n## %s\n\n_%s_\n\n| Issue | Service | Events | First seen | First release | Title |\n|---|---|---:|---|---|---|\n", title, what)
	for _, is := range issues {
		fmt.Fprintf(w, "| `%s` | %s | %d | %s | %s | %s |\n", is.ID, digestCell(is.Service), is.Events, ts(is.FirstSeen), digestCell(is.FirstVersion), digestCell(is.Title))
	}
}

// digestText is s on one line, with what could start markup neutralised: a
// title or an error message is data, and must not render as a link, an HTML
// tag or a code span. The rest stays as written, so the raw report reads as
// plainly as the rendered one.
func digestText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("`", "'", "<", "&lt;", "[", `\[`, "]", `\]`).Replace(s)
}

// digestCell is digestText safe inside a table cell.
func digestCell(s string) string {
	if s == "" {
		return "-"
	}
	return strings.ReplaceAll(digestText(s), "|", `\|`)
}
