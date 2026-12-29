package cli

// `forge obs status [env]` — what is wrong right now? (DESIGN §8.1)
//
// One document over seven independent reads: the per-service overview, the new
// and regressed issues, the active alerts, the workloads that are suspended or
// need a look (hosted), whether telemetry is arriving (and, hosted, whether the
// control plane's telemetry token reached the cluster), and the release in
// force with the last few changes. The reads run
// concurrently and each degrades on its own: a section that cannot be read is
// left out, named in `unread`, and explained in `warnings`. Readable evidence
// survives a partial read. A section the backend does not have (alerts locally)
// is named in `not_evaluated`.
//
// EXIT CODES: 0 for a complete read, whatever it says (status reports, it does
// not judge: `forge obs check` is the gate); 1 for a wrong request (a bad flag);
// 2 for a partial read or when the env's telemetry cannot be reached at all.

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

const schemaObsStatus = "forge.obs.status/v1"

var obsStatusSchema = obsout.Schema{
	Name: schemaObsStatus,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"query_mode",
		"services", "services.service", "services.requests", "services.rate_per_second", "services.errors", "services.error_rate",
		"services.p50_ms", "services.p95_ms", "services.p99_ms", "services.error_logs",
		"issues", "issues.id", "issues.platform", "issues.service", "issues.title", "issues.culprit", "issues.exception_type",
		"issues.status", "issues.first_seen", "issues.last_seen", "issues.first_version", "issues.last_version",
		"issues.events", "issues.affected", "issues.affected_unit", "issues.latest_trace_id", "issues.resolved_at", "issues.resolved_version",
		"issues.regressed_at", "issues.ignored_until", "issues_truncated",
		"alerts", "alerts.rule", "alerts.state", "alerts.fingerprint", "alerts.labels.*", "alerts.summary",
		"alerts.active_at", "alerts.firing_at", "alerts.value",
		"workloads", "workloads.workload", "workloads.namespace", "workloads.kind", "workloads.health", "workloads.cause",
		"workloads.reason", "workloads.detail", "workloads.since", "workloads.ready", "workloads.desired", "workloads.restarts",
		"workloads.last_exit_reason", "workloads.last_exit_at", "workloads.release", "workloads_total", "workloads_truncated",
		"telemetry", "telemetry.last_log_at", "telemetry.last_span_at", "telemetry.lookback",
		"telemetry.deliveries_enabled", "telemetry.deliveries", "telemetry.deliveries.cluster", "telemetry.deliveries.namespace",
		"telemetry.deliveries.name", "telemetry.deliveries.state", "telemetry.deliveries.expires_at",
		"telemetry.deliveries.last_verified_at", "telemetry.deliveries.last_error", "telemetry.deliveries.consecutive_failures",
		"current_release", "current_release.version", "current_release.promotion_id", "current_release.promoted_at",
		"current_release.direction", "current_release.actor", "current_release.via", "current_release.unsettled",
		"current_release.models", "current_release.models.name", "current_release.models.repository", "current_release.models.digest",
		"current_release.models.modelcar_repository", "current_release.models.modelcar_digest",
		"changes", "changes.kind", "changes.at", "changes.summary", "changes.version", "changes.promotion_id",
		"changes.direction", "changes.verb", "changes.target", "changes.actor", "changes.via",
		"unread", "not_evaluated", "warnings", "suggested",
	},
}

// Status sections, as `unread` and `not_evaluated` name them.
const (
	statusOverview   = "services"
	statusIssues     = "issues"
	statusAlerts     = "alerts"
	statusWorkloads  = "workloads"
	statusTelemetry  = "telemetry"
	statusDeliveries = "telemetry.deliveries"
	statusChanges    = "changes"
)

