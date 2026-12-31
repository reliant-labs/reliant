package obsbackend

import (
	"context"
	"slices"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// MaxRPCCallsRange is the longest range RPCCalls reads: how long the hosted
// store keeps metrics, and the longest a sql panel takes.
const MaxRPCCallsRange = obsquery.MaxRangeDashboards

// rpcCallsChunk bounds the names one statement carries, which keeps it under
// the size a sql panel may have.
const rpcCallsChunk = 50

// RPCCallsResult is what an env's metrics say about the calls to some proto
// services' rpcs over a range.
type RPCCallsResult struct {
	Calls []obsquery.RPCCalls
	// Coverage is every service of the env that exported metrics.
	Coverage   []obsquery.RPCCoverage
	Statements []Statement
}

// RPCCalls counts the calls to every rpc of rpcServices over n's range, and
// how much of it each service's metrics cover, through the backend's Query.
// A backend that runs no SQL (a declared Prometheus source) answers "could not
// look".
func RPCCalls(ctx context.Context, b Backend, n Narrow, rpcServices []string) (RPCCallsResult, error) {
	var res RPCCallsResult
	for chunk := range slices.Chunk(rpcServices, rpcCallsChunk) {
		sql, err := obsquery.RPCCallsSQL(chunk)
		if err != nil {
			return res, compileErr(err)
		}
		rows, err := rpcQuery(ctx, b, n, "rpc calls", sql, &res.Statements)
		if err != nil {
			return res, err
		}
		calls, err := obsquery.ParseRPCCalls(rows)
		if err != nil {
			return res, Undetermined("reading the rpc calls").Cause(err)
		}
		res.Calls = append(res.Calls, calls...)
	}
	rows, err := rpcQuery(ctx, b, n, "metrics coverage", obsquery.RPCCoverageSQL(), &res.Statements)
	if err != nil {
		return res, err
	}
	if res.Coverage, err = obsquery.ParseRPCCoverage(rows); err != nil {
		return res, Undetermined("reading the metrics' coverage").Cause(err)
	}
	return res, nil
}

// RPCCallers reads who called the named rpcs from their spans, over at most
// the last obsquery.MaxRangeTraces of n's range.
func RPCCallers(ctx context.Context, b Backend, n Narrow, names []string) ([]obsquery.RPCCaller, []Statement, error) {
	n.Range.From = later(n.Range.From, n.Range.To.Add(-obsquery.MaxRangeTraces))
	var out []obsquery.RPCCaller
	var stmts []Statement
	for chunk := range slices.Chunk(names, rpcCallsChunk) {
		sql, err := obsquery.RPCCallersSQL(chunk)
		if err != nil {
			return out, stmts, compileErr(err)
		}
		rows, err := rpcQuery(ctx, b, n, "rpc callers", sql, &stmts)
		if err != nil {
			return out, stmts, err
		}
		callers, err := obsquery.ParseRPCCallers(rows)
		if err != nil {
			return out, stmts, Undetermined("reading the rpc callers").Cause(err)
		}
		out = append(out, callers...)
	}
	return out, stmts, nil
}

// rpcQuery runs sql, or with n.Explain only compiles it, and records its
// statement. A cut answer is a failure to look: the missing rows may be calls.
func rpcQuery(ctx context.Context, b Backend, n Narrow, purpose, sql string, stmts *[]Statement) (obsquery.Rows, error) {
	r, err := b.Query(ctx, QueryRequest{Narrow: n, SQL: sql, Limit: obsquery.MaxSQLRows})
	*stmts = append(*stmts, relabel(r.Statements, purpose)...)
	if err != nil {
		return nil, err
	}
	if r.Truncated {
		return nil, Undetermined("%s: the answer was cut at %d rows", purpose, obsquery.MaxSQLRows)
	}
	return RowsOf(Result{Rows: r.Rows}), nil
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
