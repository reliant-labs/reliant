package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/obsdash"
	"github.com/reliant-labs/forge/pkg/alerting"
	"github.com/reliant-labs/forge/pkg/release"
)

// AlertsEntity mirrors kcl/schema.k Observability.alerts as render.k projects it.
type AlertsEntity struct {
	Rules    []AlertRuleEntity             `json:"rules"`
	Defaults map[string]AlertDefaultEntity `json:"defaults"`
	Routes   []AlertRouteEntity            `json:"routes"`
	// Receivers are the local stack's (forge.AlertReceiver); a hosted env's
	// receivers live in the control plane.
	Receivers []AlertReceiverEntity `json:"receivers"`
	// Heartbeats are the env's check-in monitors (forge.Heartbeat).
	Heartbeats []AlertHeartbeatEntity `json:"heartbeats,omitempty"`
}

// AlertHeartbeatEntity is one forge.Heartbeat: durations as KCL checked them,
// and either every or a cron schedule in a timezone.
type AlertHeartbeatEntity struct {
	Name     string `json:"name"`
	Every    string `json:"every"`
	Grace    string `json:"grace"`
	Schedule string `json:"schedule,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

// alertHeartbeats parses the env's heartbeats' durations and schedules.
func alertHeartbeats(decl *AlertsEntity) ([]obsdash.AlertHeartbeat, error) {
	var out []obsdash.AlertHeartbeat
	for _, h := range decl.Heartbeats {
		grace, err := time.ParseDuration(h.Grace)
		if err != nil {
			return nil, fmt.Errorf("observability.alerts: heartbeat %q: grace: %w", h.Name, err)
		}
		hb := obsdash.AlertHeartbeat{Name: h.Name, Grace: grace}
		if h.Schedule != "" {
			if hb.Schedule, err = obsdash.ParseHeartbeatSchedule(h.Schedule, h.Timezone); err != nil {
				return nil, fmt.Errorf("observability.alerts: heartbeat %q: %w", h.Name, err)
			}
		} else if hb.Every, err = time.ParseDuration(h.Every); err != nil {
			return nil, fmt.Errorf("observability.alerts: heartbeat %q: every: %w", h.Name, err)
		}
		out = append(out, hb)
	}
	return out, nil
}

// AlertReceiverEntity is one forge.AlertReceiver.
type AlertReceiverEntity struct {
	Name             string   `json:"name"`
	Type             string   `json:"type"`
	URL              string   `json:"url,omitempty"`
	Secret           string   `json:"secret,omitempty"`
	Channel          string   `json:"channel,omitempty"`
	Severities       []string `json:"severities"`
	AlwaysAlertnames []string `json:"always_alertnames"`
}

// AlertRuleEntity is one forge.AlertRule, severity already defaulted.
type AlertRuleEntity struct {
	Alert         string            `json:"alert"`
	Expr          string            `json:"expr"`
	For           string            `json:"for"`
	Interval      string            `json:"interval"`
	KeepFiringFor string            `json:"keep_firing_for,omitempty"`
	Labels        map[string]string `json:"labels"`
	Annotations   map[string]string `json:"annotations"`
	Enabled       bool              `json:"enabled"`
}

// AlertDefaultEntity is one forge.AlertDefault.
type AlertDefaultEntity struct {
	Enabled bool               `json:"enabled"`
	Labels  map[string]string  `json:"labels"`
	For     string             `json:"for,omitempty"`
	Params  map[string]float64 `json:"params"`
}

// AlertRouteEntity is one forge.AlertRoute.
type AlertRouteEntity struct {
	Match    map[string]string `json:"match"`
	Receiver string            `json:"receiver"`
	Continue bool              `json:"continue"`
}

// alertDefaultsInput reads the project's generated alert defaults. A
// project that has not run `forge generate` since alerting landed has none:
// that is no defaults, not an error, because the env's own rules still stand.
func alertDefaultsInput(projectDir string) (obsdash.AlertInput, bool, error) {
	return obsdash.ReadAlertInput(projectDir)
}

// alertTuning is how the env tunes the generated defaults, validated. A tuned
// param that no longer has an effect is reported on warn, which may be nil.
func alertTuning(warn io.Writer, envName string, decl *AlertsEntity) (map[string]obsdash.AlertTuning, error) {
	tuning := map[string]obsdash.AlertTuning{}
	for id, d := range decl.Defaults {
		tuning[id] = obsdash.AlertTuning{Enabled: d.Enabled, Labels: d.Labels, For: d.For, Params: d.Params}
	}
	if err := obsdash.ValidateAlertTuning(tuning); err != nil {
		return nil, err
	}
	if warn != nil {
		for _, d := range obsdash.AlertTuningDeprecations(tuning) {
			fmt.Fprintf(warn, "Warning (deprecated): env %s: %s\n", envName, d)
		}
	}
	return tuning, nil
}

// resolveShapeAlerts is the env's alert rules as the release shape records
// them: its own enabled rules plus the generated defaults it did not disable,
// and its routes (the in-app + Slack fan-out when it declares none).
//
// The defaults watch the project's own services and those of every other
// forge project the env deploys workloads from, read at the revision this
// project pins it to (composedAlertSources). A composed source whose
// inventory cannot be read is reported on warn, which may be nil.
//
// An env with uptime checks records the uptime defaults over them even when
// the project has no generated defaults (a static site): they read only the
// env's render.
//
// An env whose observability is off or undeclared evaluates nothing, so it
// records nothing.
func resolveShapeAlerts(ctx context.Context, warn io.Writer, projectDir, envName string, e *KCLEntities) ([]release.ShapeAlert, []release.ShapeAlertRoute, error) {
	if e == nil || e.Observability == nil || !e.Observability.Enabled {
		return nil, nil, nil
	}
	decl := e.Observability.Alerts
	if decl == nil {
		decl = &AlertsEntity{}
	}
	in, have, err := alertDefaultsInput(projectDir)
	if err != nil {
		return nil, nil, err
	}
	tuning, err := alertTuning(warn, envName, decl)
	if err != nil {
		return nil, nil, err
	}
	var disabled []string
	if e.Observability.Policy != nil {
		disabled = e.Observability.Policy.Disabled
	}
	uptimeChecks, uptimeBackends := uptimeCheckNames(e), uptimeCheckBackends(e)
	telemetryTargets := obsdash.AlertTelemetryTargetsOf(e.Telemetry)
	heartbeats, err := alertHeartbeats(decl)
	if err != nil {
		return nil, nil, err
	}
	remediation, policies := remediationAlerting(e)
	var clusters []string
	for _, p := range policies {
		clusters = append(clusters, p.Cluster)
	}
	var defaults []obsdash.AlertRule
	if have {
		sources, notes, err := composedAlertSources(ctx, projectDir, e)
		if err != nil {
			return nil, nil, err
		}
		if warn != nil {
			for _, n := range notes {
				fmt.Fprintf(warn, "warning: %s\n", n)
			}
		}
		composed, err := composedAlertServices(sources)
		if err != nil {
			return nil, nil, err
		}
		in.Services = obsdash.ComposeAlertServices(in.Services, composed...)
		in.UptimeChecks = uptimeChecks
		in.UptimeBackends = uptimeBackends
		in.TelemetryTargets = telemetryTargets
		in.Remediation = remediation
		in.RemediationClusters = clusters
		in.Heartbeats = heartbeats
		if defaults, _, err = obsdash.ResolveAlertDefaultsFor(in, envName, tuning, disabled); err != nil {
			return nil, nil, err
		}
	} else if len(uptimeChecks) > 0 || len(telemetryTargets) > 0 || remediation || len(heartbeats) > 0 {
		// No generated defaults (a static site, an app forge only monitors),
		// but the uptime, declared-telemetry, remediation and heartbeat
		// defaults read only the env's own render.
		if defaults, _, err = obsdash.ResolveEnvAlertDefaultsFor(obsdash.AlertInput{UptimeChecks: uptimeChecks, UptimeBackends: uptimeBackends, TelemetryTargets: telemetryTargets, Remediation: remediation, RemediationClusters: clusters, Heartbeats: heartbeats}, envName, tuning, disabled); err != nil {
			return nil, nil, err
		}
	}

	var out []release.ShapeAlert
	taken := map[string]bool{}
	for _, r := range decl.Rules {
		if !r.Enabled {
			continue
		}
		if err := alerting.ValidateAnnotations(r.Annotations); err != nil {
			return nil, nil, fmt.Errorf("observability.alerts: rule %q: %w", r.Alert, err)
		}
		out = append(out, release.ShapeAlert{
			Alert: r.Alert, Expr: r.Expr, For: r.For, Interval: r.Interval, KeepFiringFor: r.KeepFiringFor,
			Labels: r.Labels, Annotations: r.Annotations, Source: release.AlertSourceUser,
		})
		taken[r.Alert] = true
	}
	// The SLOs' burn-rate alerts are rules the env's SLOs declare: a rule of
	// the env's own may not take one's name.
	burns, err := sloBurnAlerts(envName, e)
	if err != nil {
		return nil, nil, fmt.Errorf("slos: %w", err)
	}
	for _, b := range burns {
		if taken[b.Alert] {
			return nil, nil, fmt.Errorf("observability.alerts: rule %q reuses the name of the burn-rate alert of slo %q; rename the rule", b.Alert, b.Labels[obsdash.SloLabel])
		}
		out = append(out, b)
		taken[b.Alert] = true
	}
	for _, name := range obsdash.AlertDefaultAlertNames() {
		if taken[name] {
			return nil, nil, fmt.Errorf("observability.alerts: rule %q reuses the name of a generated default; rename it, or tune the default with Alerts.defaults", name)
		}
	}
	for _, d := range defaults {
		// A telemetry default is named for its system (<Service>TargetDown):
		// a rule of the env's own may have taken that name.
		if taken[d.Alert] {
			return nil, nil, fmt.Errorf("observability.alerts: rule %q reuses the name of the generated default %s; rename it, or set default_alerts = False on that system's forge.Telemetry", d.Alert, d.ID)
		}
		out = append(out, release.ShapeAlert{
			Alert: d.Alert, Expr: d.Expr, For: d.For, Interval: d.Interval,
			Labels: d.Labels, Annotations: d.Annotations, Source: release.AlertSourceDefault, DefaultID: d.ID,
		})
	}
	if len(out) == 0 {
		return nil, nil, nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Alert < out[j].Alert })

	var routes []release.ShapeAlertRoute
	for _, r := range decl.Routes {
		routes = append(routes, release.ShapeAlertRoute{Match: r.Match, Receiver: r.Receiver, Continue: r.Continue})
	}
	if len(routes) == 0 {
		routes = defaultAlertRoutes()
	}
	return out, append(remediationRoutes(out, policies), routes...), nil
}

// remediationAlerting keeps the active policies and their cluster-to-receiver
// associations in declared order.
func remediationAlerting(e *KCLEntities) (armed bool, policies []MLRemediationOutput) {
	for _, p := range e.MLRemediation {
		if p.Mode == "" || p.Mode == "off" {
			continue
		}
		policies = append(policies, p)
	}
	return len(policies) > 0, policies
}

// remediationRoutes routes each recorded default to that cluster's notify
// receivers. Only the last receiver for the same cluster stops routing. A
// cluster without notify falls through to the env's routes.
func remediationRoutes(alerts []release.ShapeAlert, policies []MLRemediationOutput) []release.ShapeAlertRoute {
	recorded := map[string]bool{}
	for _, a := range alerts {
		if a.Source == release.AlertSourceDefault {
			recorded[a.Alert] = true
		}
	}
	var out []release.ShapeAlertRoute
	for _, name := range obsdash.MLRemediationAlertNames {
		if !recorded[name] {
			continue
		}
		for _, p := range policies {
			var notify []string
			seen := map[string]bool{}
			for _, r := range p.Notify {
				if !seen[r] {
					seen[r] = true
					notify = append(notify, r)
				}
			}
			for i, r := range notify {
				out = append(out, release.ShapeAlertRoute{Match: map[string]string{"alertname": name, "cluster_id": p.Cluster}, Receiver: r, Continue: i < len(notify)-1})
			}
		}
	}
	return out
}

// runbookConsole is the console an env's alert links point into: the obs
// verbs' base (FORGE_CONSOLE_URL, then forge.yaml monitoring.console_url),
// else the web app of the env's control plane (cloud.WebAppBase: Reliant's
// for Reliant cloud, none for one forge cannot know), and the project from
// forge.yaml `name`. Zero (no links) for an env on no control plane: its
// alerts are evaluated where no console runs.
func runbookConsole(projectDir string, e *KCLEntities) cloud.Console {
	if e == nil || e.ControlPlane == nil {
		return cloud.Console{}
	}
	cfg, err := config.LoadProjectDir(projectDir)
	if err != nil || cfg == nil {
		return cloud.Console{}
	}
	configured := ""
	if cfg.Monitoring != nil {
		configured = cfg.Monitoring.ConsoleURL
	}
	base := cloud.WebAppBase(e.ControlPlane.Endpoint)
	if strings.TrimSpace(os.Getenv(cloud.ConsoleURLEnv)) != "" || strings.TrimSpace(configured) != "" {
		base = cloud.ConsoleBase(configured)
	}
	if base == "" {
		return cloud.Console{}
	}
	return cloud.NewConsole(base, cfg.Name)
}

// fillRunbookURLs gives every alert that sets no runbook_url annotation one:
// the console's runbook view for its rule ID (a default's ID, else the
// rule's name), which shows the pages bound to it. A rule's own runbook_url
// is kept. A zero console or a reader without a working console view fills nothing.
func fillRunbookURLs(alerts []release.ShapeAlert, console cloud.Console, env string, reader *release.BundleReader) {
	if !console.OK() || reader == nil || !reader.Supports(release.CapabilityServesRunbookView) {
		return
	}
	for i := range alerts {
		a := &alerts[i]
		if strings.TrimSpace(a.Annotations[alerting.AnnotationRunbookURL]) != "" {
			continue
		}
		id := a.DefaultID
		if id == "" {
			id = a.Alert
		}
		annotations := make(map[string]string, len(a.Annotations)+1)
		for k, v := range a.Annotations {
			annotations[k] = v
		}
		annotations[alerting.AnnotationRunbookURL] = console.Runbooks(env, id)
		a.Annotations = annotations
	}
}

// uptimeCheckNames are the names of the env's uptime checks that arm the
// uptime alert defaults, in the order the render resolved them: a check
// declared with default_alerts = False is probed and recorded but never read
// by an alert.
func uptimeCheckNames(e *KCLEntities) []string {
	var out []string
	for _, c := range e.UptimeChecks {
		if c.AlertsArmed() {
			out = append(out, c.Name)
		}
	}
	return out
}

// uptimeCheckBackends are the backend and host of each armed check that
// records a backend (a route check), by name: what the uptime defaults group
// a backend's failing checks, and a host's certificate, by.
func uptimeCheckBackends(e *KCLEntities) map[string]obsdash.AlertUptimeBackend {
	var out map[string]obsdash.AlertUptimeBackend
	for _, c := range e.UptimeChecks {
		if !c.AlertsArmed() || c.Backend == "" {
			continue
		}
		var host string
		if u, err := url.Parse(c.URL); err == nil {
			host = u.Hostname()
		}
		if out == nil {
			out = map[string]obsdash.AlertUptimeBackend{}
		}
		out[c.Name] = obsdash.AlertUptimeBackend{Backend: c.Backend, Host: host}
	}
	return out
}

// defaultAlertRoutes is where alerts go until the author routes them: in-app
// notifications, then Slack. Never a pager.
func defaultAlertRoutes() []release.ShapeAlertRoute {
	return []release.ShapeAlertRoute{
		{Receiver: release.AlertReceiverInApp, Continue: true},
		{Receiver: release.AlertReceiverSlack},
	}
}

// alertSummary is one line per rule for `forge env shape` and
// `forge obs alerts check`.
func alertSummary(a release.ShapeAlert) string {
	return fmt.Sprintf("%s [%s, %s, for %s, every %s]", a.Alert, a.Labels["severity"], a.Source, orDash(a.For), orDash(a.Interval))
}