const (
	// statusFreshnessLookback is how far back the newest log and span are
	// looked for, at least: a quiet hour is not "telemetry stopped".
	statusFreshnessLookback = 24 * time.Hour
	// statusFreshnessProbe is the first, cheap window the newest log and span
	// are looked for in. Telemetry that is arriving answers from it; only a
	// signal with nothing that recent pays for the whole lookback. Asking a
	// hosted backend for "the newest span of the last 24h" outright sorted a
	// day of spans and timed out (HTTP 504) on prod, which made every status
	// partial.
	statusFreshnessProbe = 15 * time.Minute
	// statusChangesLookback bounds the change feed; the release in force is
	// found whatever its age.
	statusChangesLookback = 7 * 24 * time.Hour
	// statusChangesLimit is how many changes the document carries.
	statusChangesLimit = 5
	// statusWorkloadsMaxRange is the longest range the workload read takes
	// (ListWorkloads refuses more); a longer --since reads its last 7 days.
	statusWorkloadsMaxRange = 7 * 24 * time.Hour
)

// obsStatusTelemetry says whether telemetry is arriving.
type obsStatusTelemetry struct {
	// LastLogAt and LastSpanAt are the newest record of each signal within
	// Lookback; absent when there was none.
	LastLogAt  time.Time `json:"last_log_at,omitzero"`
	LastSpanAt time.Time `json:"last_span_at,omitzero"`
	Lookback   string    `json:"lookback"`
	// DeliveriesEnabled and Deliveries are the control plane's telemetry
	// token deliveries: the env's declared forge.ControlPlaneSecrets on
	// connected clusters. A hosted env's own token is not one of them.
	DeliveriesEnabled *bool                          `json:"deliveries_enabled,omitempty"`
	Deliveries        []obsbackend.TelemetryDelivery `json:"deliveries,omitzero"`
}

// obsStatusRelease is the release in force.
type obsStatusRelease struct {
	Version     string    `json:"version"`
	PromotionID string    `json:"promotion_id,omitempty"`
	PromotedAt  time.Time `json:"promoted_at"`
	Direction   string    `json:"direction,omitempty"`
	Actor       string    `json:"actor,omitempty"`
	Via         string    `json:"via,omitempty"`
	// Unsettled says the rollout had not been reported finished.
	Unsettled bool `json:"unsettled,omitempty"`
	// Models are the models the release records (forge.Model), by digest.
	// Absent when it records none, or its ledger could not be read.
	Models []release.ModelRecord `json:"models,omitempty"`
}

// obsStatusDoc is the document. A section that was read is present, as an
// empty list when there is nothing in it; a section that was not is absent.
type obsStatusDoc struct {
	obsout.Head
	Scope           obsout.Scope                 `json:"scope"`
	QueryMode       string                       `json:"query_mode"`
	Services        []obsbackend.ServiceOverview `json:"services,omitzero"`
	Issues          []obsIssueRowDoc             `json:"issues,omitzero"`
	IssuesTruncated bool                         `json:"issues_truncated,omitempty"`
	Alerts          []obsbackend.Alert           `json:"alerts,omitzero"`
	// Workloads are the env's workloads that are suspended or need a look
	// (obsbackend.Workload.Unhealthy), worst first. WorkloadsTotal counts
	// returned rows before filtering; it is not an environment total if
	// WorkloadsTruncated is true.
	Workloads          []obsbackend.Workload `json:"workloads,omitzero"`
	WorkloadsTotal     int                   `json:"workloads_total,omitempty"`
	WorkloadsTruncated bool                  `json:"workloads_truncated,omitempty"`
	Telemetry          *obsStatusTelemetry   `json:"telemetry,omitempty"`
	CurrentRelease     *obsStatusRelease     `json:"current_release,omitempty"`
	Changes            []obsbackend.Change   `json:"changes,omitzero"`
	Unread             []string              `json:"unread,omitempty"`
	NotEvaluated       []string              `json:"not_evaluated,omitempty"`
	Warnings           []string              `json:"warnings,omitempty"`
	Suggested          []string              `json:"suggested,omitempty"`
}

type obsStatusOpts struct {
	out      obsout.Flags
	backend  string
	since    time.Duration
	from, to string
	services []string
	inst     obsInstanceFlags
}

func newObsStatusCmd() *cobra.Command { return newObsStatusCmdWith(defaultObsDeps) }

