// File: error_text.go — what is done to error text before it is recorded.
//
// An error's text can quote whatever failed: a connection string, a header, a
// command line. Before it leaves the process in a span or a log line, the
// credential formats pkg/redact knows are removed from it, and it is cut to
// MaxExceptionMessage. In that order: a credential cut in half no longer looks
// like one.
//
// It is done where records leave, not where they are written, so a writer
// cannot forget it: otelconnect, Temporal's interceptor and application code
// that calls span.RecordError are covered like forge's own helpers.
//
//	spans       redactSpanExporter, around the exporter Setup and the span
//	            relay build
//	log lines   traceHandler, which NewLogHandler and NewTraceHandler build
//	OTLP logs   redactLogExporter, around the exporter Setup builds
//
// A span processor would not do: OnEnd is given a read-only span. What reads a
// span inside the process (a processor of your own, a test's recorder) sees
// the text as it was written, and so does the caller that gets the error.
//
// This is a backstop, not a guarantee; see redact.ErrorText for what it takes
// for a credential. It reads the text of errors, panics, stacks and log
// messages, not every attribute.

package observe

import (
	"context"
	"encoding"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/reliant-labs/forge/pkg/redact"
)

const (
	// maxErrorScan bounds how much of an error's text is searched. Only the
	// first MaxExceptionMessage bytes of the result are kept.
	maxErrorScan = 8 << 10
	// maxTextScan bounds text that is not shortened, a log message or a stack.
	// What is past it is dropped rather than recorded unsearched.
	maxTextScan = 64 << 10
)

// errorText is s as it may be recorded: credential formats removed, then cut to
// at most max bytes, ellipsis included.
func errorText(s string, max int) string {
	return boundString(searched(s, maxErrorScan), max)
}

// wholeText is errorText for text that is not shortened.
func wholeText(s string) string { return searched(s, maxTextScan) }

// searched removes the credential formats from the first limit bytes of s and
// drops the rest. The cut falls on white space, so that no credential is
// halved by it: one unbroken run longer than limit is dropped whole.
func searched(s string, limit int) string {
	if len(s) <= limit {
		return redact.ErrorText(s)
	}
	end := strings.LastIndexAny(s[:limit], " \t\r\n") + 1
	return redact.ErrorText(s[:end]) + ellipsis
}

// textKind is what the value of an attribute is, judged by its key.
type textKind int

const (
	otherText textKind = iota
	messageText
	stackText
)

func textKindOf(key string) textKind {
	switch key {
	case LogKeyExceptionStacktrace, "stack", "stacktrace":
		return stackText
	case LogKeyExceptionMessage, "err", "errors", "cause", "panic", "log.message", "rpc.close_message":
		return messageText
	}
	// error, last_error, startError; error.message, error_message.
	if strings.HasSuffix(key, "error") || strings.HasSuffix(key, "Error") || strings.HasSuffix(key, "_err") ||
		strings.HasSuffix(key, "error.message") || strings.HasSuffix(key, "error_message") {
		return messageText
	}
	return otherText
}

func (k textKind) text(s string) string {
	switch k {
	case messageText:
		return errorText(s, MaxExceptionMessage)
	case stackText:
		return wholeText(s)
	}
	return s
}

// redactRecord returns r with its message and its error text as they may be
// recorded. A record that holds nothing to change is returned as it is.
func redactRecord(r slog.Record) slog.Record {
	msg := wholeText(r.Message)
	var attrs []slog.Attr // set from the first attribute that changes
	i := 0
	r.Attrs(func(a slog.Attr) bool {
		red, changed := redactAttr(a)
		if changed && attrs == nil {
			attrs = make([]slog.Attr, 0, r.NumAttrs())
			r.Attrs(func(before slog.Attr) bool {
				if len(attrs) == i {
					return false
				}
				attrs = append(attrs, before)
				return true
			})
		}
		if attrs != nil {
			attrs = append(attrs, red)
		}
		i++
		return true
	})
	if attrs == nil {
		r.Message = msg
		return r
	}
	out := slog.NewRecord(r.Time, r.Level, msg, r.PC)
	out.AddAttrs(attrs...)
	return out
}

func redactSlogAttrs(attrs []slog.Attr) []slog.Attr {
	var out []slog.Attr
	for i, a := range attrs {
		if red, changed := redactAttr(a); changed {
			if out == nil {
				out = append([]slog.Attr(nil), attrs...)
			}
			out[i] = red
		}
	}
	if out == nil {
		return attrs
	}
	return out
}

