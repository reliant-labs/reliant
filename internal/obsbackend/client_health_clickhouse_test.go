package obsbackend_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsbackend/obstest"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestClientBuildsAgainstClickHouse runs the client statements on the
// exporter's tables: sessions and users per build from records and spans,
// crashes by every spelling an SDK emits them in, MetricKit's exits by the
// payload's own build, and nothing from another service or env.
func TestClientBuildsAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the client build statements against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	write(t, strings.Join(clientSeed(now), ";\n")+";")

	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-2 * time.Hour), To: now}}
	got, err := obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "ios"})
	if err != nil {
		t.Fatalf("%v\n%+v", err, got.Statements)
	}
	by := map[string]obsquery.ClientBuild{}
	for _, x := range got.Builds {
		by[x.Build] = x
	}
	// Newest first (obsquery.CompareClientBuilds): version then build as
	// numbers, whenever each was first seen. 411 and 1.3.9 are still in use
	// beside 412, their first records in the range came after 412's, and
	// 411's first retained record (its original sightings expired) is a day
	// later than 412's. MetricKit-only 10 (version 2.0) is after 9. The
	// unnumbered dev builds come last, the one first seen later first.
	// React Native binary 300's over-the-air updates are newer than it, the
	// one first seen later first (otaB's id begins with digits).
	var order []string
	for _, x := range got.Builds {
		order = append(order, x.Build)
	}
	if want := []string{"10", "9", "412", "411", "1.3.9", "410", "300." + otaA, "300." + otaB, "300", "dev-a1", "dev-z9"}; strings.Join(order, " ") != strings.Join(want, " ") {
		t.Fatalf("order = %v, want %v\n%+v", order, want, got.Builds)
	}
	// Another app whose telemetry names service.version 1.4.0+<build>, and
	// MetricKit 1.4.0: 413 (MetricKit-only until its sessions at the end of
	// the range) is newer than session build 412,
	// and session build 414 (app.build unset) newer than both; each
	// statement orders its own rows so, and limits keep the newest.
	mixed, err := obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "ios2"})
	if err != nil || len(mixed.Builds) != 3 || mixed.Builds[0].Build != "1.4.0+414" || mixed.Builds[1].Build != "413" || mixed.Builds[2].Build != "412" {
		t.Errorf("ios2 = %+v (%v), want 1.4.0+414, 413, 412", mixed.Builds, err)
	}
	// The sessions statement orders the two version spellings the same way.
	ios2 := n
	ios2.Services = []string{"ios2"}
	raw, err := l.Query(context.Background(), obsbackend.QueryRequest{Narrow: ios2, SQL: obsquery.ClientBuildsSQL(), Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	var rawOrder []string
	for _, r := range raw.Rows {
		rawOrder = append(rawOrder, fmt.Sprint(r[0]))
	}
	if strings.Join(rawOrder, " ") != "1.4.0+414 413 412" {
		t.Errorf("ios2 sessions statement order = %v, want 1.4.0+414 413 412", rawOrder)
	}
	withoutLatest := n
	withoutLatest.Range.To = now.Add(-28 * time.Minute) // before 1.4.0+414
	one, err := obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: withoutLatest, App: "ios2", Limit: 1})
	if err != nil || len(one.Builds) != 1 || one.Builds[0].Build != "413" {
		t.Errorf("ios2 limit 1 = %+v (%v), want 413", one.Builds, err)
	}
	two, err := obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "ios2", Limit: 2})
	if err != nil || len(two.Builds) != 2 || two.Builds[0].Build != "1.4.0+414" || two.Builds[1].Build != "413" {
		t.Errorf("ios2 limit 2 = %+v (%v), want 1.4.0+414 and 413", two.Builds, err)
	}
	// The statements order their rows the same way, so a limit keeps the
	// newest builds: each statement's own rows, before any merge.
	scoped := n
	scoped.Services = []string{"ios"}
	for sql, want := range map[string][]string{
		obsquery.ClientBuildsSQL(): {"412", "411", "1.3.9", "300." + otaA, "300." + otaB, "300", "dev-a1", "dev-z9"},
		obsquery.ClientExitsSQL():  {"10", "9", "412", "410"},
	} {
		res, err := l.Query(context.Background(), obsbackend.QueryRequest{Narrow: scoped, SQL: sql, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		var rows []string
		for _, r := range res.Rows {
			rows = append(rows, fmt.Sprint(r[0]))
		}
		if strings.Join(rows, " ") != strings.Join(want, " ") {
			t.Errorf("statement order = %v, want %v", rows, want)
		}
	}
	top, err := obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "ios", Limit: 2})
	if err != nil || len(top.Builds) != 2 || top.Builds[0].Build != "10" || top.Builds[1].Build != "9" {
		t.Errorf("limit 2 = %+v (%v), want 10 and 9", top.Builds, err)
	}
	top, err = obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "ios", Limit: 4})
	if err != nil || len(top.Builds) != 4 || top.Builds[2].Build != "412" || top.Builds[3].Build != "411" {
		t.Errorf("limit 4 = %+v (%v), want 10, 9, 412 and 411", top.Builds, err)
	}
	b := by["412"]
	if b.Version != "1.4.0" || b.Sessions != 4 || b.CrashedSessions != 2 || b.Users != 3 || b.CrashedUsers != 2 || b.Crashes != 3 || b.Errors != 1 {
		t.Errorf("build 412 = %+v", b)
	}
	if r, ok := b.CrashFreeSessions(); !ok || r != 0.5 {
		t.Errorf("crash-free sessions of 412 = %v %v, want 0.5", r, ok)
	}
	// 90+2+6+1+1 + 100 exits, 2+1 of them crashes (a memory-pressure or
	// resource-limit kill is the system's, not a crash).
	if b.Exits != 200 || b.CrashExits != 3 || b.Payloads != 2 {
		t.Errorf("MetricKit of 412 = exits %v crash %v payloads %d", b.Exits, b.CrashExits, b.Payloads)
	}
	// The records before the range set when a build was first seen and
	// count nothing else.
	if b := by["411"]; b.Sessions != 1 || b.CrashedSessions != 0 || !b.FirstSeen.Equal(now.AddDate(0, 0, -28)) {
		t.Errorf("build 411 = %+v", b)
	}
	// A record without app.build is of the build its service.version names.
	if b := by["1.3.9"]; b.Sessions != 1 || b.Version != "1.3.9" || !b.FirstSeen.Equal(now.AddDate(0, 0, -20)) {
		t.Errorf("build 1.3.9 = %+v", b)
	}
	if b := by["410"]; b.Version != "1.3.8" || b.Sessions != 0 || b.Exits != 20 || b.CrashExits != 10 || b.Payloads != 1 || !b.FirstSeen.Equal(now.AddDate(0, 0, -30)) {
		t.Errorf("MetricKit-only build 410 = %+v", b)
	}
	// The React Native recipe (observability/instrument/react-native):
	// session.id on the resource only, a session-start INFO record on every
	// launch. The healthy launch counts in the denominator; the launch whose
	// only crash record is a FATAL JavaScript error is crashed.
	if b := by["300"]; b.Sessions != 2 || b.CrashedSessions != 1 || b.Crashes != 1 {
		t.Errorf("React Native build 300 = %+v, want 2 sessions, 1 crashed", b)
	}
}