// newObsStatusCmdWith is newObsStatusCmd reading the world through deps: the
// CLI passes defaultObsDeps, the hosted MCP tools their own (mcp_hosted.go).
func newObsStatusCmdWith(deps obsDepsFunc) *cobra.Command {
	var o obsStatusOpts
	cmd := &cobra.Command{
		Use:   "status [env]",
		Short: "What is wrong right now? Services, open issues, alerts, telemetry and the release in force",
		Long: `One look at [env] (default dev) over --since (default 1h):

  services         requests, error rate and latency per service, busiest first
  issues           the new and regressed issues (locally: every error group)
  alerts           the alerts firing or pending (hosted envs)
  workloads        the workloads suspended or needing a look, and how many
                   there are (hosted envs): a suspended env serves no traffic
  telemetry        when the newest log and span arrived; hosted, whether the
                   control plane's telemetry token reached the cluster
  current_release  the promotion in force, and the last few changes

Each section is read on its own: one the backend cannot answer is listed in
` + "`unread`" + ` with the reason in ` + "`warnings`" + `, and the rest are still shown. The exit
status is 2 when any section is unread, with the readable evidence preserved.
A complete read exits 0; this is not a health verdict (use
` + "`" + Name() + ` obs check` + "`" + ` to gate a release).

  ` + Name() + ` obs status prod
  ` + Name() + ` obs status dev --since 15m --service api
  ` + Name() + ` obs status prod --json --fields services,issues.id,issues.title

` + obsStatusSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsStatus(cmd.Context(), deps(cmd), obsEnvArg(args, 0), o)
		},
	}
	f := cmd.Flags()
	o.out.Register(f, 10)
	f.StringVar(&o.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	obsDurationVar(f, &o.since, "since", time.Hour, "how far back to read (ignored with --from)")
	f.StringVar(&o.from, "from", "", "range start, RFC 3339")
	f.StringVar(&o.to, "to", "", "range end, RFC 3339 (default now)")
	f.StringArrayVar(&o.services, "service", nil, "only this service.name (repeatable)")
	o.inst.register(f)
	return cmd
}

// statusSection is one read of the document: it fills its own fields of doc
// and returns why it could not.
type statusSection struct {
	name string
	read func(ctx context.Context, doc *obsStatusDoc) error
}

func runObsStatus(ctx context.Context, d obsDeps, env string, o obsStatusOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsStatusSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsStatus, err)
	}
	doc, c, err := readObsStatus(ctx, d, env, o)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsStatus, err)
	}
	doc.Suggested = c.inst.carrySuggested(statusSuggestions(env, doc))
	var partial error
	if len(doc.Unread) > 0 || len(doc.Warnings) > 0 {
		partial = obsbackend.Undetermined("status for %s is partial: some evidence could not be read (see unread and warnings)", env)
	}
	doc.Stamp(schemaObsStatus, partial)
	if done, err := o.out.Emit(d.Stdout, obsStatusSchema, doc, fields); done || err != nil {
		if err != nil {
			return err
		}
		return partial
	}
	writeStatusText(d.Stdout, d.Now(), doc)
	printConsoleLink(d.Stdout, doc.Scope.Backend, obsConsole().Home(env))
	for _, w := range doc.Warnings {
		fmt.Fprintf(d.Stderr, "warning: %s\n", w)
	}
	return partial
}

// readObsStatus reads every section of env's status concurrently: the
// document unstamped and with no suggestions, and the flags state open
// resolved (the dev instance suggestions carry), or the error that nothing
// about env could be read. `forge obs digest` composes its report from the
// same reads (obs_digest.go).
func readObsStatus(ctx context.Context, d obsDeps, env string, o obsStatusOpts) (obsStatusDoc, *obsCommon, error) {
	rng, err := resolveRange(d.Now(), o.since, o.from, o.to)
	if err != nil {
		return obsStatusDoc{}, nil, err
	}
	c := &obsCommon{backend: o.backend, inst: o.inst}
	b, _, err := c.open(ctx, d, env, "status")
	if err != nil {
		return obsStatusDoc{}, nil, err
	}
	info := b.Info()
	narrow := obsbackend.Narrow{Range: rng, Services: o.services}
	doc := obsStatusDoc{Scope: obsScope(info, narrow), QueryMode: QueryModeStructured}

	sections, notEvaluated := statusSections(b, env, d.project(), narrow, o.out.Limit)
	doc.NotEvaluated = notEvaluated
	errs := make([]error, len(sections))
	parts := make([]obsStatusDoc, len(sections))
	var wg sync.WaitGroup
	for i, s := range sections {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = s.read(ctx, &parts[i])
		}()
	}
	wg.Wait()

	var first error
	read := 0
	for i, s := range sections {
		mergeStatusPart(&doc, parts[i])
		if errs[i] != nil {
			if first == nil {
				first = errs[i]
			}
			doc.Unread = append(doc.Unread, s.name)
			doc.Warnings = append(doc.Warnings, fmt.Sprintf("%s: %v", s.name, errs[i]))
			continue
		}
		read++
	}
	statusReleaseModels(ctx, d, env, &doc)
	if read == 0 {
		return obsStatusDoc{}, nil, obsbackend.Undetermined("nothing about %s could be read", env).Cause(first).With(obsbackend.SuggestedOf(first)...)
	}
	return doc, c, nil
}

