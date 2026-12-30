// Copyright (c) 2025 Reliant Labs
package llm

import (
	"context"
	"strings"
	"testing"

	anthropicsdk "github.com/anthropics/anthropic-sdk-go"
	anthropicopt "github.com/anthropics/anthropic-sdk-go/option"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/reliant-labs/reliant/internal/llm/models"
)

// A model call is one gen_ai span, ours. The SDK would write a second one
// under it, and every reader of gen_ai spans would count the call twice. The
// request still carries the trace, from the HTTP transport's own span.
func TestAnthropicSDKClientWritesNoSpanOfItsOwn(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(prevTP); otel.SetTextMapPropagator(prevProp) })
	t.Setenv("ANTHROPIC_OPEN_TELEMETRY", "true")

	srv, seen := recordingServer(t, "application/json", anthropicMessageJSON)
	client := NewAnthropicSDKClient(anthropicopt.WithBaseURL(srv.URL), anthropicopt.WithAPIKey("k"), anthropicopt.WithMaxRetries(0))
	ctx, call := StartGenAISpan(context.Background(), "claude", models.Model{APIModel: "claude-test"}, false)
	_, err := client.Messages.New(ctx, anthropicsdk.MessageNewParams{
		Model:     "claude-test",
		MaxTokens: 1,
		Messages:  []anthropicsdk.MessageParam{anthropicsdk.NewUserMessage(anthropicsdk.NewTextBlock("hi"))},
	})
	call.End()
	if err != nil {
		t.Fatalf("Messages.New: %v", err)
	}

	var genAI []string
	var httpSpan sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		isGenAI := false
		for _, kv := range s.Attributes() {
			isGenAI = isGenAI || kv.Key == attribute.Key("gen_ai.operation.name")
		}
		if isGenAI {
			genAI = append(genAI, s.Name())
		} else {
			httpSpan = s
		}
	}
	if len(genAI) != 1 || genAI[0] != "chat claude-test" {
		t.Errorf("gen_ai spans = %v, want only our own", genAI)
	}
	if httpSpan == nil {
		t.Fatal("the HTTP transport recorded no span")
	}
	sc := httpSpan.SpanContext()
	if got := seen()[0].header.Get("Traceparent"); !strings.Contains(got, sc.TraceID().String()+"-"+sc.SpanID().String()) {
		t.Errorf("traceparent = %q, want the HTTP span %s of trace %s", got, sc.SpanID(), sc.TraceID())
	}
}