// EAS Update ids: otaA's first group is letters, otaB's all digits.
const (
	otaA = "a3f1c2d4-5b6e-4f70-8a9b-0c1d2e3f4a5b"
	otaB = "12345678-9abc-4def-8012-3456789abcde"
)

// clientSeed is an iOS app's telemetry in env dev, an hour before now, with
// records of another service and env that must stay out.
func clientSeed(now time.Time) []string {
	at := func(i int) string {
		return fmt.Sprintf("toDateTime64('%s', 9)", now.Add(-time.Duration(60-i)*time.Minute).Format("2006-01-02 15:04:05.000000000"))
	}
	daysAgo := func(d int) string {
		return fmt.Sprintf("toDateTime64('%s', 9)", now.AddDate(0, 0, -d).Format("2006-01-02 15:04:05.000000000"))
	}
	resAttrs := func(svc, env, version, build string) string {
		r := fmt.Sprintf("'service.name','%s','deployment.environment.name','%s','service.version','%s'", svc, env, version)
		if build != "" {
			r += ",'app.build','" + build + "'"
		}
		return r
	}
	res := func(svc, env, version, build string) string { return "map(" + resAttrs(svc, env, version, build) + ")" }
	logRes := func(ts, svc, resource string, sev int, event, attrs string) string {
		return fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, SeverityNumber, ServiceName, Body, ResourceAttributes, LogAttributes, EventName)
SELECT %s, %d, '%s', '', %s, map(%s), '%s'`, ts, sev, svc, resource, attrs, event)
	}
	// log: a record of the app (sev, event name, attributes).
	log := func(i int, svc, env, version, build string, sev int, event, attrs string) string {
		return logRes(at(i), svc, res(svc, env, version, build), sev, event, attrs)
	}
	spanAt := func(ts string, i int, svc, env, version, build, name, attrs string) string {
		return fmt.Sprintf(`INSERT INTO otel_traces (Timestamp, TraceId, SpanId, SpanName, SpanKind, ServiceName, ResourceAttributes, SpanAttributes, Duration, StatusCode)
SELECT %s, 't%d', 's%d', '%s', 'Client', '%s', %s, map(%s), 1000, 'Unset'`, ts, i, i, name, svc, res(svc, env, version, build), attrs)
	}
	span := func(i int, svc, env, version, build, name, attrs string) string {
		return spanAt(at(i), i, svc, env, version, build, name, attrs)
	}
	// rn is a React Native launch as its recipe sends it: session.id on
	// the resource, none on the record.
	rnBuild := func(i int, build, session string, sev int, attrs string) string {
		return logRes(at(i), "ios", "map("+resAttrs("ios", "dev", "0.9.0+"+build, build)+",'session.id','"+session+"')", sev, "", attrs)
	}
	rn := func(i int, session string, sev int, attrs string) string {
		return rnBuild(i, "300", session, sev, attrs)
	}
	sess := func(id, install string) string {
		return fmt.Sprintf("'session.id','%s','app.installation.id','%s'", id, install)
	}
	stmts := []string{
		// Build 412 (1.4.0): sessions a, b, c, d over installs i1, i2, i3.
		span(1, "ios", "dev", "1.4.0", "412", "GET /v1/workouts", sess("a", "i1")),
		span(2, "ios", "dev", "1.4.0", "412", "GET /v1/workouts", sess("b", "i2")),
		log(3, "ios", "dev", "1.4.0", "412", 9, "", sess("c", "i3")),
		log(4, "ios", "dev", "1.4.0", "412", 9, "session.start", sess("d", "i1")),
		// A KSCrash crash in session a (severity unspecified, exception.type).
		log(5, "ios", "dev", "1.4.0", "412", 0, "device.crash", sess("a", "i1")+",'exception.type','EXC_BAD_ACCESS (SIGSEGV)'"),
		// An Android-style crash event with a severity of its own, in session b.
		log(6, "ios", "dev", "1.4.0", "412", 17, "app.crash", sess("b", "i2")+",'exception.type','java.lang.IllegalStateException'"),
		// An ERROR that is no crash, in session c.
		log(7, "ios", "dev", "1.4.0", "412", 17, "", sess("c", "i3")+",'exception.type','SyncError'"),
		// A FATAL with no session: a crash, not a session.
		log(8, "ios", "dev", "1.4.0", "412", 21, "", "'exception.type','Abort'"),
		// Build 411 (1.3.9), no app.build on one record: service.version is the build.
		span(9, "ios", "dev", "1.3.9", "411", "GET /v1/workouts", sess("e", "i4")),
		span(10, "ios", "dev", "1.3.9", "", "GET /v1/workouts", sess("f", "i5")),
		// MetricKit: two device-days of build 412, one of build 410 (no session telemetry).
		span(11, "ios", "dev", "1.4.0", "412", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','412','metrickit.latest_application_version','1.4.0','metrickit.app_exit.foreground.normal_app_exit_count','90','metrickit.app_exit.foreground.bad_access_exit_count','2','metrickit.app_exit.background.memory_pressure_exit_count','6','metrickit.app_exit.background.bad_access-exit_count','1','metrickit.app_exit.foreground.memory_resource_limit_exit-count','1'"),
		span(12, "ios", "dev", "1.4.0", "412", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','412','metrickit.latest_application_version','1.4.0','metrickit.app_exit.foreground.normal_app_exit_count','100'"),
		span(13, "ios", "dev", "1.4.1", "413", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','410','metrickit.latest_application_version','1.3.8','metrickit.app_exit.foreground.normal_app_exit_count','10','metrickit.app_exit.foreground.abnormal_exit_count','10'"),
		// Before the range: when 412, 411, 1.3.9 and 410 were first seen.
		// 412 and 411 shipped before retention began: their first retained
		// records are 412's, then a day later the less active 411's.
		spanAt(daysAgo(29), 24, "ios", "dev", "1.4.0", "412", "GET /v1/workouts", sess("a0", "i9")),
		spanAt(daysAgo(28), 20, "ios", "dev", "1.3.9", "411", "GET /v1/workouts", sess("e0", "i9")),
		spanAt(daysAgo(20), 21, "ios", "dev", "1.3.9", "", "GET /v1/workouts", sess("f0", "i9")),
		spanAt(daysAgo(30), 22, "ios", "dev", "1.3.8", "410", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','410','metrickit.latest_application_version','1.3.8','metrickit.app_exit.foreground.abnormal_exit_count','50'"),
		// MetricKit-only builds 9 and 10 of version 2.0, 9 first seen later.
		span(17, "ios", "dev", "2.0", "", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','9','metrickit.latest_application_version','2.0','metrickit.app_exit.foreground.normal_app_exit_count','5'"),
		span(16, "ios", "dev", "2.0", "", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','10','metrickit.latest_application_version','2.0','metrickit.app_exit.foreground.normal_app_exit_count','5'"),
		// Unnumbered builds: dev-z9 first seen five days ago, dev-a1 now.
		spanAt(daysAgo(5), 25, "ios", "dev", "dev", "dev-z9", "GET /v1/workouts", sess("z0", "i8")),
		span(26, "ios", "dev", "dev", "dev-z9", "GET /v1/workouts", sess("z1", "i8")),
		span(27, "ios", "dev", "dev", "dev-a1", "GET /v1/workouts", sess("a1", "i8")),
		// React Native build 300: a healthy launch (session start only) and
		// one ended by a fatal JavaScript error.
		rn(18, "rn1", 9, "'event.name','session.start'"),
		rn(19, "rn2", 9, "'event.name','session.start'"),
		rn(23, "rn2", 21, "'exception.type','TypeError','error.group','mobile.js:TypeError'"),
		// Over-the-air updates of 300, otaB first, then otaA.
		rnBuild(28, "300."+otaB, "rn3", 9, "'event.name','session.start'"),
		rnBuild(29, "300."+otaA, "rn4", 9, "'event.name','session.start'"),
		// App ios2: session build 412 (service.version 1.4.0+412), a later
		// session build 414 with no app.build, and MetricKit-only 413.
		span(30, "ios2", "dev", "1.4.0+412", "412", "GET /v1/workouts", sess("m1", "j1")),
		span(34, "ios2", "dev", "1.4.0+414", "", "GET /v1/workouts", sess("m2", "j2")),
		// 413's own sessions name the version as MetricKit does, 1.4.0.
		span(35, "ios2", "dev", "1.4.0", "413", "GET /v1/workouts", sess("m3", "j3")),
		spanAt(daysAgo(3), 32, "ios2", "dev", "1.4.0", "", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','413','metrickit.latest_application_version','1.4.0','metrickit.app_exit.foreground.normal_app_exit_count','5'"),
		span(31, "ios2", "dev", "1.4.0", "", "MXMetricPayload",
			"'metrickit.metadata.app_build_version','413','metrickit.latest_application_version','1.4.0','metrickit.app_exit.foreground.normal_app_exit_count','5'"),
		// Out of scope: another service, another env.
		log(14, "api", "dev", "1.4.0", "412", 0, "device.crash", sess("z", "iz")+",'exception.type','X'"),
		log(15, "ios", "prod", "1.4.0", "412", 0, "device.crash", sess("y", "iy")+",'exception.type','X'"),
	}
	return stmts
}

// TestAndroidExitsAgainstClickHouse counts Android's ApplicationExitInfo
// records as the build's exits, beside MetricKit's: crash, native crash and
// ANR exits are crashes, the system's and the user's are not; an exit is the
// build of the process that exited (app.exit.build), and it is no error of
// the build that reported it.
func TestAndroidExitsAgainstClickHouse(t *testing.T) {
	testkit.Slow(t, "boots a ClickHouse container and runs the client build statements against it")
	runner, write := obstest.Start(t)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	exit := func(i int, build, reason, exitBuild string, sev int) string {
		attrs := fmt.Sprintf("'app.exit.reason','%s','session.id','s%d'", reason, i)
		if exitBuild != "" {
			attrs += ",'app.exit.build','" + exitBuild + "'"
		}
		return fmt.Sprintf(`INSERT INTO otel_logs (Timestamp, SeverityNumber, ServiceName, Body, ResourceAttributes, LogAttributes, EventName)
SELECT toDateTime64('%s', 9), %d, 'droid', 'process exited', map('service.name','droid','deployment.environment.name','dev','service.version','1.4.0+%s','app.build','%s'), map(%s), 'app.exit'`,
			now.Add(-time.Duration(60-i)*time.Minute).Format("2006-01-02 15:04:05.000000000"), sev, build, build, attrs)
	}
	write(t, strings.Join([]string{
		exit(1, "412", "crash", "", 17),
		exit(2, "412", "crash_native", "", 17),
		exit(3, "412", "anr", "", 17),
		exit(4, "412", "user_requested", "", 9),
		exit(5, "412", "low_memory", "", 9),
		exit(6, "412", "10", "", 9), // REASON_USER_REQUESTED by number
		exit(7, "412", "5", "", 17), // REASON_CRASH_NATIVE by number
		// Reported by 412, exited while it ran 411.
		exit(8, "412", "anr", "411", 17),
		exit(9, "412", "exit_self", "411", 9),
	}, ";\n")+";")
	l := obsbackend.Local{Env: "dev", Runner: runner}
	n := obsbackend.Narrow{Range: obsbackend.Range{From: now.Add(-2 * time.Hour), To: now}}
	got, err := obsbackend.ClientBuilds(context.Background(), l, obsbackend.ClientBuildsRequest{Narrow: n, App: "droid"})
	if err != nil {
		t.Fatalf("%v\n%+v", err, got.Statements)
	}
	by := map[string]obsquery.ClientBuild{}
	for _, b := range got.Builds {
		by[b.Build] = b
	}
	if b := by["412"]; b.Exits != 7 || b.CrashExits != 4 || b.Payloads != 0 || b.Errors != 0 || b.Sessions != 9 {
		t.Errorf("build 412 = %+v, want 7 exits, 4 crash exits, no errors, 9 sessions", b)
	}
	if b := by["411"]; b.Exits != 2 || b.CrashExits != 1 {
		t.Errorf("build 411 = %+v, want 2 exits, 1 crash exit", b)
	}
	if r, ok := by["412"].CrashFreeExits(); !ok || r < 0.428 || r > 0.429 {
		t.Errorf("crash-free exits of 412 = %v %v", r, ok)
	}
}