// statusSections are the reads b can answer, and the sections it cannot.
func statusSections(b obsbackend.Backend, env, project string, n obsbackend.Narrow, issueLimit int) ([]statusSection, []string) {
	var secs []statusSection
	var notEvaluated []string
	if r, ok := b.(obsbackend.OverviewReader); ok {
		secs = append(secs, statusSection{statusOverview, func(ctx context.Context, doc *obsStatusDoc) error {
			res, err := r.Overview(ctx, obsbackend.OverviewRequest{Narrow: n})
			if err != nil {
				return err
			}
			doc.Services = append([]obsbackend.ServiceOverview{}, res.Services...)
			return nil
		}})
	} else {
		notEvaluated = append(notEvaluated, statusOverview)
	}
	if r, ok := b.(obsbackend.IssueReader); ok {
		secs = append(secs, statusSection{statusIssues, func(ctx context.Context, doc *obsStatusDoc) error {
			res, err := r.ListIssues(ctx, obsbackend.ListIssuesRequest{
				Narrow: n, Statuses: []string{obsbackend.IssueNew, obsbackend.IssueRegressed},
				Sort: obsquery.IssueSortLast, Limit: issueLimit,
			})
			if err != nil {
				return err
			}
			doc.Issues = []obsIssueRowDoc{}
			for _, is := range res.Issues {
				doc.Issues = append(doc.Issues, issueRowDoc(is))
			}
			doc.IssuesTruncated = res.Truncated || res.NextPageToken != ""
			return nil
		}})
	} else {
		notEvaluated = append(notEvaluated, statusIssues)
	}
	// Alerts and telemetry deliveries are the env's, not an instance's: an
	// instance-scoped status leaves them out (not_evaluated) rather than
	// presenting another stack's alert as evidence about this one.
	narrowed := b.Info().Instances.Narrows()
	if r, ok := b.(obsbackend.AlertReader); ok && !narrowed {
		secs = append(secs, statusSection{statusAlerts, func(ctx context.Context, doc *obsStatusDoc) error {
			alerts, err := r.Alerts(ctx)
			if err != nil {
				return err
			}
			doc.Alerts = append([]obsbackend.Alert{}, alerts...)
			return nil
		}})
	} else {
		notEvaluated = append(notEvaluated, statusAlerts)
	}
	if r, ok := b.(obsbackend.WorkloadReader); ok && !narrowed {
		secs = append(secs, statusSection{statusWorkloads, func(ctx context.Context, doc *obsStatusDoc) error {
			wn := n
			if wn.Range.To.Sub(wn.Range.From) > statusWorkloadsMaxRange {
				wn.Range.From = wn.Range.To.Add(-statusWorkloadsMaxRange)
			}
			res, err := r.Workloads(ctx, wn)
			if err != nil {
				return err
			}
			doc.Workloads, doc.WorkloadsTotal = []obsbackend.Workload{}, len(res.Workloads)
			doc.WorkloadsTruncated = res.Truncated
			for _, w := range res.Workloads {
				if w.Unhealthy() || w.Health == obsbackend.WorkloadSuspended {
					doc.Workloads = append(doc.Workloads, w)
				}
			}
			return nil
		}})
	} else {
		notEvaluated = append(notEvaluated, statusWorkloads)
	}
	secs = append(secs, statusSection{statusTelemetry, func(ctx context.Context, doc *obsStatusDoc) error {
		t, warnings, err := statusFreshness(ctx, b, n)
		if err != nil {
			return err
		}
		doc.Telemetry, doc.Warnings = t, warnings
		return nil
	}})
	if _, ok := b.(obsbackend.DeliveryReader); ok && narrowed {
		notEvaluated = append(notEvaluated, statusDeliveries)
	}
	if r, ok := b.(obsbackend.DeliveryReader); ok && !narrowed {
		secs = append(secs, statusSection{statusDeliveries, func(ctx context.Context, doc *obsStatusDoc) error {
			res, err := r.TelemetryDeliveries(ctx)
			if err != nil {
				return err
			}
			enabled := res.Enabled
			doc.Telemetry = &obsStatusTelemetry{DeliveriesEnabled: &enabled, Deliveries: append([]obsbackend.TelemetryDelivery{}, res.Deliveries...)}
			return nil
		}})
	}
	if r, ok := b.(obsbackend.ChangesReader); ok {
		secs = append(secs, statusSection{statusChanges, func(ctx context.Context, doc *obsStatusDoc) error {
			res, err := r.Changes(ctx, obsbackend.ChangesRequest{
				Env: env, Range: obsbackend.Range{From: n.Range.To.Add(-statusChangesLookback), To: n.Range.To},
				Limit: statusChangesLimit, Project: project,
			})
			if err != nil {
				return err
			}
			doc.Changes = append([]obsbackend.Change{}, res.Changes...)
			if c := res.Current; c != nil {
				doc.CurrentRelease = &obsStatusRelease{
					Version: c.Version, PromotionID: c.PromotionID, PromotedAt: c.At, Direction: c.Direction,
					Actor: c.Actor, Via: c.Via, Unsettled: res.CurrentUnsettled,
				}
			}
			for _, w := range res.Warnings {
				doc.Warnings = append(doc.Warnings, statusChanges+": "+w)
			}
			return nil
		}})
	} else {
		notEvaluated = append(notEvaluated, statusChanges)
	}
	return secs, notEvaluated
}

