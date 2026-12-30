package cli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
)

// doctorSpanRow is one service's row of the spans statement.
func doctorSpanRow(service string, spans, versioned, inEnv, otherEnvs int, otherEnv, sdk string) []any {
	return []any{service, jn(fmt.Sprint(spans)), jn(fmt.Sprint(versioned)), jn(fmt.Sprint(inEnv)), jn(fmt.Sprint(otherEnvs)), otherEnv, sdk}
}

type doctorLogCounts struct {
	logs, errs, groupable, traced, events, versioned, inEnv, otherEnvs int
	groupableTraced                                                    int
}

// doctorLogRow is one service's row of the logs statement.
func doctorLogRow(service string, counts doctorLogCounts, otherEnv, sdk string) []any {
	n := func(i int) json.Number { return jn(fmt.Sprint(i)) }
	return []any{service, n(counts.logs), n(counts.errs), n(counts.groupable), n(counts.traced), n(counts.events), n(counts.versioned), n(counts.inEnv), n(counts.otherEnvs), otherEnv, sdk, n(counts.groupableTraced)}
}

var doctorSpanCols = []obsbackend.Column{{Name: "service"}, {Name: "spans"}, {Name: "versioned"}, {Name: "in_env"}, {Name: "other_envs"}, {Name: "other_env"}, {Name: "sdk_language"}}
var doctorLogCols = []obsbackend.Column{{Name: "service"}, {Name: "logs"}, {Name: "errors"}, {Name: "errors_groupable"}, {Name: "errors_traced"}, {Name: "events"}, {Name: "versioned"}, {Name: "in_env"}, {Name: "other_envs"}, {Name: "other_env"}, {Name: "sdk_language"}, {Name: "errors_groupable_traced"}}

func doctorRunner(spans, logs [][]any) *scriptedRunner {
	return &scriptedRunner{answers: []scriptedAnswer{
		{"otel_traces", obsbackend.Result{Columns: doctorSpanCols, Rows: spans}},
		{"otel_logs", obsbackend.Result{Columns: doctorLogCols, Rows: logs}},
	}}
}

func doctorServices(t *testing.T, out string) map[string]map[string]any {
	t.Helper()
	doc := decode(t, out)
	if doc["schema"] != "forge.obs.doctor/v1" || doc["ok"] != true || doc["exit_code"] != float64(0) {
		t.Fatalf("head = %v %v %v\n%s", doc["schema"], doc["ok"], doc["exit_code"], out)
	}
	byName := map[string]map[string]any{}
	for _, s := range doc["services"].([]any) {
		m := s.(map[string]any)
		byName[m["service"].(string)] = m
	}
	return byName
}

func missingCodes(s map[string]any) []string {
	var out []string
	for _, g := range s["missing"].([]any) {
		out = append(out, g.(map[string]any)["code"].(string))
	}
	return out
}

