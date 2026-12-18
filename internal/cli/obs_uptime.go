package cli

// `forge obs uptime [env]` — uptime check results: each check's availability,
// failed probes, probe time, newest probe, state and incidents over the
// range, from the platform prober's gauges (pkg/obsquery/uptime_read.go).

import (
	"context"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	schemaObsUptime = "forge.obs.uptime/v1"
	// defaultUptimeLimit is how many checks `forge obs uptime` lists.
	defaultUptimeLimit = 100
)

// obsUptimeSchema is the document `forge obs uptime --json` writes, a public
// surface: fields are added, never renamed or removed, within v1.
var obsUptimeSchema = obsout.Schema{
	Name: schemaObsUptime,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services", "scope.instance", "scope.instance.id", "scope.instance.label", "scope.instance.user",
		"query_mode", "check", "declaration_read", "hosted",
		"rules", "rules.incident_after_failures", "rules.unknown_after_seconds",
		"summary", "summary.checks", "summary.up", "summary.down", "summary.unknown", "summary.no_data",
		"summary.availability_pct", "summary.probes", "summary.failures", "summary.incidents", "summary.downtime_seconds",
		"checks", "checks.check", "checks.env", "checks.state", "checks.availability_pct", "checks.probes", "checks.failures",
		"checks.p50_ms", "checks.p95_ms", "checks.last_probe_at", "checks.last_result", "checks.last_status",
		"checks.incident_count", "checks.downtime_seconds", "checks.down_since", "checks.tls_days_left",
		"checks.declared", "checks.source", "checks.url", "checks.target", "checks.path", "checks.interval_seconds",
		"checks.incidents", "checks.incidents.check", "checks.incidents.env", "checks.incidents.started_at", "checks.incidents.open",
		"checks.incidents.ended_at", "checks.incidents.duration_seconds", "checks.incidents.failed_probes", "checks.incidents.last_error",
		"statements", "statements.purpose", "statements.sql", "statements.params.*",
		"suggested",
	},
}

