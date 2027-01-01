package dbtrace

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"sync"
	"syscall"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// A FAILED STATEMENT IS RECORDED BY WHAT KIND OF FAILURE IT IS, NEVER BY ITS
// TEXT. The rule that keeps bind arguments off a span applies to errors too:
// a Postgres error's message, DETAIL, HINT and WHERE can quote the values the
// statement carried ("invalid input syntax for type uuid: …", "Key (email)=(…)
// already exists"), and a driver's own errors can quote an argument it could
// not encode. So a failed span carries:
//
//   - status Error, described as "<condition> (SQLSTATE <code>)" for a
//     Postgres error — "UniqueViolation (SQLSTATE 23505)" — or the error's kind
//     otherwise (below);
//   - one exception event with that same description as exception.message and
//     the error's Go type as exception.type, the type the SDK's RecordError
//     would have written;
//   - error.type: the SQLSTATE for a Postgres error, else the kind;
//   - for a Postgres error, db.response.status_code: the SQLSTATE.
//
// Nothing else of the error is recorded: not its message, DETAIL, HINT, WHERE
// or internal query, and not the schema, table, column, data type or
// constraint it names. Those are identifiers, but an identifier can be chosen
// per tenant or built from a customer's name, so a general library does not
// treat them as safe. The error the caller gets back is untouched: only the
// span is described.
//
// A SQLSTATE is five characters of [0-9A-Z]. A Postgres error whose code is
// not (one an application built itself) is described as pgErrorName with
// error.type _OTHER and no status code, so no free text rides in on it.
//
// The kinds of an error that is not from Postgres, in the order they are
// tested:
//
//	connection_unavailable     no connection could be had (the dial failed)
//	context_canceled           the statement's context was canceled
//	context_deadline_exceeded  the statement's context ran out of time
//	connection_lost            the connection broke or was already closed
//	timeout                    a network timeout with no context verdict
//	_OTHER                     anything else
//
// The description keeps "(SQLSTATE <code>)" in the shape pgconn.PgError's own
// text has, so a reader that extracts the code from an exception message (the
// issue cause, `forge obs issues`) still finds it.

// Attribute keys a failed statement's span carries.
const (
	AttrErrorType      = "error.type"
	AttrResponseStatus = "db.response.status_code"
)

// The error.type of a failed statement whose error is not from Postgres.
const (
	ErrorTypeConnectionUnavailable = "connection_unavailable"
	ErrorTypeCanceled              = "context_canceled"
	ErrorTypeDeadlineExceeded      = "context_deadline_exceeded"
	ErrorTypeConnectionLost        = "connection_lost"
	ErrorTypeTimeout               = "timeout"
	ErrorTypeOther                 = "_OTHER"
)

// pgErrorName is the condition of a Postgres error whose SQLSTATE has no
// name (a code an application raised itself), and the whole description of
// one whose code is not a SQLSTATE at all.
const pgErrorName = "PostgresError"

// validSQLState reports whether code has a SQLSTATE's shape: five characters,
// each a digit or an upper-case ASCII letter.
func validSQLState(code string) bool {
	if len(code) != 5 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if c := code[i]; (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// describeError is what a failed span says about err: its description and
// its attributes. It reads no message text.
func describeError(err error) (string, []attribute.KeyValue) {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		code := pg.Code
		if !validSQLState(code) {
			return pgErrorName, []attribute.KeyValue{attribute.String(AttrErrorType, ErrorTypeOther)}
		}
		name := pgerrcode.Name(code)
		if name == "" {
			name = pgErrorName
		}
		return name + " (SQLSTATE " + code + ")", []attribute.KeyValue{
			attribute.String(AttrErrorType, code),
			attribute.String(AttrResponseStatus, code),
		}
	}
	kind := errorKind(err)
	return kind, []attribute.KeyValue{attribute.String(AttrErrorType, kind)}
}

// errorKind is the kind of an error that is not from Postgres.
func errorKind(err error) string {
	var connect *pgconn.ConnectError
	var netErr net.Error
	switch {
	case errors.As(err, &connect):
		return ErrorTypeConnectionUnavailable
	case errors.Is(err, context.Canceled):
		return ErrorTypeCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return ErrorTypeDeadlineExceeded
	case errors.Is(err, driver.ErrBadConn), errors.Is(err, sql.ErrConnDone),
		errors.Is(err, pgconn.ErrConnClosed), errors.Is(err, net.ErrClosed),
		errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF),
		errors.Is(err, syscall.ECONNRESET), errors.Is(err, syscall.EPIPE):
		return ErrorTypeConnectionLost
	case errors.As(err, &netErr) && netErr.Timeout():
		return ErrorTypeTimeout
	}
	return ErrorTypeOther
}

