//go:build integration

package obsquery_test

// Span exception records on a real ClickHouse: a failed span's exception that
// no log record reports is an issue, grouped by the sfp rules, and every
// duplicate of a failure the rules name (an exception propagating through
// nested spans, the same failure logged through the log bridge, a handled
// child failure, a probe) is not.
//
//	go test -tags integration -run SpanException ./pkg/obsquery/

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// createIssueTables creates otel_logs and otel_traces with the exporter's
// columns the server-issue statements read.
func createIssueTables(t *testing.T, c clickhouse.Conn) {
	t.Helper()
	for _, ddl := range []string{
		`CREATE TABLE otel_logs (
			Timestamp DateTime64(9), TraceId String, SpanId String, SeverityText LowCardinality(String), SeverityNumber UInt8,
			ServiceName LowCardinality(String), ScopeName String, Body String,
			ResourceAttributes Map(LowCardinality(String), String), LogAttributes Map(LowCardinality(String), String)
		) ENGINE = MergeTree ORDER BY Timestamp`,
		"CREATE TABLE otel_traces (" +
			"Timestamp DateTime64(9), TraceId String, SpanId String, ParentSpanId String, SpanName LowCardinality(String), " +
			"SpanKind LowCardinality(String), ServiceName LowCardinality(String), ResourceAttributes Map(LowCardinality(String), String), " +
			"SpanAttributes Map(LowCardinality(String), String), StatusCode LowCardinality(String), " +
			"`Events.Timestamp` Array(DateTime64(9)), `Events.Name` Array(LowCardinality(String)), `Events.Attributes` Array(Map(LowCardinality(String), String))" +
			") ENGINE = MergeTree ORDER BY Timestamp",
	} {
		if err := c.Exec(context.Background(), ddl); err != nil {
			t.Fatal(err)
		}
	}
}

// spanRow is one otel_traces row; exc, when set, is its one exception event.
type spanRow struct {
	at                             time.Time
	trace, span, parent, svc, name string
	kind, status                   string
	res, attrs, exc                map[string]string
}

func insertSpans(t *testing.T, c clickhouse.Conn, spans ...spanRow) {
	t.Helper()
	ctx := context.Background()
	for _, s := range spans {
		var evTS []time.Time
		var evName []string
		var evAttrs []map[string]string
		if s.exc != nil {
			evTS, evName, evAttrs = []time.Time{s.at.Add(time.Millisecond)}, []string{"exception"}, []map[string]string{s.exc}
		}
		res := s.res
		if res == nil {
			res = map[string]string{"deployment.environment.name": "dev"}
		}
		attrs := s.attrs
		if attrs == nil {
			attrs = map[string]string{}
		}
		if err := c.Exec(ctx, "INSERT INTO otel_traces (Timestamp, TraceId, SpanId, ParentSpanId, SpanName, SpanKind, ServiceName, ResourceAttributes, SpanAttributes, StatusCode, `Events.Timestamp`, `Events.Name`, `Events.Attributes`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			s.at, s.trace, s.span, s.parent, s.name, s.kind, s.svc, res, attrs, s.status, evTS, evName, evAttrs); err != nil {
			t.Fatal(err)
		}
	}
}

func insertLog(t *testing.T, c clickhouse.Conn, at time.Time, trace, span string, sev uint8, svc, body string, attrs map[string]string) {
	t.Helper()
	if err := c.Exec(context.Background(), "INSERT INTO otel_logs (Timestamp, TraceId, SpanId, SeverityNumber, ServiceName, ScopeName, Body, ResourceAttributes, LogAttributes) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		at, trace, span, sev, svc, "app", body, map[string]string{"deployment.environment.name": "dev"}, attrs); err != nil {
		t.Fatal(err)
	}
}

func exc(typ, msg string) map[string]string {
	return map[string]string{"exception.type": typ, "exception.message": msg}
}

type listedIssue struct {
	fp, service, title, culprit, typ string
	events                           uint64
}

