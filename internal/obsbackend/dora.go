package obsbackend

// DORA delivery metrics over the control plane. The four figures are computed
// once, by the control plane's DeliveryInsightsService GetDoraMetrics, from
// its release ledger (deploy_promotions and deploy_releases, in Postgres) and,
// for the alert-based time to restore, its alert history. It is the read the
// console's delivery panel (dashspec.KindDelivery) makes, so `forge obs dora`
// and that panel agree by construction: forge never recomputes a figure, and
// every value travels with the definition string that produced it. The wire
// shapes are declared locally (protojson: camelCase, a Duration as "1.5s");
// the field names are those of control-plane
// proto/services/delivery_insights/v1.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"
)

const procGetDoraMetrics = "controlplane.v1.DeliveryInsightsService/GetDoraMetrics"

// MaxDoraRange is the longest range GetDoraMetrics measures.
const MaxDoraRange = 366 * 24 * time.Hour

// MaxDoraFailureWindowHours bounds the change-failure window (N).
const MaxDoraFailureWindowHours = 168

// doraConcurrency bounds the GetDoraMetrics calls one bucketed read has in
// flight.
const doraConcurrency = 4

// DoraBy is how a DORA read splits its range into windows.
type DoraBy string

// The groupings of `forge obs dora --by`. DoraByNone measures the range as
// one window.
const (
	DoraByNone  DoraBy = ""
	DoraByDay   DoraBy = "day"
	DoraByWeek  DoraBy = "week"
	DoraByMonth DoraBy = "month"
)

// ParseDoraBy reads a --by value.
func ParseDoraBy(s string) (DoraBy, error) {
	switch by := DoraBy(strings.ToLower(strings.TrimSpace(s))); by {
	case DoraByNone, DoraByDay, DoraByWeek, DoraByMonth:
		return by, nil
	}
	return "", Wrong("--by %q: use day, week or month", s)
}

// DoraWindows splits rng into the windows by names, oldest first: calendar
// days, ISO weeks (Monday) or months, in UTC. The first and last windows are
// cut to rng, so a window can be shorter than its unit; its per-day figure
// is over its own length. DoraByNone is rng itself.
func DoraWindows(rng Range, by DoraBy) []Range {
	from, to := rng.From.UTC(), rng.To.UTC()
	if by == DoraByNone || !to.After(from) {
		return []Range{{From: from, To: to}}
	}
	var out []Range
	for start := from; start.Before(to); {
		end := doraNextBoundary(start, by)
		if end.After(to) {
			end = to
		}
		out = append(out, Range{From: start, To: end})
		start = end
	}
	return out
}

// doraNextBoundary is the first unit boundary after t.
func doraNextBoundary(t time.Time, by DoraBy) time.Time {
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	switch by {
	case DoraByWeek:
		// ISO weeks start on Monday.
		back := (int(day.Weekday()) + 6) % 7
		return day.AddDate(0, 0, 7-back)
	case DoraByMonth:
		return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	default:
		return day.AddDate(0, 0, 1)
	}
}

// DoraRequest is one `forge obs dora` read.
type DoraRequest struct {
	// Project narrows the env lookup on the control plane, as every read's
	// scope does; "" is not narrowed.
	Project string
	// Windows are measured one GetDoraMetrics call each, in order.
	Windows []Range
	// FailureWindowHours is N, the hours within which a rollback marks a
	// deployment failed. 0 is the control plane's default (24), which is
	// what the console's delivery panel uses.
	FailureWindowHours int
}

// DoraResult is one DoraMetrics per requested window, in request order.
type DoraResult struct {
	Windows []DoraMetrics
}

// DoraMetrics is GetDoraMetricsResponse: the four figures over one window,
// each with its definition. A duration is in seconds; an unset one (nothing
// measured) is absent, never zero.
type DoraMetrics struct {
	From               time.Time `json:"from"`
	To                 time.Time `json:"to"`
	FailureWindowHours int       `json:"failure_window_hours"`
	// Environments is how many environments the figures span.
	Environments        int                `json:"environments"`
	DeploymentFrequency DoraFrequency      `json:"deployment_frequency"`
	LeadTime            DoraLeadTime       `json:"lead_time"`
	ChangeFailureRate   DoraChangeFailure  `json:"change_failure_rate"`
	TimeToRestore       DoraTimeToRestore  `json:"time_to_restore"`
	AlertTimeToRestore  *DoraTimeToRestore `json:"alert_time_to_restore,omitempty"`
}

// DoraFrequency is deployment frequency.
type DoraFrequency struct {
	Definition  string  `json:"definition,omitempty"`
	Deployments int     `json:"deployments"`
	PerDay      float64 `json:"per_day"`
	// Rollbacks and Reapplies are promotions in the window that are not
	// deployments.
	Rollbacks int `json:"rollbacks"`
	Reapplies int `json:"reapplies"`
}

