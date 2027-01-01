package cli

// THE DEPLOY TRACE: one signed-in deploy attempt, sent to the platform as one
// OTLP trace, so the platform can see slow deploys across every user and join
// them to its own promotion and readiness logs.
//
// It is a root span for the attempt and a child span per phase, in the
// phases' own nesting, built from the finished deploys.jsonl line. The trace
// id is derived from the attempt id (deployTraceID), so a reader holding only
// the control plane's attempt row can find the trace, and the attempt id is
// on every span as forge.deploy.attempt_id as well.
//
// IT GOES WHERE FORGE'S OWN TELEMETRY GOES, under its rules: the platform's
// keyed ingest, with the forge CLI's native key (telemetry.go), sent only
// when cliev says this install transmits (not opted out, not CI, notice
// shown) and only for an attempt the control plane opened, i.e. a signed-in
// deploy. A dev build, and the forge embedded in `reliant`, has no endpoint
// and sends nothing.
//
// WHAT IT CARRIES: phase names, durations, statuses, the byte and file
// counters, the forge version and the attempt id. Never an error message, a
// path, a target, or a name from the project's own declaration: a span named
// after an artifact or a workload (upPhaseRecord.named) is sent as
// "artifact", and every phase's Target stays local.
//
// Best effort, bounded by deployTraceTimeout, and never reported: a deploy's
// outcome cannot depend on its telemetry.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/pkg/observe/cliev"
)

// deployTraceTimeout bounds the one POST at the end of a deploy.
var deployTraceTimeout = 1500 * time.Millisecond

// deployTraceScope is the instrumentation scope of every span.
const deployTraceScope = "github.com/reliant-labs/forge/internal/cli/deploy"

// deployTraceEndpoint is the OTLP traces URL a deploy's trace goes to, ""
// when this run sends none (no endpoint, or telemetry does not transmit).
var deployTraceEndpoint = func() string {
	c := cliev.Default()
	if c == nil || !c.Transmits() {
		return ""
	}
	return tracesURLFor(telemetryEndpoint)
}

// tracesURLFor is the traces URL beside an OTLP logs URL, "" when logs is not
// one (…/v1/logs).
func tracesURLFor(logs string) string {
	base, ok := strings.CutSuffix(strings.TrimRight(logs, "/"), "/v1/logs")
	if !ok || base == "" {
		return ""
	}
	return base + "/v1/traces"
}

// deployTracePost sends one encoded trace. A var so tests capture it.
var deployTracePost = func(ctx context.Context, url string, body []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

// exportDeployTrace sends rec's trace, best effort.
func exportDeployTrace(ctx context.Context, rec deployRecord) {
	url := deployTraceEndpoint()
	if url == "" {
		return
	}
	body, err := encodeDeployTrace(rec)
	if err != nil {
		return
	}
	postCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), deployTraceTimeout)
	defer cancel()
	_ = deployTracePost(postCtx, url, body)
}

// deployTraceID is the trace id of attempt: the first 16 bytes of
// sha256("forge.deploy.attempt/" + attempt), hex.
func deployTraceID(attempt string) string {
	sum := sha256.Sum256([]byte("forge.deploy.attempt/" + attempt))
	return hex.EncodeToString(sum[:16])
}

func deploySpanID(attempt, key string) string {
	sum := sha256.Sum256([]byte("forge.deploy.span/" + attempt + "/" + key))
	return hex.EncodeToString(sum[:8])
}

// The OTLP/HTTP JSON traces encoding, just what this trace needs.
type otlpAnyValue struct {
	StringValue *string `json:"stringValue,omitempty"`
	IntValue    *string `json:"intValue,omitempty"`
}

type otlpAttr struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

func strAttr(k, v string) otlpAttr { return otlpAttr{Key: k, Value: otlpAnyValue{StringValue: &v}} }

func intAttr(k string, n int64) otlpAttr {
	v := strconv.FormatInt(n, 10)
	return otlpAttr{Key: k, Value: otlpAnyValue{IntValue: &v}}
}

type otlpStatus struct {
	// Code is 1 (OK) or 2 (ERROR).
	Code int `json:"code"`
}

