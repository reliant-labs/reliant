package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
)

var updateObsGoldens = flag.Bool("update-obs", false, "rewrite the forge obs golden files")

var obsNow = time.Date(2026, 10, 22, 12, 0, 0, 0, time.UTC)

// obsRun executes `forge obs <args>` in-process through the real root command,
// against runner (a fake ClickHouse) and the given facts, and returns stdout,
// stderr and the verb's error.
func obsRun(t *testing.T, facts obsbackend.Facts, runner obsbackend.Runner, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return facts, nil },
		Local: func(env string) obsbackend.Backend { return obsbackend.Local{Env: env, Runner: runner} },
		Now:   func() time.Time { return obsNow },
		// Nothing promoted: a verb test is not about the release ledger.
		Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
	}
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs(append([]string{"obs"}, args...))
	err := cmd.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

func devFacts() obsbackend.Facts {
	return obsbackend.Facts{Env: "dev", Declared: true, Enabled: true, HasLocal: true}
}

func obsGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "obs", name)
	if *updateObsGoldens {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update-obs)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	dec := json.NewDecoder(strings.NewReader(s))
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, s)
	}
	if dec.More() {
		t.Fatalf("stdout carries more than one document:\n%s", s)
	}
	return m
}

// scriptedRunner answers by substring and records the statements. It is safe
// for concurrent use (obs status reads its sections at once).
type scriptedRunner struct {
	mu      sync.Mutex
	ran     []string
	answers []scriptedAnswer
	err     error
}

type scriptedAnswer struct {
	contains string
	res      obsbackend.Result
}

func (s *scriptedRunner) Run(_ context.Context, st obsquery.Stmt, _ obsbackend.Limits) (obsbackend.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ran = append(s.ran, st.SQL)
	if s.err != nil {
		return obsbackend.Result{}, s.err
	}
	for _, a := range s.answers {
		if strings.Contains(st.SQL, a.contains) {
			return a.res, nil
		}
	}
	return obsbackend.Result{}, nil
}

func jn(s string) json.Number { return json.Number(s) }

func logsAnswer() scriptedAnswer {
	row := func(ts, svc, body, trace string, h int) []any {
		return []any{ts, "ERROR", jn("17"), svc, body, trace, "", map[string]any{"http.route": "/v1/jobs"}, map[string]any{}, jn(fmt.Sprint(h))}
	}
	return scriptedAnswer{"otel_logs", obsbackend.Result{Rows: [][]any{
		row("2026-10-22 11:59:50.000000000", "api", "connection refused", "0af7651916cd43dd8448eb211c80319c", 2),
		row("2026-10-22 11:59:40.000000000", "worker", "retrying", "", 1),
	}}}
}

func TestObsLogsJSONGolden(t *testing.T) {
	sr := &scriptedRunner{answers: []scriptedAnswer{logsAnswer()}}
	out, _, err := obsRun(t, devFacts(), sr, "logs", "dev", "service:api", "--json", "--limit", "10")
	if err != nil {
		t.Fatal(err)
	}
	obsGolden(t, "logs.json", out)
	doc := decode(t, out)
	for k, want := range map[string]any{"schema": "forge.obs.logs/v1", "ok": true, "exit_code": float64(0), "query_mode": "structured"} {
		if doc[k] != want {
			t.Errorf("%s = %v, want %v", k, doc[k], want)
		}
	}
	if sc := doc["scope"].(map[string]any); sc["env"] != "dev" || sc["backend"] != "local" {
		t.Errorf("scope = %v", sc)
	}
	if sug := fmt.Sprint(doc["suggested"]); !strings.Contains(sug, "forge obs trace 0af7651916cd43dd8448eb211c80319c dev") {
		t.Errorf("suggested = %s", sug)
	}
}

func TestObsLogsHumanAndPositionalDisambiguation(t *testing.T) {
	sr := &scriptedRunner{answers: []scriptedAnswer{logsAnswer()}}
	out, _, err := obsRun(t, devFacts(), sr, "logs", "service:api AND body:refused")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "connection refused") || !strings.Contains(out, "TIME") {
		t.Errorf("human output:\n%s", out)
	}
	if len(sr.ran) != 1 || !strings.Contains(sr.ran[0], "default.otel_logs") {
		t.Errorf("a lone query positional is the query, env defaults to dev: %v", sr.ran)
	}
	if looksLikeQuery("staging") || looksLikeQuery("prod-eu_1") || !looksLikeQuery("service:api") || !looksLikeQuery("a b") || !looksLikeQuery(`"x"`) {
		t.Error("env-vs-query disambiguation")
	}
}

func TestObsExplainPrintsSQLAndRunsNothing(t *testing.T) {
	sr := &scriptedRunner{}
	out, _, err := obsRun(t, devFacts(), sr, "endpoints", "dev", "--explain")
	if err != nil {
		t.Fatal(err)
	}
	if len(sr.ran) != 0 {
		t.Fatalf("--explain ran %d statements", len(sr.ran))
	}
	for _, want := range []string{"-- endpoints", "FROM default.otel_traces", "--param_p1="} {
		if !strings.Contains(out, want) {
			t.Errorf("explain output lacks %q:\n%s", want, out)
		}
	}
	out2, _, err := obsRun(t, devFacts(), sr, "traces", "dev", "--print-sql", "--json")
	if err != nil {
		t.Fatal(err)
	}
	st := decode(t, out2)["statements"].([]any)
	if len(st) == 0 || st[0].(map[string]any)["sql"] == "" || st[0].(map[string]any)["params"] == nil {
		t.Errorf("--print-sql is --explain; the JSON carries statements with params: %v", st)
	}
}