// DoraLeadTime is lead time for changes: commit time to promotion.
type DoraLeadTime struct {
	Definition      string   `json:"definition,omitempty"`
	MeasuredChanges int      `json:"measured_changes"`
	UnknownChanges  int      `json:"unknown_changes"`
	UnknownReleases int      `json:"unknown_releases"`
	MedianSeconds   *float64 `json:"median_seconds,omitempty"`
	MeanSeconds     *float64 `json:"mean_seconds,omitempty"`
}

// DoraChangeFailure is change failure rate.
type DoraChangeFailure struct {
	Definition    string `json:"definition,omitempty"`
	Changes       int    `json:"changes"`
	FailedChanges int    `json:"failed_changes"`
	// Rate is failed_changes / changes; absent when there were no changes.
	Rate *float64 `json:"rate,omitempty"`
}

// DoraTimeToRestore is time to restore, from one source: "release_ledger"
// (a failed change to the rollback that restored it) or "alert_events" (the
// platform DeployFailed alert firing to resolved). The two are different
// measurements and are never blended.
type DoraTimeToRestore struct {
	Definition    string   `json:"definition,omitempty"`
	Source        string   `json:"source"`
	Failures      int      `json:"failures"`
	Ongoing       int      `json:"ongoing"`
	MedianSeconds *float64 `json:"median_seconds,omitempty"`
	MeanSeconds   *float64 `json:"mean_seconds,omitempty"`
}

type wireDoraResponse struct {
	WindowStart         time.Time `json:"windowStart"`
	WindowEnd           time.Time `json:"windowEnd"`
	FailureWindowHours  int       `json:"failureWindowHours"`
	EnvironmentCount    int       `json:"environmentCount"`
	DeploymentFrequency struct {
		Definition  string  `json:"definition,omitempty"`
		Deployments int     `json:"deployments"`
		PerDay      float64 `json:"perDay"`
		Rollbacks   int     `json:"rollbacks"`
		Reapplies   int     `json:"reapplies"`
	} `json:"deploymentFrequency"`
	LeadTime struct {
		Definition      string       `json:"definition,omitempty"`
		MeasuredChanges int          `json:"measuredChanges"`
		UnknownChanges  int          `json:"unknownChanges"`
		UnknownReleases int          `json:"unknownReleases"`
		Median          wireDuration `json:"median"`
		Mean            wireDuration `json:"mean"`
	} `json:"leadTime"`
	ChangeFailureRate struct {
		Definition    string   `json:"definition,omitempty"`
		Changes       int      `json:"changes"`
		FailedChanges int      `json:"failedChanges"`
		Rate          *float64 `json:"rate"`
	} `json:"changeFailureRate"`
	TimeToRestore      wireTimeToRestore  `json:"timeToRestore"`
	AlertTimeToRestore *wireTimeToRestore `json:"alertTimeToRestore"`
}

type wireTimeToRestore struct {
	Definition string       `json:"definition,omitempty"`
	Source     string       `json:"source"`
	Failures   int          `json:"failures"`
	Median     wireDuration `json:"median"`
	Mean       wireDuration `json:"mean"`
	Ongoing    int          `json:"ongoing"`
}

func (w wireTimeToRestore) restore() DoraTimeToRestore {
	return DoraTimeToRestore{Definition: w.Definition, Source: w.Source, Failures: w.Failures, Ongoing: w.Ongoing,
		MedianSeconds: w.Median.seconds(), MeanSeconds: w.Mean.seconds()}
}

// wireDuration is a protojson google.protobuf.Duration ("3600s", "1.5s");
// absent or null is unset.
type wireDuration struct {
	d   time.Duration
	set bool
}

func (w *wireDuration) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*w = wireDuration{}
		return nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("duration %s: %w", b, err)
	}
	*w = wireDuration{d: d, set: true}
	return nil
}

func (w wireDuration) seconds() *float64 {
	if !w.set {
		return nil
	}
	s := w.d.Seconds()
	return &s
}

