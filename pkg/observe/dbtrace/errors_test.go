package dbtrace

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

// Values a Postgres error can carry. Each is planted in a different part of
// the error: the free text, and the identifiers it names, which can be chosen
// per tenant (a schema named after a customer). None may appear anywhere on a
// span.
var planted = []string{
	"planted-message-7f3a", "planted-detail-91c2", "planted-hint-44de", "planted-where-0b1e", "planted-internal-6d2c",
	"planted-schema-a1b2", "planted-table-c3d4", "planted-column-e5f6", "planted-type-0a1b", "planted-constraint-2c3d",
}

// plantedPgError is an invalid_text_representation with a planted value in
// every field but its code.
func plantedPgError() *pgconn.PgError {
	return &pgconn.PgError{
		Severity:       "ERROR",
		Code:           "22P02",
		Message:        `invalid input syntax for type uuid: "planted-message-7f3a"`,
		Detail:         "Key (email)=(planted-detail-91c2) already exists.",
		Hint:           "Try planted-hint-44de.",
		Where:          "PL/pgSQL function f(planted-where-0b1e)",
		InternalQuery:  "SELECT 'planted-internal-6d2c'",
		SchemaName:     "tenant_planted-schema-a1b2",
		TableName:      "planted-table-c3d4",
		ColumnName:     "planted-column-e5f6",
		DataTypeName:   "planted-type-0a1b",
		ConstraintName: "planted-constraint-2c3d",
	}
}

// exported is the span as an exporter sees it, every field of it.
func exported(t *testing.T, s sdktrace.ReadOnlySpan) string {
	t.Helper()
	b, err := json.Marshal(tracetest.SpanStubFromReadOnlySpan(s))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func spanAttrs(s sdktrace.ReadOnlySpan) map[string]string {
	m := map[string]string{}
	for _, kv := range s.Attributes() {
		m[string(kv.Key)] = kv.Value.Emit()
	}
	return m
}

// assertPgErrorSpan holds a span failed by plantedPgError to the rule: the
// SQLSTATE and the condition are on it; nothing else of the error is.
func assertPgErrorSpan(t *testing.T, s sdktrace.ReadOnlySpan) {
	t.Helper()
	all := exported(t, s)
	for _, v := range planted {
		if strings.Contains(all, v) {
			t.Errorf("span %q carries %q from the error's text:\n%s", s.Name(), v, all)
		}
	}
	const desc = "InvalidTextRepresentation (SQLSTATE 22P02)"
	if s.Status().Code != codes.Error || s.Status().Description != desc {
		t.Errorf("span %q status = %+v, want Error %q", s.Name(), s.Status(), desc)
	}
	attrs := spanAttrs(s)
	for k, want := range map[string]string{
		AttrErrorType:      "22P02",
		AttrResponseStatus: "22P02",
	} {
		if attrs[k] != want {
			t.Errorf("span %q %s = %q, want %q", s.Name(), k, attrs[k], want)
		}
	}
	for k := range attrs {
		if strings.HasPrefix(k, "db.postgresql.") {
			t.Errorf("span %q carries %s: the identifiers an error names are not recorded", s.Name(), k)
		}
	}
	var exceptions int
	for _, ev := range s.Events() {
		if ev.Name != "exception" {
			continue
		}
		exceptions++
		ea := map[string]string{}
		for _, kv := range ev.Attributes {
			ea[string(kv.Key)] = kv.Value.Emit()
		}
		if ea["exception.type"] != "*pgconn.PgError" || ea["exception.message"] != desc {
			t.Errorf("span %q exception event = %v, want type *pgconn.PgError and message %q", s.Name(), ea, desc)
		}
	}
	if exceptions != 1 {
		t.Errorf("span %q has %d exception events, want 1", s.Name(), exceptions)
	}
}

// Every pgx tracer path that can end a span on an error: query, batch (a
// statement's error and the batch's), COPY FROM and connect.
func TestPgxTracerRecordsAPostgresErrorBySQLStateNeverByItsText(t *testing.T) {
	rec, tracer := recordSpans(t)
	pt := NewPgxTracer()
	ctx, parent := tracer.Start(context.Background(), "rpc")

	q := pt.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT * FROM chats WHERE owner_id = $1"})
	pt.TraceQueryEnd(q, nil, pgx.TraceQueryEndData{Err: plantedPgError()})

	b := pt.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{})
	pt.TraceBatchQuery(b, nil, pgx.TraceBatchQueryData{SQL: "SELECT * FROM chats WHERE owner_id = $1", Err: plantedPgError()})
	pt.TraceBatchEnd(b, nil, pgx.TraceBatchEndData{})

	b2 := pt.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{})
	pt.TraceBatchEnd(b2, nil, pgx.TraceBatchEndData{Err: plantedPgError()})

	c := pt.TraceCopyFromStart(ctx, nil, pgx.TraceCopyFromStartData{TableName: pgx.Identifier{"public", "chats"}})
	pt.TraceCopyFromEnd(c, nil, pgx.TraceCopyFromEndData{Err: plantedPgError()})

	conn := pt.TraceConnectStart(ctx, pgx.TraceConnectStartData{})
	pt.TraceConnectEnd(conn, pgx.TraceConnectEndData{Err: fmt.Errorf("connect: %w", plantedPgError())})
	parent.End()

	spans := rec.Ended()
	if len(spans) != 6 {
		t.Fatalf("got %d spans (%v), want 5 failed and their parent", len(spans), names(spans))
	}
	for _, s := range spans[:5] {
		if s.Name() == "db.connect" {
			// A wrapped PgError is still found, its exception.type the wrapper's.
			if got := spanAttrs(s)[AttrResponseStatus]; got != "22P02" {
				t.Errorf("db.connect %s = %q, want 22P02", AttrResponseStatus, got)
			}
			if all := exported(t, s); strings.Contains(all, "planted-") {
				t.Errorf("db.connect carries the error's text:\n%s", all)
			}
			continue
		}
		assertPgErrorSpan(t, s)
	}
}