func TestObsFieldsProjectionAndRejection(t *testing.T) {
	sr := &scriptedRunner{answers: []scriptedAnswer{logsAnswer()}}
	out, _, err := obsRun(t, devFacts(), sr, "logs", "dev", "--json", "--fields", "logs.service,scope.env")
	if err != nil {
		t.Fatal(err)
	}
	obsGolden(t, "logs.fields.json", out)
	doc := decode(t, out)
	if _, ok := doc["suggested"]; ok {
		t.Error("--fields drops everything not selected, suggested included")
	}
	for _, k := range []string{"schema", "ok", "exit_code", "truncated"} {
		if _, ok := doc[k]; !ok {
			t.Errorf("the head and page are always kept; %s is missing", k)
		}
	}
	_, _, err = obsRun(t, devFacts(), sr, "logs", "dev", "--json", "--fields", "logs.srvice")
	if err == nil || !strings.Contains(err.Error(), "logs.service") {
		t.Errorf("a typo lists the real fields: %v", err)
	}
}

func TestObsTelemetryOffExits2WithTheRemedyInJSON(t *testing.T) {
	out, _, err := obsRun(t, obsbackend.Facts{Env: "staging"}, &scriptedRunner{}, "logs", "staging", "--json")
	if exitCodeForError(err) != 2 {
		t.Fatalf("exit code = %d (%v), want 2", exitCodeForError(err), err)
	}
	obsGolden(t, "logs.off.json", out)
	doc := decode(t, out)
	if doc["ok"] != false || doc["exit_code"] != float64(2) || !strings.Contains(doc["error"].(string), "telemetry is off for staging") {
		t.Errorf("failure document = %v", doc)
	}
}

func TestObsStoppedClickStackExits2NamingForgeEnvUp(t *testing.T) {
	down := obsbackend.DockerRunner{Env: "dev", Exec: func(context.Context, string, []string) ([]byte, error) {
		return nil, errors.New(`service "clickstack" is not running`)
	}}
	out, _, err := obsRun(t, devFacts(), down, "traces", "dev", "--json")
	if exitCodeForError(err) != 2 {
		t.Fatalf("exit code = %d, want 2: %v", exitCodeForError(err), err)
	}
	doc := decode(t, out)
	if sug := fmt.Sprint(doc["suggested"]); !strings.Contains(sug, "forge env up dev") {
		t.Errorf("suggested = %s", sug)
	}
	if doc["exit_code"] != float64(2) {
		t.Errorf("document and process disagree: %v", doc["exit_code"])
	}
}

// A cloud-resolved env reads through the control plane: the verb builds the
// cloud backend, and the document names it and the env id.
func TestObsCloudEnvReadsTheControlPlane(t *testing.T) {
	f := obsbackend.Facts{Env: "prod", Declared: true, Enabled: true, HasHosted: true, ControlPlane: "https://cp"}
	fc := &fakeCloudCaller{replies: map[string]string{
		"controlplane.v1.ObservabilityService/SearchLogs": `{"logs":[{"timestamp":"2026-10-22T11:59:00Z","severityText":"ERROR","severityNumber":17,"service":"api","body":"boom","traceId":"0af7651916cd43dd8448eb211c80319c"}]}`,
	}}
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	var out, errb bytes.Buffer
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return f, nil },
		Cloud: func(_ context.Context, env string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{Env: env, EnvID: "env-prod", OrgID: "org-1", Caller: fc}, nil
		},
		Now: func() time.Time { return obsNow },
	}
	cmd := newTestRootCmd(t)
	cmd.SetOut(&out)
	cmd.SetErr(&errb)
	cmd.SetArgs([]string{"obs", "logs", "prod", "--json"})
	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, errb.String())
	}
	doc := decode(t, out.String())
	scope, _ := doc["scope"].(map[string]any)
	if scope["backend"] != "cloud" || scope["env_id"] != "env-prod" {
		t.Errorf("scope %v", scope)
	}
	if !strings.Contains(out.String(), "boom") {
		t.Errorf("the record is missing:\n%s", out.String())
	}
	if len(fc.calls) != 1 || !strings.Contains(fc.calls[0].body, `"envIds":["env-prod"]`) || !strings.Contains(fc.calls[0].body, `"orgId":"org-1"`) {
		t.Errorf("request not bound to the env: %+v", fc.calls)
	}
}

