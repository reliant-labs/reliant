package observe_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/reliant-labs/forge/pkg/contractkit"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/observe/chtrace"
	"github.com/reliant-labs/forge/pkg/observe/genai"
	"github.com/reliant-labs/forge/pkg/observe/natsotel"
)

// The other packages of forge that record an error on a span do it themselves.
// What leaves the process is redacted all the same.
func TestOtherWritersSpansCarryNoPlantedCredential(t *testing.T) {
	const secret = "not-a-real-" + "password"
	err := errors.New("dial nats://app:" + secret + "@broker:4222: connection refused")
	for name, write := range map[string]func(trace.Span){
		"contractkit": func(s trace.Span) { contractkit.RecordSpanError(s, err) },
		"natsotel":    func(s trace.Span) { natsotel.RecordError(s, err) },
		"chtrace":     func(s trace.Span) { chtrace.RecordError(s, err) },
		"genai":       func(s trace.Span) { genai.End(s, err) },
	} {
		t.Run(name, func(t *testing.T) {
			exp := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(observe.NewRedactSpanExporter(exp)))
			_, span := tp.Tracer("t").Start(context.Background(), "op")
			write(span)
			span.End()
			got := fmt.Sprintf("%+v", exp.GetSpans())
			if strings.Contains(got, secret) || !strings.Contains(got, "@broker:4222: connection refused") {
				t.Errorf("exported span: %s", got)
			}
		})
	}
}