// Every database/sql path that can fail a span: a statement on a connection,
// a prepared statement, BEGIN, COMMIT, ROLLBACK and the dial. The error the
// caller gets back is the driver's, untouched.
func TestOpenDBRecordsAPostgresErrorBySQLStateNeverByItsText(t *testing.T) {
	ctx0 := context.Background()
	for _, tc := range []struct {
		name string
		fail failing
		run  func(context.Context, *sql.DB) error
	}{
		{"exec", failing{exec: true}, func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx, "UPDATE chats SET owner_id = $1", "arg")
			return err
		}},
		{"query", failing{query: true}, func(ctx context.Context, db *sql.DB) error {
			rows, err := db.QueryContext(ctx, "SELECT * FROM chats WHERE owner_id = $1", "arg")
			if err == nil {
				_ = rows.Close()
			}
			return err
		}},
		{"prepared statement", failing{stmt: true}, func(ctx context.Context, db *sql.DB) error {
			st, err := db.PrepareContext(ctx, "UPDATE chats SET owner_id = $1")
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			_, err = st.ExecContext(ctx, "arg")
			return err
		}},
		{"begin", failing{begin: true}, func(ctx context.Context, db *sql.DB) error {
			_, err := db.BeginTx(ctx, nil)
			return err
		}},
		{"commit", failing{commit: true}, func(ctx context.Context, db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			return tx.Commit()
		}},
		{"rollback", failing{rollback: true}, func(ctx context.Context, db *sql.DB) error {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return err
			}
			return tx.Rollback()
		}},
		{"connect", failing{connect: true}, func(ctx context.Context, db *sql.DB) error {
			_, err := db.ExecContext(ctx, "SELECT 1")
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, tracer := recordSpans(t)
			db := OpenDB(failingConnector{tc.fail})
			t.Cleanup(func() { _ = db.Close() })
			ctx, parent := tracer.Start(ctx0, "rpc")
			err := tc.run(ctx, db)
			parent.End()

			var pg *pgconn.PgError
			if !errors.As(err, &pg) || pg.Message != plantedPgError().Message || pg.Detail != plantedPgError().Detail {
				t.Fatalf("the caller's error = %v; want the driver's PgError, message and detail intact", err)
			}
			var failed []sdktrace.ReadOnlySpan
			for _, s := range rec.Ended() {
				if s.Status().Code == codes.Error {
					failed = append(failed, s)
				}
			}
			if len(failed) != 1 {
				t.Fatalf("%d failed spans (%v), want 1", len(failed), names(rec.Ended()))
			}
			assertPgErrorSpan(t, failed[0])
		})
	}
}

