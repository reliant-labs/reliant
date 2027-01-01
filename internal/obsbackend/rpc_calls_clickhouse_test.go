package obsbackend_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/obstest"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestRPCCallsAgainstClickHouse runs the statements behind `forge obs
// removed-rpcs` on the exporter's tables: a rare call must be counted, however
// its series began.
func TestRPCCallsAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the rpc call statements against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)
	from := now.Add(-14 * 24 * time.Hour)
	at := func(ts time.Time) string {
		return "toDateTime64('" + ts.UTC().Format("2006-01-02 15:04:05") + "', 9)"
	}
	// points writes a cumulative series from start, one point an hour.
	points := func(env, svc, inst, metric, procedure string, start, end, born time.Time, value string) string {
		attrs := "map()"
		if procedure != "" {
			attrs = "map('procedure','" + procedure + "')"
		}
		return fmt.Sprintf(`INSERT INTO otel_metrics_sum (ResourceAttributes, ServiceName, MetricName, Attributes, StartTimeUnix, TimeUnix, Value, AggregationTemporality, IsMonotonic)
SELECT map('deployment.environment.name','%s','service.instance.id','%s'), '%s', '%s', %s, %s, %s + INTERVAL n HOUR, %s, 2, true FROM (SELECT toInt64(number) n FROM numbers(%d))`,
			env, inst, svc, metric, attrs, at(born), at(start), value, int(end.Sub(start).Hours()))
	}
	old := from.Add(-30 * 24 * time.Hour)
	before, minuteIn := from.Add(-30*time.Minute), from.Add(time.Minute)
	restarted := from.Add(5*24*time.Hour + 30*time.Minute)
	span := func(svc, name, kind, attrs string, ago time.Duration) string {
		return fmt.Sprintf(`INSERT INTO otel_traces (Timestamp, TraceId, SpanId, SpanName, SpanKind, ServiceName, ResourceAttributes, SpanAttributes, Duration, StatusCode, TraceState)
SELECT %s, 't', 's', '%s', '%s', '%s', map('deployment.environment.name','prod','service.version','v9'), map(%s), 1, 'Unset', 'ot=th:e6666666666666'`, at(now.Add(-ago)), name, kind, svc, attrs)
	}
	write(t, strings.Join([]string{
		// The api runs through the whole window.
		points("prod", "api", "i1", "go.goroutine.count", "", before, now, old, "10"),
		// Called before the window and never in it.
		points("prod", "api", "i1", "rpc.server.calls", "/todo.v1.TodoService/Old", before, now, old, "500"),
		// Last called before the window by a process that stopped before it.
		points("prod", "api", "i0", "rpc.server.calls", "/todo.v1.TodoService/Gone", before, before.Add(time.Hour), old, "3"),
		// Called once, a minute into the window, by a process that runs since
		// long before it.
		points("prod", "api", "i1", "rpc.server.calls", "/todo.v1.TodoService/Early", minuteIn, now, old, "1"),
		// A process that started inside the window, called at once.
		points("prod", "api", "i5", "rpc.server.calls", "/todo.v1.TodoService/Young", minuteIn, now, from.Add(30*time.Second), "1"),
		// An old process first heard of a minute into the window: whether its
		// counter grew in it is not known, except for what it gained since.
		points("prod", "api", "i4", "rpc.server.calls", "/todo.v1.TodoService/Unknown", minuteIn, now, old, "7"),
		points("prod", "api", "i4", "rpc.server.calls", "/todo.v1.TodoService/UnknownThenCalled", minuteIn, now, old, "if(n < 5, 7, 9)"),
		// Called once before the window, and once by the process that took
		// its place: the counter reads 1 throughout.
		points("prod", "api", "i6", "rpc.server.calls", "/todo.v1.TodoService/Restarted", before, from.Add(5*24*time.Hour), old, "1"),
		points("prod", "api", "i6", "rpc.server.calls", "/todo.v1.TodoService/Restarted", restarted, now, restarted.Add(-time.Minute), "1"),
		// Called once, on day 7: the series is born with that call, and its
		// start time is the process's, before the window.
		points("prod", "api", "i1", "rpc.server.calls", "/todo.v1.TodoService/Weekly", from.Add(7*24*time.Hour), now, old, "1"),
		// Ten more an hour.
		points("prod", "api", "i1", "rpc.server.calls", "/todo.v1.TodoService/Busy", from.Add(-time.Hour), now, old, "1000 + n*10"),
		// Another env's calls, and another proto service's.
		points("staging", "api", "i2", "rpc.server.calls", "/todo.v1.TodoService/Old", from, now, old, "n"),
		points("prod", "api", "i1", "rpc.server.calls", "/bill.v1.BillService/Pay", from, now, old, "n"),
		// A worker that started two days ago and serves no rpc.
		points("prod", "worker", "i3", "go.goroutine.count", "", now.Add(-48*time.Hour), now, now.Add(-48*time.Hour), "10"),
		span("api", "todo.v1.TodoService/Weekly", "Server", "'forge.client_release','v7'", time.Hour),
		span("billing", "todo.v1.TodoService/Weekly", "Client", "", time.Hour),
		span("web", "todo.v1.TodoService/Weekly", "Client", "'forge.release','v7'", time.Hour),
		span("api", "todo.v1.TodoService/Weekly", "Internal", "", time.Hour),
		// Past the seven days a span read covers.
		span("ancient", "todo.v1.TodoService/Weekly", "Client", "", 9*24*time.Hour),
	}, ";\n")+";")

	l := obsbackend.Local{Env: "prod", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: from, To: now}}
	res, err := obsbackend.RPCCalls(context.Background(), l, n, []string{"todo.v1.TodoService"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, c := range res.Calls {
		got[c.Service+c.Procedure] = fmt.Sprintf("%v %s %v", c.Calls, c.LastCall.Format(time.DateTime), c.Unsettled)
	}
	want := map[string]string{
		"api/todo.v1.TodoService/Busy":              "3360 2026-01-20 11:00:00 0",
		"api/todo.v1.TodoService/Weekly":            "1 2026-01-13 12:00:00 0",
		"api/todo.v1.TodoService/Old":               "0 0001-01-01 00:00:00 0",
		"api/todo.v1.TodoService/Early":             "1 2026-01-06 12:01:00 0",
		"api/todo.v1.TodoService/Young":             "1 2026-01-06 12:01:00 0",
		"api/todo.v1.TodoService/Unknown":           "0 0001-01-01 00:00:00 1",
		"api/todo.v1.TodoService/UnknownThenCalled": "2 2026-01-06 17:01:00 1",
		"api/todo.v1.TodoService/Restarted":         "1 2026-01-11 12:30:00 0",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("calls = %v\nwant    %v", got, want)
	}
	cov := map[string]string{}
	for _, c := range res.Coverage {
		cov[c.Service] = fmt.Sprintf("%v %v %s", c.Hours, c.RPCSamples > 0, c.FirstSeen.Format(time.DateTime))
	}
	if w := "map[api:336 true 2026-01-06 12:00:00 worker:48 false 2026-01-18 12:00:00]"; fmt.Sprint(cov) != w {
		t.Errorf("coverage = %v\nwant       %s", cov, w)
	}

	callers, _, err := obsbackend.RPCCallers(context.Background(), l, n, []string{"todo.v1.TodoService/Weekly"})
	if err != nil {
		t.Fatal(err)
	}
	var who []string
	for _, c := range callers {
		who = append(who, fmt.Sprintf("%s %s %s %v", c.Service, c.Side, c.Release, c.Calls))
	}
	if w := "[api server v7 10 billing client v9 10 web client v7 10]"; fmt.Sprint(who) != w {
		t.Errorf("callers = %v\nwant      %s", who, w)
	}
}