// recordError marks span failed by err as the file comment says. It returns
// the description it set as the status, which safeSpan reapplies. A span that
// is not recording keeps nothing, so nothing is built for it.
func recordError(span trace.Span, err error) string {
	if !span.IsRecording() {
		return ""
	}
	desc, attrs := describeError(err)
	span.SetAttributes(attrs...)
	span.AddEvent("exception", trace.WithAttributes(
		attribute.String("exception.type", exceptionType(err)),
		attribute.String("exception.message", desc),
	))
	span.SetStatus(codes.Error, desc)
	return desc
}

// exceptionType is the exception.type the SDK's RecordError writes for err,
// so issue grouping on it is unchanged.
func exceptionType(err error) string {
	t := reflect.TypeOf(err)
	if t.PkgPath() == "" && t.Name() == "" {
		return t.String()
	}
	return fmt.Sprintf("%s.%s", t.PkgPath(), t.Name())
}

// THE database/sql PATH. otelsql records a failed statement itself, with
// span.RecordError(err) — the message as exception.message — and
// SetStatus(Error, ""). It offers no hook that replaces either, so the
// spans it opens come from a tracer whose spans route both through
// recordError: RecordError describes the error, and the Error status otelsql
// sets after it keeps that description.
//
// The wrapper is also the span in the context Start returns, so a driver or
// hook that reaches the statement's span with trace.SpanFromContext gets the
// same wrapper, not the SDK span underneath. Everything else is the SDK
// span's: the same SpanContext, parent, links and sampling decision, and SDK
// span processors still see the SDK span. What changes for a caller holding
// the span is its type: it is a *safeSpan, not an sdktrace.ReadWriteSpan, so a
// type assertion to an SDK span type fails on it.

// safeTracerProvider hands otelsql tracers whose spans record errors safely.
type safeTracerProvider struct{ trace.TracerProvider }

func (p safeTracerProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return safeTracer{p.TracerProvider.Tracer(name, opts...)}
}

type safeTracer struct{ trace.Tracer }

func (t safeTracer) Start(ctx context.Context, name string, opts ...trace.SpanStartOption) (context.Context, trace.Span) {
	ctx, span := t.Tracer.Start(ctx, name, opts...) //nolint:spancheck // the caller ends the span through the returned safeSpan
	wrapped := &safeSpan{Span: span}
	return trace.ContextWithSpan(ctx, wrapped), wrapped //nolint:spancheck // safeSpan.End delegates to the underlying span
}

// safeSpan is a span whose RecordError never records an error's text. It is
// safe for concurrent use: through the context, a driver's hook may call it
// from a goroutine other than the statement's.
type safeSpan struct {
	trace.Span
	mu   sync.Mutex
	desc string
}

// RecordError records err as recordError describes it. The event options a
// caller passes are dropped: an attribute among them could carry the text
// this exists to keep off the span.
func (s *safeSpan) RecordError(err error, _ ...trace.EventOption) {
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if desc := recordError(s.Span, err); desc != "" {
		s.desc = desc
	}
}

// SetStatus keeps an Error status described as the last recorded error was.
func (s *safeSpan) SetStatus(code codes.Code, description string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == codes.Error && s.desc != "" {
		description = s.desc
	}
	s.Span.SetStatus(code, description)
}
