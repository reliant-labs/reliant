package genai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// The span contract this package shares with the Python (sdk/python,
// reliant_forge.genai) and TypeScript (web-runtime, ./genai) helpers. Each
// replays testdata/sdk_vectors.json through its own helpers, and each reads
// testdata/attrs.json for the names, so none of the three can drift from the
// others without a red test. testdata/sdk_vectors.json's header says how a
// case reads.

var update = flag.Bool("update", false, "rewrite testdata/attrs.json from attrs.go")

const (
	sdkVectorsPath = "testdata/sdk_vectors.json"
	attrsJSONPath  = "testdata/attrs.json"
)

// sdkValue is a typed attribute value: exactly one field is set.
type sdkValue struct {
	String      *string  `json:"string,omitempty"`
	Int         *int64   `json:"int,omitempty"`
	Double      *float64 `json:"double,omitempty"`
	Bool        *bool    `json:"bool,omitempty"`
	StringArray []string `json:"string_array,omitempty"`
}

func (v sdkValue) keyValue(k string) attribute.KeyValue {
	switch {
	case v.String != nil:
		return attribute.String(k, *v.String)
	case v.Int != nil:
		return attribute.Int64(k, *v.Int)
	case v.Double != nil:
		return attribute.Float64(k, *v.Double)
	case v.Bool != nil:
		return attribute.Bool(k, *v.Bool)
	case v.StringArray != nil:
		return attribute.StringSlice(k, v.StringArray)
	}
	panic("sdk_vectors.json: an untyped value for " + k)
}

func typedValue(v attribute.Value) sdkValue {
	switch v.Type() {
	case attribute.STRING:
		s := v.AsString()
		return sdkValue{String: &s}
	case attribute.INT64:
		i := v.AsInt64()
		return sdkValue{Int: &i}
	case attribute.FLOAT64:
		f := v.AsFloat64()
		return sdkValue{Double: &f}
	case attribute.BOOL:
		b := v.AsBool()
		return sdkValue{Bool: &b}
	case attribute.STRINGSLICE:
		return sdkValue{StringArray: v.AsStringSlice()}
	}
	return sdkValue{String: ptr("unsupported type " + v.Type().String())}
}

func ptr[T any](v T) *T { return &v }

type sdkAttrs map[string]sdkValue

func (a sdkAttrs) keyValues() []attribute.KeyValue {
	keys := make([]string, 0, len(a))
	for k := range a {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]attribute.KeyValue, 0, len(a))
	for _, k := range keys {
		out = append(out, a[k].keyValue(k))
	}
	return out
}

func attrsOf(kvs []attribute.KeyValue) sdkAttrs {
	out := sdkAttrs{}
	for _, kv := range kvs {
		out[string(kv.Key)] = typedValue(kv.Value)
	}
	return out
}

type sdkError struct {
	Kind      string `json:"kind"`
	Message   string `json:"message"`
	ErrorType string `json:"error_type"`
}

type sdkStep struct {
	Do         string          `json:"do"`
	As         string          `json:"as"`
	In         string          `json:"in"`
	Span       string          `json:"span"`
	Args       json.RawMessage `json:"args"`
	Attributes sdkAttrs        `json:"attributes"`
	Error      *sdkError       `json:"error"`
}

type sdkEvent struct {
	Name       string   `json:"name"`
	Attributes sdkAttrs `json:"attributes"`
}

type sdkStatus struct {
	Code        string  `json:"code"`
	Description *string `json:"description"`
}

type sdkSpan struct {
	Name       string     `json:"name"`
	Kind       string     `json:"kind"`
	Parent     *string    `json:"parent"`
	Attributes sdkAttrs   `json:"attributes"`
	Events     []sdkEvent `json:"events"`
	Status     sdkStatus  `json:"status"`
}

type sdkCase struct {
	Name    string    `json:"name"`
	Sampler string    `json:"sampler"`
	Steps   []sdkStep `json:"steps"`
	Want    struct {
		Spans   map[string]sdkSpan `json:"spans"`
		Dropped []string           `json:"dropped"`
	} `json:"want"`
}