// An error that is not from Postgres is recorded by its kind, its text never:
// a driver's own error can quote an argument it could not encode.
func TestNonPostgresErrorsAreRecordedByKind(t *testing.T) {
	const secret = "planted-arg-5e7b"
	var timeoutErr error = &pgconnTimeout{}
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&pgconn.ConnectError{}, ErrorTypeConnectionUnavailable},
		{fmt.Errorf("query %s: %w", secret, context.Canceled), ErrorTypeCanceled},
		{fmt.Errorf("query %s: %w", secret, context.DeadlineExceeded), ErrorTypeDeadlineExceeded},
		{fmt.Errorf("conn %s: %w", secret, driver.ErrBadConn), ErrorTypeConnectionLost},
		{fmt.Errorf("read %s: %w", secret, io.ErrUnexpectedEOF), ErrorTypeConnectionLost},
		{fmt.Errorf("op %s: %w", secret, pgconn.ErrConnClosed), ErrorTypeConnectionLost},
		{fmt.Errorf("read %s: %w", secret, timeoutErr), ErrorTypeTimeout},
		{fmt.Errorf("failed to encode args[0]: unable to encode %q into binary format", secret), ErrorTypeOther},
	} {
		t.Run(tc.want, func(t *testing.T) {
			rec, tracer := recordSpans(t)
			pt := NewPgxTracer()
			ctx, parent := tracer.Start(context.Background(), "rpc")
			q := pt.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT 1"})
			pt.TraceQueryEnd(q, nil, pgx.TraceQueryEndData{Err: tc.err})
			parent.End()
			s := rec.Ended()[0]
			if all := exported(t, s); strings.Contains(all, secret) {
				t.Errorf("span carries the error's text:\n%s", all)
			}
			if s.Status().Code != codes.Error || s.Status().Description != tc.want {
				t.Errorf("status = %+v, want Error %q", s.Status(), tc.want)
			}
			if got := spanAttrs(s)[AttrErrorType]; got != tc.want {
				t.Errorf("error.type = %q, want %q", got, tc.want)
			}
			if _, ok := spanAttrs(s)[AttrResponseStatus]; ok {
				t.Error("db.response.status_code set for an error that is not from Postgres")
			}
		})
	}
}

// A SQLSTATE with no condition name (one an application raises itself) is
// still described by its code, in the shape readers extract it from.
func TestAnUnnamedSQLStateIsDescribedByItsCode(t *testing.T) {
	desc, _ := describeError(&pgconn.PgError{Code: "XA123", Message: "planted"})
	if desc != "PostgresError (SQLSTATE XA123)" {
		t.Errorf("description = %q", desc)
	}
}

// A code that is not a SQLSTATE (a PgError an application built by hand) is a
// fixed description: its text never rides in on the code.
func TestACodeThatIsNotASQLStateIsAFixedFallback(t *testing.T) {
	for _, code := range []string{"", "2350", "235050", "23p02", "a value", "planted-code-77aa"} {
		desc, attrs := describeError(&pgconn.PgError{Code: code})
		got := map[string]string{}
		for _, kv := range attrs {
			got[string(kv.Key)] = kv.Value.Emit()
		}
		if desc != pgErrorName || got[AttrErrorType] != ErrorTypeOther || len(got) != 1 {
			t.Errorf("code %q: description %q, attributes %v; want %q and only error.type %s", code, desc, got, pgErrorName, ErrorTypeOther)
		}
	}
}

// A driver or hook that reaches the statement's span through its context gets
// the same safe span the tracer returned, not the SDK span underneath, and the
// span keeps its identity and parent.
func TestTheContextHoldsTheSafeSpan(t *testing.T) {
	rec, tracer := recordSpans(t)
	ctx, parent := tracer.Start(context.Background(), "rpc")
	st := safeTracerProvider{otel.GetTracerProvider()}.Tracer("db") // recordSpans installed it
	sctx, span := st.Start(ctx, "UPDATE chats")
	if trace.SpanFromContext(sctx) != span {
		t.Fatalf("the context holds %T, not the span Start returned", trace.SpanFromContext(sctx))
	}
	if !trace.SpanContextFromContext(sctx).Equal(span.SpanContext()) {
		t.Error("the context's span context is not the span's")
	}
	trace.SpanFromContext(sctx).RecordError(plantedPgError())
	trace.SpanFromContext(sctx).SetStatus(codes.Error, "")
	span.End()
	parent.End()

	got := rec.Ended()[0]
	if got.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Error("the safe span is not a child of the caller's span")
	}
	if got.SpanContext().SpanID() != span.SpanContext().SpanID() {
		t.Error("the exported span is not the one Start returned")
	}
	assertPgErrorSpan(t, got)
}

