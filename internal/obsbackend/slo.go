package obsbackend

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// SloCountsRequest asks for each SLO's eligible and bad requests over
// Windows, every window ending at Range.To (`forge obs slo list|show|check`).
// Range.From must reach back past the longest window by obsquery.SloLookback;
// SloRange builds it.
type SloCountsRequest struct {
	Narrow
	Slos    []release.ShapeSlo
	Windows []time.Duration
}

// SloCountsResult holds the counts per SLO key (release.ShapeSlo.Key), one
// row per window and release.
type SloCountsResult struct {
	Counts     map[string][]obsquery.SloCount
	Statements []Statement
}

// SloRange is the range a SloCountsRequest over windows ending at end reads.
func SloRange(end time.Time, windows []time.Duration) Range {
	var longest time.Duration
	for _, w := range windows {
		longest = max(longest, w)
	}
	return Range{From: end.Add(-longest - obsquery.SloLookback), To: end}
}

// SloCounts reads each SLO's counts from the env's raw rpc.server.* metrics:
// one sql statement per SLO, run through the backend's Query (the path
// `forge obs query --sql` takes), so the local ClickStack and a control
// plane's QueryPanel answer it alike. A backend that runs no SQL (a declared
// Prometheus source) answers "could not look".
func SloCounts(ctx context.Context, b Backend, req SloCountsRequest) (SloCountsResult, error) {
	res := SloCountsResult{Counts: map[string][]obsquery.SloCount{}}
	for _, s := range req.Slos {
		sql, err := obsquery.SloCountsQuery{Slo: s, Windows: req.Windows}.SQL()
		if err != nil {
			return res, compileErr(err)
		}
		qr, err := b.Query(ctx, QueryRequest{Narrow: req.Narrow, SQL: sql, Limit: obsquery.MaxSQLRows})
		res.Statements = append(res.Statements, relabel(qr.Statements, "slo "+s.Key())...)
		if err != nil {
			return res, sloErr(s.Key(), err)
		}
		if req.Explain {
			continue
		}
		if qr.Truncated {
			return res, Undetermined("slo %s: the counts were cut at %d rows (one per window and release); narrow the window", s.Key(), obsquery.MaxSQLRows)
		}
		counts, err := obsquery.ParseSloCounts(RowsOf(Result{Rows: qr.Rows}))
		if err != nil {
			return res, Undetermined("reading slo %s's counts", s.Key()).Cause(err)
		}
		res.Counts[s.Key()] = counts
	}
	return res, nil
}

// SloObservedResult is what every rpc of an env achieved over a range: its
// availability and its latency per bucket bound (`forge obs slo suggest`).
type SloObservedResult struct {
	Availability []obsquery.SloObservedRPC
	Latency      []obsquery.SloObservedBucket
	Statements   []Statement
}

// SloObserved reads every rpc's availability and latency distribution over
// n's range, through the backend's Query.
func SloObserved(ctx context.Context, b Backend, n Narrow) (SloObservedResult, error) {
	var res SloObservedResult
	q := obsquery.SloObservedQuery{Services: n.Services}
	// Services is bound into the statement itself, and the range is all the
	// scope the statements read.
	scoped := n
	scoped.Services = nil
	for _, st := range []struct{ purpose, sql string }{{"availability", q.AvailabilitySQL()}, {"latency", q.LatencySQL()}} {
		qr, err := b.Query(ctx, QueryRequest{Narrow: scoped, SQL: st.sql, Limit: obsquery.MaxSQLRows})
		res.Statements = append(res.Statements, relabel(qr.Statements, "slo suggest "+st.purpose)...)
		if err != nil {
			return res, sloErr("suggest", err)
		}
		if n.Explain {
			continue
		}
		rows := RowsOf(Result{Rows: qr.Rows})
		if st.purpose == "availability" {
			res.Availability, err = obsquery.ParseSloObservedAvailability(rows)
		} else {
			res.Latency, err = obsquery.ParseSloObservedLatency(rows)
		}
		if err != nil {
			return res, Undetermined("reading the observed rpc %s", st.purpose).Cause(err)
		}
	}
	return res, nil
}

// sloErr says what could not be read, keeping a classified error's exit code.
func sloErr(what string, err error) error {
	var e *Error
	if errors.As(err, &e) {
		return err
	}
	msg := err.Error()
	if strings.Contains(msg, "otel_metrics_") && (strings.Contains(msg, "UNKNOWN_TABLE") || strings.Contains(strings.ToLower(msg), "unknown table")) {
		return Undetermined("slo %s: the env's telemetry has no metric tables yet: nothing has exported rpc.server.* metrics to it", what).Cause(err)
	}
	return Undetermined("slo %s: reading the rpc metrics", what).Cause(err)
}

