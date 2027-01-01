package obsdash

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/obsbuiltin"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

// AlertDefaultsVersion identifies the serialized shape of AlertDefaultsFile.
// v2 dropped input.services: each service's entry is its alertServicePart's Alert
// (see alertServicePart for why), and ReadAlertInput puts them back.
const AlertDefaultsVersion = "forge.alert-defaults/v3"

// AlertDefaultsFile is the project-relative file `forge generate` writes: the
// project metadata the default alert rules are derived from, plus the catalog
// of defaults with their tunable parameters. The per-service metadata is in
// each alertServicePart. `forge env shape` reads both back (ReadAlertInput) to
// resolve the defaults for one env (the SQL names the env, so a default is
// rendered per env, not once per project). It sits beside the dashboard spec,
// not in the dashboards directory the HyperDX provisioner scans.
const AlertDefaultsFile = "deploy/observability/alert-defaults_gen.json"

// Alert severities, the values of the `severity` label.
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// AlertService is one Connect service the defaults watch. RPCService is the
// procedure prefix the RPC interceptors label metrics with:
// "<package>.<ProtoService>", the second segment of "/orders.v1.OrdersService/GetOrder".
type AlertService struct {
	Name       string `json:"name"`
	RPCService string `json:"rpc_service"`
}

// AlertInput is what the defaults are derived from.
type AlertInput struct {
	Project string `json:"project"`
	// Services are the project's services that have at least one rpc. The
	// generated file leaves them out (each is in its alertServicePart).
	Services []AlertService `json:"services,omitempty"`
	// FrontendServices are the service.names the project's web frontends'
	// browser SDK reports (naming.FrontendServiceName: "<project>-<frontend>",
	// what each otel_gen.ts bakes as SERVICE_NAME), empty when the project has
	// no web frontend. The frontend defaults fire per service.name.
	FrontendServices []string `json:"frontend_services,omitempty"`
	// UptimeChecks are the names of the env's uptime checks that arm the
	// alert defaults (the release shape's uptime_checks, less those declared
	// with default_alerts = False). They are a fact about one env, not the
	// project, so the generated file never records them: the resolver sets
	// them per env. The uptime defaults apply only to an env that has such
	// checks, and read only those checks' series, so a check an env opts out
	// of, or keeps out of its alerts, cannot alert.
	UptimeChecks []string `json:"-"`
	// UptimeBackends are the armed checks of UptimeChecks that route to a
	// backend (release.ShapeUptimeCheck.Backend), by check name: route
	// checks, derived or declared. The uptime defaults raise one alert per
	// backend, and the certificate defaults one per host, so one outage is
	// one alert. A check absent here (a url or target check) alerts on its
	// own. An env's fact like UptimeChecks: the resolver sets it.
	UptimeBackends map[string]AlertUptimeBackend `json:"-"`
	// TelemetryTargets are the declared telemetry systems (forge.Telemetry)
	// that arm the default alerts. Like UptimeChecks they are an env's: the
	// resolver sets them from the env's render (AlertTelemetryTargetsOf), and
	// the generated file never records them. AlertInputOf sets them from
	// every env's, so the catalog lists the telemetry defaults exactly when
	// some env declares a system.
	TelemetryTargets []AlertTelemetryTarget `json:"-"`
	// Crons are the project's cron jobs (processes of kind cron), empty when
	// it has none. The cron defaults judge each one's scheduled runs, from the
	// Kubernetes events its CronJob and Jobs leave.
	Crons []AlertCron `json:"crons,omitempty"`
	// Remediation is whether the env declares a forge.Remediation in a mode
	// other than off, which arms the ML remediation defaults
	// (alerts_remediation.go). An env's fact like UptimeChecks: the resolver
	// sets it, and the generated file never records it.
	Remediation bool `json:"-"`
	// RemediationClusters limits remediation log queries to the env's active policies.
	RemediationClusters []string `json:"-"`
	// Heartbeats are the env's declared check-in monitors (forge.Heartbeat):
	// an env's fact like UptimeChecks, set by the resolver and never recorded
	// in the generated file. They arm the heartbeat default.
	Heartbeats []AlertHeartbeat `json:"-"`
}

// AlertUptimeBackend is where a route check sends: its HTTPRoute's backend
// ("<namespace>/<service>:<port>") and the hostname of its URL, which names
// the certificate it is served.
type AlertUptimeBackend struct {
	Backend string
	Host    string
}

// AlertHeartbeat is one forge.Heartbeat: a job that must check in with an
// `ok` at least every Every, Grace late at most — or, with a Schedule, after
// every run the schedule names, Grace late at most.
type AlertHeartbeat struct {
	Name  string
	Every time.Duration
	Grace time.Duration
	// Schedule replaces Every when the heartbeat declares a cron schedule.
	Schedule *HeartbeatSchedule
}

// AlertCron is one cron job the cron defaults watch: its forge name, and
// every workload name an environment gives it (Process.Workloads), which is
// the name of its CronJob and the prefix of each run's Job.
type AlertCron struct {
	Name      string   `json:"name"`
	Workloads []string `json:"workloads"`
}

// AlertInputOf derives the defaults' input from the same Input the dashboards
// are built from, so the two can never disagree about what a project has.
func AlertInputOf(in Input) AlertInput {
	out := AlertInput{Project: in.Project, Services: []AlertService{}}
	for _, s := range in.Services {
		if len(s.Methods) == 0 {
			continue
		}
		out.Services = append(out.Services, AlertService{Name: s.Name, RPCService: s.Package + "." + s.ProtoService})
	}
	sort.Slice(out.Services, func(i, j int) bool { return out.Services[i].Name < out.Services[j].Name })
	out.FrontendServices = in.frontendServiceNames()
	for _, sys := range in.Telemetry {
		if sys.DefaultAlerts {
			out.TelemetryTargets = append(out.TelemetryTargets, AlertTelemetryTarget{Service: sys.Service, Platform: sys.Platform,
				Scrapes: len(sys.Scrapes) > 0, Checks: sys.TCPChecks || sys.HTTPChecks})
		}
	}
	for _, p := range in.Processes {
		if p.Kind != KindCronProc {
			continue
		}
		workloads := append([]string(nil), p.Workloads...)
		if len(workloads) == 0 {
			workloads = []string{p.Name}
		}
		sort.Strings(workloads)
		out.Crons = append(out.Crons, AlertCron{Name: p.Name, Workloads: workloads})
	}
	sort.Slice(out.Crons, func(i, j int) bool { return out.Crons[i].Name < out.Crons[j].Name })
	return out
}

// AlertParam is one numeric knob of a default's query.
type AlertParam struct {
	Name    string  `json:"name"`
	Default float64 `json:"default"`
	Doc     string  `json:"doc"`
}

