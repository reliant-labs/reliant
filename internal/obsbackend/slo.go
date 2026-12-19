package obsbackend

import (
	"context"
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
