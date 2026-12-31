package obsquery

// Whether anything still calls an rpc (`forge obs removed-rpcs`).
//
// The answer gates the rpc's removal, so it must not miss a rare caller. The
// calls are counted from the rpc.server.calls metric, which every call a forge
// server receives adds to: spans are tail-sampled, so one weekly call has most
// likely left none. Spans only add who called (the CLIENT span of the calling
// service, and the release handshake on the SERVER span) and calls the metric
// missed.
//
// No calls is evidence only while the server's telemetry was arriving, so
// RPCCoverageSQL reads how many hours of the window each service exported a
// metric in. go.goroutine.count is exported every minute a forge process runs,
// called or not: a quiet server is told from a silent one by it.
//
// The statements are sql panels with only the scope parameters, as slo.go's.

import (
	"strconv"
	"strings"
	"time"
)

// rpcCallsLookback is how far before the range RPCCallsSQL looks for what a
// counter read when the range opened. Metrics are exported every minute.
const rpcCallsLookback = "1 HOUR"

// RPCCallsSQL counts the calls to every rpc of the proto services (fully
// qualified, "todo.v1.TodoService") in the range, per service.name that served
// them. Rows: service, procedure ("/todo.v1.TodoService/Get"), calls, last_call
// (Unix seconds, 0 when calls is 0), unsettled.
//
// It differences a cumulative series as slo.go does, from the last point
// before the range. A series without one either did not exist when the range
// opened, and its first value is calls in the range, or was not exported then,
// and its first value may be older calls. It did not exist when its start time
// is inside the range, when it appears more than ten export intervals into it,
// or when its process was exporting before the range and not this series: the
// SDK stamps every series with the process's start, so an old start time says
// nothing. Otherwise the first value is not counted, and unsettled counts the
// series it was left out of: calls 0 with unsettled above 0 is not "no calls".
//
// A process that started after the previous point is a reset even when its
// counter is back at the same value. Whatever is over-counted (a counter
// resuming after a gap, a call seconds before the range) errs on the side of a
// caller.
func RPCCallsSQL(rpcServices []string) (string, error) {
	if len(rpcServices) == 0 {
		return "", invalid("an rpc call count needs at least one proto service")
	}
	return `WITH exporting AS (
    SELECT DISTINCT cityHash64(ServiceName, toString(ResourceAttributes)) AS process
    FROM otel_metrics_sum
    WHERE MetricName IN ('rpc.server.calls', 'go.goroutine.count')
      AND TimeUnix >= {from:DateTime64(9)} - INTERVAL ` + rpcCallsLookback + ` AND TimeUnix < {from:DateTime64(9)}
      AND ` + sloEnvScope + `
), series AS (
    SELECT ServiceName AS service, Attributes['procedure'] AS procedure,
           cityHash64(ServiceName, toString(ResourceAttributes)) AS process,
           arraySort(x -> x.1, groupArray((TimeUnix, Value, StartTimeUnix))) AS pts,
           any(AggregationTemporality) AS temporality
    FROM otel_metrics_sum
    WHERE MetricName = 'rpc.server.calls'
      AND splitByChar('/', Attributes['procedure'])[2] IN ` + sqlStrings(rpcServices) + `
      AND TimeUnix >= {from:DateTime64(9)} - INTERVAL ` + rpcCallsLookback + ` AND TimeUnix <= {to:DateTime64(9)}
      AND ` + sloEnvScope + `
    GROUP BY ServiceName, ResourceAttributes, Attributes
    HAVING max(TimeUnix) >= {from:DateTime64(9)}
), judged AS (
    SELECT service, procedure, pts, temporality,
           pts[1].1 > addMinutes({from:DateTime64(9)}, 10)
               OR (pts[1].3 >= {from:DateTime64(9)} AND pts[1].3 <= pts[1].1)
               OR process IN (SELECT process FROM exporting) AS born,
           arrayMap(p -> p.2, pts) AS vs
    FROM series
), steps AS (
    SELECT service, procedure,
           arrayMap(p -> toFloat64(toUnixTimestamp(p.1)), pts) AS ts,
           arrayMap((p, v, d, i) -> multiIf(
               p.1 < {from:DateTime64(9)}, 0.,
               temporality = 1, v,
               i > 1, if(d < 0 OR p.3 > pts[i - 1].1, v, d),
               born, v,
               0.), pts, vs, arrayDifference(vs), arrayEnumerate(vs)) AS inc,
           temporality != 1 AND pts[1].1 >= {from:DateTime64(9)} AND NOT born AND vs[1] > 0 AS left_out
    FROM judged
)
SELECT service, procedure, sum(arraySum(inc)) AS calls,
       max(arrayMax(arrayMap((t, n) -> if(n > 0, t, 0.), ts, inc))) AS last_call,
       toFloat64(sum(left_out)) AS unsettled
FROM steps
GROUP BY service, procedure
ORDER BY calls DESC, service, procedure`, nil
}