// statusFreshness finds the newest log and span within the lookback (at
// least statusFreshnessLookback, and never shorter than the range). Either
// signal alone answers, and the other's failure is a warning; the section
// fails only when both reads do.
func statusFreshness(ctx context.Context, b obsbackend.Backend, n obsbackend.Narrow) (*obsStatusTelemetry, []string, error) {
	look := max(statusFreshnessLookback, n.Range.To.Sub(n.Range.From))
	fn := obsbackend.Narrow{Range: obsbackend.Range{From: n.Range.To.Add(-look), To: n.Range.To}, Services: n.Services}
	t := &obsStatusTelemetry{Lookback: look.String()}
	var lerr, terr error
	t.LastLogAt, lerr = newestWithin(fn, func(n obsbackend.Narrow) (time.Time, bool, error) {
		logs, err := b.Logs(ctx, obsbackend.LogsRequest{Narrow: n, Limit: 1})
		if err != nil || len(logs.Logs) == 0 {
			return time.Time{}, false, err
		}
		return logs.Logs[0].Time, true, nil
	})
	t.LastSpanAt, terr = newestWithin(fn, func(n obsbackend.Narrow) (time.Time, bool, error) {
		traces, err := b.Traces(ctx, obsbackend.TracesRequest{Narrow: n, Limit: 1})
		if err != nil || len(traces.Traces) == 0 {
			return time.Time{}, false, err
		}
		return traces.Traces[0].Start, true, nil
	})
	switch {
	case lerr != nil && terr != nil:
		return nil, nil, lerr
	case lerr != nil:
		return t, []string{fmt.Sprintf("%s: the newest log is unknown: %v", statusTelemetry, lerr)}, nil
	case terr != nil:
		return t, []string{fmt.Sprintf("%s: the newest span is unknown: %v", statusTelemetry, terr)}, nil
	}
	return t, nil, nil
}

// newestWithin asks read for the newest record over the last
// statusFreshnessProbe of fn first, and over all of fn only when that probe
// found nothing (or failed: a failing probe says nothing about the wider read).
func newestWithin(fn obsbackend.Narrow, read func(obsbackend.Narrow) (time.Time, bool, error)) (time.Time, error) {
	if fn.Range.To.Sub(fn.Range.From) > statusFreshnessProbe {
		probe := fn
		probe.Range.From = fn.Range.To.Add(-statusFreshnessProbe)
		if at, ok, err := read(probe); err == nil && ok {
			return at, nil
		}
	}
	at, _, err := read(fn)
	return at, err
}