// A service that does everything reaches tier 3 and has nothing missing; the
// others stop at the first tier their telemetry does not prove, each with the
// concrete gap and the command that closes it.
func TestObsDoctorJudgesEachServicesTier(t *testing.T) {
	sr := doctorRunner(
		[][]any{
			doctorSpanRow("api", 100, 100, 100, 0, "", "python"),
			doctorSpanRow("billing", 40, 0, 0, 0, "", "go"),      // traces only: no logs, no release attributes
			doctorSpanRow("worker", 30, 30, 30, 0, "", "nodejs"), // spans fine; logs unbridged errors
			doctorSpanRow("web", 50, 50, 0, 1, "production", "ruby"),
		},
		[][]any{
			// api: errors with exception.type and a trace id, events, release attrs: tier 3.
			doctorLogRow("api", doctorLogCounts{60, 5, 5, 5, 3, 60, 60, 0, 5}, "", "python"),
			// worker: ERROR records, but only message text and no trace id.
			doctorLogRow("worker", doctorLogCounts{20, 4, 0, 0, 0, 20, 20, 0, 0}, "", "nodejs"),
			// web: bridged and traced, but deployment.environment.name is "production", not the env.
			doctorLogRow("web", doctorLogCounts{10, 2, 2, 2, 0, 10, 0, 1, 2}, "production", "ruby"),
		},
	)
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	svcs := doctorServices(t, out)
	if len(svcs) != 4 {
		t.Fatalf("services = %v", svcs)
	}

	api := svcs["api"]
	if api["tier"] != float64(3) || api["tier_name"] != "events" || len(missingCodes(api)) != 0 {
		t.Errorf("api: tier=%v name=%v missing=%v, want tier 3 with nothing missing", api["tier"], api["tier_name"], missingCodes(api))
	}
	if api["sdk_language"] != "python" {
		t.Errorf("api sdk_language = %v", api["sdk_language"])
	}

	billing := svcs["billing"]
	if billing["tier"] != float64(0) || billing["tier_name"] != "traces" {
		t.Errorf("billing: tier=%v, want 0 (traces)", billing["tier"])
	}
	if got := strings.Join(missingCodes(billing), ","); got != "no_logs_exported,no_service_version,wrong_environment,no_events" {
		t.Errorf("billing missing = %s", got)
	}
	sug := fmt.Sprint(billing["suggested"])
	if strings.Contains(sug, "forge obs init dev") {
		t.Errorf("a suggested fix must not register the env and mint another token: %s", sug)
	}
	if !strings.Contains(sug, "forge obs init --lang go --write --service billing") || !strings.Contains(sug, "forge obs doctor dev --service billing --since 15m") {
		t.Errorf("billing suggested = %s", sug)
	}

	worker := svcs["worker"]
	if worker["tier"] != float64(0) || strings.Join(missingCodes(worker), ",") != "error_logs_ungroupable,error_logs_untraced,no_events" {
		t.Errorf("worker: tier=%v missing=%v (ERROR records with no exception data and no trace id must not reach issues)", worker["tier"], missingCodes(worker))
	}
	if !strings.Contains(fmt.Sprint(worker["suggested"]), "--lang node") {
		t.Errorf("telemetry.sdk.language nodejs must suggest --lang node: %v", worker["suggested"])
	}
	if tiers := worker["tiers"].(map[string]any); tiers["traces"] != true || tiers["issues"] != false || tiers["releases"] != true {
		t.Errorf("worker tiers = %v: releases can be reached without issues", tiers)
	}

	web := svcs["web"]
	if web["tier"] != float64(1) || web["tier_name"] != "issues" {
		t.Errorf("web: tier=%v, want 1", web["tier"])
	}
	var envGap map[string]any
	for _, g := range web["missing"].([]any) {
		if g.(map[string]any)["code"] == "wrong_environment" {
			envGap = g.(map[string]any)
		}
	}
	if envGap == nil || !strings.Contains(envGap["message"].(string), `"production" arrives`) || !strings.Contains(envGap["message"].(string), `not "dev"`) {
		t.Errorf("web wrong_environment gap = %v: it must name the env that arrives", envGap)
	}

	doc := decode(t, out)
	sum := doc["summary"].(map[string]any)
	tiers := sum["tiers"].(map[string]any)
	if sum["services"] != float64(4) || tiers["traces"] != float64(4) || tiers["issues"] != float64(2) || tiers["releases"] != float64(1) || tiers["events"] != float64(1) {
		t.Errorf("summary = %v", sum)
	}
	// The least advanced service's fix leads the document's suggestions.
	if s := fmt.Sprint(doc["suggested"]); !strings.HasPrefix(s, "[forge obs init --lang") {
		t.Errorf("suggested = %s", s)
	}
}