// The control plane's SloService (it advertises release.CapabilityServesSloStatus):
// every SLO's error budget as its recorder last computed it, read without
// touching the env's telemetry.
const (
	procListSlos = "controlplane.v1.SloService/ListSlos"
	procGetSlo   = "controlplane.v1.SloService/GetSlo"
)

// The states a recorded SLO status carries (controlplane.v1.SloState).
const (
	SloStateUnspecified = "SLO_STATE_UNSPECIFIED"
	SloStateOK          = "SLO_STATE_OK"
	SloStateBurning     = "SLO_STATE_BURNING"
	SloStateExhausted   = "SLO_STATE_EXHAUSTED"
	SloStateThin        = "SLO_STATE_THIN"
)

// SloStatusCounts is one window's eligible and bad requests
// (controlplane.v1.SloCounts), the window ending at the status's ComputedAt.
type SloStatusCounts struct {
	// WindowSeconds is an int64, which proto3 JSON writes as a string.
	WindowSeconds json.Number `json:"windowSeconds"`
	Total         float64     `json:"total"`
	Bad           float64     `json:"bad"`
}

// Window is the counts' window, 0 when it does not parse.
func (c SloStatusCounts) Window() time.Duration {
	n, err := c.WindowSeconds.Int64()
	if err != nil {
		return 0
	}
	return time.Duration(n) * time.Second
}

// SloStatus is one SLO and its recorded error budget
// (controlplane.v1.SloStatus in proto3 JSON). The definition is the one the
// env's running release declares.
type SloStatus struct {
	Key               string            `json:"key"`
	Workload          string            `json:"workload"`
	Name              string            `json:"name"`
	Service           string            `json:"service"`
	Kind              string            `json:"kind"`
	Target            float64           `json:"target"`
	WindowDays        int               `json:"windowDays"`
	LatencyThreshold  string            `json:"latencyThreshold"`
	Procedures        []string          `json:"procedures"`
	ExcludeProcedures []string          `json:"excludeProcedures"`
	MinRequests       int               `json:"minRequests"`
	State             string            `json:"state"`
	ComputedAt        *time.Time        `json:"computedAt"`
	Requests          float64           `json:"requests"`
	Bad               float64           `json:"bad"`
	SLI               *float64          `json:"sli"`
	BudgetRemaining   *float64          `json:"budgetRemaining"`
	BurnRate1h        *float64          `json:"burnRate1h"`
	BurnRate6h        *float64          `json:"burnRate6h"`
	BurningSeverities []string          `json:"burningSeverities"`
	Counts            []SloStatusCounts `json:"counts"`
	// Error is why the recorder's last pass could not judge the SLO; the
	// figures are then the previous pass's.
	Error    string `json:"error"`
	GateName string `json:"gateName"`
}

// SloStatusRelease is one release's share of an SLO's recorded window
// (controlplane.v1.SloRelease).
type SloStatusRelease struct {
	Version  string  `json:"version"`
	Requests float64 `json:"requests"`
	Bad      float64 `json:"bad"`
	BadShare float64 `json:"badShare"`
}

// SloStatusList is ListSlos' answer.
type SloStatusList struct {
	Slos            []SloStatus `json:"slos"`
	ErrorBudgetMode string      `json:"errorBudgetMode"`
	// Now is the server's clock, against which ComputedAt is fresh or
	// stale; nil from a server that did not say.
	Now *time.Time `json:"now"`
}

// SloStatusDetail is GetSlo's answer.
type SloStatusDetail struct {
	Slo      SloStatus          `json:"slo"`
	Releases []SloStatusRelease `json:"releases"`
	Now      *time.Time         `json:"now"`
}

// The cloud backend is the one SloStatusReader.
var _ SloStatusReader = Cloud{}

// ListSloStatuses reads every SLO the control plane records for the env,
// only workload's when it is set.
func (c Cloud) ListSloStatuses(ctx context.Context, workload string) (SloStatusList, error) {
	req := map[string]any{"environmentId": c.EnvID}
	if workload != "" {
		req["workload"] = workload
	}
	var out SloStatusList
	err := c.callEnvWide(ctx, procListSlos, req, &out)
	return out, err
}

// GetSloStatus reads one SLO's recorded status, with the releases that
// served its window.
func (c Cloud) GetSloStatus(ctx context.Context, key string) (SloStatusDetail, error) {
	var out SloStatusDetail
	err := c.callEnvWide(ctx, procGetSlo, map[string]any{"environmentId": c.EnvID, "key": key}, &out)
	return out, err
}