// mergeStatusPart copies what one section read into doc. Sections fill
// disjoint fields, except telemetry, which the freshness and delivery reads
// share.
func mergeStatusPart(doc *obsStatusDoc, p obsStatusDoc) {
	if p.Services != nil {
		doc.Services = p.Services
	}
	if p.Issues != nil {
		doc.Issues, doc.IssuesTruncated = p.Issues, p.IssuesTruncated
	}
	if p.Alerts != nil {
		doc.Alerts = p.Alerts
	}
	if p.Workloads != nil {
		doc.Workloads, doc.WorkloadsTotal, doc.WorkloadsTruncated = p.Workloads, p.WorkloadsTotal, p.WorkloadsTruncated
	}
	if t := p.Telemetry; t != nil {
		if doc.Telemetry == nil {
			doc.Telemetry = &obsStatusTelemetry{}
		}
		if t.Lookback != "" {
			doc.Telemetry.LastLogAt, doc.Telemetry.LastSpanAt, doc.Telemetry.Lookback = t.LastLogAt, t.LastSpanAt, t.Lookback
		}
		if t.DeliveriesEnabled != nil {
			doc.Telemetry.DeliveriesEnabled, doc.Telemetry.Deliveries = t.DeliveriesEnabled, t.Deliveries
		}
	}
	if p.Changes != nil {
		doc.Changes = p.Changes
	}
	if p.CurrentRelease != nil {
		doc.CurrentRelease = p.CurrentRelease
	}
	doc.Warnings = append(doc.Warnings, p.Warnings...)
}

// statusSuggestions are the next commands: resuming a suspended env, the
// workloads view when one needs a look, the newest issue, the failing endpoints when a service is erroring, and the
// release in force's check.
func statusSuggestions(env string, doc obsStatusDoc) []string {
	var cmds []string
	suspended, unhealthy := statusWorkloadCounts(doc.Workloads)
	if suspended > 0 {
		cmds = append(cmds, obsout.Command("forge", "env", "start", env))
	}
	if unhealthy > 0 || doc.WorkloadsTruncated {
		cmds = append(cmds, obsout.Command("forge", "obs", "workloads", env))
	}
	if len(doc.Issues) > 0 {
		cmds = append(cmds, obsout.Command("forge", "obs", "issue", doc.Issues[0].ID, env))
	}
	for _, s := range doc.Services {
		if s.Errors > 0 {
			cmds = append(cmds, obsout.Command("forge", "obs", "endpoints", env, "--service", s.Service, "--sort", "errors"))
			break
		}
	}
	if r := doc.CurrentRelease; r != nil && r.PromotionID != "" {
		cmds = append(cmds, obsout.Command("forge", "obs", "check", env, "--promotion", r.PromotionID))
	}
	// The logs behind the longest-firing alert, narrowed to its subject, and
	// the workloads view (restarts, crash loops, failed jobs).
	for _, a := range doc.Alerts {
		if a.State == obsbackend.AlertFiring {
			if ns := a.Labels["namespace"]; ns != "" {
				cmds = append(cmds, workloadLogsCommand(env, "1h", ns, firstNonEmptyString(a.Labels["workload"], a.Labels["job"], a.Labels["deployment"])))
			}
			cmds = append(cmds, obsout.Command("forge", "obs", "workloads", env))
			break
		}
	}
	return obsout.Suggest(cmds...)
}

// statusWorkloadCounts counts the suspended workloads and those that need a
// look.
func statusWorkloadCounts(ws []obsbackend.Workload) (suspended, unhealthy int) {
	for _, w := range ws {
		if w.Health == obsbackend.WorkloadSuspended {
			suspended++
		}
		if w.Unhealthy() {
			unhealthy++
		}
	}
	return suspended, unhealthy
}

// ── text ────────────────────────────────────────────────────────────────