func TestObsDoctorDisjointGroupableAndTracedErrors(t *testing.T) {
	// One ERROR has exception.type but no trace id; the other has a trace id
	// but no grouping attributes. Neither satisfies the issues contract.
	sr := doctorRunner(
		[][]any{doctorSpanRow("api", 1, 1, 1, 0, "", "python")},
		[][]any{doctorLogRow("api", doctorLogCounts{
			logs: 2, errs: 2, groupable: 1, traced: 1, groupableTraced: 0,
			events: 1, versioned: 2, inEnv: 2,
		}, "", "python")},
	)
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	api := doctorServices(t, out)["api"]
	tiers := api["tiers"].(map[string]any)
	if tiers["issues"] != false || tiers["releases"] != true || tiers["events"] != true || api["tier"] != float64(0) {
		t.Errorf("disjoint errors must not reach issues or higher cumulative tiers: %v", api)
	}
	if got := strings.Join(missingCodes(api), ","); got != "error_logs_untraced" {
		t.Errorf("missing = %s", got)
	}
	summary := decode(t, out)["summary"].(map[string]any)["tiers"].(map[string]any)
	for _, tier := range []string{"issues", "releases", "events"} {
		if summary[tier] != float64(0) {
			t.Errorf("summary promoted disjoint errors to %s: %v", tier, summary)
		}
	}
	want := "countIf(SeverityNumber >= 17 AND (LogAttributes['exception.type'] != '' OR LogAttributes['code.function.name'] != '' OR LogAttributes['error.group'] != '') AND TraceId != '') AS errors_groupable_traced"
	if len(sr.ran) != 2 || !strings.Contains(sr.ran[1], want) {
		t.Errorf("logs statement must count the intersection: %v", sr.ran)
	}
}

// No ERROR log in the window proves nothing about exception capture: the
// issues tier is reported missing, never passed.
func TestObsDoctorNoErrorLogsIsUnprovenNotPassed(t *testing.T) {
	sr := doctorRunner(
		[][]any{doctorSpanRow("api", 10, 10, 10, 0, "", "python")},
		[][]any{doctorLogRow("api", doctorLogCounts{8, 0, 0, 0, 0, 8, 8, 0, 0}, "", "python")},
	)
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	api := doctorServices(t, out)["api"]
	if api["tiers"].(map[string]any)["issues"] != false || api["tier"] != float64(0) {
		t.Errorf("api = %v: no ERROR log reached issues", api)
	}
	if got := strings.Join(missingCodes(api), ","); got != "no_error_logs,no_events" {
		t.Errorf("missing = %s", got)
	}
}

// The SDK's default service name is flagged, and a service with logs only is
// still listed (a worker that exports no spans).
func TestObsDoctorUnnamedServiceAndLogsOnly(t *testing.T) {
	sr := doctorRunner(
		[][]any{doctorSpanRow("unknown_service:node", 5, 5, 5, 0, "", "nodejs")},
		[][]any{doctorLogRow("cron", doctorLogCounts{3, 1, 1, 0, 0, 3, 3, 0, 0}, "", "")},
	)
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	svcs := doctorServices(t, out)
	if !strings.Contains(strings.Join(missingCodes(svcs["unknown_service:node"]), ","), "unnamed_service") {
		t.Errorf("an SDK-default service name must be flagged: %v", missingCodes(svcs["unknown_service:node"]))
	}
	cron := svcs["cron"]
	if cron["tier"] != float64(-1) || cron["tier_name"] != "no traces" || !strings.Contains(strings.Join(missingCodes(cron), ","), "no_traces") {
		t.Errorf("cron = %v: logs with no spans is below tier 0", cron)
	}
	if strings.Contains(fmt.Sprint(cron["suggested"]), "--lang") {
		t.Errorf("no sdk language is reported, so no --lang is guessed: %v", cron["suggested"])
	}
	if !strings.Contains(fmt.Sprint(cron["suggested"]), "skill load observability/monitoring-only") {
		t.Errorf("cron suggested = %v", cron["suggested"])
	}
}

func TestObsDoctorEmptyEnvSaysSoAndPointsAtInit(t *testing.T) {
	out, _, err := obsRun(t, devFacts(), doctorRunner(nil, nil), "doctor", "dev", "--json")
	if err != nil {
		t.Fatal(err)
	}
	doc := decode(t, out)
	if !strings.Contains(fmt.Sprint(doc["note"]), "no spans or logs arrived from env dev") || fmt.Sprint(doc["services"]) != "[]" {
		t.Errorf("note = %v services = %v", doc["note"], doc["services"])
	}
	if !strings.Contains(fmt.Sprint(doc["suggested"]), "forge obs init dev") {
		t.Errorf("suggested = %v", doc["suggested"])
	}
}