// redactAttr returns a as it may be recorded, and whether that differs. An
// error is error text under any key; a string, or another value, under a key
// that names error text.
func redactAttr(a slog.Attr) (slog.Attr, bool) {
	kind := textKindOf(a.Key)
	switch a.Value.Kind() {
	case slog.KindString:
		if kind == otherText {
			return a, false
		}
		s := a.Value.String()
		red := kind.text(s)
		return slog.String(a.Key, red), red != s
	case slog.KindGroup:
		group := a.Value.Group()
		red := redactSlogAttrs(group)
		if len(group) == 0 || &red[0] == &group[0] {
			return a, false
		}
		return slog.Attr{Key: a.Key, Value: slog.GroupValue(red...)}, true
	case slog.KindLogValuer:
		resolved := slog.Attr{Key: a.Key, Value: a.Value.Resolve()}
		if resolved.Value.Kind() == slog.KindLogValuer {
			return a, false
		}
		red, changed := redactAttr(resolved)
		if !changed {
			return a, false
		}
		return red, true
	case slog.KindAny:
		v := a.Value.Any()
		if err, ok := v.(error); ok {
			if kind == otherText {
				kind = messageText
			}
			s, ok := textOf(err)
			if !ok {
				return a, false
			}
			red := kind.text(s)
			if red == s && !formatsCredential(err) {
				return a, false
			}
			return slog.Any(a.Key, recordedError{err, red}), true
		}
		if kind == otherText || v == nil {
			return a, false
		}
		// A panic's value, or a list of errors: replaced by its text, and only
		// when that text changes.
		s := fmt.Sprint(v)
		red := kind.text(s)
		return slog.String(a.Key, red), red != s
	}
	return a, false
}

// recordedError is err as a log line shows it. It unwraps to err, so a handler
// that classifies the error it is given still can.
type recordedError struct {
	err  error
	text string
}

func (e recordedError) Error() string { return e.text }
func (e recordedError) Unwrap() error { return e.err }

// textOf is err.Error(). ok is false when that panics, which a nil pointer in
// an error does: slog writes such a value itself.
func textOf(err error) (s string, ok bool) {
	defer func() {
		if recover() != nil {
			s, ok = "", false
		}
	}()
	return err.Error(), true
}

// formatsCredential reports whether err, whose text holds none, has a form of
// its own that does: slog's handlers write an error that marshals itself, or
// formats itself for %+v, in that form.
func formatsCredential(err error) (found bool) {
	defer func() {
		if recover() != nil {
			found = false
		}
	}()
	holds := func(s string) bool { return wholeText(s) != s }
	if m, ok := err.(json.Marshaler); ok {
		if b, mErr := m.MarshalJSON(); mErr == nil && holds(string(b)) {
			return true
		}
	}
	if m, ok := err.(encoding.TextMarshaler); ok {
		b, mErr := m.MarshalText()
		return mErr == nil && holds(string(b))
	}
	if _, ok := err.(fmt.Formatter); ok {
		return holds(fmt.Sprintf("%+v", err))
	}
	return false
}

// redactKeyValues is redactSlogAttrs for OpenTelemetry attributes.
func redactKeyValues(kvs []attribute.KeyValue) ([]attribute.KeyValue, bool) {
	kvs = shortenRepeats(kvs)
	var out []attribute.KeyValue
	for i, kv := range kvs {
		red, changed := redactValue(textKindOf(string(kv.Key)), kv.Value)
		if !changed {
			continue
		}
		if out == nil {
			out = append([]attribute.KeyValue(nil), kvs...)
		}
		out[i].Value = red
	}
	if out == nil {
		return kvs, false
	}
	return out, true
}

func redactValue(kind textKind, v attribute.Value) (attribute.Value, bool) {
	switch v.Type() {
	case attribute.STRING:
		if kind == otherText {
			return v, false
		}
		s := v.AsString()
		red := kind.text(s)
		return attribute.StringValue(red), red != s
	case attribute.STRINGSLICE:
		if kind == otherText {
			return v, false
		}
		list, changed := v.AsStringSlice(), false
		for i, s := range list {
			list[i] = kind.text(s)
			changed = changed || list[i] != s
		}
		return attribute.StringSliceValue(list), changed
	case attribute.SLICE:
		list, changed := v.AsSlice(), false
		out := make([]attribute.Value, len(list))
		for i, e := range list {
			red, c := redactValue(kind, e)
			out[i], changed = red, changed || c
		}
		return attribute.SliceValue(out...), changed
	case attribute.MAP:
		kvs, changed := redactKeyValues(v.AsMap())
		if !changed {
			return v, false
		}
		return attribute.MapValue(kvs...), true
	}
	return v, false
}

// NewRedactSpanExporter returns next behind the redaction Setup applies to the
// spans it exports: the known credential formats are removed from the status
// description and from attributes of the span and its events that hold error
// text (exception.message, exception.stacktrace, error.message, …), and all but
// stacks are cut to MaxExceptionMessage bytes. Use it for a TracerProvider the
// application builds itself; Setup and NewRelaySpanExporter already do.
//
// It is pattern-based, a backstop and not a guarantee: see redact.ErrorText.
func NewRedactSpanExporter(next sdktrace.SpanExporter) sdktrace.SpanExporter {
	return redactSpanExporter{next}
}