func writeStatusText(w io.Writer, now time.Time, doc obsStatusDoc) {
	fmt.Fprintf(w, "%s (%s backend), %s .. %s\n", doc.Scope.Env, doc.Scope.Backend,
		doc.Scope.From.Format(time.RFC3339), doc.Scope.To.Format(time.RFC3339))
	if in := doc.Scope.Instance; in != nil {
		fmt.Fprintf(w, "instance %s\n", instanceName(*in))
	}

	if r := doc.CurrentRelease; r != nil {
		line := fmt.Sprintf("release %s, promoted %s ago", r.Version, ago(now, r.PromotedAt))
		if r.Actor != "" {
			line += " by " + r.Actor
		}
		if r.Unsettled {
			line += " (rollout not reported finished)"
		}
		fmt.Fprintln(w, line)
		if len(r.Models) > 0 {
			fmt.Fprintln(w, "models:")
			renderModelRecords(w, "  ", r.Models)
		}
	} else if doc.Changes != nil {
		fmt.Fprintln(w, "no promotion on record")
	}
	if t := doc.Telemetry; t != nil {
		writeStatusTelemetry(w, now, t)
	}
	if doc.Workloads != nil {
		writeStatusWorkloads(w, now, doc)
	}

	if doc.Services != nil {
		fmt.Fprintln(w)
		if len(doc.Services) == 0 {
			fmt.Fprintln(w, "no service traffic in the range")
		} else {
			rows := make([][]string, len(doc.Services))
			for i, s := range doc.Services {
				rows[i] = []string{s.Service, fmt.Sprintf("%.2f/s", s.RatePerSecond), fmt.Sprintf("%.1f%%", s.ErrorRate*100),
					fmt.Sprintf("%.0fms", s.P95Ms), fmt.Sprint(s.ErrorLogs)}
			}
			obsout.Table(w, []string{"SERVICE", "RATE", "ERRORS", "P95", "ERROR LOGS"}, rows, 40)
		}
	}

	if doc.Issues != nil {
		fmt.Fprintln(w)
		if len(doc.Issues) == 0 {
			fmt.Fprintln(w, "no new or regressed issues")
		} else {
			rows := make([][]string, len(doc.Issues))
			for i, is := range doc.Issues {
				rows[i] = []string{is.ID, is.Status, is.Service, fmt.Sprint(is.Events), ago(now, is.LastSeen), is.Title}
			}
			obsout.Table(w, []string{"ISSUE", "STATUS", "SERVICE", "EVENTS", "LAST SEEN", "TITLE"}, rows, 60)
			if doc.IssuesTruncated {
				fmt.Fprintln(w, "(more; --limit to show them)")
			}
		}
	}

	if doc.Alerts != nil {
		fmt.Fprintln(w)
		if len(doc.Alerts) == 0 {
			fmt.Fprintln(w, "no alerts firing")
		} else {
			for _, a := range doc.Alerts {
				line := fmt.Sprintf("%-8s %s", strings.ToUpper(a.State), a.Rule)
				if a.Summary != "" {
					line += ": " + a.Summary
				}
				fmt.Fprintln(w, line)
			}
		}
	}

	if len(doc.Changes) > 0 {
		fmt.Fprintln(w)
		rows := make([][]string, len(doc.Changes))
		for i, c := range doc.Changes {
			rows[i] = []string{c.At.UTC().Format("01-02 15:04"), c.Summary, firstNonEmptyStr(c.Actor, c.Via)}
		}
		obsout.Table(w, []string{"CHANGED", "WHAT", "BY"}, rows, 60)
	}
	if len(doc.NotEvaluated) > 0 {
		where := "on this backend"
		if doc.Scope.Instance != nil {
			where = "for an instance (env-wide sections; --all-instances reads them) or on this backend"
		}
		fmt.Fprintf(w, "\nnot evaluated %s: %s\n", where, strings.Join(doc.NotEvaluated, ", "))
	}
}

