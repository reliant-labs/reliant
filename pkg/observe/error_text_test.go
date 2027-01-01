package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/reliant-labs/forge/pkg/redact"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// error_text_test.go — the error text a span or a log line leaves the process
// with holds no credential format pkg/redact knows, and is bounded.

// plantedSecret is the part of plantedText that must never be recorded.
const (
	plantedSecret = "not-a-real-" + "password"
	plantedText   = "dial postgres://app:" + plantedSecret + "@db:5432/orders: connection refused"
	plantedClean  = "dial postgres://[redacted]@db:5432/orders: connection refused"
)

// exportedSpans runs write under a provider whose exporter is wrapped as
// Setup's is, and returns what was exported.
func exportedSpans(t *testing.T, write func(ctx context.Context, span trace.Span)) tracetest.SpanStubs {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(NewRedactSpanExporter(exp)))
	ctx, span := tp.Tracer("t").Start(context.Background(), "op")
	write(ctx, span)
	span.End()
	return exp.GetSpans()
}

func TestSpansCarryNoPlantedCredential(t *testing.T) {
	err := errors.New(plantedText)
	for name, write := range map[string]func(context.Context, trace.Span){
		"RecordSpanError":     func(_ context.Context, s trace.Span) { RecordSpanError(s, err) },
		"server fault, stack": func(_ context.Context, s trace.Span) { RecordSpanError(s, svcerr.Internal(err.Error())) },
		"expected close":      func(_ context.Context, s trace.Span) { recordSpanClose(s, err, "handover") },
		"application code": func(_ context.Context, s trace.Span) {
			s.RecordError(err, trace.WithStackTrace(true))
			s.SetStatus(codes.Error, err.Error())
		},
		"attribute": func(_ context.Context, s trace.Span) {
			s.SetAttributes(attribute.String("error.message", err.Error()), attribute.StringSlice("errors", []string{err.Error()}))
		},
		"stack that repeats the message": func(_ context.Context, s trace.Span) {
			s.RecordError(err, trace.WithAttributes(attribute.String(LogKeyExceptionStacktrace, err.Error()+"\nmain.main()")))
		},
		"log line's event": func(ctx context.Context, _ trace.Span) {
			slog.New(NewTraceHandler(slog.NewJSONHandler(io.Discard, nil))).ErrorContext(ctx, "failed: "+err.Error(), "error", err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := fmt.Sprintf("%+v", exportedSpans(t, write))
			if strings.Contains(got, plantedSecret) {
				t.Errorf("the credential was exported: %s", got)
			}
			if !strings.Contains(got, "@db:5432/orders") {
				t.Errorf("the rest of the error is gone: %s", got)
			}
		})
	}
}

func TestLogLinesCarryNoPlantedCredential(t *testing.T) {
	clearOTelEnv(t)
	err := errors.New(plantedText)
	for name, write := range map[string]func(*slog.Logger){
		"error":                   func(l *slog.Logger) { l.Error("failed", "error", err) },
		"wrapped, info":           func(l *slog.Logger) { l.Info("failed", "why", fmt.Errorf("open: %w", err)) },
		"error's string":          func(l *slog.Logger) { l.Error("failed", "last_error", err.Error()) },
		"message":                 func(l *slog.Logger) { l.Info("failed: " + err.Error()) },
		"group":                   func(l *slog.Logger) { l.Error("failed", slog.Group("db", slog.Any("err", err))) },
		"With":                    func(l *slog.Logger) { l.With("error", err).Info("failed") },
		"WithGroup":               func(l *slog.Logger) { l.WithGroup("db").Error("failed", "error", err) },
		"joined":                  func(l *slog.Logger) { l.Error("failed", "error", errors.Join(errors.New("first"), err)) },
		"list of errors":          func(l *slog.Logger) { l.Error("failed", "errors", []error{err}) },
		"withheld cause":          func(l *slog.Logger) { l.Error("failed", "error", svcerr.Wrap(err)) },
		"panic, error":            func(l *slog.Logger) { LogPanic(context.Background(), l, "panic", err) },
		"panic, string":           func(l *slog.Logger) { LogPanic(context.Background(), l, "panic", plantedText) },
		"error with its own form": func(l *slog.Logger) { l.Error("failed", "error", formattedErr{}) },
		"stack attribute":         func(l *slog.Logger) { l.Error("failed", "stack", plantedText+"\nmain.main()") },
	} {
		for format, handler := range map[string]func(io.Writer) slog.Handler{
			"json": func(w io.Writer) slog.Handler { return slog.NewJSONHandler(w, nil) },
			"text": func(w io.Writer) slog.Handler { return slog.NewTextHandler(w, nil) },
		} {
			t.Run(name+"/"+format, func(t *testing.T) {
				var buf bytes.Buffer
				write(slog.New(NewLogHandler(handler(&buf), Config{})))
				if buf.Len() == 0 {
					t.Fatal("nothing was logged")
				}
				if strings.Contains(buf.String(), plantedSecret) {
					t.Errorf("the credential was logged: %s", buf.String())
				}
			})
		}
	}
}