// AlertDefaultInfo is a default as the generated file records it.
type AlertDefaultInfo struct {
	ID       string `json:"id"`
	Alert    string `json:"alert"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
	For      string `json:"for"`
	Interval string `json:"interval"`
	// Signal is where the default reads: metrics, traces, metadata (the node
	// agent's customer metadata) or platform (the control plane's own events).
	Signal string `json:"signal"`
	// Requires names the observability category whose opt-out leaves the
	// default nothing to read ("metadata"). Empty = always applicable.
	Requires string `json:"requires,omitempty"`
	// AlertNames are further rule names the default also takes, beyond Alert.
	AlertNames []string     `json:"alert_names,omitempty"`
	Params     []AlertParam `json:"params"`
}

// AlertDefaultsDoc is the serialized AlertDefaultsFile.
type AlertDefaultsDoc struct {
	Version  string             `json:"version"`
	Input    AlertInput         `json:"input"`
	Defaults []AlertDefaultInfo `json:"defaults"`
}

// AlertTuning is how an env adjusts one default (forge.AlertDefault).
type AlertTuning struct {
	Enabled bool
	Labels  map[string]string
	For     string
	Params  map[string]float64
}

// AlertRule is one resolved default: a rule ready for an env's shape.
type AlertRule struct {
	ID          string
	Alert       string
	Expr        string
	For         string
	Interval    string
	Labels      map[string]string
	Annotations map[string]string
}

type alertDef struct {
	AlertDefaultInfo
	annotations map[string]string
	applies     func(AlertInput) bool
	// sql is nil for a platform default: the control plane evaluates those from
	// events it owns (see platformExpr), so forge records only how the env
	// tuned them.
	sql func(env string, in AlertInput, p map[string]float64) string
	// platform lists the rules a platform default stands for.
	platform []platformRule
	// needs is a per-env gate on top of applies: applies decides whether the
	// project has anything the default could watch (and so whether the
	// generated catalog lists it), needs whether this env does. Nil = always.
	needs func(AlertInput) bool
	// levels, when set, make one default several rules, one per severity:
	// the sql runs once per level with the param pCritical set to 1 for a
	// critical level and 0 otherwise, and decides its band from that. The
	// levels share the default's params, so a threshold is tuned once.
	levels []alertLevel
	// envScoped marks a default that reads only what the env's render
	// declares (its uptime checks), nothing from the project's generated
	// metadata. ResolveEnvAlertDefaultsFor resolves these alone, for a
	// project forge generate writes no alert defaults for (a static site).
	envScoped bool
	// perTarget, when set, makes the default one rule per declared telemetry
	// target it holds for (AlertInput.TelemetryTargets), named for the
	// target's service (TelemetryAlertName: Alert is "<Service><suffix>"),
	// labelled service = its service.name, and compiled by targetSQL instead
	// of sql. The default is tuned once for every target; a target opts out
	// with Telemetry.default_alerts = False.
	perTarget func(AlertTelemetryTarget) bool
	targetSQL func(env string, t AlertTelemetryTarget, p map[string]float64) string
}

// alertLevel is one severity of a default with levels.
type alertLevel struct {
	alert, severity string
	critical        bool
}

type platformRule struct{ key, alert, severity string }

const (
	pWindow      = "window_minutes"
	pMinRequests = "min_requests"
	pMinSamples  = "min_samples"
	// pCritical is the synthetic param a default with levels is given: 1 for
	// the rule of its critical level, 0 for the others. It is not tunable.
	pCritical = "critical_level"

	pFailures         = "failures"
	pCriticalFailures = "critical_failures"
	pWarnDays         = "warn_days"
	pCriticalDays     = "critical_days"
	// pMinGroupedChecks is a deprecated no-op on the uptime defaults: v1.50.0
	// grouped a backend's route checks only when it was set, and per check
	// otherwise. They are always one alert per backend now. Still accepted, so
	// an env that sets it renders (removal: v2).
	pMinGroupedChecks = "min_grouped_checks"
)

// Platform default ids: alerts the control plane raises from events it owns (a
// failed convergence, a quota state). They are tunable in forge.Alerts.defaults
// like any other id, and recorded in the shape's platform_alerts.
const (
	PlatformDeployFailed = "deploy-failed"
	PlatformQuota        = "observability-quota"
	// The issue alerts need the issue registry (new / regressed are state
	// transitions, and a spike is measured per issue), which the control plane
	// owns. They cover every issue the env has, browser or server.
	PlatformNewIssue = "new-issue"
	// PClientTimeoutMinSessions is new-issue's one param: a client-side timeout
	// issue (the browser gave up on a request, or several of its requests hung
	// together) pages only once this many distinct sessions have hit it. One
	// slow tab is a latency the server already records, or a dead connection;
	// two sessions are a pattern. The issue opens at once either way.
	PClientTimeoutMinSessions = "client_timeout_min_sessions"
	PlatformIssueRegressed    = "issue-regressed"
	PlatformIssueSpike        = "issue-spike"
	// PlatformReleaseRegressed fires when a promotion's after-window closes
	// and the release-health verdict is FAIL: the env's release_health.fail_on
	// findings, evaluated by the control plane with the same rule as
	// `forge obs check`. It stays silent on PASS and on INCONCLUSIVE.
	PlatformReleaseRegressed = "release-regressed"
	// PlatformServiceAnomaly fires when a service's request rate, error rate
	// or p95 leaves its seasonal baseline: the same hour of the week over the
	// previous 4 weeks (obsquery.EvalAnomalies, over the rpc.server.* metrics,
	// never spans). The control plane evaluates it; its limits (4 MADs, 50
	// requests, a 1 point error-rate rise or a 1.5x p95 rise, 7 days of
	// history) are obsquery.DefaultAnomalyParams, not tunable params. The
	// alert is one per service and release (labels: service, env, release,
	// dedupe_key), with every signal that moved a finding in its why payload,
	// so a summary can quote no signal label.
	PlatformServiceAnomaly = "service-anomaly"
	// PlatformReleaseSkew fires when a service keeps answering pages loaded
	// from another release well after a promotion: from 30 minutes after the
	// env's current promotion, its skewed + outdated calls are at least 5% of
	// the calls whose caller named a release (at least 50 of them) over the
	// last 15 minutes, held for 15 minutes. The signal is the release
	// handshake's forge.rpc.release_skew counter (serverkit, by
	// forge.release.skew), never spans. The control plane evaluates it
	// (control-plane internal/alerting/release_skew.go); its limits are not
	// tunable params. Labels: service, env, release (the one in force);
	// value: the mismatched percentage. `forge obs skew <env>` shows which
	// releases the callers run.
	PlatformReleaseSkew = "release-skew"
)

// Heartbeat is the default id of the check-in monitor (forge.Heartbeat):
// HeartbeatMissed, one instance per heartbeat that is late or whose newest
// check-in failed.
const Heartbeat = "heartbeat"

// The cron default ids. Both read the Kubernetes events the node agent's
// cluster collector ships (customer metadata), so they hold wherever that
// agent runs: Reliant Cloud, or a cluster of the author's own that runs it.
const (
	// CronRunFailed fires while a cron's newest finished run failed: its Job
	// hit its backoff limit (every retry failed), its active deadline, or its
	// pod failure policy.
	CronRunFailed = "cron-run-failed"
	// CronMissedSchedule fires while a cron's newest scheduling event is a
	// start it did not make: a tick past its starting deadline, too many
	// missed ticks to catch up, a Job it could not create, or a schedule or
	// time zone the cluster cannot read.
	CronMissedSchedule = "cron-missed-schedule"
)

// hasIssues reports whether the env has anything that can raise an issue.
func hasIssues(in AlertInput) bool { return len(in.Services) > 0 || hasFrontends(in) }

func hasFrontends(in AlertInput) bool { return len(in.FrontendServices) > 0 }

func hasServices(in AlertInput) bool { return len(in.Services) > 0 }

func hasUptimeChecks(in AlertInput) bool { return len(in.UptimeChecks) > 0 }

func hasCrons(in AlertInput) bool { return len(in.Crons) > 0 }

func hasHeartbeats(in AlertInput) bool { return len(in.Heartbeats) > 0 }

// The defaults. Where the signal is rpc traffic they read the RPC server
// METRICS (rpc.server.calls / .errors / .duration, pkg/observe), never spans:
// metrics are not sampled, while the gateway's tail sampler keeps all error
// traces and a fraction of the rest, so a span count of healthy requests
// reports a fraction of the traffic and a ratio of the two is wrong. The one
// span-based default (frontend errors) counts ERROR spans only, which the tail
// sampler always keeps, and compares them to themselves, so sampling cancels.
// The gateway writes no sample-rate attribute, so there is nothing to weight a
// non-error span count by: see the observability/alerts skill.
var alertDefs = []alertDef{
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "error-rate", Alert: "ServiceErrorRateHigh", Title: "Service error rate above 5%",
			Severity: SeverityCritical, For: "5m", Interval: "1m", Signal: "metrics",
			Params: []AlertParam{
				{"threshold", 0.05, "error ratio (0..1) that fires"},
				{pWindow, 5, "minutes the ratio is computed over"},
				{pMinRequests, 20, "fewer requests than this in the window never fire (a ratio of 1 call is noise)"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} fails {{ $value }} of its requests (server errors / all requests)"},
		applies:     func(in AlertInput) bool { return len(in.Services) > 0 },
		sql:         errorRateSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "p95-latency", Alert: "ServiceLatencyP95High", Title: "Service p95 latency above 1s",
			Severity: SeverityWarning, For: "10m", Interval: "1m", Signal: "metrics",
			Params: []AlertParam{
				{"threshold_seconds", 1, "p95 latency in seconds that fires"},
				{pWindow, 5, "minutes the percentile is computed over"},
				{pMinRequests, 20, "fewer requests than this in the window never fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} p95 latency is {{ $value }}s"},
		applies:     func(in AlertInput) bool { return len(in.Services) > 0 },
		sql:         latencySQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "service-silent", Alert: "ServiceSilent", Title: "A service with steady traffic went quiet",
			// This warning scans a day of traffic and already requires ten minutes of silence.
			Severity: SeverityWarning, For: "0s", Interval: "5m", Signal: "metrics",
			Params: []AlertParam{
				{"silent_minutes", 10, "minutes without a request before it fires"},
				{"min_active_hours", 18, "of the previous 24h, the hours the service must have served requests in to count as steady (a quiet staging service never pages)"},
				{"max_prior_silences", 2, "of the previous 24h, the most gaps of silent_minutes or longer a steady service may have had (a bursty service that is often this quiet never pages)"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} has served no requests for {{ $value }}s, after serving traffic through most of the last day"},
		applies:     func(in AlertInput) bool { return len(in.Services) > 0 },
		sql:         silentSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "frontend-js-errors", Alert: "FrontendJSErrorSpike", Title: "Frontend JS errors spiking against the 1h baseline",
			Severity: SeverityWarning, For: "10m", Interval: "1m", Signal: "traces",
			Params: []AlertParam{
				{"spike_factor", 3, "times the baseline rate that fires"},
				{pWindow, 10, "minutes of the current window"},
				{"baseline_minutes", 60, "minutes before the window that set the baseline rate"},
				{"min_errors", 10, "fewer errors than this in the window never fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} reported {{ $value }} JS errors in the current window, over the spike factor times its baseline"},
		applies:     hasFrontends,
		sql:         frontendErrorsSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "frontend-lcp-poor", Alert: "FrontendLCPPoor", Title: "Frontend Largest Contentful Paint p75 is poor",
			Severity: SeverityInfo, For: "10m", Interval: "5m", Signal: "traces",
			Params: []AlertParam{
				{"threshold_ms", 4000, "p75 LCP in milliseconds that fires (Core Web Vitals call above 4000 poor)"},
				{pWindow, 30, "minutes the percentile is computed over"},
				{pMinSamples, 100, "fewer LCP measurements than this in the window never fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} p75 LCP is {{ $value }} ms, over the poor threshold"},
		applies:     hasFrontends,
		sql:         frontendLCPSQL,
	},
	// The AI defaults (llm-agent-observability §12): a service's GenAI model
	// and tool calls, read from its spans (pkg/obsbuiltin ai_alerts.go, beside
	// the AI hub's dashboards). AI calls come from a project's backends, so
	// they follow services, like release-regressed; an app that calls no
	// model never matches a span, and the bloom filter on span attribute
	// keys keeps the read near free. All warn, never page. The thresholds are
	// conservative on purpose: these run always, on every env, against a
	// signal far noisier than request RED (provider throttling, output
	// length, an agent's retries), so each fires only on what is plainly
	// broken; release health judges the subtler moves across a promotion
	// (ai_error_rate, ai_latency, ai_tool_errors, ai_cost). They are read
	// every 5 minutes or slower: raw spans, not a rollup.
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "ai-error-rate", Alert: "AIErrorRateHigh", Title: "A service's model and tool calls fail more than 10% of the time",
			Severity: SeverityWarning, For: "10m", Interval: "5m", Signal: "traces", Requires: "traces",
			Params: []AlertParam{
				// Provider APIs fail 1-3% of calls in normal operation (429s,
				// 5xx, timeouts), most of it absorbed by SDK retries; a tenth
				// held for 15 minutes plus `for` is an outage or a broken
				// prompt or tool, not that background.
				{obsbuiltin.AIAlertThreshold, 0.1, "failed share (0..1) of model and tool calls that fires; a cancelled call is no failure"},
				{pWindow, 15, "minutes the share is computed over"},
				// As release health's ai_min_calls: one failing conversation
				// of a quiet agent never fires it.
				{obsbuiltin.AIAlertMinCalls, 50, "fewer model and tool calls than this in the window never fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} fails {{ $value }} of its model and tool calls (GenAI spans with an error status, cancellations excepted)"},
		applies:     hasServices,
		sql: func(env string, _ AlertInput, p map[string]float64) string {
			return obsbuiltin.AIErrorRateAlertSQL(env, p)
		},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "ai-tool-errors", Alert: "AIToolErrorRateHigh", Title: "One of an agent's tools fails more than a quarter of its calls",
			Severity: SeverityWarning, For: "10m", Interval: "5m", Signal: "traces", Requires: "traces",
			Params: []AlertParam{
				// Tools fail by design more often than models (a search with
				// no hit, a command exiting non-zero), and an agent recovers
				// from one failed call; a quarter of a tool's calls failing
				// over half an hour is a broken tool.
				{obsbuiltin.AIAlertThreshold, 0.25, "failed share (0..1) of one tool's calls that fires"},
				{pWindow, 30, "minutes the share is computed over: longer than ai-error-rate's, as one tool's calls are fewer"},
				{obsbuiltin.AIAlertMinCalls, 20, "fewer calls of the tool than this in the window never fire"},
			},
		},
		annotations: map[string]string{"summary": "Tool {{ $labels.tool }} of {{ $labels.service }} fails {{ $value }} of its calls"},
		applies:     hasServices,
		sql: func(env string, _ AlertInput, p map[string]float64) string {
			return obsbuiltin.AIToolErrorsAlertSQL(env, p)
		},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "ai-latency", Alert: "AILatencyRegressed", Title: "A service's model calls got twice as slow as in the 2 hours before",
			Severity: SeverityWarning, For: "10m", Interval: "5m", Signal: "traces", Requires: "traces",
			Params: []AlertParam{
				// Release health's 1.5x compares two windows across one known
				// event; an always-on rule sees every drift in provider load
				// and output length, so it waits for a doubling held for
				// `for`.
				{obsbuiltin.AIAlertRatio, 2, "times the baseline p95 that fires"},
				{pWindow, 15, "minutes of the current p95"},
				// Two hours smooths a burst of long answers without spanning
				// the day's traffic cycle.
				{obsbuiltin.AIAlertBaselineMinutes, 120, "minutes before the window that set the baseline p95"},
				{obsbuiltin.AIAlertMinCalls, 50, "fewer model calls than this in the window, or in the baseline, never fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} model-call p95 is {{ $value }} times its p95 over the baseline before it"},
		applies:     hasServices,
		sql: func(env string, _ AlertInput, p map[string]float64) string {
			return obsbuiltin.AILatencyAlertSQL(env, p)
		},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "ai-cost-spike", Alert: "AICostSpike", Title: "A service's model calls spent over 3 times their usual tokens in the last hour",
			// The 60-minute window already smooths, and its 24-hour
			// baseline is the heaviest read here: every 15 minutes, no `for`.
			Severity: SeverityWarning, For: "0s", Interval: "15m", Signal: "traces", Requires: "traces",
			Params: []AlertParam{
				// The busiest hour of a day is rarely past 2-2.5 times the
				// day's hourly mean, so 3 times is beyond the daily cycle: a
				// loop, a runaway agent, or abuse.
				{obsbuiltin.AIAlertSpikeFactor, 3, "times the baseline's mean spend per window that fires"},
				{pWindow, 60, "minutes of current spend"},
				{obsbuiltin.AIAlertBaselineHours, 24, "hours before the window whose mean spend per window is the baseline"},
				// About $0.50-$3 of tokens at mid-tier list prices: a spike
				// smaller than that costs too little to raise.
				{obsbuiltin.AIAlertMinTokens, 200000, "fewer tokens than this in the window never fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} model calls spent {{ $value }} times their usual tokens in the last window (input and output tokens, what providers bill by)"},
		applies:     hasServices,
		sql: func(env string, _ AlertInput, p map[string]float64) string {
			return obsbuiltin.AICostSpikeAlertSQL(env, p)
		},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformNewIssue, Alert: "NewIssue", Title: "A new issue appeared",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "platform",
			Params: []AlertParam{
				{PClientTimeoutMinSessions, 2, "distinct browser sessions a client-side timeout issue (a request the browser gave up on, or a connection stall) must reach before NewIssue fires for it; the issue itself opens at once. 1 pages on first sight like any other issue"},
			},
		},
		annotations: map[string]string{"summary": "New issue in {{ $labels.service }} ({{ $labels.env }}): {{ $labels.title }}. Details: {{ $labels.console_url }}"},
		applies:     hasIssues,
		platform:    []platformRule{{PlatformNewIssue, "NewIssue", SeverityWarning}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformIssueRegressed, Alert: "IssueRegressed", Title: "A resolved issue came back in a later release",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "A resolved issue came back in {{ $labels.service }} ({{ $labels.env }}): {{ $labels.title }}. Details: {{ $labels.console_url }}"},
		applies:     hasIssues,
		platform:    []platformRule{{PlatformIssueRegressed, "IssueRegressed", SeverityWarning}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformIssueSpike, Alert: "IssueSpike", Title: "An issue's error rate is spiking against its previous day",
			Severity: SeverityWarning, For: "0s", Interval: "5m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "Issue spiking in {{ $labels.service }} ({{ $labels.env }}): {{ $labels.title }}, {{ $value }} events/hour, over 5 times its rate the day before. Details: {{ $labels.console_url }}"},
		applies:     hasIssues,
		platform:    []platformRule{{PlatformIssueSpike, "IssueSpike", SeverityWarning}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformReleaseRegressed, Alert: "ReleaseRegressed", Title: "A promoted release made the env worse once its health window closed",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "Release {{ $labels.release }} regressed {{ $labels.env }}: {{ $value }} failing release-health findings after its window closed. Check it: forge obs check {{ $labels.env }} --release {{ $labels.release }}"},
		applies:     func(in AlertInput) bool { return len(in.Services) > 0 },
		platform:    []platformRule{{PlatformReleaseRegressed, "ReleaseRegressed", SeverityWarning}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformServiceAnomaly, Alert: "ServiceAnomaly", Title: "A service's traffic, errors or latency left what is usual for this hour of the week",
			Severity: SeverityWarning, For: "0s", Interval: "5m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }} left what is usual for this hour of the week ({{ $labels.env }}). What moved and against what are in the alert's why payload; to look yourself: forge obs status {{ $labels.env }} --service {{ $labels.service }}"},
		applies:     hasServices,
		platform:    []platformRule{{PlatformServiceAnomaly, "ServiceAnomaly", SeverityWarning}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformReleaseSkew, Alert: "ReleaseSkewSustained", Title: "A service keeps answering pages loaded from another release well after a promotion",
			// The control plane's own values (builtin.go), so a shape that
			// records it and one it injects are one rule.
			Severity: SeverityWarning, For: "15m", Interval: "5m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "{{ $value }}% of {{ $labels.service }}'s requests ({{ $labels.env }}) come from pages loaded from another release than {{ $labels.release }}, 30 minutes or more after it was promoted: open tabs are not reloading, or a pod still runs an old release. The env's Live client releases card shows which releases browsers run"},
		// Every forge service records the handshake (serverkit's Release
		// slot); a caller naming no release is never skewed, so a project
		// without browsers is silent, never wrong.
		applies:  hasServices,
		platform: []platformRule{{PlatformReleaseSkew, "ReleaseSkewSustained", SeverityWarning}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "uptime-check-failing", Alert: "UptimeCheckFailing", AlertNames: []string{"UptimeCheckDown"},
			Title:    "An uptime check failed several probes in a row (warning), then many (critical)",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "metrics", Requires: "metrics",
			Params: []AlertParam{
				{pFailures, 3, "consecutive failed probes that raise UptimeCheckFailing (warning)"},
				{pCriticalFailures, 10, "consecutive failed probes that raise UptimeCheckDown (critical) instead"},
				{pWindow, 30, "minutes of probes considered; keep it above failures times the check's interval"},
				{pMinGroupedChecks, 0, minGroupedChecksDoc},
			},
		},
		annotations: map[string]string{"summary": "{{ if $labels.backend }}Route checks of {{ $labels.backend }} are failing, the longest for {{ $value }} probes in a row{{ else }}{{ $labels.check }} has failed {{ $value }} probes in a row{{ end }}"},
		applies:     func(AlertInput) bool { return true },
		needs:       hasUptimeChecks,
		levels:      []alertLevel{{"UptimeCheckFailing", SeverityWarning, false}, {"UptimeCheckDown", SeverityCritical, true}},
		envScoped:   true,
		sql:         uptimeFailingSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "certificate-expiring", Alert: "CertificateExpiring", AlertNames: []string{"CertificateExpiringSoon"},
			Title:    "A probed certificate expires within 14 days (warning) or 3 days (critical)",
			Severity: SeverityWarning, For: "10m", Interval: "5m", Signal: "metrics", Requires: "metrics",
			Params: []AlertParam{
				{pWarnDays, 14, "days to expiry at or below which CertificateExpiring (warning) fires"},
				{pCriticalDays, 3, "days to expiry at or below which CertificateExpiringSoon (critical) fires instead, an expired certificate included"},
				{pWindow, 30, "minutes of probes considered"},
				{pMinGroupedChecks, 0, minGroupedChecksDoc},
			},
		},
		annotations: map[string]string{"summary": "The certificate {{ or $labels.host $labels.check }} serves expires in {{ $value }} days"},
		applies:     func(AlertInput) bool { return true },
		needs:       hasUptimeChecks,
		levels:      []alertLevel{{"CertificateExpiring", SeverityWarning, false}, {"CertificateExpiringSoon", SeverityCritical, true}},
		envScoped:   true,
		sql:         certificateExpiringSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: TelemetryTargetDown, Alert: telemetryAlertPlaceholder + "TargetDown",
			Title:    "A declared telemetry target's scrape keeps failing (up = 0)",
			Severity: SeverityWarning, For: "5m", Interval: "1m", Signal: "metrics", Requires: "metrics",
			Params: []AlertParam{
				{pWindow, 10, "minutes back the newest scrape result of each endpoint is looked for; keep it above the scrape interval"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }}: scraping {{ $labels.instance }} has failed for 5 minutes (up = 0: the target is down, the scrape times out, or it returns more samples than its sample_limit)"},
		applies:     func(in AlertInput) bool { return slices.ContainsFunc(in.TelemetryTargets, scrapedTarget) },
		perTarget:   scrapedTarget,
		targetSQL:   telemetryTargetDownSQL,
		envScoped:   true,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: TelemetryCheckFailing, Alert: telemetryAlertPlaceholder + "CheckFailing",
			Title:    "A declared telemetry check has not succeeded for 5 minutes",
			Severity: SeverityWarning, For: "5m", Interval: "1m", Signal: "metrics", Requires: "metrics",
			Params: []AlertParam{
				{pWindow, 5, "minutes of probes considered: the check fires when none of them succeeded"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.service }}: the check of {{ $labels.check }} has not succeeded once in the window ({{ $value }} failed probes)"},
		applies:     func(in AlertInput) bool { return slices.ContainsFunc(in.TelemetryTargets, checkedTarget) },
		perTarget:   checkedTarget,
		targetSQL:   telemetryCheckFailingSQL,
		envScoped:   true,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "crash-loop", Alert: "WorkloadCrashLooping", Title: "A container keeps restarting",
			Severity: SeverityCritical, For: "0s", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{"min_restarts", 3, "restarts in the window that fire (the agent reports restarts every 5 minutes)"},
				{pWindow, 10, "minutes the restart growth is measured over"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }} is crash-looping: {{ $value }} restarts (or back-off events) in the last window"},
		applies:     hasServices,
		sql:         crashLoopSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "oom-killed", Alert: "WorkloadOOMKilled", Title: "A container was killed for running out of memory",
			Severity: SeverityCritical, For: "0s", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{pWindow, 10, "minutes a fresh OOM kill stays visible (a container that restarted in the window and last died of OOMKilled)"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }} was OOM-killed"},
		applies:     hasServices,
		sql:         oomKilledSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "memory-near-limit", Alert: "WorkloadMemoryNearLimit", Title: "A container is close to its memory limit",
			Severity: SeverityWarning, For: "10m", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{"threshold", 0.9, "memory / limit ratio (0..1) that fires"},
				{pWindow, 5, "minutes the ratio is averaged over, so a spike does not fire"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }}/{{ $labels.container }} uses {{ $value }} of its memory limit"},
		applies:     hasServices,
		sql:         memoryNearLimitSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "image-pull-failed", Alert: "WorkloadImagePullFailed", Title: "A workload cannot pull its image",
			Severity: SeverityWarning, For: "5m", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{"min_events", 1, "pull-failure events in the window that fire"},
				{pWindow, 15, "minutes of events considered"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }} cannot pull its image ({{ $value }} failure events)"},
		applies:     hasServices,
		sql:         imagePullFailedSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: "evicted", Alert: "WorkloadEvicted", Title: "A pod was evicted",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{"min_events", 1, "eviction events in the window that fire"},
				{pWindow, 15, "minutes of events considered"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }} had {{ $value }} pod evictions"},
		applies:     hasServices,
		sql:         evictedSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: CronRunFailed, Alert: "CronRunFailed", Title: "A cron job's latest scheduled run failed",
			Severity: SeverityCritical, For: "0s", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{pWindow, 1440, "minutes back each cron's newest run outcome is looked for: the alert holds while that run failed, and clears when a later run completes"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }}: its latest scheduled run {{ $labels.reason }} ({{ $value }} failed runs in the window)"},
		applies:     hasCrons,
		sql:         cronRunFailedSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: CronMissedSchedule, Alert: "CronMissedSchedule", Title: "A cron job did not start a scheduled run",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "metadata", Requires: "metadata",
			Params: []AlertParam{
				{pWindow, 1440, "minutes back each cron's newest scheduling event is looked for: the alert holds while it is a missed start, and clears when a later run starts"},
			},
		},
		annotations: map[string]string{"summary": "{{ $labels.workload }} {{ $labels.reason }} ({{ $value }} times in the window)"},
		applies:     hasCrons,
		sql:         cronMissedScheduleSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: Heartbeat, Alert: "HeartbeatMissed", Title: "A job declared as a heartbeat did not check in on time, or its last run failed",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "logs", Requires: "logs",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "{{ $labels.heartbeat }}: {{ if eq $labels.reason \"failed\" }}its latest check-in reported an error{{ else }}no successful check-in for at least {{ humanizeDuration $value }}{{ end }}"},
		applies:     hasHeartbeats,
		envScoped:   true,
		sql:         heartbeatSQL,
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformDeployFailed, Alert: "DeployFailed", Title: "A promoted release did not converge",
			Severity: SeverityCritical, For: "5m", Interval: "1m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "The release promoted to this env failed to converge on {{ $labels.cluster }}: {{ $labels.reason }}"},
		applies:     func(AlertInput) bool { return true },
		platform:    []platformRule{{PlatformDeployFailed, "DeployFailed", SeverityCritical}},
	},
	{
		AlertDefaultInfo: AlertDefaultInfo{
			ID: PlatformQuota, Alert: "ObservabilityQuotaOver100", AlertNames: []string{"ObservabilityQuotaOver150"},
			Title:    "Observability usage is at or over its monthly allowance (warning from 100%, critical from 150%)",
			Severity: SeverityWarning, For: "0s", Interval: "1m", Signal: "platform",
			Params: []AlertParam{},
		},
		annotations: map[string]string{"summary": "This org's observability usage is at {{ $value }}% of its monthly allowance; the gateway is limiting ingest"},
		applies:     func(AlertInput) bool { return true },
		platform:    []platformRule{{PlatformQuota + ":over_100", "ObservabilityQuotaOver100", SeverityWarning}, {PlatformQuota + ":over_150", "ObservabilityQuotaOver150", SeverityCritical}},
	},
}

// AlertDefaultIDs are the ids a forge.Alerts.defaults map may tune.
func AlertDefaultIDs() []string {
	ids := make([]string, 0, len(alertDefs))
	for _, d := range alertDefs {
		ids = append(ids, d.ID)
	}
	return ids
}

// AlertDefaultAlertNames are the rule names the defaults take: a user rule may
// not reuse one.
func AlertDefaultAlertNames() []string {
	names := make([]string, 0, len(alertDefs))
	for _, d := range alertDefs {
		names = append(names, d.Alert)
		names = append(names, d.AlertNames...)
	}
	return names
}

const minGroupedChecksDoc = "deprecated, no effect at any value: route checks always raise one alert per backend (certificates one per host), so neither 0 nor a large number gives one alert per check"

// AlertTuningDeprecations is one line per tuned param that is accepted and no
// longer does anything, for the render to print.
func AlertTuningDeprecations(tuning map[string]AlertTuning) []string {
	var out []string
	for id, t := range tuning {
		if _, set := t.Params[pMinGroupedChecks]; set {
			out = append(out, fmt.Sprintf("alerts.defaults[%q].params[%q] is deprecated and has no effect: route checks always raise one alert per backend (certificates one per host), and no value gives one alert per check. Remove it (removal: v2)", id, pMinGroupedChecks))
		}
	}
	sort.Strings(out)
	return out
}

// ValidateAlertTuning refuses a tuning that names an unknown default or an
// unknown parameter of one, so a typo is an error at render, not a default
// that silently keeps its old threshold.
func ValidateAlertTuning(tuning map[string]AlertTuning) error {
	ids := map[string]alertDef{}
	for _, d := range alertDefs {
		ids[d.ID] = d
	}
	keys := make([]string, 0, len(tuning))
	for id := range tuning {
		keys = append(keys, id)
	}
	sort.Strings(keys)
	for _, id := range keys {
		d, ok := ids[id]
		if !ok {
			return fmt.Errorf("alerts.defaults names %q, which is not a generated default (have: %s)", id, strings.Join(AlertDefaultIDs(), ", "))
		}
		known := map[string]bool{}
		var names []string
		for _, p := range d.Params {
			known[p.Name] = true
			names = append(names, p.Name)
		}
		pk := make([]string, 0, len(tuning[id].Params))
		for name := range tuning[id].Params {
			pk = append(pk, name)
		}
		sort.Strings(pk)
		for _, name := range pk {
			if !known[name] {
				return fmt.Errorf("alerts.defaults[%q].params has %q, which %s does not take (params: %s)", id, name, d.ID, strings.Join(names, ", "))
			}
			v := tuning[id].Params[name]
			if name == pMinGroupedChecks {
				// What v1.50.0 accepted, it still does.
				if v < 0 || v != math.Trunc(v) {
					return fmt.Errorf("alerts.defaults[%q].params[%q] = %v: a number of checks must be a whole number, 0 or more", id, name, v)
				}
				continue
			}
			if v <= 0 {
				return fmt.Errorf("alerts.defaults[%q].params[%q] = %v: a threshold or window must be positive", id, name, v)
			}
			if name == PClientTimeoutMinSessions && v != math.Trunc(v) {
				return fmt.Errorf("alerts.defaults[%q].params[%q] = %v: a number of sessions must be a whole number", id, name, v)
			}
		}
	}
	return nil
}

// AlertDefaults is the catalog for the generated file: every default the input
// applies to, at its default parameters.
func AlertDefaults(in AlertInput) AlertDefaultsDoc {
	doc := AlertDefaultsDoc{Version: AlertDefaultsVersion, Input: in, Defaults: []AlertDefaultInfo{}}
	for _, d := range alertDefs {
		if d.applies(in) {
			doc.Defaults = append(doc.Defaults, d.AlertDefaultInfo)
		}
	}
	return doc
}

// MarshalAlertDefaults is the file's bytes: the catalog for in, with the
// services left to their alertServiceParts.
func MarshalAlertDefaults(in AlertInput) ([]byte, error) {
	doc := AlertDefaults(in)
	doc.Input.Services = nil
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// ParseAlertDefaults reads the generated file: the input without its
// services (ReadAlertInput adds them).
func ParseAlertDefaults(b []byte) (AlertInput, error) {
	var doc AlertDefaultsDoc
	if err := json.Unmarshal(b, &doc); err != nil {
		return AlertInput{}, fmt.Errorf("%s: %w", AlertDefaultsFile, err)
	}
	if doc.Version != AlertDefaultsVersion {
		return AlertInput{}, fmt.Errorf("%s: version %q, this forge reads %q: run `forge generate`", AlertDefaultsFile, doc.Version, AlertDefaultsVersion)
	}
	return doc.Input, nil
}

// ReadAlertInput reads the alert defaults' input forge generate last wrote
// under projectDir: AlertDefaultsFile, with each alertServicePart's Alert as its
// services. ok is false when there is no AlertDefaultsFile — a project that
// has not run `forge generate` since alerting landed has no defaults, which
// is not an error.
func ReadAlertInput(projectDir string) (in AlertInput, ok bool, err error) {
	b, err := os.ReadFile(filepath.Join(projectDir, filepath.FromSlash(AlertDefaultsFile)))
	if errors.Is(err, os.ErrNotExist) {
		return AlertInput{}, false, nil
	}
	if err != nil {
		return AlertInput{}, false, err
	}
	if in, err = ParseAlertDefaults(b); err != nil {
		return AlertInput{}, false, err
	}
	in.Services, err = readAlertServices(projectDir)
	if err != nil {
		return AlertInput{}, false, err
	}
	sort.Slice(in.Services, func(i, j int) bool { return in.Services[i].Name < in.Services[j].Name })
	return in, true, nil
}

// AlertSkip is a default left out of an env's rules, and why.
type AlertSkip struct{ ID, Reason string }

// ResolveAlertDefaults renders the defaults for one env, with the env's tuning
// applied. A default the env disables is left out. Rules come back sorted by
// alert name.
func ResolveAlertDefaults(in AlertInput, env string, tuning map[string]AlertTuning) ([]AlertRule, error) {
	rules, _, err := ResolveAlertDefaultsFor(in, env, tuning, nil)
	return rules, err
}

// ResolveAlertDefaultsFor is ResolveAlertDefaults for an env that opted out of
// the observability categories in disabled. A default that reads a disabled
// category's data has nothing to read, so it is left out and reported as
// skipped, not recorded as a rule that can only ever be empty.
//
// A platform default (deploy-failed, observability-quota) is always recorded,
// because the control plane raises it from its own events: enabled, it is an
// entry carrying the env's `for` and labels; disabled, an entry marked off.
func ResolveAlertDefaultsFor(in AlertInput, env string, tuning map[string]AlertTuning, disabled []string) ([]AlertRule, []AlertSkip, error) {
	return resolveAlertDefaults(in, env, tuning, disabled, func(alertDef) bool { return true })
}

// ResolveEnvAlertDefaultsFor is ResolveAlertDefaultsFor for an env whose
// project has no generated alert defaults (ReadAlertInput's ok is false, as
// for a static site): it resolves only the defaults that read nothing but the
// env's own render (the uptime defaults, from in.UptimeChecks), so such an
// env still records them, and nothing that needs the project's metadata.
func ResolveEnvAlertDefaultsFor(in AlertInput, env string, tuning map[string]AlertTuning, disabled []string) ([]AlertRule, []AlertSkip, error) {
	return resolveAlertDefaults(in, env, tuning, disabled, func(d alertDef) bool { return d.envScoped })
}

func resolveAlertDefaults(in AlertInput, env string, tuning map[string]AlertTuning, disabled []string, include func(alertDef) bool) ([]AlertRule, []AlertSkip, error) {
	if err := ValidateAlertTuning(tuning); err != nil {
		return nil, nil, err
	}
	off := map[string]bool{}
	for _, c := range disabled {
		off[c] = true
	}
	var (
		out     []AlertRule
		skipped []AlertSkip
		// telemetryNamed is each per-target rule's name → its service:
		// TelemetryAlertName folds punctuation, so two accepted services
		// (foo.bar, foo-bar) can name one rule, which is refused below.
		telemetryNamed = map[string]telemetryAlertOrigin{}
	)
	for _, d := range alertDefs {
		if !include(d) || !d.applies(in) || (d.needs != nil && !d.needs(in)) {
			continue
		}
		t, tuned := tuning[d.ID]
		if tuned && !t.Enabled && d.platform == nil {
			continue
		}
		if d.Requires != "" && off[d.Requires] {
			skipped = append(skipped, AlertSkip{ID: d.ID, Reason: "the env opted out of " + d.Requires + " telemetry, so there is nothing for it to read"})
			continue
		}
		params := map[string]float64{}
		for _, p := range d.Params {
			params[p.Name] = p.Default
		}
		for k, v := range t.Params {
			params[k] = v
		}
		if d.platform != nil {
			for _, pr := range d.platform {
				r := AlertRule{
					ID: d.ID, Alert: pr.alert, Expr: PlatformExpr(pr.key, tuned && !t.Enabled) + platformParams(d.Params, params),
					For: d.For, Interval: d.Interval,
					Labels:      map[string]string{"severity": pr.severity},
					Annotations: map[string]string{},
				}
				applyAlertTuning(&r, d, t)
				out = append(out, r)
			}
			continue
		}
		if d.perTarget != nil {
			for _, tt := range in.TelemetryTargets {
				if !d.perTarget(tt) {
					continue
				}
				r := AlertRule{
					ID: d.ID, Alert: TelemetryAlertName(tt.Service, strings.TrimPrefix(d.Alert, telemetryAlertPlaceholder)),
					Expr: d.targetSQL(env, tt, params), For: d.For, Interval: d.Interval,
					Labels:      map[string]string{"severity": d.Severity, "service": tt.Service},
					Annotations: map[string]string{},
				}
				applyAlertTuning(&r, d, t)
				if other, ok := telemetryNamed[r.Alert]; ok && other.service != tt.Service {
					return nil, nil, telemetryNameCollision(r.Alert, other.service, tt.Service)
				}
				telemetryNamed[r.Alert] = telemetryAlertOrigin{service: tt.Service, defaultID: d.ID}
				out = append(out, r)
			}
			continue
		}
		levels := d.levels
		if levels == nil {
			levels = []alertLevel{{d.Alert, d.Severity, false}}
		}
		for _, lv := range levels {
			lp := map[string]float64{}
			for k, v := range params {
				lp[k] = v
			}
			if lv.critical {
				lp[pCritical] = 1
			}
			r := AlertRule{
				ID: d.ID, Alert: lv.alert, Expr: d.sql(env, in, lp),
				For: d.For, Interval: d.Interval,
				Labels:      map[string]string{"severity": lv.severity},
				Annotations: map[string]string{},
			}
			applyAlertTuning(&r, d, t)
			out = append(out, r)
		}
	}
	if err := validateTelemetryDefaultNames(out, telemetryNamed); err != nil {
		return nil, nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alert < out[j].Alert })
	return out, skipped, nil
}

func applyAlertTuning(r *AlertRule, d alertDef, t AlertTuning) {
	for k, v := range d.annotations {
		r.Annotations[k] = v
	}
	if t.For != "" {
		r.For = t.For
	}
	for k, v := range t.Labels {
		r.Labels[k] = v
	}
}

// Track origin separately from labels, which alert tuning may override.
type telemetryAlertOrigin struct {
	service   string
	defaultID string
}

// A per-target name must not be one another default already raises.
func validateTelemetryDefaultNames(rules []AlertRule, named map[string]telemetryAlertOrigin) error {
	for _, r := range rules {
		if origin, ok := named[r.Alert]; ok && r.ID != origin.defaultID {
			return fmt.Errorf("telemetry system %q raises the default alert %q, which the default %s already names; rename the service, or set default_alerts = False on its forge.Telemetry", origin.service, r.Alert, r.ID)
		}
	}
	return nil
}

// telemetryNameCollision is the error for two declared systems whose
// service names TelemetryAlertName folds into one rule name.
func telemetryNameCollision(alert, a, b string) error {
	return fmt.Errorf("telemetry systems %q and %q both raise the default alert %q (its name keeps only the letters and digits of service.name); rename one service, or set default_alerts = False on one of their forge.Telemetry", a, b, alert)
}

// EnvIDPlaceholder stands for the env's id in a rule whose data is stamped with
// the id rather than the env's name: customer metadata, which the node agent
// labels from the namespace. The env id is not known when forge renders, so the
// SQL carries this token and whoever evaluates the rule binds it (BindEnvID
// here, for `forge obs alerts check`; the control plane for a deployed env).
const EnvIDPlaceholder = "{reliant_env_id:String}"

// BindEnvID replaces EnvIDPlaceholder with envID as a quoted literal.
func BindEnvID(expr, envID string) string {
	return strings.ReplaceAll(expr, EnvIDPlaceholder, sqlQuote(envID))
}

// PlatformExpr is the expr a platform default is recorded under; key is
// "<id>" or "<id>:<level>". It is a real
// SELECT that returns no row, so a ClickHouse evaluator that does not know the
// marker finds nothing and never fires; the control plane recognizes the
// comment, binds the env id and evaluates the event itself. `off` records that
// the env disabled the default.
func PlatformExpr(key string, off bool) string {
	m := "SELECT 1 AS value WHERE 0 /* reliant:platform " + key + " env:" + EnvIDPlaceholder
	if off {
		m += " off"
	}
	return m + " */"
}

// PlatformParamsPrefix opens the comment a platform default's tuned params
// travel in, after its marker: `/* reliant:params name=value … */`.
const PlatformParamsPrefix = "/* reliant:params "

// platformParams is the params comment of a platform default: only the params
// the env tuned away from their default, sorted, so an untuned default records
// exactly the bare marker it always has (a control plane that predates the
// params, and its injected built-ins, see one rule). It rides as a SECOND
// comment rather than inside the marker, whose shape older control planes
// match exactly. The control plane holds the same defaults for a missing
// param.
func platformParams(defs []AlertParam, params map[string]float64) string {
	var kv []string
	for _, p := range defs {
		if v, ok := params[p.Name]; ok && v != p.Default {
			kv = append(kv, p.Name+"="+num(v))
		}
	}
	if len(kv) == 0 {
		return ""
	}
	sort.Strings(kv)
	return " " + PlatformParamsPrefix + strings.Join(kv, " ") + " */"
}

// IsPlatformExpr reports whether expr is a recorded platform default.
func IsPlatformExpr(expr string) bool { return strings.Contains(expr, "/* reliant:platform ") }

// ── SQL ──────────────────────────────────────────────────────────────────────
//
// Native ClickHouse SQL against the OpenTelemetry tables the clickhouseexporter
// creates (otel_metrics_sum, otel_metrics_histogram, otel_traces). Every
// statement returns one row per firing instance: the label columns, then
// `value`, and only when the condition holds. Counters are cumulative by
// default, so each series is turned into its increase over the window from the
// differences of consecutive points, treating a drop as a restart (the new
// value is the increase since zero). Series are grouped by their full
// attribute set first, so two replicas never subtract each other.

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func sqlQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func frontendServiceList(in AlertInput) string {
	q := make([]string, len(in.FrontendServices))
	for i, s := range in.FrontendServices {
		q[i] = sqlQuote(s)
	}
	return strings.Join(q, ", ")
}

func rpcServiceList(in AlertInput) string {
	q := make([]string, len(in.Services))
	for i, s := range in.Services {
		q[i] = sqlQuote(s.RPCService)
	}
	return strings.Join(q, ", ")
}

// windowFilter keeps the points a window's increase needs: a cumulative series
// needs one point BEFORE the window to difference against (two minutes back
// covers the SDK's default 60s export interval with one missed export to
// spare), a delta series does not (its points are already increases).
func windowFilter(w float64) string {
	return fmt.Sprintf("((AggregationTemporality = 1 AND TimeUnix >= now() - INTERVAL %s MINUTE) OR (AggregationTemporality != 1 AND TimeUnix >= now() - INTERVAL %s MINUTE - INTERVAL 2 MINUTE))", num(w), num(w))
}

func errorRateSQL(env string, in AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`WITH series AS (
    SELECT ServiceName AS service,
           MetricName AS metric,
           Attributes['error_class'] AS error_class,
           arrayMap(x -> x.2, arraySort(x -> x.1, groupArray((TimeUnix, Value)))) AS vals,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_sum
    WHERE MetricName IN ('rpc.server.calls', 'rpc.server.errors')
      AND %s
      AND ResourceAttributes['deployment.environment.name'] = %s
      AND splitByChar('/', Attributes['procedure'])[2] IN (%s)
    GROUP BY ServiceName, ResourceAttributes, Attributes, MetricName
), increase AS (
    SELECT service, metric, error_class,
           if(temporality = 1, arraySum(vals), arraySum((v, d) -> if(d < 0, v, d), vals, arrayDifference(vals))) AS n
    FROM series
)
SELECT service,
       sumIf(n, metric = 'rpc.server.errors' AND error_class NOT IN ('user', 'canceled')) / sumIf(n, metric = 'rpc.server.calls') AS value
FROM increase
GROUP BY service
HAVING sumIf(n, metric = 'rpc.server.calls') >= %s AND value > %s
ORDER BY service`, windowFilter(p[pWindow]), sqlQuote(env), rpcServiceList(in), num(p[pMinRequests]), num(p["threshold"]))
}

func latencySQL(env string, in AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`WITH series AS (
    SELECT ServiceName AS service,
           ExplicitBounds AS bounds,
           arrayMap(x -> x.2, arraySort(x -> x.1, groupArray((TimeUnix, arrayMap(c -> toFloat64(c), BucketCounts))))) AS snaps,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_histogram
    WHERE MetricName = 'rpc.server.duration'
      AND %s
      AND ResourceAttributes['deployment.environment.name'] = %s
      AND splitByChar('/', Attributes['procedure'])[2] IN (%s)
    GROUP BY ServiceName, ResourceAttributes, Attributes, ExplicitBounds
), increase AS (
    SELECT service, bounds,
           if(temporality = 1,
              arrayReduce('sumForEach', snaps),
              arrayReduce('sumForEach', arrayMap((cur, prev) -> arrayMap((c, q) -> if(c < q, c, c - q), cur, prev),
                                                 arraySlice(snaps, 2), arraySlice(snaps, 1, length(snaps) - 1)))) AS inc
    FROM series
    WHERE length(snaps) >= 2 OR temporality = 1
), merged AS (
    SELECT service, bounds, sumForEach(inc) AS counts FROM increase GROUP BY service, bounds
)
SELECT service,
       quantilePrometheusHistogram(0.95)(le, cum) AS value,
       max(cum) AS requests
FROM (
    SELECT service,
           arrayJoin(arrayZip(arrayPushBack(bounds, inf), arrayCumSum(counts))) AS pair,
           pair.1 AS le, pair.2 AS cum
    FROM merged
)
GROUP BY service
HAVING requests >= %s AND value > %s
ORDER BY service`, windowFilter(p[pWindow]), sqlQuote(env), rpcServiceList(in), num(p[pMinRequests]), num(p["threshold_seconds"]))
}

// silentSQL fires for a steady service whose calls counter has not moved for
// silent_minutes. The project's rpc services decide WHICH services it judges
// (one that served any of them in the window), but liveness counts every call
// the service serves: a service in the env may also serve procedures of a
// package another project owns too (a proxy, a mirrored API), and judging it
// on the project's procedures alone reads a busy server as silent.
// moves holds only the samples where the counter changed, so a quiet period
// is the distance between two consecutive moves: the unchanged snapshots
// exported inside it, and samples never exported, both fall in that distance.
// The current silence (last move to now) is not a prior one.
// A counter that began in the window (StartTimeUnix) moved at its first sample
// too: a new pod's counter is first exported with its first call, already at 1,
// and without this a rollout read as silence until the new pod's second call.
// One that began earlier and is only seen again after a gap did not.
func silentSQL(env string, in AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`WITH moves AS (
    SELECT service, arrayJoin(t) AS t
    FROM (
        SELECT ServiceName AS service,
               arraySort(x -> x.1, groupArray((TimeUnix, Value))) AS pts,
               arrayMap(x -> x.1, pts) AS ts,
               arrayMap(x -> x.2, pts) AS vs,
               if(any(AggregationTemporality) = 1, vs, arrayDifference(vs)) AS moved,
               any(AggregationTemporality) != 1
                   AND min(StartTimeUnix) >= now() - INTERVAL 24 HOUR - INTERVAL %[1]s MINUTE - INTERVAL 1 MINUTE AS began,
               arrayFilter((tm, d) -> d != 0, ts, if(began, arrayPushFront(arrayPopFront(moved), vs[1]), moved)) AS t
        FROM otel_metrics_sum
        WHERE MetricName = 'rpc.server.calls'
          AND TimeUnix >= now() - INTERVAL 24 HOUR - INTERVAL %[1]s MINUTE - INTERVAL 1 MINUTE
          AND ResourceAttributes['deployment.environment.name'] = %[2]s
          AND ServiceName IN (
              SELECT ServiceName
              FROM otel_metrics_sum
              WHERE MetricName = 'rpc.server.calls'
                AND TimeUnix >= now() - INTERVAL 24 HOUR - INTERVAL %[1]s MINUTE - INTERVAL 1 MINUTE
                AND ResourceAttributes['deployment.environment.name'] = %[2]s
                AND splitByChar('/', Attributes['procedure'])[2] IN (%[3]s))
        GROUP BY ServiceName, ResourceAttributes, Attributes
    )
)
SELECT service, dateDiff('second', max(t), now()) AS value
FROM moves
GROUP BY service
HAVING max(t) < now() - INTERVAL %[1]s MINUTE
   AND uniqExactIf(toStartOfHour(t), t < now() - INTERVAL %[1]s MINUTE) >= %[4]s
   AND arrayCount(d -> d >= %[1]s * 60, arrayDifference(arraySort(groupUniqArray(toUInt32(toUnixTimestamp(t)))))) <= %[5]s
ORDER BY service`, num(p["silent_minutes"]), sqlQuote(env), rpcServiceList(in), num(p["min_active_hours"]), num(p["max_prior_silences"]))
}

func frontendErrorsSQL(env string, in AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`SELECT ServiceName AS service,
       countIf(Timestamp >= now() - INTERVAL %[1]s MINUTE) AS value
FROM otel_traces
WHERE ServiceName IN (%[2]s)
  AND Timestamp >= now() - INTERVAL %[1]s MINUTE - INTERVAL %[3]s MINUTE
  AND ResourceAttributes['deployment.environment.name'] = %[4]s
  AND ResourceAttributes['rum.sessionId'] != ''
  AND lower(StatusCode) = 'error'
  AND SpanAttributes['component'] NOT IN ('fetch', 'xml-http-request')
  AND (SpanName != 'console.error' OR has(Events.Name, 'exception'))
GROUP BY ServiceName
HAVING value >= %[5]s
   AND value > %[6]s * countIf(Timestamp < now() - INTERVAL %[1]s MINUTE) * %[1]s / %[3]s
ORDER BY service`, num(p[pWindow]), frontendServiceList(in), num(p["baseline_minutes"]), sqlQuote(env), num(p["min_errors"]), num(p["spike_factor"]))
}

// frontendLCPSQL fires per frontend when the p75 of its LCP web-vitals spans
// (the SDK emits one `webvitals` span per measurement, with the metric as an
// attribute named for it) is over the poor threshold. It reads the p75 the
// Core Web Vitals program grades by, not an average, and needs a minimum
// sample so a handful of slow loads never fires it. It reads the people's
// measurements only: a crawler that renders the page measures it too, and a
// slow one would fire it for nobody (obsquery.BotClientSQL, the same rule
// `forge obs vitals --class human` leaves bots out by; without the flag the
// command counts them).
func frontendLCPSQL(env string, in AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`SELECT ServiceName AS service,
       quantile(0.75)(toFloat64OrZero(SpanAttributes['lcp'])) AS value,
       count() AS samples
FROM otel_traces
WHERE ServiceName IN (%[1]s)
  AND Timestamp >= now() - INTERVAL %[2]s MINUTE
  AND ResourceAttributes['deployment.environment.name'] = %[3]s
  AND ResourceAttributes['rum.sessionId'] != ''
  AND SpanName = 'webvitals'
  AND SpanAttributes['lcp'] != ''
  AND NOT %[6]s
GROUP BY ServiceName
HAVING samples >= %[4]s AND value > %[5]s
ORDER BY service`, frontendServiceList(in), num(p[pWindow]), sqlQuote(env), num(p[pMinSamples]), num(p["threshold_ms"]), obsquery.BotClientSQL())
}

// ── customer metadata ────────────────────────────────────────────────────────
//
// The node agent delivers these (control-plane contract K2): container
// restarts and the last terminated reason on otel_metrics_gauge, memory against
// its limit on the same table, and Kubernetes events as otel_logs rows. They
// carry no deployment.environment.name; the namespace labels stamp
// reliant.env.id, so the SQL is scoped by EnvIDPlaceholder. They are gauges, not
// counters: a restart count is the pod's own number, so growth over a window is
// max - min per series (a replaced pod is a new series, never a decrease). The
// agent samples restarts every 5 minutes, so the window gets one export
// interval of lookback.

const (
	metaEnv      = "ResourceAttributes['reliant.env.id'] = " + EnvIDPlaceholder
	metaWorkload = "ResourceAttributes['k8s.workload.name']"
	// restartLookback is one export interval of the restarts gauge.
	restartLookback = 6
	lastReason      = "if(mapContains(Attributes, 'k8s.container.last_terminated_reason'), Attributes['k8s.container.last_terminated_reason'], ResourceAttributes['k8s.container.last_terminated_reason'])"
)

func restartGrowth(w float64, extra string) string {
	return fmt.Sprintf(`SELECT %[1]s AS workload,
           max(Value) - min(Value) AS grown%[4]s
    FROM otel_metrics_gauge
    WHERE MetricName = 'k8s.container.restarts'
      AND TimeUnix >= now() - INTERVAL %[2]s MINUTE - INTERVAL %[3]d MINUTE
      AND %[5]s
      AND %[1]s != ''
    GROUP BY workload, ResourceAttributes['k8s.container.name'], ResourceAttributes['k8s.pod.uid'], ResourceAttributes['k8s.pod.name']`,
		metaWorkload, num(w), restartLookback, extra, metaEnv)
}

func eventCount(w float64, cond string) string {
	return fmt.Sprintf(`SELECT %[1]s AS workload, count() AS n
    FROM otel_logs
    WHERE Timestamp >= now() - INTERVAL %[2]s MINUTE
      AND %[3]s
      AND %[1]s != ''
      AND (%[4]s)
    GROUP BY workload`, metaWorkload, num(w), metaEnv, cond)
}

const (
	eventReason = "LogAttributes['k8s.event.reason']"
	// A crash loop shows as a BackOff event whose message says the kubelet is
	// restarting a failed container; the same reason on an image pull says
	// "pulling image", which is a different problem.
	crashEvent = eventReason + " = 'CrashLoopBackOff' OR (" + eventReason + " = 'BackOff' AND positionCaseInsensitive(Body, 'restarting') > 0)"
	pullEvent  = eventReason + " IN ('ErrImagePull', 'ImagePullBackOff', 'ErrImageNeverPull', 'InspectFailed') OR (" + eventReason + " IN ('Failed', 'BackOff') AND positionCaseInsensitive(Body, 'pull') > 0 AND positionCaseInsensitive(Body, 'image') > 0)"
	oomEvent   = eventReason + " = 'OOMKilling' OR LogAttributes['k8s.container.last_terminated_reason'] = 'OOMKilled'"
	evictEvent = eventReason + " = 'Evicted'"
)

func crashLoopSQL(_ string, _ AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`WITH grown_restarts AS (
    %s
), backoff_events AS (
    %s
)
SELECT workload, greatest(total_restarts, toFloat64(total_backoffs)) AS value
FROM (
    SELECT workload, sum(grown) AS total_restarts, sum(ev) AS total_backoffs
    FROM (
        SELECT workload, grown, 0 AS ev FROM grown_restarts
        UNION ALL
        SELECT workload, 0 AS grown, n AS ev FROM backoff_events
    )
    GROUP BY workload
)
WHERE total_restarts >= %s OR total_backoffs >= 1
ORDER BY workload`, restartGrowth(p[pWindow], ""), eventCount(p[pWindow], crashEvent), num(p["min_restarts"]))
}

func oomKilledSQL(_ string, _ AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`WITH grown_restarts AS (
    %s
), oom_events AS (
    %s
)
SELECT workload, max(oom) AS value
FROM (
    SELECT workload, grown AS oom FROM grown_restarts WHERE grown > 0 AND reason = 'OOMKilled'
    UNION ALL
    SELECT workload, toFloat64(n) AS oom FROM oom_events
)
GROUP BY workload
ORDER BY workload`, restartGrowth(p[pWindow], ",\n           argMax("+lastReason+", TimeUnix) AS reason"), eventCount(p[pWindow], oomEvent))
}

func memoryNearLimitSQL(_ string, _ AlertInput, p map[string]float64) string {
	return fmt.Sprintf(`SELECT workload, container, max(used) AS value
FROM (
    SELECT %[1]s AS workload,
           ResourceAttributes['k8s.container.name'] AS container,
           avg(Value) AS used
    FROM otel_metrics_gauge
    WHERE MetricName = 'k8s.container.memory_limit_utilization'
      AND TimeUnix >= now() - INTERVAL %[2]s MINUTE
      AND %[3]s
      AND %[1]s != ''
    GROUP BY workload, container, ResourceAttributes['k8s.pod.uid'], ResourceAttributes['k8s.pod.name']
)
GROUP BY workload, container
HAVING value > %[4]s
ORDER BY workload, container`, metaWorkload, num(p[pWindow]), metaEnv, num(p["threshold"]))
}

func eventRuleSQL(cond string) func(string, AlertInput, map[string]float64) string {
	return func(_ string, _ AlertInput, p map[string]float64) string {
		return fmt.Sprintf(`SELECT workload, n AS value
FROM (
    %s
)
WHERE n >= %s
ORDER BY workload`, eventCount(p[pWindow], cond), num(p["min_events"]))
	}
}

var (
	imagePullFailedSQL = eventRuleSQL(pullEvent)
	evictedSQL         = eventRuleSQL(evictEvent)
)

// The cron defaults read the events of two kinds of object, as the node agent
// names them (control-plane otel_agent.k, transform/events_identity): a
// CronJob's own events carry the CronJob's name, which is the cron's workload
// name; a run's Job events carry the Job's, which the CronJob controller
// makes "<cronjob>-<scheduled time in minutes since the epoch>".
const (
	eventObjectKind = "if(mapContains(LogAttributes, 'k8s.object.kind'), LogAttributes['k8s.object.kind'], ResourceAttributes['k8s.object.kind'])"
	// The event's object name survives workload enrichment/renaming. Older
	// collectors only supplied the workload name, so retain that fallback.
	eventObjectName = "coalesce(nullIf(LogAttributes['k8s.object.name'], ''), nullIf(ResourceAttributes['k8s.object.name'], ''), " + metaWorkload + ")"
	// k8sattributes can supply the owning CronJob even for a Job whose name
	// does not follow the scheduled-run convention (for example a manual run).
	eventCronOwner = "coalesce(nullIf(LogAttributes['k8s.cronjob.name'], ''), ResourceAttributes['k8s.cronjob.name'])"
	// cronRunSuffix is a cron run's Job-name suffix: decimal minutes since
	// the epoch, with no fixed digit count, never a standalone Job's hex spec hash.
	cronRunSuffix = "-[0-9]+$"
)

// cronOutcome is one event reason a cron default reads, and how its summary
// says it.
type cronOutcome struct{ reason, words string }

var (
	// cronRunOutcomes are the Job controller's terminal events, success first.
	cronRunOutcomes = []cronOutcome{
		{jobEventCompleted, "completed"},
		{"BackoffLimitExceeded", "failed after exhausting its retries"},
		{"DeadlineExceeded", "ran past its time limit"},
		{"PodFailurePolicy", "was failed by its pod failure policy"},
	}
	// cronScheduleOutcomes are the CronJob controller's scheduling events, a
	// started run first.
	cronScheduleOutcomes = []cronOutcome{
		{jobEventCreated, "started a run"},
		{"MissSchedule", "missed a scheduled run: it could not start within its starting deadline"},
		{"TooManyMissedTimes", "missed too many scheduled runs to catch up"},
		{"FailedCreate", "could not create the Job for a scheduled run"},
		{"InvalidSchedule", "has a schedule the cluster cannot parse, so it never runs"},
		{"UnknownTimeZone", "names a time zone the cluster does not know, so it never runs"},
	}
)

// cronRunFailedSQL fires per cron whose newest Job outcome in the window is a
// failure. A run that completes later clears it, so a daily cron's failure
// holds until the next day's run succeeds, not for a fixed window.
func cronRunFailedSQL(_ string, in AlertInput, p map[string]float64) string {
	cronName := "if(" + eventCronOwner + " != '', " + eventCronOwner + ", if(match(" + eventObjectName + ", '" + cronRunSuffix + "'), replaceRegexpOne(" + eventObjectName + ", '" + cronRunSuffix + "', ''), ''))"
	cronOf := "tupleElement(arrayFirst(c -> has(c.2, " + cronName + "), cron_identity), 1)"
	return cronLatestSQL(in, p[pWindow], "Job", cronOf, cronRunOutcomes)
}

// cronMissedScheduleSQL fires per cron whose newest scheduling event in the
// window is a start it did not make. The next run it starts clears it. A
// suspended cron (the owner's stop, or a lapsed hosted org) schedules nothing
// and so emits none of these.
func cronMissedScheduleSQL(_ string, in AlertInput, p map[string]float64) string {
	cronOf := "tupleElement(arrayFirst(c -> has(c.2, " + eventObjectName + "), cron_identity), 1)"
	return cronLatestSQL(in, p[pWindow], "CronJob", cronOf, cronScheduleOutcomes)
}

// cronLatestSQL is one row per cron of the project whose newest event among
// outcomes (on objects of kind) is not outcomes[0], the good one: workload is
// the cron's forge name, reason that newest event in words, value how many
// bad events the window holds. cronOf maps an event to its cron through the
// cron_identity tuples (empty for anything else).
func cronLatestSQL(in AlertInput, window float64, kind, cronOf string, outcomes []cronOutcome) string {
	rows := make([]string, len(in.Crons))
	for i, c := range in.Crons {
		ws := make([]string, len(c.Workloads))
		for j, w := range c.Workloads {
			ws[j] = sqlQuote(w)
		}
		rows[i] = "(" + sqlQuote(c.Name) + ", [" + strings.Join(ws, ", ") + "])"
	}
	reasons := make([]string, len(outcomes))
	words := make([]string, 0, 2*len(outcomes))
	for i, o := range outcomes {
		reasons[i] = sqlQuote(o.reason)
		if i > 0 {
			words = append(words, "latest = "+sqlQuote(o.reason), sqlQuote(o.words))
		}
	}
	return fmt.Sprintf(`SELECT workload, multiIf(%[1]s, latest) AS reason, value
FROM (
    SELECT workload, argMax(event, at) AS latest, countIf(event != %[2]s) AS value
    FROM (
        WITH [%[3]s] AS cron_identity
        SELECT %[4]s AS workload, LogAttributes['k8s.event.reason'] AS event, Timestamp AS at
        FROM otel_logs
        WHERE Timestamp >= now() - INTERVAL %[5]s MINUTE
          AND %[6]s
          AND LogAttributes['k8s.event.reason'] IN (%[7]s)
          AND %[8]s = %[9]s
    )
    WHERE workload != ''
    GROUP BY workload
)
WHERE latest != %[2]s
ORDER BY workload`, strings.Join(words, ", "), reasons[0], strings.Join(rows, ", "), cronOf, num(window), metaEnv,
		strings.Join(reasons, ", "), eventObjectKind, sqlQuote(kind))
}

// The check-in record (forge obs checkin): an OTLP log record whose
// attributes name the heartbeat and how its run ended.
const (
	CheckinNameAttr   = "checkin.name"
	CheckinStatusAttr = "checkin.status"
	CheckinOK         = "ok"
	CheckinError      = "error"
)

// heartbeatSQL is one row per declared heartbeat that is late (no ok
// check-in within every + grace, or since its last scheduled run once grace
// has passed: reason missed) or whose newest check-in is an error (reason
// failed). value is the seconds since its last ok check-in, or the whole
// lookback when there was none in it. A heartbeat with no check-in at all
// joins as no row (the epoch, or NULL under join_use_nulls), so it is missed.
//
// Each heartbeat's budget is how far back its last ok check-in may be: a
// constant for every, and for a schedule an expression of now()
// (HeartbeatSchedule.dueBudgetSQL), so the same rule follows the schedule.
func heartbeatSQL(env string, in AlertInput, _ map[string]float64) string {
	rows := make([]string, len(in.Heartbeats))
	names := make([]string, len(in.Heartbeats))
	var longest int64
	for i, h := range in.Heartbeats {
		budget := strconv.FormatInt(int64((h.Every+h.Grace)/time.Second), 10)
		reach := h.Every + h.Grace
		if h.Schedule != nil {
			budget = h.Schedule.dueBudgetSQL(h.Grace)
			reach = h.Schedule.MaxGap + h.Grace + heartbeatCheckinSkew
		}
		longest = max(longest, int64(reach/time.Second))
		rows[i] = "(" + sqlQuote(h.Name) + ", " + budget + ")"
		names[i] = sqlQuote(h.Name)
	}
	// The lookback holds every budget, plus an hour so a check-in at the
	// edge of the longest is still seen.
	lookback := longest + 3600
	return fmt.Sprintf(`SELECT heartbeat,
       if(ok_at < now() - toIntervalSecond(budget), 'missed', 'failed') AS reason,
       least(dateDiff('second', ok_at, now()), %[1]d) AS value
FROM (
    SELECT h.heartbeat AS heartbeat, h.budget AS budget,
           ifNull(c.last_ok, toDateTime64(0, 9)) AS ok_at,
           ifNull(c.last_error, toDateTime64(0, 9)) AS error_at
    FROM (
        SELECT tupleElement(d, 1) AS heartbeat, tupleElement(d, 2) AS budget
        FROM (SELECT arrayJoin([%[2]s]) AS d)
    ) AS h
    LEFT JOIN (
        SELECT LogAttributes[%[3]s] AS name,
               maxIf(Timestamp, LogAttributes[%[4]s] = %[5]s) AS last_ok,
               maxIf(Timestamp, LogAttributes[%[4]s] = %[6]s) AS last_error
        FROM otel_logs
        WHERE Timestamp >= now() - INTERVAL %[1]d SECOND
          AND LogAttributes[%[3]s] IN (%[7]s)
          AND ResourceAttributes['deployment.environment.name'] = %[8]s
        GROUP BY name
    ) AS c ON c.name = h.heartbeat
)
WHERE ok_at < now() - toIntervalSecond(budget) OR error_at > ok_at
ORDER BY heartbeat`, lookback, strings.Join(rows, ", "), sqlQuote(CheckinNameAttr), sqlQuote(CheckinStatusAttr),
		sqlQuote(CheckinOK), sqlQuote(CheckinError), strings.Join(names, ", "), sqlQuote(env))
}
