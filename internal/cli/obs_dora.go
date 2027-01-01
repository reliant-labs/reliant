package cli

// `forge obs dora [env]` — the four DORA delivery metrics (deployment
// frequency, lead time for changes, change failure rate, time to restore)
// over a range, or per day, week or month. The figures are the control
// plane's DeliveryInsightsService GetDoraMetrics, computed from its release
// ledger and alert history: the read the console's delivery panel makes,
// with the same definitions (internal/obsbackend/dora.go).

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
)

const schemaObsDora = "forge.obs.dora/v1"

const (
	// defaultDoraWindows / maxDoraWindows bound the windows --by reads, one
	// GetDoraMetrics call each.
	defaultDoraWindows = 60
	maxDoraWindows     = 120
)

// obsDoraSchema is the document `forge obs dora --json` writes, a public
// surface: fields are added, never renamed or removed, within v1.
var obsDoraSchema = obsout.Schema{
	Name: schemaObsDora,
	Fields: append([]string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to",
		"query_mode", "by", "failure_window_hours",
		"suggested",
	}, append(doraMetricsFields("totals"), doraMetricsFields("windows")...)...),
}

// doraMetricsFields are the paths of one obsbackend.DoraMetrics under prefix.
func doraMetricsFields(prefix string) []string {
	out := []string{prefix}
	for _, f := range []string{
		"from", "to", "failure_window_hours", "environments",
		"deployment_frequency", "deployment_frequency.definition", "deployment_frequency.deployments",
		"deployment_frequency.per_day", "deployment_frequency.rollbacks", "deployment_frequency.reapplies",
		"lead_time", "lead_time.definition", "lead_time.measured_changes", "lead_time.unknown_changes",
		"lead_time.unknown_releases", "lead_time.median_seconds", "lead_time.mean_seconds",
		"change_failure_rate", "change_failure_rate.definition", "change_failure_rate.changes",
		"change_failure_rate.failed_changes", "change_failure_rate.rate",
	} {
		out = append(out, prefix+"."+f)
	}
	for _, r := range []string{"time_to_restore", "alert_time_to_restore"} {
		for _, f := range []string{"", ".definition", ".source", ".failures", ".ongoing", ".median_seconds", ".mean_seconds"} {
			out = append(out, prefix+"."+r+f)
		}
	}
	return out
}

// obsDoraDoc is forge.obs.dora/v1. totals is the whole range, measured as
// one window; windows are the --by windows, oldest first ([] without --by).
// Each figure's definition is on totals; the windows are measured by the
// same definitions and do not repeat them.
type obsDoraDoc struct {
	obsout.Head
	Scope              obsout.Scope             `json:"scope"`
	QueryMode          string                   `json:"query_mode"`
	By                 string                   `json:"by"`
	FailureWindowHours int                      `json:"failure_window_hours"`
	Totals             obsbackend.DoraMetrics   `json:"totals"`
	Windows            []obsbackend.DoraMetrics `json:"windows"`
	obsout.Page
	Suggested []string `json:"suggested,omitempty"`
}

type obsDoraOpts struct {
	out           obsout.Flags
	backend       string
	since         time.Duration
	from, to      string
	by            string
	failureWindow time.Duration
}