func listIssues(t *testing.T, c clickhouse.Conn, scope obsquery.Scope) []listedIssue {
	t.Helper()
	st, err := obsquery.ServerIssues{Scope: scope, Limit: 25}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Query(paramCtx(context.Background(), st), st.SQL)
	if err != nil {
		t.Fatalf("%v\n%s", err, st.SQL)
	}
	defer rows.Close()
	var out []listedIssue
	for rows.Next() {
		var is listedIssue
		var trace, lv, fv, src, unit string
		var affected uint64
		var first, last time.Time
		if err := rows.Scan(&is.fp, &is.service, &is.title, &is.culprit, &is.typ, &is.events, &affected, &first, &last, &trace, &lv, &fv, &src, &unit); err != nil {
			t.Fatal(err)
		}
		out = append(out, is)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSpanExceptionIssuesOnClickHouse(t *testing.T) {
	c := startClickHouse(t)
	ctx := context.Background()
	createIssueTables(t, c)
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	at := func(sec int) time.Time { return base.Add(time.Duration(sec) * time.Second) }

	var spans []spanRow
	// py: an unhandled ValueError propagating out through three nested spans,
	// each recording it (Python's start_as_current_span), in two requests. No
	// log. One issue of two events, at the innermost span.
	for i, lit := range []string{"'abc'", "'xyz'"} {
		tr := fmt.Sprintf("py-%d", i)
		e := exc("ValueError", "invalid literal for int() with base 10: "+lit)
		spans = append(spans,
			spanRow{at: at(i), trace: tr, span: tr + "-s", svc: "py", name: "POST /orders", kind: "Server", status: "Error", attrs: map[string]string{"http.route": "/orders"}, exc: e},
			spanRow{at: at(i), trace: tr, span: tr + "-c", parent: tr + "-s", svc: "py", name: "create_order", kind: "Internal", status: "Error", exc: e},
			spanRow{at: at(i), trace: tr, span: tr + "-g", parent: tr + "-c", svc: "py", name: "parse_amount", kind: "Internal", status: "Error", exc: e})
	}
	// A -> B -> C: only A and C record the propagating exception. B is
	// manually instrumented and records neither an exception nor error status.
	// Only C may contribute an issue event, just like the adjacent case above.
	e := exc("ValueError", "invalid literal for int() with base 10: 'def'")
	spans = append(spans,
		spanRow{at: at(2), trace: "py-2", span: "py-2-s", svc: "py", name: "POST /orders", kind: "Server", status: "Error", attrs: map[string]string{"http.route": "/orders"}, exc: e},
		spanRow{at: at(2), trace: "py-2", span: "py-2-c", parent: "py-2-s", svc: "py", name: "create_order", kind: "Internal", status: "Unset"},
		spanRow{at: at(2), trace: "py-2", span: "py-2-g", parent: "py-2-c", svc: "py", name: "parse_amount", kind: "Internal", status: "Error", exc: e})
	// go: the server span records the wrapped error, the database span the
	// cause, and forge's interceptor logs the cause's type on the server span.
	// The log wins: one issue, the log's.
	spans = append(spans,
		spanRow{at: at(10), trace: "go-1", span: "go-1-s", svc: "go", name: "jobs.v1.JobService/ListJobs", kind: "Server", status: "Error",
			attrs: map[string]string{"rpc.service": "jobs.v1.JobService", "rpc.method": "ListJobs"}, exc: exc("*fmt.wrapError", "list jobs: relation does not exist")},
		spanRow{at: at(10), trace: "go-1", span: "go-1-d", parent: "go-1-s", svc: "go", name: "SELECT jobs", kind: "Client", status: "Error", exc: exc("*pgconn.PgError", "relation does not exist")})
	insertLog(t, c, at(10), "go-1", "go-1-s", 17, "go", "rpc failed", map[string]string{"exception.type": "*pgconn.PgError", "procedure": "/jobs.v1.JobService/ListJobs"})
	// go: a unique violation the handler turned into AlreadyExists: the query
	// span failed, the request did not. No issue.
	spans = append(spans,
		spanRow{at: at(20), trace: "go-2", span: "go-2-s", svc: "go", name: "jobs.v1.JobService/CreateJob", kind: "Server", status: "Ok"},
		spanRow{at: at(20), trace: "go-2", span: "go-2-d", parent: "go-2-s", svc: "go", name: "INSERT jobs", kind: "Client", status: "Error", exc: exc("*pgconn.PgError", "duplicate key value violates unique constraint (SQLSTATE 23505)")})
	// go: a caller's own deadline, logged at WARN and classed by forge's
	// error-class policy: no issue from the log, and none from the span.
	spans = append(spans, spanRow{at: at(25), trace: "go-3", span: "go-3-s", svc: "go", name: "jobs.v1.JobService/Slow", kind: "Server", status: "Error", exc: exc("context.deadlineExceededError", "context deadline exceeded")})
	insertLog(t, c, at(25), "go-3", "go-3-s", 13, "go", "rpc failed", map[string]string{"error_class": "server", "deadline": "caller"})
	// An exception recorded on a span that succeeded was handled.
	spans = append(spans, spanRow{at: at(30), trace: "ok-1", span: "ok-1-s", svc: "py", name: "GET /health", kind: "Server", status: "Unset", exc: exc("KeyError", "cache miss")})
	// A browser session's exception is the browser pipeline's.
	spans = append(spans, spanRow{at: at(31), trace: "web-1", span: "web-1-s", svc: "web", name: "click", kind: "Internal", status: "Error",
		res: map[string]string{"deployment.environment.name": "dev", "rum.sessionId": "sess-1"}, exc: exc("TypeError", "x is undefined")})
	// A release probe's failure is judged as the release's probe finding.
	spans = append(spans, spanRow{at: at(32), trace: "probe-1", span: "probe-1-s", svc: "py", name: "GET /", kind: "Server", status: "Error",
		attrs: map[string]string{"forge.probe": "true"}, exc: exc("RuntimeError", "probe broke")})
	// Another service's log in the trace covers that service, not this one.
	spans = append(spans, spanRow{at: at(40), trace: "x-1", span: "x-1-s", svc: "py2", name: "POST /pay", kind: "Server", status: "Error", exc: exc("RuntimeError", "gateway refused")})
	insertLog(t, c, at(40), "x-1", "x-1-a", 17, "api", "upstream failed", map[string]string{"exception.type": "*connect.Error"})
	// A different env's failure is out of scope.
	spans = append(spans, spanRow{at: at(41), trace: "prod-1", span: "prod-1-s", svc: "py", name: "POST /orders", kind: "Server", status: "Error",
		res: map[string]string{"deployment.environment.name": "prod"}, exc: exc("ValueError", "prod")})
	insertSpans(t, c, spans...)

	scope := obsquery.Scope{Database: "default", Local: true, Start: base.Add(-time.Hour), End: base.Add(time.Hour),
		Filters: []obsquery.AttrFilter{{Key: "deployment.environment.name", Op: "eq", Value: "dev"}}}
	issues := listIssues(t, c, scope)
	got := map[string]listedIssue{}
	var names []string
	for _, is := range issues {
		got[is.service] = is
		names = append(names, fmt.Sprintf("%s %q (%d)", is.service, is.title, is.events))
	}
	if len(issues) != 4 {
		t.Fatalf("want 4 issues (py's span exception, go's log, api's log, py2's span exception), got %d:\n%s", len(issues), strings.Join(names, "\n"))
	}
	py := got["py"]
	if py.events != 3 || py.typ != "ValueError" || py.culprit != "parse_amount" ||
		py.title != "ValueError: invalid literal for int() with base <n>: <str>" {
		t.Errorf("py: want one ValueError issue of 3 events at the innermost span parse_amount, got %+v", py)
	}
	if g := got["go"]; g.title != "*pgconn.PgError: rpc failed" || g.events != 1 {
		t.Errorf("go: the logged failure must win over its span events, got %+v", g)
	}
	if p := got["py2"]; p.title != "RuntimeError: gateway refused" || p.events != 1 {
		t.Errorf("py2: another service's log must not cover it, got %+v", p)
	}

	// The issue's events are the innermost spans', marked as span exceptions.
	ev, err := obsquery.ServerIssueEvents{Scope: scope, Fingerprint: py.fp, Limit: 10}.Compile()
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.Query(paramCtx(ctx, ev), ev.SQL)
	if err != nil {
		t.Fatalf("%v\n%s", err, ev.SQL)
	}
	var spanIDs []string
	for rows.Next() {
		var ts time.Time
		var trace, span, svc, version, body string
		var attrs map[string]string
		if err := rows.Scan(&ts, &trace, &span, &svc, &version, &body, &attrs); err != nil {
			t.Fatal(err)
		}
		spanIDs = append(spanIDs, span)
		if attrs["issue.input"] != "span_exception" || attrs["procedure"] != "" || attrs["exception.type"] != "ValueError" {
			t.Errorf("event attributes = %v", attrs)
		}
	}
	rows.Close()
	if strings.Join(spanIDs, ",") != "py-2-g,py-1-g,py-0-g" {
		t.Errorf("events are on spans %v, want the innermost of each request, newest first", spanIDs)
	}
}

// The span exception record ClickHouse projects is SpanExceptionRecord, so its
// fingerprint, title, culprit and cause are the Go reference's.
func TestSpanExceptionRecordsMatchTheGoReferenceOnClickHouse(t *testing.T) {
	c := startClickHouse(t)
	createIssueTables(t, c)
	base := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	cases := []obsquery.SpanException{
		{ServiceName: "go", SpanName: "jobs.v1.JobService/ListJobs",
			SpanAttributes:  map[string]string{"rpc.service": "jobs.v1.JobService", "rpc.method": "ListJobs", "code.function.name": "github.com/acme/app.(*Service).ListJobs", "code.file.path": "rpc_list_jobs.go", "user.id": "u1"},
			EventAttributes: map[string]string{"exception.type": "*pgconn.PgError", "exception.message": `ERROR: relation "jobs" does not exist (SQLSTATE 42P01)`, "exception.stacktrace": "goroutine 1\nmain.main()"}},
		{ServiceName: "py", SpanName: "POST /orders/{id}", SpanAttributes: map[string]string{"http.route": "/orders/{id}", "code.function": "create_order", "code.filepath": "app/orders.py"},
			EventAttributes: map[string]string{"exception.type": "KeyError", "exception.message": "'sku-1234'"}},
		{ServiceName: "go", SpanName: "reconcile", SpanAttributes: map[string]string{"error.group": "ledger-drift"},
			EventAttributes: map[string]string{"exception.type": "*errors.errorString", "exception.message": "ledger drift on 12 rows"}},
		{ServiceName: "node", SpanName: "worker.tick", EventAttributes: map[string]string{"exception.message": "connect ECONNREFUSED 10.0.0.5:5432"}},
		{ServiceName: "rb", SpanName: "GET /x", SpanAttributes: map[string]string{"rpc.method": "OnlyMethod", "http.route": "/x"},
			EventAttributes: map[string]string{"exception.type": "NoMethodError", "exception.message": "undefined method `id' for nil\nline two"}},
	}
	var spans []spanRow
	for i, e := range cases {
		tr := fmt.Sprintf("t%d", i)
		spans = append(spans, spanRow{at: base.Add(time.Duration(i) * time.Second), trace: tr, span: tr + "-s", svc: e.ServiceName, name: e.SpanName,
			kind: "Server", status: "Error", attrs: e.SpanAttributes, exc: e.EventAttributes})
	}
	insertSpans(t, c, spans...)

	records := obsquery.ServerIssueRecordsSQL("otel_logs", "otel_traces", "toDateTime64('2026-12-12 09:00:00', 9)", "toDateTime64('2026-12-12 11:00:00', 9)")
	rows, err := c.Query(context.Background(), "SELECT TraceId, ScopeName, Body, LogAttributes, "+obsquery.ServerFingerprintSQL+", "+obsquery.ServerTitleSQL+", "+
		obsquery.ServerIssueCulpritSQL+", "+obsquery.ServerCauseSQL+" FROM ("+records+") ORDER BY TraceId")
	if err != nil {
		t.Fatalf("%v\n%s", err, records)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var trace, scope, body, fp, title, culprit, cause string
		var attrs map[string]string
		if err := rows.Scan(&trace, &scope, &body, &attrs, &fp, &title, &culprit, &cause); err != nil {
			t.Fatal(err)
		}
		var i int
		fmt.Sscanf(trace, "t%d", &i)
		want := obsquery.SpanExceptionRecord(cases[i])
		if scope != want.ScopeName || body != want.Body || fmt.Sprint(attrs) != fmt.Sprint(want.Attributes) {
			t.Errorf("case %d: SQL row (%q, %q, %v), Go (%q, %q, %v)", i, scope, body, attrs, want.ScopeName, want.Body, want.Attributes)
		}
		for _, cmp := range []struct{ what, sql, gold string }{
			{"fingerprint", fp, obsquery.ServerFingerprint(want)},
			{"title", title, obsquery.ServerTitle(want)},
			{"culprit", culprit, obsquery.ServerIssueCulprit(want)},
			{"cause", cause, obsquery.ServerCause(want)},
		} {
			if cmp.sql != cmp.gold {
				t.Errorf("case %d: %s: SQL %q, Go %q", i, cmp.what, cmp.sql, cmp.gold)
			}
		}
		n++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(cases) {
		t.Fatalf("read %d span exception records, want %d", n, len(cases))
	}
}