type redactSpanExporter struct{ next sdktrace.SpanExporter }

func (e redactSpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	// The slice and the spans are shared with other processors: a span that
	// changes is replaced in a copy.
	out := spans
	for i, s := range spans {
		red, changed := redactSpan(s)
		if !changed {
			continue
		}
		if &out[0] == &spans[0] {
			out = append([]sdktrace.ReadOnlySpan(nil), spans...)
		}
		out[i] = red
	}
	return e.next.ExportSpans(ctx, out)
}

func (e redactSpanExporter) Shutdown(ctx context.Context) error { return e.next.Shutdown(ctx) }

// redactedSpan is a span with its error text replaced.
type redactedSpan struct {
	sdktrace.ReadOnlySpan
	status sdktrace.Status
	attrs  []attribute.KeyValue
	events []sdktrace.Event
}

func (s redactedSpan) Status() sdktrace.Status          { return s.status }
func (s redactedSpan) Attributes() []attribute.KeyValue { return s.attrs }
func (s redactedSpan) Events() []sdktrace.Event         { return s.events }

func redactSpan(s sdktrace.ReadOnlySpan) (sdktrace.ReadOnlySpan, bool) {
	if s == nil {
		return s, false
	}
	status, events := s.Status(), s.Events()
	desc := errorText(status.Description, MaxExceptionMessage)
	changed := desc != status.Description
	status.Description = desc

	attrs, attrsChanged := redactKeyValues(s.Attributes())
	changed = changed || attrsChanged

	copied := false
	for i, ev := range events {
		red, evChanged := redactKeyValues(ev.Attributes)
		if !evChanged {
			continue
		}
		if !copied {
			events, copied = append([]sdktrace.Event(nil), events...), true
		}
		events[i].Attributes = red
	}
	if !changed && !copied {
		return s, false
	}
	return redactedSpan{ReadOnlySpan: s, status: status, attrs: attrs, events: events}, true
}

// shortenRepeats shortens an exception's message where its stack repeats it.
// The stacks forge and the SDK record are frames alone, but another language's
// layout, or a %+v, puts the message first, and a stack is not cut.
func shortenRepeats(attrs []attribute.KeyValue) []attribute.KeyValue {
	msg, stack := "", -1
	for i, kv := range attrs {
		switch kv.Key {
		case LogKeyExceptionMessage:
			msg = kv.Value.AsString()
		case LogKeyExceptionStacktrace:
			stack = i
		}
	}
	if len(msg) <= MaxExceptionMessage || stack < 0 {
		return attrs
	}
	trace := attrs[stack].Value.AsString()
	if !strings.Contains(trace, msg) {
		return attrs
	}
	out := append([]attribute.KeyValue(nil), attrs...)
	out[stack].Value = attribute.StringValue(strings.ReplaceAll(trace, msg, errorText(msg, MaxExceptionMessage)))
	return out
}

// NewRedactLogExporter is NewRedactSpanExporter for log records: the body, and
// the attributes that hold error text, which are cut as a span's are. The body
// is not shortened. Use it for a LoggerProvider the application builds itself.
func NewRedactLogExporter(next sdklog.Exporter) sdklog.Exporter {
	return redactLogExporter{next}
}

type redactLogExporter struct{ next sdklog.Exporter }

func (e redactLogExporter) Export(ctx context.Context, records []sdklog.Record) error {
	out := records
	for i := range records {
		red, changed := redactLogRecord(&records[i])
		if !changed {
			continue
		}
		if &out[0] == &records[0] {
			out = append([]sdklog.Record(nil), records...)
		}
		out[i] = red
	}
	return e.next.Export(ctx, out)
}

func (e redactLogExporter) Shutdown(ctx context.Context) error   { return e.next.Shutdown(ctx) }
func (e redactLogExporter) ForceFlush(ctx context.Context) error { return e.next.ForceFlush(ctx) }

func redactLogRecord(r *sdklog.Record) (sdklog.Record, bool) {
	body, bodyChanged := r.Body(), false
	if body.Type() == attribute.STRING {
		red := wholeText(body.AsString())
		bodyChanged = red != body.AsString()
		body = attribute.StringValue(red)
	}
	attrs := make([]attribute.KeyValue, 0, r.AttributesLen())
	r.WalkAttributes(func(kv attribute.KeyValue) bool {
		attrs = append(attrs, kv)
		return true
	})
	attrs, attrsChanged := redactKeyValues(attrs)
	if !bodyChanged && !attrsChanged {
		return *r, false
	}
	out := r.Clone()
	if bodyChanged {
		out.SetBody(body)
	}
	if attrsChanged {
		out.SetAttributes(attrs...)
	}
	return out, true
}