type otlpSpan struct {
	TraceID           string     `json:"traceId"`
	SpanID            string     `json:"spanId"`
	ParentSpanID      string     `json:"parentSpanId,omitempty"`
	Name              string     `json:"name"`
	Kind              int        `json:"kind"`
	StartTimeUnixNano string     `json:"startTimeUnixNano"`
	EndTimeUnixNano   string     `json:"endTimeUnixNano"`
	Attributes        []otlpAttr `json:"attributes"`
	Status            otlpStatus `json:"status"`
}

type otlpScopeSpans struct {
	Scope struct {
		Name string `json:"name"`
	} `json:"scope"`
	Spans []otlpSpan `json:"spans"`
}

type otlpResourceSpans struct {
	Resource struct {
		Attributes []otlpAttr `json:"attributes"`
	} `json:"resource"`
	ScopeSpans []otlpScopeSpans `json:"scopeSpans"`
}

type otlpTraces struct {
	ResourceSpans []otlpResourceSpans `json:"resourceSpans"`
}

// encodeDeployTrace is rec as one OTLP/HTTP JSON traces body.
func encodeDeployTrace(rec deployRecord) ([]byte, error) {
	traceID := deployTraceID(rec.AttemptID)
	rootID := deploySpanID(rec.AttemptID, "")
	nanos := func(t time.Time) string { return strconv.FormatInt(t.UnixNano(), 10) }
	status := func(s string) otlpStatus {
		if s == upSpanOK || s == upSpanSkipped || s == "queued" {
			return otlpStatus{Code: 1}
		}
		return otlpStatus{Code: 2}
	}
	attempt := strAttr("forge.deploy.attempt_id", rec.AttemptID)
	spans := []otlpSpan{{
		TraceID: traceID, SpanID: rootID, Name: "forge env deploy", Kind: 1,
		StartTimeUnixNano: nanos(rec.StartedAt), EndTimeUnixNano: nanos(rec.EndedAt),
		Attributes: []otlpAttr{
			attempt,
			strAttr("forge.deploy.status", rec.Status),
			intAttr("forge.deploy.exit_code", int64(rec.ExitCode)),
			intAttr("forge.deploy.phases", int64(len(rec.Phases))),
		},
		Status: status(rec.Status),
	}}
	ids := map[string]string{}
	sent := map[string]string{}
	for i, p := range rec.Phases {
		id := deploySpanID(rec.AttemptID, strconv.Itoa(i)+"/"+p.Name)
		ids[p.Name] = id
		parent := rootID
		if pid, ok := ids[p.Parent]; ok && p.Parent != "" {
			parent = pid
		}
		// The name as sent: the parent's sent name, then this span's own
		// segment, generalized when the segment is the project's data.
		seg := p.Name
		if p.Parent != "" {
			seg = strings.TrimPrefix(p.Name, p.Parent+"/")
		}
		if p.named {
			seg = "artifact"
		}
		name := seg
		if pn, ok := sent[p.Parent]; ok && p.Parent != "" {
			name = pn + "/" + seg
		}
		sent[p.Name] = name
		start := rec.StartedAt.Add(time.Duration(p.StartMS) * time.Millisecond)
		attrs := []otlpAttr{attempt, strAttr("forge.phase.status", p.Status)}
		for _, k := range sortedCounterKeys(p.Counters) {
			attrs = append(attrs, intAttr("forge.phase."+k, p.Counters[k]))
		}
		spans = append(spans, otlpSpan{
			TraceID: traceID, SpanID: id, ParentSpanID: parent, Name: name, Kind: 1,
			StartTimeUnixNano: nanos(start),
			EndTimeUnixNano:   nanos(start.Add(time.Duration(p.DurationMS) * time.Millisecond)),
			Attributes:        attrs,
			Status:            status(p.Status),
		})
	}

	scope := otlpScopeSpans{Spans: spans}
	scope.Scope.Name = deployTraceScope
	res := otlpResourceSpans{ScopeSpans: []otlpScopeSpans{scope}}
	res.Resource.Attributes = []otlpAttr{
		strAttr("service.name", "forge-cli"),
		strAttr("service.version", buildinfo.Version()),
		strAttr("os.type", runtime.GOOS),
	}
	doc := otlpTraces{ResourceSpans: []otlpResourceSpans{res}}
	return json.Marshal(doc)
}

func sortedCounterKeys(m map[string]int64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
