package cli

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"
)

func sampleDeployRecord() deployRecord {
	start := time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC)
	return deployRecord{
		AttemptID: "att_0123", Env: "prod", Status: "failed", ExitCode: 1,
		StartedAt: start, EndedAt: start.Add(10 * time.Minute), TotalMS: 600_000,
		Error: "push to ghcr.io/acme/secret-app refused",
		Phases: []upPhaseRecord{
			{Name: "build", StartMS: 0, DurationMS: 540_000, Status: "ok"},
			{Name: "build/acme-web", Parent: "build", StartMS: 1000, DurationMS: 400_000, Status: "ok", named: true},
			{Name: "build/push", Parent: "build", StartMS: 401_000, DurationMS: 2000, Status: "ok", Target: "acme-web",
				Counters: map[string]int64{"bytes_pushed": 1234}},
			{Name: "rollout", StartMS: 540_000, DurationMS: 60_000, Status: "failed", Error: "readiness timed out at /home/me"},
		},
	}
}

// The trace is a root span for the attempt and a child per phase, in the
// phases' nesting, under a trace id any holder of the attempt id derives.
func TestEncodeDeployTrace(t *testing.T) {
	rec := sampleDeployRecord()
	body, err := encodeDeployTrace(rec)
	if err != nil {
		t.Fatal(err)
	}
	var doc otlpTraces
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	spans := doc.ResourceSpans[0].ScopeSpans[0].Spans
	if len(spans) != 5 {
		t.Fatalf("%d spans, want a root and 4 phases", len(spans))
	}
	root := spans[0]
	if root.TraceID != deployTraceID("att_0123") || len(root.TraceID) != 32 || root.ParentSpanID != "" || root.Status.Code != 2 {
		t.Errorf("root = %+v", root)
	}
	byName := map[string]otlpSpan{}
	for _, s := range spans {
		if s.TraceID != root.TraceID {
			t.Errorf("span %s is in trace %s", s.Name, s.TraceID)
		}
		if !hasAttr(s, "forge.deploy.attempt_id", "att_0123") {
			t.Errorf("span %s does not carry the attempt id", s.Name)
		}
		byName[s.Name] = s
	}
	build := byName["build"]
	if build.ParentSpanID != root.SpanID {
		t.Errorf("build's parent = %s, want the root", build.ParentSpanID)
	}
	if push := byName["build/push"]; push.ParentSpanID != build.SpanID || !hasAttr(push, "forge.phase.bytes_pushed", "1234") {
		t.Errorf("push = %+v", push)
	}
	if _, ok := byName["build/artifact"]; !ok {
		t.Errorf("spans %v: a span named by the project's data is not generalized", spanNames(byName))
	}
	if r := byName["rollout"]; r.Status.Code != 2 || r.StartTimeUnixNano != strconv.FormatInt(rec.StartedAt.Add(540*time.Second).UnixNano(), 10) {
		t.Errorf("rollout = %+v", r)
	}
	// Nothing of the project's own: no workload name, target, error or path.
	for _, leak := range []string{"acme", "secret-app", "readiness timed out", "/home/me"} {
		if strings.Contains(string(body), leak) {
			t.Errorf("the trace carries %q:\n%s", leak, body)
		}
	}
}

// The trace goes beside forge's logs endpoint, and only for a run whose
// telemetry transmits.
func TestExportDeployTrace(t *testing.T) {
	if got := tracesURLFor("https://ingest.reliantlabs.dev/k/key/v1/logs"); got != "https://ingest.reliantlabs.dev/k/key/v1/traces" {
		t.Errorf("tracesURLFor = %q", got)
	}
	if got := tracesURLFor(""); got != "" {
		t.Errorf("no endpoint gave %q", got)
	}
	oldEndpoint, oldPost := deployTraceEndpoint, deployTracePost
	t.Cleanup(func() { deployTraceEndpoint, deployTracePost = oldEndpoint, oldPost })
	var posted []string
	deployTracePost = func(_ context.Context, url string, _ []byte) error {
		posted = append(posted, url)
		return nil
	}
	deployTraceEndpoint = func() string { return "" }
	exportDeployTrace(context.Background(), sampleDeployRecord())
	if len(posted) != 0 {
		t.Fatalf("a run that does not transmit posted %v", posted)
	}
	deployTraceEndpoint = func() string { return "https://ingest.example/k/key/v1/traces" }
	exportDeployTrace(context.Background(), sampleDeployRecord())
	if len(posted) != 1 || posted[0] != "https://ingest.example/k/key/v1/traces" {
		t.Errorf("posted = %v", posted)
	}
}

func hasAttr(s otlpSpan, key, value string) bool {
	for _, a := range s.Attributes {
		if a.Key != key {
			continue
		}
		if a.Value.StringValue != nil && *a.Value.StringValue == value {
			return true
		}
		if a.Value.IntValue != nil && *a.Value.IntValue == value {
			return true
		}
	}
	return false
}

func spanNames(m map[string]otlpSpan) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