// A cloud env whose control plane cannot be reached is "could not look".
func TestObsCloudUnreachableIsUndetermined(t *testing.T) {
	f := obsbackend.Facts{Env: "prod", Declared: true, Enabled: true, HasHosted: true, ControlPlane: "https://cp"}
	old := obsDepsOverride
	t.Cleanup(func() { obsDepsOverride = old })
	obsDepsOverride = &obsDeps{
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return f, nil },
		Cloud: func(context.Context, string) (obsbackend.Cloud, error) {
			return obsbackend.Cloud{}, obsbackend.Undetermined("env prod: cannot reach its control plane")
		},
		Now: func() time.Time { return obsNow },
	}
	cmd := newTestRootCmd(t)
	cmd.SetOut(io.Discard)
	cmd.SetErr(io.Discard)
	cmd.SetArgs([]string{"obs", "traces", "prod"})
	if err := cmd.ExecuteContext(context.Background()); exitCodeForError(err) != 2 {
		t.Errorf("err = %v, want exit 2", err)
	}
}

// fakeCloudCaller answers procedures with canned JSON and records requests.
// It is safe for concurrent use.
type fakeCloudCaller struct {
	mu      sync.Mutex
	replies map[string]string
	errs    map[string]error
	calls   []fakeCloudCall
	// refuse, when set, may refuse a call by its procedure and request body
	// before errs and replies are consulted.
	refuse func(procedure, body string) error
}

type fakeCloudCall struct{ procedure, body string }

func (f *fakeCloudCaller) Call(_ context.Context, procedure string, req, out any) error {
	b, _ := json.Marshal(req)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, fakeCloudCall{procedure, string(b)})
	if f.refuse != nil {
		if err := f.refuse(procedure, string(b)); err != nil {
			return err
		}
	}
	if err := f.errs[procedure]; err != nil {
		return err
	}
	reply, ok := f.replies[procedure]
	if !ok {
		return fmt.Errorf("unexpected call %s", procedure)
	}
	return json.Unmarshal([]byte(reply), out)
}

func TestObsQueryRefusesWritesAndCountsRawQueries(t *testing.T) {
	t.Setenv("FORGE_OBS_DEBUG", "1")
	sr := &scriptedRunner{}
	out, errOut, err := obsRun(t, devFacts(), sr, "query", "dev", "--sql", "drop table otel_logs", "--json")
	if exitCodeForError(err) != 1 {
		t.Fatalf("exit = %d, want 1: %v", exitCodeForError(err), err)
	}
	if len(sr.ran) != 0 {
		t.Error("a refused statement reached ClickHouse")
	}
	doc := decode(t, out)
	if doc["ok"] != false || !strings.Contains(doc["error"].(string), "must start with SELECT") {
		t.Errorf("guard message missing: %v", doc)
	}
	if !strings.Contains(errOut, "query_mode=raw") || !strings.Contains(errOut, "shape=") {
		t.Errorf("the raw query's shape is logged to stderr:\n%s", errOut)
	}

	sr = &scriptedRunner{answers: []scriptedAnswer{{"otel_logs", obsbackend.Result{Columns: []obsbackend.Column{{Name: "n", Type: "UInt64"}}, Rows: [][]any{{jn("7")}}}}}}
	out, errOut, err = obsRun(t, devFacts(), sr, "query", "dev", "--sql", "SELECT count() AS n FROM otel_logs WHERE ServiceName = 'checkout-secret-id-77'", "--json")
	if err != nil {
		t.Fatal(err)
	}
	obsGolden(t, "query.json", out)
	if doc := decode(t, out); doc["query_mode"] != "raw" {
		t.Errorf("query_mode = %v", doc["query_mode"])
	}
	if strings.Contains(errOut, "checkout-secret-id-77") || !strings.Contains(errOut, "ServiceName = ?") {
		t.Errorf("the shape log carries no literal:\n%s", errOut)
	}
}