// obsUptimeDoc is forge.obs.uptime/v1. checks is one entry per uptime check:
// every one with a probe in the range (or an open incident reaching it), and,
// when declaration_read, every check this checkout declares for the env, a
// declared one with no probe as state no-data. Down first, then unknown, then
// no-data, then by availability, lowest first. [] when there is none.
type obsUptimeDoc struct {
	obsout.Head
	Scope     obsout.Scope `json:"scope"`
	QueryMode string       `json:"query_mode"`
	// Check is the --check the list is narrowed to; "" lists every check.
	Check string `json:"check"`
	// DeclarationRead says the env's checks were read from this checkout's
	// declaration (deploy/kcl), so each check says whether it is declared.
	DeclarationRead bool `json:"declaration_read"`
	// Hosted says the env runs on Reliant Cloud, the only place the
	// platform's prober runs.
	Hosted     bool                   `json:"hosted"`
	Rules      obsUptimeRules         `json:"rules"`
	Summary    obsUptimeSummary       `json:"summary"`
	Checks     []obsUptimeCheckDoc    `json:"checks"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
	obsout.Page
	Suggested []string `json:"suggested,omitempty"`
}

// obsUptimeRules are the definitions the states and incidents are judged by.
type obsUptimeRules struct {
	// IncidentAfterFailures failed probes in a row open an incident; the
	// next passing probe closes it.
	IncidentAfterFailures int `json:"incident_after_failures"`
	// UnknownAfterSeconds is how old a check's newest probe may be at the
	// end of the range before its state is unknown.
	UnknownAfterSeconds int `json:"unknown_after_seconds"`
}

// obsUptimeSummary is every check of the list taken together, before --limit
// cuts it.
type obsUptimeSummary struct {
	Checks  int `json:"checks"`
	Up      int `json:"up"`
	Down    int `json:"down"`
	Unknown int `json:"unknown"`
	NoData  int `json:"no_data"`
	// AvailabilityPct is passed probes over probes across every listed
	// check; absent when there was no probe.
	AvailabilityPct *float64 `json:"availability_pct,omitempty"`
	Probes          uint64   `json:"probes"`
	Failures        uint64   `json:"failures"`
	Incidents       int      `json:"incidents"`
	DowntimeSeconds int64    `json:"downtime_seconds"`
}

// obsUptimeCheckDoc is one check: its results, what the declaration says of
// it (when declaration_read), and its incidents in the range, newest first.
type obsUptimeCheckDoc struct {
	obsquery.UptimeCheck
	// Declared is set when declaration_read: whether this checkout declares
	// the check for the env. A probed check it does not declare was removed
	// or renamed since, or is declared on another branch.
	Declared *bool `json:"declared,omitempty"`
	// Source is release.UptimeSourceUser (a forge.UptimeCheck) or
	// release.UptimeSourceDefault (derived), for a declared check.
	Source string `json:"source,omitempty"`
	// URL, or Target and Path, is what the check requests.
	URL             string                    `json:"url,omitempty"`
	Target          string                    `json:"target,omitempty"`
	Path            string                    `json:"path,omitempty"`
	IntervalSeconds int                       `json:"interval_seconds,omitempty"`
	Incidents       []obsquery.UptimeIncident `json:"incidents"`
}

type obsUptimeOpts struct {
	obsCommon
	check string
}

func newObsUptimeCmd() *cobra.Command {
	var o obsUptimeOpts
	cmd := &cobra.Command{
		Use:   "uptime [env]",
		Short: "Uptime check results: availability, failures, p50/p95, last probe, state and incidents per check",
		Long: `Read the results of the env's uptime checks: the platform's outside-in HTTP
probes of its public frontends and routes and every forge.UptimeCheck it
declares (skill load observability/uptime). Per check: availability (the
share of the range's probes that passed), failed probes, p50 and p95 probe
time, the newest probe's result and when it ran, the state at the end of the
range, and every incident in the range. [env] defaults to dev; --since
defaults to 7d (at most 30d).

  ` + Name() + ` obs uptime prod
  ` + Name() + ` obs uptime prod --check checkout --since 24h
  ` + Name() + ` obs uptime prod --json

An incident opens at the first of 3 failed probes in a row and closes at the
next passing probe; one still open has no end, and one open when the range
starts begins where its failures began. A check is down while an incident is
open, unknown when its newest probe is over 15 minutes old (the prober could
not say), up otherwise, and no-data when this checkout declares it but no
probe has run (not deployed yet, or the env is not hosted).

The prober runs on Reliant Cloud only: a local env has no results. The list
holds every check with a probe in the range and every check this checkout
declares for the env (forge env render <env> resolves them).

On a hosted env the read runs as a sql panel on the control plane, which a
credential bound to one environment may not run. The same definitions draw
the Uptime dashboard (forge obs dashboards).

` + obsUptimeSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsUptime(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	o.register(cmd, 7*24*time.Hour, defaultUptimeLimit)
	cmd.Flags().StringVar(&o.check, "check", "", "only the check of this name")
	return cmd
}

func (o obsUptimeOpts) validate() error {
	if o.out.Limit < 1 || o.out.Limit > obsquery.MaxUptimeChecks {
		return obsbackend.Wrong("--limit must be 1-%d", obsquery.MaxUptimeChecks)
	}
	if len(o.filters) > 0 {
		return obsbackend.Wrong("--filter does not apply to uptime checks; narrow with --check")
	}
	if len(o.services) > 0 {
		return obsbackend.Wrong("--service does not apply to uptime checks; narrow with --check")
	}
	return nil
}

func runObsUptime(ctx context.Context, d obsDeps, env string, o obsUptimeOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsUptimeSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsUptime, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsUptime, err) }
	if err := o.validate(); err != nil {
		return fail(err)
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	if n.Range.To.Sub(n.Range.From) > obsquery.MaxRangeUptime {
		return fail(obsbackend.Wrong("the range is longer than the %s metrics are kept", obsquery.MaxRangeUptime))
	}
	b, _, err := o.open(ctx, d, env, "uptime")
	if err != nil {
		return fail(err)
	}
	res, err := obsbackend.Uptime(ctx, b, obsbackend.UptimeRequest{Narrow: n, Check: o.check})
	if err != nil {
		return fail(err)
	}
	doc := uptimeDoc(obsScope(b.Info(), n), o.facts, o.check, res)
	if n.Explain {
		doc.Statements = res.Statements
	}
	doc.Summary = uptimeSummary(doc.Checks)
	truncated := res.ChecksTruncated || res.IncidentsTruncated
	if len(doc.Checks) > o.out.Limit {
		doc.Checks, truncated = doc.Checks[:o.out.Limit], true
	}
	doc.Page = obsout.Page{Truncated: truncated}
	doc.Suggested = o.inst.carrySuggested(uptimeSuggestions(env, doc))
	doc.Stamp(schemaObsUptime, nil)
	if done, err := o.out.Emit(d.Stdout, obsUptimeSchema, doc, fields); done || err != nil {
		return err
	}
	if n.Explain {
		explainText(d.Stdout, res.Statements)
		return nil
	}
	renderObsUptime(d.Stdout, doc, d.Now())
	return nil
}

// uptimeDoc builds the document: the probed checks, joined with the env's
// declared ones when its declaration was read, narrowed to check, each with
// its incidents.
func uptimeDoc(scope obsout.Scope, f obsbackend.Facts, check string, res obsbackend.UptimeResult) obsUptimeDoc {
	doc := obsUptimeDoc{
		Scope: scope, QueryMode: QueryModeStructured, Check: check,
		DeclarationRead: f.UptimeRead, Hosted: f.HasHosted,
		Rules:  obsUptimeRules{IncidentAfterFailures: obsquery.UptimeIncidentFailures, UnknownAfterSeconds: obsquery.UptimeStaleAfterSeconds},
		Checks: []obsUptimeCheckDoc{},
	}
	declared := map[string]release.ShapeUptimeCheck{}
	for _, c := range f.UptimeChecks {
		declared[c.Name] = c
	}
	incidents := map[string][]obsquery.UptimeIncident{}
	for _, in := range res.Incidents {
		incidents[in.Env+"\x00"+in.Check] = append(incidents[in.Env+"\x00"+in.Check], in)
	}
	probed := map[string]bool{}
	add := func(c obsUptimeCheckDoc) {
		if check != "" && c.Check != check {
			return
		}
		if f.UptimeRead {
			decl, ok := declared[c.Check]
			c.Declared = &ok
			if ok {
				c.Source, c.URL, c.Target, c.Path, c.IntervalSeconds = decl.Source, decl.URL, decl.Target, decl.Path, decl.IntervalSeconds
			}
		}
		c.Incidents = append([]obsquery.UptimeIncident{}, incidents[c.Env+"\x00"+c.Check]...)
		doc.Checks = append(doc.Checks, c)
	}
	for _, c := range res.Checks {
		probed[c.Check] = true
		add(obsUptimeCheckDoc{UptimeCheck: c})
	}
	// A declared check no probe reached: listed after the probed ones.
	var silent []obsUptimeCheckDoc
	for _, c := range f.UptimeChecks {
		if !probed[c.Name] {
			silent = append(silent, obsUptimeCheckDoc{UptimeCheck: obsquery.UptimeCheck{Check: c.Name, Env: scope.Env, State: obsquery.UptimeNoData}})
		}
	}
	sort.Slice(silent, func(i, j int) bool { return silent[i].Check < silent[j].Check })
	for _, c := range silent {
		add(c)
	}
	// The statement orders down, unknown, then up; no-data sits before up.
	sort.SliceStable(doc.Checks, func(i, j int) bool {
		return uptimeStateRank(doc.Checks[i].State) < uptimeStateRank(doc.Checks[j].State)
	})
	return doc
}

func uptimeStateRank(s string) int {
	switch s {
	case obsquery.UptimeDown:
		return 0
	case obsquery.UptimeUnknown:
		return 1
	case obsquery.UptimeNoData:
		return 2
	}
	return 3
}

func uptimeSummary(checks []obsUptimeCheckDoc) obsUptimeSummary {
	s := obsUptimeSummary{Checks: len(checks)}
	for _, c := range checks {
		switch c.State {
		case obsquery.UptimeUp:
			s.Up++
		case obsquery.UptimeDown:
			s.Down++
		case obsquery.UptimeUnknown:
			s.Unknown++
		case obsquery.UptimeNoData:
			s.NoData++
		}
		s.Probes += c.Probes
		s.Failures += c.Failures
		s.Incidents += len(c.Incidents)
		s.DowntimeSeconds += c.DowntimeSeconds
	}
	if s.Probes > 0 {
		pct := math.Round(100*float64(s.Probes-s.Failures)/float64(s.Probes)*1000) / 1000
		s.AvailabilityPct = &pct
	}
	return s
}

func uptimeSuggestions(env string, doc obsUptimeDoc) []string {
	if len(doc.Checks) == 0 {
		return []string{Name() + " skill load observability/uptime"}
	}
	var out []string
	for _, c := range doc.Checks {
		if c.State == obsquery.UptimeDown && doc.Check == "" {
			out = append(out, Name()+" obs uptime "+env+" --check "+c.Check+" --since 24h")
			break
		}
	}
	if doc.Summary.Down > 0 || doc.Summary.Failures > 0 {
		out = append(out, Name()+" obs metrics query "+env+" uptime.check.up --group-by check --since 3h")
	}
	if doc.Summary.NoData > 0 && !doc.Hosted {
		out = append(out, Name()+" skill load observability/uptime")
	}
	return out
}

func renderObsUptime(w io.Writer, doc obsUptimeDoc, now time.Time) {
	if len(doc.Checks) == 0 {
		switch {
		case doc.Check != "":
			fmt.Fprintf(w, "no uptime check %q in the range or the declaration\n", doc.Check)
		case !doc.Hosted:
			fmt.Fprintln(w, "no uptime checks: the platform probes hosted envs only, and this env is not on Reliant Cloud (skill load observability/uptime)")
		default:
			fmt.Fprintln(w, "no uptime checks in the range: the env declares none and no probe ran (skill load observability/uptime)")
		}
		return
	}
	rows := make([][]string, len(doc.Checks))
	for i, c := range doc.Checks {
		rows[i] = []string{c.Check, uptimeStateCell(c, doc.Scope.To), uptimePct(c.AvailabilityPct),
			uptimeFailures(c), uptimeMs(c.P50Ms), uptimeMs(c.P95Ms), uptimeLast(c, now), uptimeIncidentsCell(c)}
	}
	obsout.Table(w, []string{"CHECK", "STATE", "AVAILABILITY", "FAILED", "P50", "P95", "LAST PROBE", "INCIDENTS"}, rows, 48)
	s := doc.Summary
	fmt.Fprintf(w, "\n%d checks: %d up, %d down, %d unknown, %d no data; %s of %s probes passed\n",
		s.Checks, s.Up, s.Down, s.Unknown, s.NoData, uptimePct(s.AvailabilityPct), thousands(int(s.Probes)))
	var inc [][]string
	for _, c := range doc.Checks {
		for _, in := range c.Incidents {
			ended := "open"
			if in.EndedAt != nil {
				ended = in.EndedAt.Format("2006-01-02 15:04")
			}
			inc = append(inc, []string{c.Check, in.StartedAt.Format("2006-01-02 15:04"), ended,
				uptimeDuration(in.DurationSeconds), strconv.FormatUint(in.FailedProbes, 10), in.LastError})
		}
	}
	if len(inc) > 0 {
		fmt.Fprintln(w, "\nINCIDENTS (UTC)")
		obsout.Table(w, []string{"CHECK", "STARTED", "ENDED", "DURATION", "FAILED PROBES", "LAST ERROR"}, inc, 48)
	}
	fmt.Fprintf(w, "\n(an incident: %d failed probes in a row, until one passes; unknown: no probe in the last %d minutes)\n",
		doc.Rules.IncidentAfterFailures, doc.Rules.UnknownAfterSeconds/60)
	if doc.Truncated {
		fmt.Fprintln(w, "\n(more checks or incidents: raise --limit, or narrow with --check or --since)")
	}
}

// uptimeStateCell is the state, with how long an open incident has lasted.
func uptimeStateCell(c obsUptimeCheckDoc, now time.Time) string {
	if c.State == obsquery.UptimeDown && c.DownSince != nil {
		return "down " + ago(now, *c.DownSince)
	}
	return c.State
}

func uptimePct(p *float64) string {
	if p == nil {
		return "-"
	}
	return strconv.FormatFloat(*p, 'f', -1, 64) + "%"
}

func uptimeFailures(c obsUptimeCheckDoc) string {
	if c.Probes == 0 {
		return "-"
	}
	return thousands(int(c.Failures)) + "/" + thousands(int(c.Probes))
}

func uptimeMs(p *float64) string {
	if p == nil {
		return "-"
	}
	return strconv.FormatFloat(*p, 'f', 0, 64) + "ms"
}

// uptimeLast is the newest probe's result, status and age: "pass HTTP 200 1m ago".
func uptimeLast(c obsUptimeCheckDoc, now time.Time) string {
	if c.LastProbeAt == nil {
		return "-"
	}
	parts := []string{c.LastResult}
	if c.LastStatus != "" {
		parts = append(parts, c.LastStatus)
	}
	return strings.Join(append(parts, ago(now, *c.LastProbeAt)+" ago"), " ")
}

func uptimeIncidentsCell(c obsUptimeCheckDoc) string {
	if len(c.Incidents) == 0 {
		return "-"
	}
	return fmt.Sprintf("%d (%s down)", len(c.Incidents), uptimeDuration(c.DowntimeSeconds))
}

// uptimeDuration renders seconds coarsely: 45s, 4m, 1h5m, 2d3h.
func uptimeDuration(s int64) string {
	d := time.Duration(s) * time.Second
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", s)
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
	return fmt.Sprintf("%dd%dh", int(d.Hours()/24), int(d.Hours())%24)
}