func loadSDKVectors(t *testing.T) []sdkCase {
	t.Helper()
	raw, err := os.ReadFile(sdkVectorsPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Comment []string  `json:"//"`
		Cases   []sdkCase `json:"cases"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("%s: %v", sdkVectorsPath, err)
	}
	if len(doc.Cases) == 0 {
		t.Fatalf("%s holds no cases", sdkVectorsPath)
	}
	return doc.Cases
}

// The args of each step, by the helper's field names in snake_case.
type (
	usageArgs struct {
		InputTokens              int64 `json:"input_tokens"`
		OutputTokens             int64 `json:"output_tokens"`
		CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
		CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
		ReasoningOutputTokens    int64 `json:"reasoning_output_tokens"`
	}
	stepArgs struct {
		// start_*
		Name           string   `json:"name"`
		ID             string   `json:"id"`
		Ref            string   `json:"ref"`
		Trigger        string   `json:"trigger"`
		RunID          string   `json:"run_id"`
		RootRunID      string   `json:"root_run_id"`
		ParentRunID    string   `json:"parent_run_id"`
		Type           string   `json:"type"`
		Iteration      int      `json:"iteration"`
		ConversationID string   `json:"conversation_id"`
		Provider       string   `json:"provider"`
		Model          string   `json:"model"`
		Operation      string   `json:"operation"`
		Stream         bool     `json:"stream"`
		MaxTokens      int64    `json:"max_tokens"`
		Temperature    *float64 `json:"temperature"`
		CallID         string   `json:"call_id"`
		Location       string   `json:"location"`
		Attributes     sdkAttrs `json:"attributes"`
		// set_usage
		usageArgs
		// set_response
		FinishReasons []string   `json:"finish_reasons"`
		Usage         *usageArgs `json:"usage"`
		CostUSD       *float64   `json:"cost_usd"`
		Retries       int        `json:"retries"`
		// retry_wait
		Attempt    int    `json:"attempt"`
		StatusCode int    `json:"status_code"`
		Reason     string `json:"reason"`
		DelayMs    int64  `json:"delay_ms"`
	}
)

func (u usageArgs) usage() Usage {
	return Usage{
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheReadInputTokens: u.CacheReadInputTokens, CacheCreationInputTokens: u.CacheCreationInputTokens,
		ReasoningOutputTokens: u.ReasoningOutputTokens,
	}
}

// replay runs c's steps through this package's helpers and returns the span
// each step named.
func replay(t *testing.T, c sdkCase) map[string]trace.Span {
	t.Helper()
	ctxs := map[string]context.Context{}
	spans := map[string]trace.Span{}
	in := func(s sdkStep) context.Context {
		if s.In == "" {
			return context.Background()
		}
		ctx, ok := ctxs[s.In]
		if !ok {
			t.Fatalf("step %s: no context %q", s.Do, s.In)
		}
		return ctx
	}
	span := func(s sdkStep) trace.Span {
		sp, ok := spans[s.Span]
		if !ok {
			t.Fatalf("step %s: no span %q", s.Do, s.Span)
		}
		return sp
	}
	for _, s := range c.Steps {
		var a stepArgs
		if len(s.Args) > 0 {
			dec := json.NewDecoder(bytes.NewReader(s.Args))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&a); err != nil {
				t.Fatalf("step %s args: %v", s.Do, err)
			}
		}
		extra := a.Attributes.keyValues()
		var ctx context.Context
		var sp trace.Span
		switch s.Do {
		case "scope":
			ctxs[s.As] = WithScope(in(s), s.Attributes.keyValues()...)
			continue
		case "start_workflow":
			ctx, sp = StartWorkflow(in(s), Workflow{Name: a.Name, Ref: a.Ref, Trigger: a.Trigger, RunID: a.RunID,
				RootRunID: a.RootRunID, ParentRunID: a.ParentRunID, Attributes: extra})
		case "start_node":
			ctx, sp = StartNode(in(s), Node{ID: a.ID, Type: a.Type, Iteration: a.Iteration, Attributes: extra})
		case "start_agent":
			ctx, sp = StartAgent(in(s), Agent{Name: a.Name, ID: a.ID, ConversationID: a.ConversationID, Attributes: extra})
		case "start_chat":
			ctx, sp = StartChat(in(s), Chat{Provider: a.Provider, Model: a.Model, Operation: a.Operation, Stream: a.Stream,
				MaxTokens: a.MaxTokens, Temperature: a.Temperature, Attributes: extra})
		case "start_tool":
			ctx, sp = StartTool(in(s), Tool{Name: a.Name, CallID: a.CallID, Type: a.Type, Location: a.Location, Attributes: extra})
		case "start_plain":
			ctx, sp = otel.Tracer("plain").Start(in(s), a.Name)
		case "set_usage":
			SetUsage(span(s), a.usage())
			continue
		case "set_response":
			r := Response{Model: a.Model, ID: a.ID, FinishReasons: a.FinishReasons, CostUSD: a.CostUSD, Retries: a.Retries}
			if a.Usage != nil {
				r.Usage = a.Usage.usage()
			}
			SetResponse(span(s), r)
			continue
		case "first_token":
			FirstToken(span(s))
			continue
		case "retry_wait":
			RetryWait(span(s), Retry{Attempt: a.Attempt, StatusCode: a.StatusCode, Reason: a.Reason,
				Delay: time.Duration(a.DelayMs) * time.Millisecond})
			continue
		case "end":
			endStep(t, span(s), s.Error)
			continue
		default:
			t.Fatalf("unknown step %q", s.Do)
		}
		ctxs[s.As], spans[s.As] = ctx, sp
	}
	return spans
}

func endStep(t *testing.T, sp trace.Span, e *sdkError) {
	t.Helper()
	if e == nil {
		End(sp, nil)
		return
	}
	switch e.Kind {
	case "canceled":
		End(sp, context.Canceled)
	case "timeout":
		End(sp, context.DeadlineExceeded)
	case "error":
		EndWithErrorType(sp, errors.New(e.Message), e.ErrorType)
	default:
		t.Fatalf("unknown error kind %q", e.Kind)
	}
}

var spanKinds = map[trace.SpanKind]string{
	trace.SpanKindInternal: "internal", trace.SpanKindClient: "client", trace.SpanKindServer: "server",
	trace.SpanKindProducer: "producer", trace.SpanKindConsumer: "consumer",
}

// TestSDKVectors replays the shared golden vectors through the Go helpers:
// the reference the Python and TypeScript helpers are held to.
func TestSDKVectors(t *testing.T) {
	for _, c := range loadSDKVectors(t) {
		t.Run(c.Name, func(t *testing.T) {
			var sampler sdktrace.Sampler = sdktrace.AlwaysSample()
			switch c.Sampler {
			case "":
			case "keep_never":
				sampler = KeepSampler(sdktrace.NeverSample())
			default:
				t.Fatalf("unknown sampler %q", c.Sampler)
			}
			rec := recorder(t, sampler)
			started := replay(t, c)

			ended := map[trace.SpanID]sdktrace.ReadOnlySpan{}
			for _, s := range rec.Ended() {
				ended[s.SpanContext().SpanID()] = s
			}
			stepOf := map[trace.SpanID]string{}
			for step, sp := range started {
				stepOf[sp.SpanContext().SpanID()] = step
			}
			for _, step := range c.Want.Dropped {
				if _, ok := ended[started[step].SpanContext().SpanID()]; ok {
					t.Errorf("span %s was exported, want it dropped by the sampler", step)
				}
			}
			if got, want := len(ended), len(c.Want.Spans); got != want {
				t.Errorf("exported %d spans, want %d", got, want)
			}
			for step, want := range c.Want.Spans {
				sp, ok := started[step]
				if !ok {
					t.Fatalf("want names span %s, which no step starts", step)
				}
				got, ok := ended[sp.SpanContext().SpanID()]
				if !ok {
					t.Errorf("span %s was not exported", step)
					continue
				}
				checkSpan(t, step, got, want, stepOf)
			}
		})
	}
}

func checkSpan(t *testing.T, step string, got sdktrace.ReadOnlySpan, want sdkSpan, stepOf map[trace.SpanID]string) {
	t.Helper()
	if got.Name() != want.Name {
		t.Errorf("%s: name %q, want %q", step, got.Name(), want.Name)
	}
	if k := spanKinds[got.SpanKind()]; k != want.Kind {
		t.Errorf("%s: kind %s, want %s", step, k, want.Kind)
	}
	parent := ""
	if got.Parent().IsValid() {
		parent = stepOf[got.Parent().SpanID()]
		if parent == "" {
			parent = "<a span no step started>"
		}
	}
	if w := deref(want.Parent); parent != w {
		t.Errorf("%s: parent %q, want %q", step, parent, w)
	}
	if a := attrsOf(got.Attributes()); !reflect.DeepEqual(a, want.Attributes) {
		t.Errorf("%s: attributes\n got %s\nwant %s", step, jsonOf(a), jsonOf(want.Attributes))
	}
	events := got.Events()
	if len(events) != len(want.Events) {
		t.Errorf("%s: %d events, want %d", step, len(events), len(want.Events))
	} else {
		for i, we := range want.Events {
			if events[i].Name != we.Name {
				t.Errorf("%s: event %d is %q, want %q", step, i, events[i].Name, we.Name)
			}
			if we.Attributes != nil {
				if a := attrsOf(events[i].Attributes); !reflect.DeepEqual(a, we.Attributes) {
					t.Errorf("%s: event %s attributes\n got %s\nwant %s", step, we.Name, jsonOf(a), jsonOf(we.Attributes))
				}
			}
		}
	}
	code := map[codes.Code]string{codes.Unset: "unset", codes.Error: "error", codes.Ok: "ok"}[got.Status().Code]
	if code != want.Status.Code {
		t.Errorf("%s: status %s, want %s", step, code, want.Status.Code)
	}
	if d := want.Status.Description; d != nil && got.Status().Description != *d {
		t.Errorf("%s: status description %q, want %q", step, got.Status().Description, *d)
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// contractEntry is one name of the attribute contract, as testdata/attrs.json
// carries it to the Python and TypeScript helpers.
type contractEntry struct {
	// Go is the constant's name in this package.
	Go string `json:"go"`
	// Name is the constant's name in Python and TypeScript.
	Name string `json:"name"`
	// Value is the name on the wire.
	Value string `json:"value"`
	// Emitted is false for a name the helpers read but never write (its doc
	// says so); the vectors must exercise every emitted Attr*/Event* name.
	Emitted bool `json:"emitted"`
}

// contractFromSource reads every string constant attrs.go declares.
func contractFromSource(t *testing.T) []contractEntry {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "attrs.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var out []contractEntry
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			doc := strings.ToLower(vs.Doc.Text() + " " + gd.Doc.Text())
			if len(gd.Specs) > 1 {
				doc = strings.ToLower(vs.Doc.Text())
			}
			for i, name := range vs.Names {
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					t.Fatalf("attrs.go: %s is not a string literal", name.Name)
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil {
					t.Fatal(err)
				}
				out = append(out, contractEntry{
					Go: name.Name, Name: screamingSnake(name.Name), Value: v,
					Emitted: !strings.Contains(doc, "never emitted") && !strings.Contains(doc, "do not emit"),
				})
			}
		}
	}
	return out
}

// screamingSnake is AttrCostUSDReliant → ATTR_COST_USD_RELIANT.
func screamingSnake(s string) string {
	r := []rune(s)
	var b strings.Builder
	for i, c := range r {
		if i > 0 && unicode.IsUpper(c) && (unicode.IsLower(r[i-1]) || i+1 < len(r) && unicode.IsLower(r[i+1])) {
			b.WriteByte('_')
		}
		b.WriteRune(unicode.ToUpper(c))
	}
	return b.String()
}

func TestScreamingSnake(t *testing.T) {
	for in, want := range map[string]string{
		"AttrCostUSDReliant": "ATTR_COST_USD_RELIANT", "AttrHTTPStatusCode": "ATTR_HTTP_STATUS_CODE",
		"AttrRetryDelayMs": "ATTR_RETRY_DELAY_MS", "AttrUserID": "ATTR_USER_ID", "OpChat": "OP_CHAT",
		"AttrUsageCacheReadInputTokensLegacy": "ATTR_USAGE_CACHE_READ_INPUT_TOKENS_LEGACY",
	} {
		if got := screamingSnake(in); got != want {
			t.Errorf("screamingSnake(%s) = %s, want %s", in, got, want)
		}
	}
}

// TestContractFileMatchesAttrsGo holds testdata/attrs.json, which the Python
// and TypeScript tests read to check their constants, to attrs.go. -update
// rewrites it.
func TestContractFileMatchesAttrsGo(t *testing.T) {
	entries := contractFromSource(t)
	want, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *update {
		if err := os.WriteFile(attrsJSONPath, want, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(attrsJSONPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.ReplaceAll(got, []byte("\r\n"), []byte("\n")), want) {
		t.Errorf("%s is stale: go test ./pkg/observe/genai -run TestContractFile -update", attrsJSONPath)
	}
	// The values the file carries are the constants the package compiles.
	compiled := map[string]string{
		"AttrOperationName": AttrOperationName, "AttrUsageInputTokens": AttrUsageInputTokens,
		"EventRetryWait": EventRetryWait, "ErrorTypeCanceled": ErrorTypeCanceled, "AttrConvention": AttrConvention,
	}
	for _, e := range entries {
		if v, ok := compiled[e.Go]; ok && v != e.Value {
			t.Errorf("%s: parsed %q, compiled %q", e.Go, e.Value, v)
		}
	}
	if len(entries) < 50 {
		t.Errorf("attrs.go yielded %d constants; the parser lost some", len(entries))
	}
}

// TestSDKVectorsExerciseEveryEmittedName fails when a helper gains an
// attribute or event the vectors never show, so the Python and TypeScript
// helpers cannot silently lack it.
func TestSDKVectorsExerciseEveryEmittedName(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range loadSDKVectors(t) {
		for _, s := range c.Want.Spans {
			for k := range s.Attributes {
				seen[k] = true
			}
			for _, e := range s.Events {
				seen[e.Name] = true
				for k := range e.Attributes {
					seen[k] = true
				}
			}
		}
	}
	for _, e := range contractFromSource(t) {
		if !e.Emitted || !(strings.HasPrefix(e.Go, "Attr") || strings.HasPrefix(e.Go, "Event")) {
			continue
		}
		if !seen[e.Value] {
			t.Errorf("%s (%s) is emitted by the helpers but no case in %s shows it", e.Go, e.Value, sdkVectorsPath)
		}
	}
	// And the never-emitted names never appear.
	for _, e := range contractFromSource(t) {
		if !e.Emitted && seen[e.Value] {
			t.Errorf("%s (%s) is documented as never emitted, but a case expects it", e.Go, e.Value)
		}
	}
}
