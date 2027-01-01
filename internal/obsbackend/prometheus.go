package obsbackend

// The prometheus backend: an env's declared Prometheus-compatible source
// (Observability.read.prometheus), read directly from the operator's machine
// or CI with the operator's own credential (docs/proposals/selfhosted-metrics.md).
//
// It holds metrics only. It judges releases (HealthReader, InferenceReader)
// from request metrics, the inference servers' vLLM metrics, ALERTS and
// kube-state-metrics, each check mapped to PromQL as the proposal's §4 maps
// it. Everything that needs spans or logs is refused with a reason, and in a
// release-health report is named not evaluated.

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/prometheus/common/model"

	"github.com/reliant-labs/forge/internal/obsbackend/promread"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// Prometheus reads an env's declared Prometheus-compatible source.
type Prometheus struct {
	Env    string
	Client *promread.Client
	// Source is the declaration: the selector every query carries, the
	// labels that name a series' service and version, judge_by.
	Source PrometheusSource
	// Namespaces are the env's cluster namespaces: where workload restarts
	// are read (kube-state-metrics). Empty: restarts are not evaluated.
	Namespaces []string
	// Promotions reads the env's release ledger, oldest first: what picks
	// the promotion a check judges. Nil: a check names its instant (--since).
	Promotions func(ctx context.Context) ([]release.Promotion, error)
	// FailOnExplicit are the codes the env's release_health.fail_on names
	// itself (ReadSource.FailOnExplicit): a finding this source cannot judge
	// holds the verdict only when it is one of them (decision 4).
	FailOnExplicit []string
}

// Info implements Backend.
func (p Prometheus) Info() Info {
	return Info{Env: p.Env, Backend: BackendPrometheus, Source: BackendPrometheus + " " + p.Client.Host()}
}

// holdsNo is the refusal of a read that needs a signal a Prometheus does not
// hold.
func (p Prometheus) holdsNo(what string) *Error {
	return Undetermined("env %s is read from its declared Prometheus (observability.read.prometheus at %s), which holds metrics only: no %s", p.Env, p.Client.Host(), what)
}

// Logs implements Backend: a Prometheus holds no logs.
func (p Prometheus) Logs(context.Context, LogsRequest) (LogsResult, error) {
	return LogsResult{}, p.holdsNo("logs")
}

// Traces implements Backend: a Prometheus holds no spans.
func (p Prometheus) Traces(context.Context, TracesRequest) (TracesResult, error) {
	return TracesResult{}, p.holdsNo("traces")
}

// Trace implements Backend.
func (p Prometheus) Trace(context.Context, TraceRequest) (TraceResult, error) {
	return TraceResult{}, p.holdsNo("traces")
}

// Endpoints implements Backend: the endpoint table is read from spans.
func (p Prometheus) Endpoints(context.Context, EndpointsRequest) (EndpointsResult, error) {
	return EndpointsResult{}, p.holdsNo("spans to rank endpoints by")
}

// MetricsList implements Backend. The metric verbs compile pkg/obsquery's
// ClickHouse panels, which a Prometheus does not run.
func (p Prometheus) MetricsList(context.Context, MetricsListRequest) (MetricsListResult, error) {
	return MetricsListResult{}, p.holdsNo("ClickHouse tables for `forge obs metrics` (query the server's own UI or API)")
}

// MetricsQuery implements Backend.
func (p Prometheus) MetricsQuery(context.Context, MetricsQueryRequest) (MetricsQueryResult, error) {
	return MetricsQueryResult{}, p.holdsNo("ClickHouse tables for `forge obs metrics` (query the server's own UI or API)")
}

// MetricsDescribe implements Backend.
func (p Prometheus) MetricsDescribe(context.Context, MetricsDescribeRequest) (MetricsDescribeResult, error) {
	return MetricsDescribeResult{}, p.holdsNo("ClickHouse tables for `forge obs metrics` (query the server's own UI or API)")
}

// MetricsExemplars implements Backend.
func (p Prometheus) MetricsExemplars(context.Context, MetricsExemplarsRequest) (MetricsExemplarsResult, error) {
	return MetricsExemplarsResult{}, p.holdsNo("exemplars forge reads")
}

// Query implements Backend: `forge obs query` runs SQL.
func (p Prometheus) Query(context.Context, QueryRequest) (QueryResult, error) {
	return QueryResult{}, p.holdsNo("SQL tables for `forge obs query`")
}

// scope is the declared selector: what every query is narrowed by.
func (p Prometheus) scope() (promread.Selector, error) {
	s, err := promread.SelectorOf(p.Source.Selector)
	if err != nil {
		return nil, Wrong("observability.read.prometheus.selector: %v", err)
	}
	return s, nil
}

func (p Prometheus) serviceLabel() string {
	if p.Source.ServiceLabel != "" {
		return p.Source.ServiceLabel
	}
	return "service_name"
}

func (p Prometheus) versionLabel() string {
	if p.Source.VersionLabel != "" {
		return p.Source.VersionLabel
	}
	return "service_version"
}

// row is one series of an instant vector: its grouping labels' values and
// its value.
type row struct {
	labels map[string]string
	value  float64
}

// vector runs one instant query, recording it as a statement, and returns
// its rows. A NaN or infinite value (a quantile over no data) is dropped.
func (p Prometheus) vector(ctx context.Context, out *HealthResult, purpose, q string, at time.Time) ([]row, error) {
	if out != nil {
		out.Statements = append(out.Statements, Statement{Purpose: purpose, SQL: q, Params: map[string]string{"time": at.UTC().Format(time.RFC3339)}})
	}
	v, err := p.Client.Vector(ctx, q, at)
	if err != nil {
		return nil, p.readErr(err)
	}
	rows := make([]row, 0, len(v))
	for _, s := range v {
		f := float64(s.Value)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		rows = append(rows, row{labels: labelsOf(s.Metric), value: f})
	}
	return rows, nil
}

// readErr names the source in a failed read; the client's own errors already
// carry the host and never the credential.
func (p Prometheus) readErr(err error) error {
	return Undetermined("the prometheus source of %s", p.Env).Cause(err)
}

func labelsOf(m model.Metric) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[string(k)] = string(v)
	}
	return out
}

// identity is a series' labels, without the ones named, as one stable key.
func identity(labels map[string]string, drop ...string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		skip := k == model.MetricNameLabel
		for _, d := range drop {
			skip = skip || k == d
		}
		if !skip {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + labels[k]
	}
	return strings.Join(parts, ",")
}

// windowArgs is a window's range selector and evaluation instant: an
// increase over [From, To) is one instant query at To.
func windowArgs(w releasehealth.Range) (string, time.Time) {
	return promread.Range(w.To.Sub(w.From)), w.To
}

// metric renders a metric's selector, refusing what the builder refuses (a
// declared selector it cannot quote is caught earlier, in scope).
func metric(name string, s promread.Selector) string {
	m, err := promread.Metric(name, s)
	if err != nil {
		// Every name passed here is a constant or a resolved alias, and every
		// matcher was validated: an error is a forge bug.
		panic(fmt.Sprintf("obsbackend: metric %s: %v", name, err))
	}
	return m
}