// A span that is not recording keeps nothing, so nothing is built for it.
func TestANonRecordingSpanIsLeftAlone(t *testing.T) {
	var s countingSpan
	if desc := recordError(&s, plantedPgError()); desc != "" || s.calls != 0 {
		t.Errorf("recordError on a non-recording span returned %q and made %d calls, want none", desc, s.calls)
	}
}

// countingSpan is a non-recording span that counts what is written to it.
type countingSpan struct {
	noop.Span
	calls int
}

func (s *countingSpan) IsRecording() bool                       { return false }
func (s *countingSpan) SetAttributes(...attribute.KeyValue)     { s.calls++ }
func (s *countingSpan) AddEvent(string, ...trace.EventOption)   { s.calls++ }
func (s *countingSpan) SetStatus(codes.Code, string)            { s.calls++ }
func (s *countingSpan) RecordError(error, ...trace.EventOption) { s.calls++ }

type pgconnTimeout struct{}

func (*pgconnTimeout) Error() string   { return "i/o timeout" }
func (*pgconnTimeout) Timeout() bool   { return true }
func (*pgconnTimeout) Temporary() bool { return true }

// failing is a fake driver that fails one operation with plantedPgError.
type failing struct{ connect, exec, query, stmt, begin, commit, rollback bool }

type failingConnector struct{ f failing }

func (c failingConnector) Connect(context.Context) (driver.Conn, error) {
	if c.f.connect {
		return nil, plantedPgError()
	}
	return &failingConn{f: c.f}, nil
}
func (failingConnector) Driver() driver.Driver { return fakeDriver{} }

type failingConn struct{ f failing }

func (c *failingConn) Prepare(string) (driver.Stmt, error) {
	if !c.f.stmt {
		return nil, driver.ErrSkip
	}
	return failingStmt{}, nil
}
func (c *failingConn) Close() error { return nil }
func (c *failingConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *failingConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	if c.f.begin {
		return nil, plantedPgError()
	}
	return failingTx{f: c.f}, nil
}
func (c *failingConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if c.f.exec {
		return nil, plantedPgError()
	}
	if c.f.stmt {
		return nil, driver.ErrSkip // take the prepared-statement path
	}
	return driver.RowsAffected(1), nil
}
func (c *failingConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	if c.f.query {
		return nil, plantedPgError()
	}
	return fakeRows{}, nil
}

type failingStmt struct{}

func (failingStmt) Close() error                               { return nil }
func (failingStmt) NumInput() int                              { return -1 }
func (failingStmt) Exec([]driver.Value) (driver.Result, error) { return nil, plantedPgError() }
func (failingStmt) Query([]driver.Value) (driver.Rows, error)  { return nil, plantedPgError() }

type failingTx struct{ f failing }

func (t failingTx) Commit() error {
	if t.f.commit {
		return plantedPgError()
	}
	return nil
}
func (t failingTx) Rollback() error {
	if t.f.rollback {
		return plantedPgError()
	}
	return nil
}

// A failed statement's exception event is an issue input (obsquery's span
// exception records): the cause an incident is built from is still its
// SQLSTATE, and two conditions on one statement are still two issues. The
// condition name is what keeps them apart: the fingerprint masks a numeric
// code like 23505 to <n>.
func TestSpanExceptionIssuesStillKeyOnTheSQLState(t *testing.T) {
	record := func(code string) obsquery.ServerErrorRecord {
		desc, _ := describeError(&pgconn.PgError{Code: code, Message: "planted"})
		return obsquery.SpanExceptionRecord(obsquery.SpanException{
			ServiceName: "api", SpanName: "INSERT chats",
			EventAttributes: map[string]string{"exception.type": "*pgconn.PgError", "exception.message": desc},
		})
	}
	unique, fk := record("23505"), record("23503")
	if got := obsquery.ServerCause(unique); got != "SQLSTATE 23505" {
		t.Errorf("cause = %q, want SQLSTATE 23505", got)
	}
	if obsquery.ServerFingerprint(unique) == obsquery.ServerFingerprint(fk) {
		t.Error("a unique violation and a foreign-key violation on one statement share a fingerprint")
	}
	if title := obsquery.ServerTitle(unique); !strings.Contains(title, "UniqueViolation") {
		t.Errorf("title = %q, want the condition named", title)
	}
}