func (w wireDoraResponse) metrics() DoraMetrics {
	m := DoraMetrics{
		From: w.WindowStart.UTC(), To: w.WindowEnd.UTC(),
		FailureWindowHours: w.FailureWindowHours, Environments: w.EnvironmentCount,
		DeploymentFrequency: DoraFrequency{
			Definition: w.DeploymentFrequency.Definition, Deployments: w.DeploymentFrequency.Deployments,
			PerDay: w.DeploymentFrequency.PerDay, Rollbacks: w.DeploymentFrequency.Rollbacks, Reapplies: w.DeploymentFrequency.Reapplies,
		},
		LeadTime: DoraLeadTime{
			Definition: w.LeadTime.Definition, MeasuredChanges: w.LeadTime.MeasuredChanges,
			UnknownChanges: w.LeadTime.UnknownChanges, UnknownReleases: w.LeadTime.UnknownReleases,
			MedianSeconds: w.LeadTime.Median.seconds(), MeanSeconds: w.LeadTime.Mean.seconds(),
		},
		ChangeFailureRate: DoraChangeFailure{
			Definition: w.ChangeFailureRate.Definition, Changes: w.ChangeFailureRate.Changes,
			FailedChanges: w.ChangeFailureRate.FailedChanges, Rate: w.ChangeFailureRate.Rate,
		},
		TimeToRestore: w.TimeToRestore.restore(),
	}
	if w.AlertTimeToRestore != nil {
		r := w.AlertTimeToRestore.restore()
		m.AlertTimeToRestore = &r
	}
	return m
}

// Dora reads the DORA metrics of c's env over each window of req: the env's
// promotions, rollbacks and alerts as the control plane's ledger holds them.
// It is about the env as a whole, never its telemetry, so an instance
// narrowing does not apply. Any window that cannot be read fails the read: a
// series with a hole would chart as a quiet week.
func (c Cloud) Dora(ctx context.Context, req DoraRequest) (DoraResult, error) {
	if len(req.Windows) == 0 {
		return DoraResult{}, Wrong("no window to measure")
	}
	out := make([]DoraMetrics, len(req.Windows))
	errs := make([]error, len(req.Windows))
	sem := make(chan struct{}, doraConcurrency)
	var wg sync.WaitGroup
	for i, w := range req.Windows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i], errs[i] = c.doraWindow(ctx, req, w)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return DoraResult{}, err
		}
	}
	return DoraResult{Windows: out}, nil
}

func (c Cloud) doraWindow(ctx context.Context, req DoraRequest, w Range) (DoraMetrics, error) {
	scope := map[string]any{
		"orgId":     c.OrgID,
		"envIds":    []string{c.EnvID},
		"timeRange": map[string]any{"start": w.From.UTC(), "end": w.To.UTC()},
	}
	if req.Project != "" {
		scope["projectId"] = req.Project
	}
	body := map[string]any{"scope": scope}
	if req.FailureWindowHours > 0 {
		body["failureWindowHours"] = req.FailureWindowHours
	}
	var resp wireDoraResponse
	if err := c.callEnvWide(ctx, procGetDoraMetrics, body, &resp); err != nil {
		return DoraMetrics{}, err
	}
	m := resp.metrics()
	if m.From.IsZero() {
		m.From, m.To = w.From.UTC(), w.To.UTC()
	}
	return m, nil
}

// DoraPanelStatement is what --explain reports for a delivery panel: it runs
// no SQL; the control plane reads its release ledger.
func DoraPanelStatement() Statement {
	return Statement{Purpose: "panel delivery",
		SQL: "-- no SQL: served by " + procGetDoraMetrics + " from the control plane's release ledger and alert history"}
}

// DoraTable flattens m into the table `forge obs query --panel` prints for a
// delivery panel: one row per figure, with the observations behind it (the
// deployments, measured changes or restored failures) and its definition. A
// figure with nothing measured has a null value.
func DoraTable(m DoraMetrics) QueryResult {
	cols := []Column{
		{Name: "metric", Type: "String"}, {Name: "source", Type: "String"},
		{Name: "value", Type: "Nullable(Float64)"}, {Name: "unit", Type: "String"},
		{Name: "observations", Type: "Int64"}, {Name: "definition", Type: "String"},
	}
	val := func(p *float64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	f, lt, cf := m.DeploymentFrequency, m.LeadTime, m.ChangeFailureRate
	rows := [][]any{
		{"deployment_frequency", "release_ledger", f.PerDay, "per_day", f.Deployments, f.Definition},
		{"lead_time_median", "release_ledger", val(lt.MedianSeconds), "seconds", lt.MeasuredChanges, lt.Definition},
		{"lead_time_mean", "release_ledger", val(lt.MeanSeconds), "seconds", lt.MeasuredChanges, lt.Definition},
		{"change_failure_rate", "release_ledger", val(cf.Rate), "ratio", cf.Changes, cf.Definition},
	}
	for _, r := range []*DoraTimeToRestore{&m.TimeToRestore, m.AlertTimeToRestore} {
		if r == nil {
			continue
		}
		rows = append(rows,
			[]any{"time_to_restore_median", r.Source, val(r.MedianSeconds), "seconds", r.Failures, r.Definition},
			[]any{"time_to_restore_mean", r.Source, val(r.MeanSeconds), "seconds", r.Failures, r.Definition})
	}
	return QueryResult{Columns: cols, Rows: rows}
}