func TestObsRawQueryLogIsSilentByDefault(t *testing.T) {
	t.Setenv("FORGE_OBS_DEBUG", "")
	sr := &scriptedRunner{answers: []scriptedAnswer{{"otel_logs", obsbackend.Result{}}}}
	_, errOut, err := obsRun(t, devFacts(), sr, "query", "dev", "--sql", "SELECT 1 FROM otel_logs", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if errOut != "" {
		t.Errorf("stderr must be silent unless FORGE_OBS_DEBUG is set: %q", errOut)
	}
}

func TestObsQueryNeedsExactlyOneSource(t *testing.T) {
	for _, args := range [][]string{{"query", "dev"}, {"query", "dev", "--sql", "SELECT 1", "--panel", "p.json"}} {
		if _, _, err := obsRun(t, devFacts(), &scriptedRunner{}, args...); exitCodeForError(err) != 1 {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func TestObsStructuredQueryModeAndRawAreDistinguishedInEveryDocument(t *testing.T) {
	sr := &scriptedRunner{}
	for _, v := range []string{"logs", "traces", "endpoints", "ops"} {
		out, _, err := obsRun(t, devFacts(), sr, v, "dev", "--json")
		if err != nil {
			t.Fatal(err)
		}
		if decode(t, out)["query_mode"] != "structured" {
			t.Errorf("%s: query_mode", v)
		}
	}
}

func TestResolveRange(t *testing.T) {
	r, err := resolveRange(obsNow, time.Hour, "", "")
	if err != nil || !r.To.Equal(obsNow) || !r.From.Equal(obsNow.Add(-time.Hour)) {
		t.Fatalf("%+v %v", r, err)
	}
	r, err = resolveRange(obsNow, time.Hour, "2026-10-22T10:00:00Z", "2026-10-22T10:30:00Z")
	if err != nil || r.To.Sub(r.From) != 30*time.Minute {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range [][3]string{{"yesterday", "", ""}, {"", "x", ""}, {"2026-10-22T13:00:00Z", "", ""}} {
		if _, err := resolveRange(obsNow, time.Hour, bad[0], bad[1]); err == nil || exitCodeForError(err) != 1 {
			t.Errorf("%v must be refused with exit 1: %v", bad, err)
		}
	}
	if _, err := resolveRange(obsNow, 0, "", ""); err == nil {
		t.Error("--since 0")
	}
}

func TestParseParams(t *testing.T) {
	got, err := parseParams([]string{"threshold=500", "name=a=b"})
	if err != nil || got["threshold"] != "500" || got["name"] != "a=b" {
		t.Errorf("%v %v", got, err)
	}
	for _, bad := range []string{"novalue", "=x", "bad name=1", "x;drop=1"} {
		if _, err := parseParams([]string{bad}); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestObsGroupHasNoObserveAlias(t *testing.T) {
	root := newTestRootCmd(t)
	for _, c := range root.Commands() {
		if c.Name() == "observe" {
			t.Error("`forge observe` is renamed to `forge obs` with no alias")
		}
		for _, a := range c.Aliases {
			if a == "observe" {
				t.Error("no alias for the old name")
			}
		}
	}
	var obs bool
	for _, c := range root.Commands() {
		if c.Name() == "obs" {
			obs = true
			var verbs []string
			for _, s := range c.Commands() {
				verbs = append(verbs, s.Name())
			}
			for _, want := range []string{"logs", "traces", "trace", "endpoints", "ops", "blast-radius", "metrics", "query", "profile", "alerts", "dashboards"} {
				if !strings.Contains(" "+strings.Join(verbs, " ")+" ", " "+want+" ") {
					t.Errorf("forge obs lacks %s (has %v)", want, verbs)
				}
			}
		}
	}
	if !obs {
		t.Error("no `forge obs` group")
	}
}

type cancelAfterRunner struct {
	inner  obsbackend.Runner
	calls  int
	cancel context.CancelFunc
	after  int
}

func (c *cancelAfterRunner) Run(ctx context.Context, st obsquery.Stmt, lim obsbackend.Limits) (obsbackend.Result, error) {
	c.calls++
	if c.calls >= c.after {
		c.cancel()
	}
	return c.inner.Run(ctx, st, lim)
}

// --follow --json is NDJSON: one record per line, each row once even when a
// later poll returns it again, and a closing envelope line on ^C that is a
// success (ending a follow is how it is used).
func TestObsLogsFollowIsNDJSONDedupedAndEndsWithTheEnvelope(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run := &cancelAfterRunner{inner: &scriptedRunner{answers: []scriptedAnswer{logsAnswer()}}, cancel: cancel, after: 3}

	var out bytes.Buffer
	d := obsDeps{Stdout: &out, Stderr: io.Discard, Now: func() time.Time { return obsNow },
		Facts: func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
		Local: func(env string) obsbackend.Backend { return obsbackend.Local{Env: env, Runner: run} }}
	var o obsLogsOpts
	o.out.JSON, o.out.Limit, o.follow, o.interval, o.since = true, 10, true, time.Millisecond, time.Minute
	if err := runObsLogs(ctx, d, "dev", "", o); err != nil {
		t.Fatalf("ending a follow is not a failure: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 2 records (each once, though every poll returned both) and the envelope, got %d lines:\n%s", len(lines), out.String())
	}
	for _, l := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not one JSON object per line: %v\n%s", err, l)
		}
	}
	if !strings.Contains(lines[0], `"body":"connection refused"`) || !strings.Contains(lines[2], `"end":true`) || !strings.Contains(lines[2], `"ok":true`) {
		t.Errorf("lines:\n%s", out.String())
	}
}

// traceOnlyBackend answers Trace with one span; nothing else is called.
type traceOnlyBackend struct {
	obsbackend.Backend
	start time.Time
}

func (b traceOnlyBackend) Info() obsbackend.Info {
	return obsbackend.Info{Env: "dev", Backend: obsbackend.BackendLocal}
}

func (b traceOnlyBackend) Trace(_ context.Context, req obsbackend.TraceRequest) (obsbackend.TraceResult, error) {
	return obsbackend.TraceResult{TraceID: req.TraceID, Spans: []obsbackend.Span{{SpanID: "a", Name: "GET /x", Service: "api", Start: b.start, DurationNs: 1e6}}}, nil
}

// `obs trace` stamps the release live when the trace started; an unreadable
// ledger warns and leaves the field out, never failing the verb.
func TestObsTraceStampsTheLiveRelease(t *testing.T) {
	start := obsNow.Add(-10 * time.Minute)
	run := func(release func(context.Context, string, time.Time) (*liveRelease, error)) (string, string, error) {
		var out, errb bytes.Buffer
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		obsDepsOverride = &obsDeps{
			Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
			Local:   func(string) obsbackend.Backend { return traceOnlyBackend{start: start} },
			Now:     func() time.Time { return obsNow },
			Release: release,
		}
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs([]string{"obs", "trace", "0af7651916cd43dd8448eb211c80319c", "dev", "--json"})
		err := cmd.ExecuteContext(context.Background())
		return out.String(), errb.String(), err
	}
	var askedAt time.Time
	out, _, err := run(func(_ context.Context, env string, at time.Time) (*liveRelease, error) {
		askedAt = at
		return &liveRelease{Version: "v1.4.2", PromotionID: "p-9", PromotedAt: at.Add(-time.Hour)}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !askedAt.Equal(start) {
		t.Errorf("looked up the release at %v, want the trace start %v", askedAt, start)
	}
	rel, _ := decode(t, out)["release"].(map[string]any)
	if rel["version"] != "v1.4.2" || rel["promotion_id"] != "p-9" {
		t.Errorf("release %v", rel)
	}

	out, errOut, err := run(func(context.Context, string, time.Time) (*liveRelease, error) {
		return nil, errors.New("ledger unreadable")
	})
	if err != nil {
		t.Fatalf("an unreadable ledger failed the verb: %v", err)
	}
	if _, ok := decode(t, out)["release"]; ok || !strings.Contains(errOut, "release live in dev is unknown") {
		t.Errorf("stdout %s stderr %s", out, errOut)
	}
}

// richTraceBackend answers Trace with the shape of trace
// 5546d32c35e0aede4eb48417a8cb43c2: a 10s handler, canceled, whose children
// cover 14ms, and an INFO "rpc failed" log whose attributes say why.
type richTraceBackend struct {
	obsbackend.Backend
	start time.Time
}

func (b richTraceBackend) Info() obsbackend.Info {
	return obsbackend.Info{Env: "dev", Backend: obsbackend.BackendLocal}
}

func (b richTraceBackend) Trace(_ context.Context, req obsbackend.TraceRequest) (obsbackend.TraceResult, error) {
	at := func(ms int) time.Time { return b.start.Add(time.Duration(ms) * time.Millisecond) }
	return obsbackend.TraceResult{TraceID: req.TraceID,
		Spans: []obsbackend.Span{
			{SpanID: "r", Name: "a.v1.Obs/GetServiceSignals", Kind: "server", Service: "admin", Start: at(0), DurationNs: 10_000 * 1e6, StatusCode: "unset",
				Attributes: map[string]string{"rpc.method": "a.v1.Obs/GetServiceSignals", "rpc.response.status_code": "CANCELED", "error.type": "CANCELED"}},
			{SpanID: "c", ParentID: "r", Name: "SELECT accounts", Kind: "client", Service: "admin", Start: at(11), DurationNs: 3e6, StatusCode: "unset",
				Attributes: map[string]string{"db.query.text": "SELECT id FROM accounts WHERE org_id = $1"}},
			{SpanID: "q", ParentID: "r", Name: "SELECT t.otel_logs", Kind: "client", Service: "admin", Start: at(1), DurationNs: 2e6, StatusCode: "error",
				StatusMessage: "context canceled", Attributes: map[string]string{"db.query.summary": "SELECT t.otel_logs", "db.clickhouse.query_id": "q-1", "db.clickhouse.read_rows": "2500000"}},
		},
		Logs: []obsbackend.LogRecord{{Time: at(10_000), Severity: "INFO", Service: "admin", Body: "rpc failed", SpanID: "r",
			Attributes: map[string]string{"error": "canceled: the request was canceled", "cause": "context canceled", "log.file.path": "/var/log/x"}}},
	}, nil
}

// The tree answers "why" without a second command: the rpc outcome and the
// failed statement inline, the failing log's error and cause under its span,
// and the 9.99s no child covers called out as uninstrumented.
func TestObsTraceShowsWhyAndWhereTheTimeWent(t *testing.T) {
	start := obsNow.Add(-10 * time.Minute)
	run := func(args ...string) string {
		var out, errb bytes.Buffer
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		obsDepsOverride = &obsDeps{
			Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
			Local:   func(string) obsbackend.Backend { return richTraceBackend{start: start} },
			Now:     func() time.Time { return obsNow },
			Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
		}
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs(append([]string{"obs", "trace", "0af7651916cd43dd8448eb211c80319c", "dev"}, args...))
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v\n%s", err, errb.String())
		}
		return out.String()
	}
	text := run()
	for _, want := range []string{
		"a.v1.Obs/GetServiceSignals  10.00s  rpc=CANCELED",
		`↳ log INFO rpc failed: error="canceled: the request was canceled" cause="context canceled"`,
		"SELECT t.otel_logs  2.0ms  read_rows=2.5M query_id=q-1  ERROR context canceled",
		"⋯ uninstrumented 9.99s of 10.00s (100%): largest gap +14ms → +10.00s, after the last child",
		`rpc failed  error="canceled: the request was canceled" cause="context canceled"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "/var/log/x") {
		t.Errorf("the log shipper's file path reached the output:\n%s", text)
	}

	doc := decode(t, run("--json"))
	root := doc["tree"].([]any)[0].(map[string]any)
	if root["key_attributes"].(map[string]any)["rpc"] != "CANCELED" || root["uninstrumented_ms"].(float64) < 9980 || root["gap_from_ms"].(float64) != 14 {
		t.Errorf("root node = %v", root)
	}
	var failed map[string]any
	for _, c := range root["children"].([]any) {
		if m := c.(map[string]any); m["name"] == "SELECT t.otel_logs" {
			failed = m
		}
	}
	if failed["message"] != "context canceled" || failed["key_attributes"].(map[string]any)["query_id"] != "q-1" {
		t.Errorf("failed statement node = %v", failed)
	}
	// A healthy span carries only its key attributes, unless --attributes
	// asks for every attribute (--full alone keeps the prior shape): the whole statement of a span named "SELECT accounts"
	// is in no key attribute (bug report 2d2db3bc).
	child := func(d map[string]any, name string) map[string]any {
		for _, c := range d["tree"].([]any)[0].(map[string]any)["children"].([]any) {
			if m := c.(map[string]any); m["name"] == name {
				return m
			}
		}
		return nil
	}
	if a := child(doc, "SELECT accounts")["attributes"]; a != nil {
		t.Errorf("a healthy span's attributes without --full: %v", a)
	}
	if a := child(decode(t, run("--json", "--full")), "SELECT accounts")["attributes"]; a != nil {
		t.Errorf("--full alone must keep its prior shape, got attributes %v", a)
	}
	all := decode(t, run("--json", "--attributes"))
	if a, _ := child(all, "SELECT accounts")["attributes"].(map[string]any); a["db.query.text"] != "SELECT id FROM accounts WHERE org_id = $1" {
		t.Errorf("--attributes must carry every span's attributes: %v", child(all, "SELECT accounts"))
	}
	log := doc["logs"].([]any)[0].(map[string]any)
	attrs := log["attributes"].(map[string]any)
	if attrs["cause"] != "context canceled" || attrs["log.file.path"] != nil {
		t.Errorf("log attributes = %v", attrs)
	}
}

// truncatedTraceBackend answers Trace with the shape of trace
// 6cdcc2b8d409e05528b82b2687a58af2: a handler that ran an N+1 loop for 30s
// until its deadline, 158,864 spans, of which the read got the first 10,000
// (the first ~2s), plus the backend's whole-trace counts.
type truncatedTraceBackend struct {
	obsbackend.Backend
	start time.Time
	// counted is whether the backend counted the whole trace (the local one
	// does; a control plane that cannot leaves the counts empty).
	counted bool
}

func (b truncatedTraceBackend) Info() obsbackend.Info {
	return obsbackend.Info{Env: "dev", Backend: obsbackend.BackendLocal}
}

func (b truncatedTraceBackend) Trace(_ context.Context, req obsbackend.TraceRequest) (obsbackend.TraceResult, error) {
	at := func(us int) time.Time { return b.start.Add(time.Duration(us) * time.Microsecond) }
	spans := []obsbackend.Span{{SpanID: "r", Name: "services.customers.v1.CustomersService/ArchiveCustomer", Kind: "server", Service: "api",
		Start: at(0), DurationNs: 30_000 * 1e6, StatusCode: "error", StatusMessage: "deadline exceeded"}}
	for i := 0; len(spans) < obsquery.MaxSpansPerTrace; i++ {
		id := fmt.Sprintf("u%d", i)
		spans = append(spans,
			obsbackend.Span{SpanID: id, ParentID: "r", Name: "orm.UpdateMaskedOrder", Kind: "internal", Service: "api", Start: at(i * 400), DurationNs: 300_000, StatusCode: "unset"},
			obsbackend.Span{SpanID: id + "q", ParentID: id, Name: "UPDATE orders", Kind: "client", Service: "api", Start: at(i*400 + 10), DurationNs: 200_000, StatusCode: "unset"})
	}
	res := obsbackend.TraceResult{TraceID: req.TraceID, Spans: spans[:obsquery.MaxSpansPerTrace], SpansTruncated: true}
	if b.counted {
		res.SpansInTrace = 158_864
		res.SpanNames = []obsbackend.SpanGroup{
			{Service: "api", Name: "orm.UpdateMaskedOrder", Count: 79_427, Total: 29_110 * time.Millisecond, P50: 300 * time.Microsecond, P95: 700 * time.Microsecond, Max: 40 * time.Millisecond, Errors: 1},
			{Service: "api", Name: "UPDATE orders", Count: 79_427, Total: 22_080 * time.Millisecond, P50: 200 * time.Microsecond, P95: 500 * time.Microsecond, Max: 39 * time.Millisecond},
			{Service: "api", Name: "services.customers.v1.CustomersService/ArchiveCustomer", Count: 1, Total: 30 * time.Second, Errors: 1},
		}
		res.SiblingRuns = []obsbackend.SpanGroup{{ParentID: "r", Service: "api", Name: "orm.UpdateMaskedOrder", StatusCode: "unset", Count: 79_426,
			Total: 29_100 * time.Millisecond, Min: 100 * time.Microsecond, P50: 300 * time.Microsecond, P95: 700 * time.Microsecond, Max: 40 * time.Millisecond}}
	}
	return res, nil
}

// A trace bigger than the read is reported as read, never as uninstrumented:
// the header says how many spans the trace has and how many were read, the
// handler's time past the read is "not read", the N+1 run carries the whole
// trace's count, and the whole trace's spans by name follow the tree.
func TestObsTraceIsHonestAboutATruncatedRead(t *testing.T) {
	start := obsNow.Add(-10 * time.Minute)
	run := func(counted bool, args ...string) string {
		var out, errb bytes.Buffer
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		obsDepsOverride = &obsDeps{
			Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
			Local:   func(string) obsbackend.Backend { return truncatedTraceBackend{start: start, counted: counted} },
			Now:     func() time.Time { return obsNow },
			Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
		}
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs(append([]string{"obs", "trace", "6cdcc2b8d409e05528b82b2687a58af2", "dev"}, args...))
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v\n%s", err, errb.String())
		}
		return out.String()
	}
	text := run(true)
	for _, want := range []string{
		"30.00s  158,864 spans (10,000 read)",
		"×79,426 api orm.UpdateMaskedOrder  min 0.1ms p50 0.3ms p95 0.7ms max 40ms  total 29.10s  (5,000 read)",
		"⋯ not read: 28.00s of 30.00s (93%) from +2.00s; the read stopped at 10,000 of 158,864 spans",
		"read the first 10,000 spans by start time, up to +2.00s",
		"the whole trace by span name (158,864 spans, read or not):",
		"79,427  22.08s",
		"… and 1 failing spans past the read",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output lacks %q:\n%s", want, text)
		}
	}
	for _, never := range []string{"uninstrumented", "--full shows everything"} {
		if strings.Contains(text, never) {
			t.Errorf("text output says %q of spans it did not read:\n%s", never, text)
		}
	}

	doc := decode(t, run(true, "--json"))
	if doc["spans_total"] != float64(158_864) || doc["spans_read"] != float64(10_000) || doc["spans_truncated"] != true ||
		doc["read_until_ms"] != float64(1999.6) || doc["errors_unread"] != float64(1) {
		t.Errorf("counts: total %v read %v truncated %v until %v errors_unread %v", doc["spans_total"], doc["spans_read"], doc["spans_truncated"], doc["read_until_ms"], doc["errors_unread"])
	}
	if names := doc["span_names"].([]any); len(names) != 3 || names[1].(map[string]any)["count"] != float64(79_427) || names[1].(map[string]any)["name"] != "UPDATE orders" {
		t.Errorf("span_names = %v", names)
	}
	root := doc["tree"].([]any)[0].(map[string]any)
	if root["unread_ms"].(float64) < 27_900 || root["unread_from_ms"] != float64(1999.9) || root["uninstrumented_ms"] != nil {
		t.Errorf("root = unread %v from %v uninstrumented %v", root["unread_ms"], root["unread_from_ms"], root["uninstrumented_ms"])
	}
	whole := root["children"].([]any)[0].(map[string]any)
	if whole["count"] != float64(5000) || whole["whole_trace"].(map[string]any)["count"] != float64(79_426) {
		t.Errorf("run = %v", whole)
	}

	// A backend that could not count still says the read stopped.
	text = run(false)
	if !strings.Contains(text, "more than 10,000 spans (10,000 read)") || !strings.Contains(text, "⋯ not read: 28.00s") || strings.Contains(text, "uninstrumented") {
		t.Errorf("uncounted truncated read:\n%s", text)
	}
}

// forensicsTraceBackend answers Trace with an RPC that failed because a
// component call three levels down did: the call recorded its arguments (an
// email in an ID field among them), a slow sibling recorded its own, and the
// failing statement and the RPC recorded none.
type forensicsTraceBackend struct {
	obsbackend.Backend
	start time.Time
}

func (b forensicsTraceBackend) Info() obsbackend.Info {
	return obsbackend.Info{Env: "dev", Backend: obsbackend.BackendLocal}
}

func (b forensicsTraceBackend) Trace(_ context.Context, req obsbackend.TraceRequest) (obsbackend.TraceResult, error) {
	at := func(ms int) time.Time { return b.start.Add(time.Duration(ms) * time.Millisecond) }
	code := func(op string) map[string]string {
		return map[string]string{"forge.op": op, "code.function.name": "example.com/shop/internal/checkout.Service.Charge", "code.file.path": "internal/checkout/service.go"}
	}
	return obsbackend.TraceResult{TraceID: req.TraceID, Spans: []obsbackend.Span{
		{SpanID: "r", Name: "shop.v1.Orders/Pay", Kind: "server", Service: "api", Start: at(0), DurationNs: 900 * 1e6, StatusCode: "error"},
		{SpanID: "s", ParentID: "r", Name: "stock.Reserve", Kind: "internal", Service: "api", Start: at(1), DurationNs: 700 * 1e6, StatusCode: "unset",
			Events: []obsbackend.SpanEvent{{Name: "forge.forensics", Attributes: map[string]string{"forensics.reason": "slow", "forensics.arg.skuIDs": "[count=240]"}}}},
		{SpanID: "c", ParentID: "r", Name: "checkout.Charge", Kind: "internal", Service: "api", Start: at(702), DurationNs: 190 * 1e6, StatusCode: "error",
			Attributes: code("checkout.Charge"), Events: []obsbackend.SpanEvent{
				{Name: "exception", Attributes: map[string]string{"exception.type": "*pgconn.PgError", "exception.message": "db down"}},
				{Name: "forge.forensics", Attributes: map[string]string{"forensics.reason": "error", "forensics.truncated": "true",
					"forensics.arg.orderID": "ord_1042", "forensics.arg.req.customer_id": "jane@example.com", "forensics.arg.req.note": "[len=42]", "forensics.arg.req.amount": "1999"}},
			}},
		{SpanID: "q", ParentID: "c", Name: "UPDATE orders", Kind: "client", Service: "api", Start: at(703), DurationNs: 180 * 1e6, StatusCode: "error"},
	}}, nil
}

// A failed or slow call shows the arguments forge recorded for it, under its
// span and in the document: in errors[] too, which a reader that bounds
// nesting still reaches. A span with no such event shows nothing new, and an
// email an ID field carried never comes out.
func TestObsTraceShowsTheRecordedArguments(t *testing.T) {
	run := func(args ...string) string {
		var out, errb bytes.Buffer
		old := obsDepsOverride
		t.Cleanup(func() { obsDepsOverride = old })
		obsDepsOverride = &obsDeps{
			Facts:   func(context.Context, io.Writer, string) (obsbackend.Facts, error) { return devFacts(), nil },
			Local:   func(string) obsbackend.Backend { return forensicsTraceBackend{start: obsNow.Add(-10 * time.Minute)} },
			Now:     func() time.Time { return obsNow },
			Release: func(context.Context, string, time.Time) (*liveRelease, error) { return nil, nil },
		}
		cmd := newTestRootCmd(t)
		cmd.SetOut(&out)
		cmd.SetErr(&errb)
		cmd.SetArgs(append([]string{"obs", "trace", "0af7651916cd43dd8448eb211c80319c", "dev"}, args...))
		if err := cmd.ExecuteContext(context.Background()); err != nil {
			t.Fatalf("%v\n%s", err, errb.String())
		}
		if strings.Contains(out.String(), "jane@") {
			t.Errorf("%v printed the email an ID field held:\n%s", args, out.String())
		}
		return out.String()
	}

	text := run()
	for _, want := range []string{
		"ERROR *pgconn.PgError: db down\n     ↳ arguments (error): orderID=ord_1042 req.amount=1999 req.customer_id=[len=16] req.note=[len=42] … (more were not recorded)\n",
		"↳ arguments (slow): skuIDs=[count=240]\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text output lacks %q:\n%s", want, text)
		}
	}
	if n := strings.Count(text, "arguments ("); n != 2 {
		t.Errorf("%d argument lines, want one per event:\n%s", n, text)
	}

	doc := decode(t, run("--json"))
	errs := map[string]map[string]any{}
	for _, e := range doc["errors"].([]any) {
		errs[e.(map[string]any)["span_id"].(string)] = e.(map[string]any)
	}
	failed := errs["c"]
	if failed["function"] != "example.com/shop/internal/checkout.Service.Charge" || failed["file"] != "internal/checkout/service.go" {
		t.Errorf("errors[] does not say where the operation lives: %v", failed)
	}
	f, _ := failed["forensics"].(map[string]any)
	args, _ := f["arguments"].(map[string]any)
	if f["reason"] != "error" || f["truncated"] != true || len(args) != 4 || args["orderID"] != "ord_1042" || args["req.customer_id"] != "[len=16]" || args["req.note"] != "[len=42]" {
		t.Errorf("errors[].forensics = %v", f)
	}
	for _, id := range []string{"r", "q"} {
		for _, k := range []string{"forensics", "function", "file"} {
			if v, ok := errs[id][k]; ok {
				t.Errorf("span %s recorded no %s, got %v", id, k, v)
			}
		}
	}
	root := doc["tree"].([]any)[0].(map[string]any)
	nodes := map[string]map[string]any{"r": root}
	for _, c := range root["children"].([]any) {
		nodes[c.(map[string]any)["span_id"].(string)] = c.(map[string]any)
	}
	slow, _ := nodes["s"]["forensics"].(map[string]any)
	if slow["reason"] != "slow" || slow["truncated"] != nil || slow["arguments"].(map[string]any)["skuIDs"] != "[count=240]" {
		t.Errorf("a slow call's tree node = %v", nodes["s"])
	}
	if tf, _ := nodes["c"]["forensics"].(map[string]any); tf["reason"] != "error" || nodes["r"]["forensics"] != nil {
		t.Errorf("tree forensics: failed %v, rpc %v", tf, nodes["r"]["forensics"])
	}

	// The schema names every new field, so --fields can select them.
	for _, field := range []string{"errors.function", "errors.file", "errors.forensics", "errors.forensics.reason", "errors.forensics.arguments", "errors.forensics.truncated",
		"tree.forensics", "tree.forensics.reason", "tree.forensics.arguments", "tree.forensics.truncated"} {
		run("--json", "--fields", field)
	}
	only := decode(t, run("--json", "--fields", "errors.forensics.arguments"))
	if got, _ := json.Marshal(only["errors"]); !strings.Contains(string(got), `"orderID":"ord_1042"`) || only["tree"] != nil {
		t.Errorf("--fields errors.forensics.arguments = %v", only)
	}
}