// formattedErr says more in JSON and in %+v than in Error.
type formattedErr struct{}

func (formattedErr) Error() string { return "refused" }
func (formattedErr) MarshalJSON() ([]byte, error) {
	return json.Marshal(map[string]string{"dsn": plantedText})
}
func (formattedErr) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, plantedText) }

// Setup's own exporters, and the span relay's, are the wrapped ones.
func TestSetupExportsNoPlantedCredential(t *testing.T) {
	clearOTelEnv(t)
	snapshotGlobals(t)
	rcv := newOTLPReceiver(t)
	cfg := Config{ServiceName: "svc", OTLPEndpoint: rcv.URL, OTLPLogs: true}
	shutdown, _, err := Setup(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	failure := errors.New(plantedText)
	ctx, span := otel.Tracer("t").Start(context.Background(), "op")
	span.RecordError(failure)
	span.SetStatus(codes.Error, failure.Error())
	span.End()
	logger := slog.New(NewLogHandler(slog.NewJSONHandler(io.Discard, nil), cfg))
	logger.ErrorContext(ctx, "failed: "+failure.Error(), "error", failure, "last_error", failure.Error())
	flush(t, shutdown)

	for _, path := range []string{"/v1/traces", "/v1/logs"} {
		reqs := rcv.requests(path)
		if len(reqs) == 0 {
			t.Errorf("nothing was exported to %s", path)
		}
		for _, r := range reqs {
			if bytes.Contains(r.Body, []byte(plantedSecret)) {
				t.Errorf("%s carries the credential", path)
			}
			if !bytes.Contains(r.Body, []byte(plantedClean)) {
				t.Errorf("%s does not carry the redacted error", path)
			}
		}
	}
}

func TestRelayExportsNoPlantedCredential(t *testing.T) {
	var sent []byte
	exp, err := NewRelaySpanExporter(func(_ context.Context, payload []byte) error {
		sent = append(sent, payload...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	_, span := tp.Tracer("t").Start(context.Background(), "op")
	RecordSpanError(span, errors.New(plantedText))
	span.End()
	if bytes.Contains(sent, []byte(plantedSecret)) || !bytes.Contains(sent, []byte(plantedClean)) {
		t.Errorf("relayed payload: %q", sent)
	}
}

// straddling is error text with a credential that starts before byte max and
// ends after it. Cut first, its head is recorded: the pattern needs the '@'.
func straddling(t *testing.T, max int) string {
	t.Helper()
	head := "postgres://app:"
	s := strings.Repeat("x ", (max-len(head)-len(plantedSecret)/2)/2) + head + plantedSecret + "@db:5432/orders"
	if swapped := redact.ErrorText(boundString(s, max)); !strings.Contains(swapped, plantedSecret[:4]) {
		t.Fatalf("the fixture proves nothing: cutting first records %q", swapped[len(swapped)-40:])
	}
	return s
}

// The credential is removed before the text is cut, in every place it is cut.
func TestErrorTextIsRedactedBeforeItIsCut(t *testing.T) {
	clearOTelEnv(t)
	err := errors.New(straddling(t, MaxExceptionMessage))
	leaked := "app:" + plantedSecret[:4]
	check := func(t *testing.T, got string, max int) {
		t.Helper()
		if strings.Contains(got, leaked) {
			t.Errorf("half a credential was recorded: …%s", got[len(got)-40:])
		}
		if len(got) > max || len(got) < max/2 {
			t.Errorf("len = %d, want it near and at most %d", len(got), max)
		}
	}

	spans := exportedSpans(t, func(_ context.Context, s trace.Span) { RecordSpanError(s, err) })
	t.Run("span status", func(t *testing.T) { check(t, spans[0].Status.Description, MaxExceptionMessage) })
	t.Run("span exception.message", func(t *testing.T) {
		check(t, eventText(spans[0].Events[0], LogKeyExceptionMessage), MaxExceptionMessage)
	})

	var buf bytes.Buffer
	slog.New(NewLogHandler(slog.NewJSONHandler(&buf, nil), Config{})).Error("failed", "error", err)
	line := decodeLines(t, &buf)[0]
	for _, key := range []string{"error", LogKeyExceptionMessage} {
		t.Run("log "+key, func(t *testing.T) { check(t, line[key].(string), MaxExceptionMessage) })
	}

	t.Run("log event on the span", func(t *testing.T) {
		err := errors.New(straddling(t, maxLogEventMessage))
		spans := exportedSpans(t, func(ctx context.Context, _ trace.Span) {
			slog.New(NewTraceHandler(slog.NewJSONHandler(io.Discard, nil))).ErrorContext(ctx, err.Error(), "error", err)
		})
		for _, key := range []string{"log.message", LogKeyExceptionMessage} {
			check(t, eventText(spans[0].Events[0], key), maxLogEventMessage+len(ellipsis))
		}
	})

	t.Run("the bound on what is searched", func(t *testing.T) {
		if got := wholeText(straddling(t, maxTextScan)); strings.Contains(got, leaked) || !strings.HasSuffix(got, ellipsis) {
			t.Errorf("wholeText ends in %q", got[len(got)-40:])
		}
	})
}

func eventText(ev sdktrace.Event, key string) string {
	for _, kv := range ev.Attributes {
		if string(kv.Key) == key {
			return kv.Value.AsString()
		}
	}
	return ""
}

func TestErrorTextBounds(t *testing.T) {
	for name, in := range map[string]string{
		"ascii":           strings.Repeat("word ", 1000),
		"multi-byte":      strings.Repeat("é世 ", 1000),
		"past the search": strings.Repeat("世界 ", 1<<20),
	} {
		got := errorText(in, MaxExceptionMessage)
		if len(got) > MaxExceptionMessage || !strings.HasSuffix(got, ellipsis) || !utf8.ValidString(got) {
			t.Errorf("%s: %d bytes ending %q", name, len(got), got[len(got)-8:])
		}
	}
	if got := errorText(strings.Repeat("x", maxErrorScan+1), MaxExceptionMessage); got != ellipsis {
		t.Errorf("one run longer than the search = %q, want it dropped whole", got)
	}
	exact := strings.Repeat("a ", MaxExceptionMessage/2)
	if got := errorText(exact, MaxExceptionMessage); got != exact {
		t.Error("text of exactly the bound was changed")
	}
}

// A stack is not shortened, and does not bring the whole message back.
func TestStackKeepsItsFramesButNotTheWholeMessage(t *testing.T) {
	msg := strings.Repeat("detail ", 600)
	frames := strings.Repeat("main.handler()\n\t/src/main.go:42 +0x1d\n", 200)
	spans := exportedSpans(t, func(_ context.Context, s trace.Span) {
		s.RecordError(errors.New(msg), trace.WithAttributes(attribute.String(LogKeyExceptionStacktrace, "panic: "+msg+"\n"+frames)))
	})
	stack := eventText(spans[0].Events[0], LogKeyExceptionStacktrace)
	if strings.Contains(stack, msg) {
		t.Error("the stack carries the message whole")
	}
	if !strings.HasSuffix(stack, frames) {
		t.Error("the stack lost frames")
	}
}

// Only the record changes: the error is the caller's, and a handler below
// still finds it.
func TestRedactionLeavesTheErrorAlone(t *testing.T) {
	cause := &typedErr{plantedText}
	err := svcerr.Wrap(fmt.Errorf("open: %w", cause))
	code, class := svcerr.Code(err), svcerr.Classify(err)
	var seen error
	h := NewTraceHandler(handlerFunc(func(r slog.Record) {
		r.Attrs(func(a slog.Attr) bool { seen, _ = a.Value.Any().(error); return true })
	}))
	slog.New(h).Error("failed", "error", fmt.Errorf("open: %w", cause))
	exportedSpans(t, func(_ context.Context, s trace.Span) { RecordSpanError(s, err) })

	var typed *typedErr
	if !errors.As(seen, &typed) || typed != cause {
		t.Errorf("the handler was given %#v, which no longer unwraps to the cause", seen)
	}
	if cause.msg != plantedText || svcerr.Code(err) != code || svcerr.Classify(err) != class {
		t.Error("recording the error changed it")
	}
}

type handlerFunc func(slog.Record)

func (handlerFunc) Enabled(context.Context, slog.Level) bool        { return true }
func (f handlerFunc) Handle(_ context.Context, r slog.Record) error { f(r); return nil }
func (f handlerFunc) WithAttrs([]slog.Attr) slog.Handler            { return f }
func (f handlerFunc) WithGroup(string) slog.Handler                 { return f }

// A span or a record with nothing to remove is passed on as it is.
func TestOrdinaryTextIsNotTouched(t *testing.T) {
	var nilErr *typedErr
	for _, a := range []slog.Attr{
		slog.Any("error", errors.New("refresh token: dial tcp 10.0.0.7:5432: connect: connection refused")),
		slog.Any("error", nilErr),
		slog.String("query", plantedText), // not error text
		slog.Int("last_error", 3),
	} {
		if _, changed := redactAttr(a); changed {
			t.Errorf("%s=%v was changed", a.Key, a.Value.Kind())
		}
	}
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	_, span := tp.Tracer("t").Start(context.Background(), "op")
	RecordSpanError(span, errors.New("connection refused"))
	span.End()
	if _, changed := redactSpan(rec.Ended()[0]); changed {
		t.Error("a span with nothing to remove was copied")
	}
}

// Redaction happens where telemetry leaves, so a new writer needs nothing. A
// new way out does: code in pkg/ that builds an exporter or a provider belongs
// behind NewRedactSpanExporter or NewRedactLogExporter.
func TestEveryExporterIsKnown(t *testing.T) {
	builds := regexp.MustCompile(`\b(?:otlptrace|otlptracehttp|otlptracegrpc|otlploghttp|otlploggrpc|stdouttrace|stdoutlog)\.New\w*\(|\bNew(?:Tracer|Logger)Provider\(`)
	known := []string{
		"observe/observetest/observetest.go", // a test's recorder
		"observe/otlp_exporters.go",          // wrapped by Setup; the client is also the relay forwarder's
		"observe/relay.go",
		"observe/setup.go",
		"orm/client.go", // a no-op provider
	}
	var found []string
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for line := range strings.Lines(string(src)) {
			if builds.MatchString(line) && !strings.HasPrefix(strings.TrimSpace(line), "//") {
				rel, _ := filepath.Rel("..", path)
				found = append(found, filepath.ToSlash(rel))
				break
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	if !slices.Equal(found, known) {
		t.Errorf("files in pkg/ that build an exporter or a provider: %q, want %q.\nWrap a new exporter in NewRedactSpanExporter or NewRedactLogExporter, then list its file here.", found, known)
	}
}

func BenchmarkErrorText(b *testing.B) {
	for _, bc := range []struct{ name, text string }{
		{"short", "load order: dial tcp 10.0.0.7:5432: connect: connection refused"},
		{"short with credential", plantedText},
		{"1KiB", strings.Repeat("dial tcp 10.0.0.7:5432: refused ", 32)},
		{"1KiB with credential", strings.Repeat("dial tcp 10.0.0.7:5432: refused ", 28) + plantedText},
		{"10MiB", strings.Repeat("dial tcp 10.0.0.7:5432: refused ", 10<<20/32)},
		{"10MiB of credentials", strings.Repeat(plantedText+" ", 10<<20/len(plantedText))},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				errorText(bc.text, MaxExceptionMessage)
			}
		})
	}
}

// A stack is searched whole. The name of a key in it ("token", as in the frames
// of an auth path) must not be enough to run the patterns.
func BenchmarkStackText(b *testing.B) {
	const frame = "example.test/orders/internal/handlers.(*Service).Get(0xc000123456)\n\t/src/internal/handlers/rpc_get.go:42 +0x1d\n"
	const auth = "example.test/orders/internal/auth.(*Verifier).VerifyToken(0xc000123456)\n\t/src/internal/auth/token.go:42 +0x1d\n"
	for _, bc := range []struct{ name, text string }{
		{"8KiB", strings.Repeat(frame, 8<<10/len(frame))},
		{"8KiB naming a token", strings.Repeat(auth, 8<<10/len(auth))},
		{"64KiB naming a token", strings.Repeat(auth, 64<<10/len(auth))},
		{"8KiB with a credential", strings.Repeat(auth, 8<<10/len(auth)) + plantedText},
		{"64KiB of letters", strings.Repeat("a", 64<<10)},
		{"64KiB of cookie: words", strings.Repeat("cookie: ", 64<<10/8)},
		{"64KiB of key: value pairs", strings.Repeat("token: refused; ", 64<<10/16)},
		{"8KiB of key: value pairs", strings.Repeat("token: refused; ", 8<<10/16)},
	} {
		b.Run(bc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				wholeText(bc.text)
			}
		})
	}
}

func BenchmarkLogLine(b *testing.B) {
	err := errors.New("load order: dial tcp 10.0.0.7:5432: connect: connection refused")
	for _, bc := range []struct {
		name  string
		attrs []slog.Attr
	}{
		{"no error", []slog.Attr{slog.String("procedure", "/orders.v1.Orders/Get"), slog.String("request_id", "b7c1"), slog.Int("n", 3)}},
		{"error", []slog.Attr{slog.String("procedure", "/orders.v1.Orders/Get"), slog.String("request_id", "b7c1"), slog.Any("error", err)}},
	} {
		r := slog.NewRecord(time.Unix(0, 0), slog.LevelInfo, "rpc completed", 0)
		r.AddAttrs(bc.attrs...)
		b.Run(bc.name+"/redaction alone", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				redactRecord(r)
			}
		})
		b.Run(bc.name+"/whole line", func(b *testing.B) {
			h := NewTraceHandler(slog.NewJSONHandler(io.Discard, nil))
			b.ReportAllocs()
			for b.Loop() {
				_ = h.Handle(context.Background(), r)
			}
		})
	}
}

func BenchmarkRedactSpan(b *testing.B) {
	rec := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
	_, ok := tp.Tracer("b").Start(context.Background(), "ok", trace.WithAttributes(attribute.String("rpc.method", "Get"), attribute.Int("n", 1)))
	ok.End()
	_, failed := tp.Tracer("b").Start(context.Background(), "failed")
	RecordSpanError(failed, errors.New(plantedText))
	failed.End()
	for _, s := range rec.Ended() {
		b.Run(s.Name(), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				redactSpan(s)
			}
		})
	}
}