func newObsDoraCmd() *cobra.Command {
	var o obsDoraOpts
	cmd := &cobra.Command{
		Use:   "dora [env]",
		Short: "DORA metrics: deployment frequency, lead time, change failure rate and time to restore",
		Long: `Read how often and how safely [env] ships: the four DORA metrics over --since
(default 30d, at most 366d), or per day, week or month with --by. [env]
defaults to dev, but the figures are the control plane's, so name a deployed
env (prod).

  ` + Name() + ` obs dora prod
  ` + Name() + ` obs dora prod --since 90d --by week
  ` + Name() + ` obs dora prod --json --fields totals.change_failure_rate

The figures are computed once, by the control plane, from its release ledger
(every promotion and rollback of the env) and its alert history: the read the
Releases dashboard's Delivery panel makes, with the same definitions, so the
two always agree. Each figure travels with its definition, printed under the
table and in the JSON (totals.<metric>.definition). In short:

  deployment frequency   promotions that put a different release in the env,
                         per day; rollbacks and re-applies are not deployments
  lead time              the release's source commit time to its promotion;
                         a release cut with no commit time is counted unknown
  change failure rate    the share of deployments rolled back within
                         --failure-window (default 24h, the panel's)
  time to restore        a failed deployment to the rollback that restored the
                         release before it (release ledger), and separately the
                         platform DeployFailed alert firing to resolved (alerts)

A rollback is a promotion recorded as one, or of a release older than the one
running; forge recovers by rolling forward, so most are recognised, not
labelled. A window holds a deployment by its promotion time; a rollback just
after the window still fails a deployment inside it.

--by day|week|month splits the range at UTC calendar boundaries (ISO weeks
start Monday), one read per window; the first and last windows are cut to the
range and their per-day figure is over their own length. totals is always the
whole range as one window, so it is not the sum of the windows' rates. --limit
keeps the newest windows (default 60, at most 120).

A local env has no DORA figures: its releases are recorded on this machine,
not on the control plane (` + Name() + ` env releases list <env> lists them).

` + obsDoraSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsDora(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	f := cmd.Flags()
	o.out.Register(f, defaultDoraWindows)
	f.StringVar(&o.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	obsDurationVar(f, &o.since, "since", 30*24*time.Hour, "how far back to measure (ignored with --from); at most 366d")
	f.StringVar(&o.from, "from", "", "range start, RFC 3339")
	f.StringVar(&o.to, "to", "", "range end, RFC 3339 (default now)")
	f.StringVar(&o.by, "by", "", "also measure each day, week or month of the range")
	obsDurationVar(f, &o.failureWindow, "failure-window", 0, "a rollback this soon after a deployment fails it, in whole hours up to 168h (default 24h, the Delivery panel's)")
	return cmd
}

func (o obsDoraOpts) validate() (obsbackend.DoraBy, int, error) {
	by, err := obsbackend.ParseDoraBy(o.by)
	if err != nil {
		return "", 0, err
	}
	if o.out.Limit < 1 || o.out.Limit > maxDoraWindows {
		return "", 0, obsbackend.Wrong("--limit must be 1-%d windows", maxDoraWindows)
	}
	hours := 0
	if o.failureWindow != 0 {
		if o.failureWindow%time.Hour != 0 || o.failureWindow < time.Hour || o.failureWindow > obsbackend.MaxDoraFailureWindowHours*time.Hour {
			return "", 0, obsbackend.Wrong("--failure-window must be whole hours from 1h to %dh", obsbackend.MaxDoraFailureWindowHours)
		}
		hours = int(o.failureWindow / time.Hour)
	}
	return by, hours, nil
}

func runObsDora(ctx context.Context, d obsDeps, env string, o obsDoraOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsDoraSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsDora, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsDora, err) }
	by, hours, err := o.validate()
	if err != nil {
		return fail(err)
	}
	rng, err := resolveRange(d.Now(), o.since, o.from, o.to)
	if err != nil {
		return fail(err)
	}
	if rng.To.Sub(rng.From) > obsbackend.MaxDoraRange {
		return fail(obsbackend.Wrong("the range is longer than the 366 days the control plane measures at once"))
	}
	cb, err := openDeliveryLedger(ctx, d, env, o.backend)
	if err != nil {
		return fail(err)
	}
	windows := obsbackend.DoraWindows(rng, by)
	page := obsout.Page{}
	if by != obsbackend.DoraByNone && len(windows) > o.out.Limit {
		page = obsout.Page{Truncated: true, Omitted: len(windows) - o.out.Limit}
		windows = windows[len(windows)-o.out.Limit:]
	}
	reads := []obsbackend.Range{rng}
	if by != obsbackend.DoraByNone {
		reads = append(reads, windows...)
	}
	res, err := cb.Dora(ctx, obsbackend.DoraRequest{Project: d.project(), Windows: reads, FailureWindowHours: hours})
	if err != nil {
		return fail(err)
	}
	doc := doraDoc(obsout.Scope{Env: env, Backend: cb.Info().Backend, EnvID: cb.Info().EnvID, From: rng.From, To: rng.To}, by, res)
	doc.Page = page
	doc.Suggested = doraSuggestions(env, by, rng, doc)
	doc.Stamp(schemaObsDora, nil)
	if done, err := o.out.Emit(d.Stdout, obsDoraSchema, doc, fields); done || err != nil {
		return err
	}
	renderDora(d.Stdout, doc)
	return nil
}

// openDeliveryLedger resolves releases independently of telemetry: disabling
// observability or exporting to another store does not move the release ledger.
func openDeliveryLedger(ctx context.Context, d obsDeps, env, backend string) (obsbackend.Cloud, error) {
	switch backend {
	case "", obsbackend.BackendCloud, obsbackend.BackendLocal:
	default:
		return obsbackend.Cloud{}, obsbackend.Wrong("--backend %q cannot read the release ledger; use cloud", backend)
	}
	f, err := d.Facts(ctx, d.Stderr, env)
	if err != nil {
		return obsbackend.Cloud{}, err
	}
	// Hosted-dev hosts telemetry only; its releases still belong to this
	// machine, even when --backend cloud is requested.
	if backend == obsbackend.BackendLocal || f.LocalLifecycle || (f.HasLocal && !f.HasHosted && !f.HasCluster) {
		return obsbackend.Cloud{}, obsbackend.Undetermined("env %s has no DORA metrics: its releases are recorded on this machine, and the figures are computed by the control plane from its release ledger", env).
			With(obsbackend.Cmd("forge", "env", "releases", "list", env), obsbackend.Cmd("forge", "obs", "dora", "prod"))
	}
	if f.ControlPlane == "" {
		return obsbackend.Cloud{}, obsbackend.Undetermined("env %s declares no control_plane to read its release ledger", env)
	}
	return d.Cloud(ctx, env)
}

// doraDoc builds the document from res: its first window is the whole range,
// the rest the --by windows, whose definitions are dropped (totals has them).
func doraDoc(scope obsout.Scope, by obsbackend.DoraBy, res obsbackend.DoraResult) obsDoraDoc {
	doc := obsDoraDoc{Scope: scope, QueryMode: QueryModeStructured, By: string(by), Windows: []obsbackend.DoraMetrics{}}
	if len(res.Windows) == 0 {
		return doc
	}
	doc.Totals = res.Windows[0]
	doc.FailureWindowHours = doc.Totals.FailureWindowHours
	for _, w := range res.Windows[1:] {
		w.DeploymentFrequency.Definition, w.LeadTime.Definition, w.ChangeFailureRate.Definition = "", "", ""
		w.TimeToRestore.Definition = ""
		if w.AlertTimeToRestore != nil {
			a := *w.AlertTimeToRestore
			a.Definition = ""
			w.AlertTimeToRestore = &a
		}
		doc.Windows = append(doc.Windows, w)
	}
	return doc
}

func doraSuggestions(env string, by obsbackend.DoraBy, rng obsbackend.Range, doc obsDoraDoc) []string {
	changes := obsout.Command("forge", "obs", "changes", env, "--from", rng.From.Format(time.RFC3339), "--to", rng.To.Format(time.RFC3339))
	t := doc.Totals
	var out []string
	switch {
	case t.DeploymentFrequency.Deployments == 0 && t.DeploymentFrequency.Rollbacks == 0:
		out = append(out, obsout.Command("forge", "env", "releases", "list", env))
	case t.ChangeFailureRate.FailedChanges > 0 || t.DeploymentFrequency.Rollbacks > 0:
		out = append(out, changes)
	}
	if by == obsbackend.DoraByNone && t.DeploymentFrequency.Deployments > 0 {
		out = append(out, obsout.Command("forge", "obs", "dora", env, "--since", doraDays(rng), "--by", "week"))
	}
	if doc.Truncated {
		out = append(out, obsout.Command("forge", "obs", "dora", env, "--since", doraDays(rng), "--by", doraCoarser(by)))
	}
	return obsout.Suggest(out...)
}

// doraDays is rng's length as a --since value in whole days, at least 1d.
func doraDays(rng obsbackend.Range) string {
	days := int((rng.To.Sub(rng.From) + 12*time.Hour) / (24 * time.Hour))
	return strconv.Itoa(max(days, 1)) + "d"
}

func doraCoarser(by obsbackend.DoraBy) string {
	if by == obsbackend.DoraByDay {
		return string(obsbackend.DoraByWeek)
	}
	return string(obsbackend.DoraByMonth)
}

func renderDora(w io.Writer, doc obsDoraDoc) {
	t := doc.Totals
	envs := "1 environment"
	if t.Environments != 1 {
		envs = fmt.Sprintf("%d environments", t.Environments)
	}
	fmt.Fprintf(w, "DORA metrics of %s, %s to %s (%s), %s, from the control plane's release ledger\n\n",
		doc.Scope.Env, doc.Scope.From.Format("2006-01-02 15:04"), doc.Scope.To.Format("2006-01-02 15:04 MST"), doraDays(obsbackend.Range{From: doc.Scope.From, To: doc.Scope.To}), envs)
	f := t.DeploymentFrequency
	rows := [][]string{{
		"deployment frequency", fmt.Sprintf("%.2f/day", f.PerDay),
		fmt.Sprintf("%d deployments; %s and %s not counted", f.Deployments, doraCount(f.Rollbacks, "rollback", "rollbacks"), doraCount(f.Reapplies, "re-apply", "re-applies")),
	}}
	lt := t.LeadTime
	lead := fmt.Sprintf("%d measured", lt.MeasuredChanges)
	if lt.UnknownChanges > 0 {
		lead += fmt.Sprintf(", %d unknown (%s recorded no commit time)", lt.UnknownChanges, doraCount(lt.UnknownReleases, "release", "releases"))
	}
	rows = append(rows, []string{"lead time", doraStats(lt.MedianSeconds, lt.MeanSeconds), lead})
	cf := t.ChangeFailureRate
	rows = append(rows, []string{"change failure rate", doraRate(cf.Rate),
		fmt.Sprintf("%d of %d deployments rolled back within %dh", cf.FailedChanges, cf.Changes, t.FailureWindowHours)})
	r := t.TimeToRestore
	rows = append(rows, []string{"time to restore", doraStats(r.MedianSeconds, r.MeanSeconds),
		fmt.Sprintf("%s restored by a rollback (release ledger)", doraCount(r.Failures, "failed change", "failed changes"))})
	if a := t.AlertTimeToRestore; a != nil {
		rows = append(rows, []string{"  by alerts", doraStats(a.MedianSeconds, a.MeanSeconds),
			fmt.Sprintf("%s resolved, %d ongoing (DeployFailed alert history)", doraCount(a.Failures, "incident", "incidents"), a.Ongoing)})
	}
	obsout.Table(w, []string{"METRIC", "VALUE", "OVER"}, rows, 100)

	if doc.By != "" {
		fmt.Fprintln(w)
		key := strings.ToUpper(doc.By)
		if doc.By == string(obsbackend.DoraByWeek) {
			key = "WEEK OF"
		}
		rows := make([][]string, len(doc.Windows))
		for i, m := range doc.Windows {
			label := m.From.Format("2006-01-02")
			if doc.By == string(obsbackend.DoraByMonth) {
				label = m.From.Format("2006-01")
			}
			rows[i] = []string{
				label, strconv.Itoa(m.DeploymentFrequency.Deployments), fmt.Sprintf("%.2f", m.DeploymentFrequency.PerDay),
				doraMedian(m.LeadTime.MedianSeconds),
				fmt.Sprintf("%s (%d/%d)", doraRate(m.ChangeFailureRate.Rate), m.ChangeFailureRate.FailedChanges, m.ChangeFailureRate.Changes),
				doraMedian(m.TimeToRestore.MedianSeconds),
			}
		}
		obsout.Table(w, []string{key, "DEPLOYS", "PER DAY", "LEAD TIME p50", "CHANGE FAILURE", "RESTORE p50"}, rows, 40)
		if doc.Truncated {
			fmt.Fprintf(w, "\n(%d older windows not shown; raise --limit or use a coarser --by)\n", doc.Omitted)
		}
	}

	fmt.Fprintln(w, "\nHow each figure is computed:")
	for _, d := range []struct{ name, def string }{
		{"deployment frequency", f.Definition}, {"lead time", lt.Definition},
		{"change failure rate", cf.Definition}, {"time to restore", r.Definition},
	} {
		if d.def != "" {
			fmt.Fprintf(w, "  %s: %s\n", d.name, d.def)
		}
	}
	if a := t.AlertTimeToRestore; a != nil && a.Definition != "" {
		fmt.Fprintf(w, "  time to restore by alerts: %s\n", a.Definition)
	}
}

// doraCount is "1 rollback", "3 rollbacks".
func doraCount(n int, one, many string) string {
	return strconv.Itoa(n) + " " + plural(n, one, many)
}

func doraRate(r *float64) string {
	if r == nil {
		return "-"
	}
	return strconv.FormatFloat(*r*100, 'f', 1, 64) + "%"
}

func doraStats(median, mean *float64) string {
	if median == nil {
		return "-"
	}
	s := "median " + doraDuration(*median)
	if mean != nil {
		s += ", mean " + doraDuration(*mean)
	}
	return s
}

func doraMedian(median *float64) string {
	if median == nil {
		return "-"
	}
	return doraDuration(*median)
}

// doraDuration is seconds as two units at most: "3d4h", "5h12m", "42m", "35s".
func doraDuration(seconds float64) string {
	d := time.Duration(seconds * float64(time.Second)).Round(time.Second)
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%dd%dh", d/(24*time.Hour), (d%(24*time.Hour))/time.Hour)
	case d >= time.Hour:
		return fmt.Sprintf("%dh%dm", d/time.Hour, (d%time.Hour)/time.Minute)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%ds", d/time.Second)
}