func TestObsDoctorHumanOutput(t *testing.T) {
	sr := doctorRunner(
		[][]any{doctorSpanRow("api", 10, 0, 0, 0, "", "python")},
		[][]any{doctorLogRow("api", doctorLogCounts{4, 1, 1, 1, 0, 0, 0, 0, 1}, "", "python")},
	)
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SERVICE", "TIER", "api", "issues", "service.version is missing on 14 of 14 records", "fix: set service.version", "next:", Name() + " skill load observability/monitoring-only", "forge obs doctor dev --since 15m"} {
		if !strings.Contains(out, want) {
			t.Errorf("human output lacks %q:\n%s", want, out)
		}
	}
}

// doctor reads with two read-only statements bound to the env's scope, and
// --explain prints them without running either.
func TestObsDoctorStatementsAreScopedAndExplainRunsNothing(t *testing.T) {
	sr := doctorRunner(nil, nil)
	if _, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--service", "api"); err != nil {
		t.Fatal(err)
	}
	if len(sr.ran) != 2 {
		t.Fatalf("ran %d statements, want 2 (spans, logs): %v", len(sr.ran), sr.ran)
	}
	for _, sql := range sr.ran {
		for _, want := range []string{"ResourceAttributes['rum.sessionId'] = ''", "GROUP BY"} {
			if !strings.Contains(sql, want) {
				t.Errorf("statement lacks %q:\n%s", want, sql)
			}
		}
	}

	sr = doctorRunner(nil, nil)
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--explain")
	if err != nil {
		t.Fatal(err)
	}
	if len(sr.ran) != 0 {
		t.Errorf("--explain ran %d statements", len(sr.ran))
	}
	for _, want := range []string{"-- doctor spans", "-- doctor logs", "FROM otel_traces", "FROM otel_logs"} {
		if !strings.Contains(out, want) {
			t.Errorf("--explain output lacks %q:\n%s", want, out)
		}
	}
}

// An unreadable env is exit 2 with the document saying so, not an empty
// "nothing arrived" that reads as an adoption gap.
func TestObsDoctorUnreadableTelemetryExitsTwo(t *testing.T) {
	sr := &scriptedRunner{err: obsbackend.Undetermined("the local ClickStack cannot be reached")}
	out, _, err := obsRun(t, devFacts(), sr, "doctor", "dev", "--json")
	if exitCodeForError(err) != 2 {
		t.Fatalf("exit = %d (%v), want 2", exitCodeForError(err), err)
	}
	doc := decode(t, out)
	if doc["schema"] != "forge.obs.doctor/v1" || doc["ok"] != false || doc["exit_code"] != float64(2) {
		t.Errorf("head = %v", doc)
	}
	if _, has := doc["services"]; has {
		t.Errorf("a failed read states no services: %v", doc["services"])
	}

	// A mistyped flag is the caller's mistake: exit 1.
	_, _, err = obsRun(t, devFacts(), doctorRunner(nil, nil), "doctor", "dev", "--filter", "a=b")
	if exitCodeForError(err) != 1 {
		t.Errorf("--filter: exit = %d (%v), want 1", exitCodeForError(err), err)
	}
}

// The --lang a doctor suggestion names, from what the SDK reported: an Android
// app runs the Java SDK, so its os.name decides.
func TestObsDoctorLang(t *testing.T) {
	for _, c := range []struct{ sdk, os, want string }{
		{"python", "", "python"},
		{"nodejs", "linux", "node"},
		{"java", "Linux", "java"},
		{"java", "Android", "android"},
		{"swift", "iOS", "swift"},
		{"deno", "", "deno"},
		{"deno-rust", "", "deno"},
		{"webjs", "", ""},
		{"", "", ""},
	} {
		if got := obsDoctorLang(c.sdk, c.os); got != c.want {
			t.Errorf("obsDoctorLang(%q, %q) = %q, want %q", c.sdk, c.os, got, c.want)
		}
	}
}
