package obsquery_test

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// TestSloStatementsAreSQLPanels: every SLO statement passes the sql panel's
// guard and binds only the scope parameters, so QueryPanel runs it as the
// local ClickStack does. TestSloStatementsOnClickHouse runs them.
func TestSloStatementsAreSQLPanels(t *testing.T) {
	sc := obsquery.Scope{Database: "d", EnvRestricted: true, EnvIDs: []string{"env-1"}, Envs: []obsquery.Env{{ID: "env-1", Name: "prod"}},
		Start: time.Unix(0, 0), End: time.Unix(3600, 0)}
	avail := release.ShapeSlo{Workload: "api", Name: "a", Service: "api", Kind: release.SloKindAvailability, Target: 0.999, WindowDays: 28,
		Procedures: []string{"/x.v1.X/*", "/y.v1.Y/Get"}, ExcludeProcedures: []string{"/x.v1.X/Health"}}
	lat := release.ShapeSlo{Workload: "api", Name: "l", Service: "api", Kind: release.SloKindLatency, Target: 0.99, WindowDays: 7, LatencyThreshold: "250ms"}
	var sqls []string
	for _, s := range []release.ShapeSlo{avail, lat} {
		sql, err := obsquery.SloCountsQuery{Slo: s, Windows: []time.Duration{time.Hour, 28 * 24 * time.Hour}}.SQL()
		if err != nil {
			t.Fatal(err)
		}
		sqls = append(sqls, sql)
	}
	q := obsquery.SloObservedQuery{Services: []string{"b", "a"}}
	sqls = append(sqls, q.AvailabilitySQL(), q.LatencySQL())
	for _, sql := range sqls {
		if !strings.Contains(sql, "StartTimeUnix") || !strings.Contains(sql, "pts[1].3 > {from:DateTime64(9)} AND pts[1].3 <= pts[1].1") {
			t.Errorf("statement lacks initial cumulative sample accounting:\n%s", sql)
		}
		if _, err := (obsquery.SQLPanel{Scope: sc, SQL: sql, StepSeconds: 60}).Compile(); err != nil {
			t.Errorf("not a sql panel: %v\n%s", err, sql)
		}
	}
	for _, want := range []string{
		"startsWith(Attributes['procedure'], '/x.v1.X/') OR Attributes['procedure'] = '/y.v1.Y/Get'",
		"AND NOT (Attributes['procedure'] = '/x.v1.X/Health')",
		"ARRAY JOIN [3600, 2419200] AS w",
		"Attributes['error_class'] NOT IN ('user', 'canceled')",
	} {
		if !strings.Contains(sqls[0], want) {
			t.Errorf("availability statement lacks %q:\n%s", want, sqls[0])
		}
	}
	if !strings.Contains(sqls[1], "arrayCount(b -> b <= 0.250000001, bounds)") {
		t.Errorf("latency statement does not count buckets up to the threshold:\n%s", sqls[1])
	}
	if !strings.Contains(sqls[2], "ServiceName IN ('a', 'b')") {
		t.Errorf("observed statement does not narrow to the services:\n%s", sqls[2])
	}
}

func TestSloCountsQueryRefuses(t *testing.T) {
	ok := release.ShapeSlo{Workload: "api", Name: "a", Service: "api", Kind: release.SloKindAvailability, Target: 0.999, WindowDays: 28}
	for name, q := range map[string]obsquery.SloCountsQuery{
		"no window":       {Slo: ok},
		"a short window":  {Slo: ok, Windows: []time.Duration{time.Second}},
		"no service":      {Slo: release.ShapeSlo{Workload: "api", Name: "a", Kind: release.SloKindAvailability}, Windows: []time.Duration{time.Hour}},
		"an unknown kind": {Slo: release.ShapeSlo{Workload: "api", Name: "a", Service: "api", Kind: "joy"}, Windows: []time.Duration{time.Hour}},
		"no threshold":    {Slo: release.ShapeSlo{Workload: "api", Name: "a", Service: "api", Kind: release.SloKindLatency}, Windows: []time.Duration{time.Hour}},
	} {
		if _, err := q.SQL(); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
}