// RPCCalls is one row of RPCCallsSQL.
type RPCCalls struct {
	Service, Procedure string
	Calls              float64
	// LastCall is when the count last grew; zero when Calls is 0.
	LastCall time.Time
	// Unsettled is how many counters already stood above zero when they were
	// first seen, minutes into the range, with nothing to say whether those
	// calls were made in it. They are not in Calls.
	Unsettled float64
}

// ParseRPCCalls reads RPCCallsSQL's rows.
func ParseRPCCalls(rows Rows) ([]RPCCalls, error) {
	defer rows.Close()
	var out []RPCCalls
	for rows.Next() {
		var c RPCCalls
		var last float64
		if err := rows.Scan(&c.Service, &c.Procedure, &c.Calls, &last, &c.Unsettled); err != nil {
			return nil, err
		}
		c.LastCall = unixSeconds(last)
		out = append(out, c)
	}
	return out, rows.Err()
}

// RPCCoverageSQL is how much of the range each service's metrics cover. Rows:
// service, hours (the clock hours it exported in), rpc_samples (its
// rpc.server.calls points; 0 for a service that serves no rpc), first_seen and
// last_seen (Unix seconds).
func RPCCoverageSQL() string {
	return `SELECT ServiceName AS service,
       toFloat64(uniqExact(toStartOfHour(TimeUnix))) AS hours,
       toFloat64(countIf(MetricName = 'rpc.server.calls')) AS rpc_samples,
       toFloat64(toUnixTimestamp(min(TimeUnix))) AS first_seen,
       toFloat64(toUnixTimestamp(max(TimeUnix))) AS last_seen
FROM otel_metrics_sum
WHERE MetricName IN ('rpc.server.calls', 'go.goroutine.count')
  AND TimeUnix >= {from:DateTime64(9)} AND TimeUnix <= {to:DateTime64(9)}
  AND ` + sloEnvScope + `
GROUP BY service
ORDER BY service`
}

// RPCCoverage is one row of RPCCoverageSQL.
type RPCCoverage struct {
	Service             string
	Hours, RPCSamples   float64
	FirstSeen, LastSeen time.Time
}

// ParseRPCCoverage reads RPCCoverageSQL's rows.
func ParseRPCCoverage(rows Rows) ([]RPCCoverage, error) {
	defer rows.Close()
	var out []RPCCoverage
	for rows.Next() {
		var c RPCCoverage
		var first, last float64
		if err := rows.Scan(&c.Service, &c.Hours, &c.RPCSamples, &first, &last); err != nil {
			return nil, err
		}
		c.FirstSeen, c.LastSeen = unixSeconds(first), unixSeconds(last)
		out = append(out, c)
	}
	return out, rows.Err()
}

// The two ends of a call a span records: RPCCaller.Side.
const (
	// RPCSideServer: the serving service's span; Release is the release its
	// caller loaded (forge.client_release).
	RPCSideServer = "server"
	// RPCSideClient: the calling service's span; Release is its own.
	RPCSideClient = "client"
)

// RPCCallersLimit is the most rows RPCCallersSQL returns, busiest first.
const RPCCallersLimit = 500

// RPCCallersSQL reads the spans of the named rpcs ("todo.v1.TodoService/Get"),
// both ends of each call. Rows: service, name, side (RPCSide*), release (""
// when the span names none), calls (weighted for tail sampling).
func RPCCallersSQL(names []string) (string, error) {
	if len(names) == 0 {
		return "", invalid("an rpc's callers need at least one rpc")
	}
	return `SELECT service, name, side, release, sum(weight) AS calls
FROM (
    SELECT ServiceName AS service, SpanName AS name,
           if(` + spanServerExpr + `, '` + RPCSideServer + `', '` + RPCSideClient + `') AS side,
           multiIf(side = '` + RPCSideServer + `', SpanAttributes['forge.client_release'],
                   SpanAttributes['forge.release'] != '', SpanAttributes['forge.release'],
                   ResourceAttributes['service.version']) AS release,
           ` + spanWeightExpr + ` AS weight
    FROM otel_traces
    WHERE SpanName IN ` + sqlStrings(names) + `
      AND (` + spanServerExpr + ` OR SpanKind IN ('Client', 'SPAN_KIND_CLIENT'))
      AND Timestamp >= {from:DateTime64(9)} AND Timestamp <= {to:DateTime64(9)}
      AND ` + sloEnvScope + `
)
GROUP BY service, name, side, release
ORDER BY calls DESC, service, name, side, release
LIMIT ` + strconv.Itoa(RPCCallersLimit), nil
}

// RPCCaller is one row of RPCCallersSQL.
type RPCCaller struct {
	Service, Name, Side, Release string
	Calls                        float64
}

// ParseRPCCallers reads RPCCallersSQL's rows.
func ParseRPCCallers(rows Rows) ([]RPCCaller, error) {
	defer rows.Close()
	var out []RPCCaller
	for rows.Next() {
		var c RPCCaller
		if err := rows.Scan(&c.Service, &c.Name, &c.Side, &c.Release, &c.Calls); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RPCOfProcedure is the op name of a procedure: without its leading slash.
func RPCOfProcedure(procedure string) string { return strings.TrimPrefix(procedure, "/") }

func unixSeconds(s float64) time.Time {
	if s <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(s), 0).UTC()
}