// writeStatusWorkloads says first whether the env is suspended: a suspended
// env serves nothing, so its quiet services, issues and alerts mean nothing.
func writeStatusWorkloads(w io.Writer, now time.Time, doc obsStatusDoc) {
	suspended, _ := statusWorkloadCounts(doc.Workloads)
	switch {
	case suspended > 0 && doc.WorkloadsTruncated:
		fmt.Fprintf(w, "SUSPENDED: %d of %d returned workloads of %s are suspended; `%s env start %s` resumes them\n",
			suspended, doc.WorkloadsTotal, doc.Scope.Env, Name(), doc.Scope.Env)
	case doc.WorkloadsTotal > 0 && suspended == doc.WorkloadsTotal:
		fmt.Fprintf(w, "SUSPENDED: every workload of %s (%d) is suspended and serves no traffic; `%s env start %s` resumes it\n",
			doc.Scope.Env, suspended, Name(), doc.Scope.Env)
	case suspended > 0:
		fmt.Fprintf(w, "SUSPENDED: %d of %d workloads of %s are suspended and serve no traffic; `%s env start %s` resumes them\n",
			suspended, doc.WorkloadsTotal, doc.Scope.Env, Name(), doc.Scope.Env)
	}
	if doc.WorkloadsTruncated {
		fmt.Fprintf(w, "workloads: %d read; result truncated (narrow with --service to inspect others)\n", doc.WorkloadsTotal)
	}
	if len(doc.Workloads) == 0 {
		if !doc.WorkloadsTruncated {
			fmt.Fprintf(w, "workloads: %d, every one healthy with no restarts in the range\n", doc.WorkloadsTotal)
		}
		return
	}
	rows := make([][]string, len(doc.Workloads))
	for i, wl := range doc.Workloads {
		why := firstNonEmptyString(wl.Reason, wl.Detail)
		if wl.LatestWarning != nil && why == "" {
			why = firstNonEmptyString(wl.LatestWarning.Plain, wl.LatestWarning.Reason)
		}
		since := ""
		if !wl.Since.IsZero() {
			since = ago(now, wl.Since) + " ago"
		}
		rows[i] = []string{wl.Workload, strings.ToUpper(wl.Health), since, fmt.Sprint(wl.Restarts), why}
	}
	fmt.Fprintln(w)
	obsout.Table(w, []string{"WORKLOAD", "HEALTH", "SINCE", "RESTARTS", "WHY"}, rows, 60)
}

func writeStatusTelemetry(w io.Writer, now time.Time, t *obsStatusTelemetry) {
	if t.Lookback != "" {
		switch {
		case t.LastLogAt.IsZero() && t.LastSpanAt.IsZero():
			fmt.Fprintf(w, "telemetry: nothing received in the last %s\n", t.Lookback)
		default:
			var parts []string
			if !t.LastLogAt.IsZero() {
				parts = append(parts, "last log "+ago(now, t.LastLogAt)+" ago")
			}
			if !t.LastSpanAt.IsZero() {
				parts = append(parts, "last span "+ago(now, t.LastSpanAt)+" ago")
			}
			fmt.Fprintf(w, "telemetry: %s\n", strings.Join(parts, ", "))
		}
	}
	// THE DELIVERY RECONCILER ONLY SERVES DECLARED SECRETS. It writes the
	// token into a forge.ControlPlaneSecret on a cluster the env CONNECTED.
	// A hosted env's own token is minted and renewed by the platform's
	// workload operator and is not a delivery. So the reconciler being off
	// is news only to an env that declared one; for any other env it says
	// nothing about the token. Saying "nothing keeps the token valid" there
	// was false, and alarming.
	if t.DeliveriesEnabled != nil && !*t.DeliveriesEnabled && len(t.Deliveries) > 0 {
		fmt.Fprintf(w, "telemetry token: %d declared Secret(s) on connected clusters are not delivered: "+
			"the control plane's external delivery reconciler is off, so nothing writes or renews them\n", len(t.Deliveries))
	}
	for _, dl := range t.Deliveries {
		if dl.State == obsbackend.DeliveryDelivered || dl.State == obsbackend.DeliveryWithdrawn {
			continue
		}
		line := fmt.Sprintf("telemetry token %s/%s on %s: %s", dl.Namespace, dl.Name, dl.Cluster, dl.State)
		if dl.LastError != "" {
			line += " (" + dl.LastError + ")"
		}
		fmt.Fprintln(w, line)
	}
}

// ago renders the time since t, coarsely.
func ago(now, t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return d.Truncate(time.Second).String()
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
