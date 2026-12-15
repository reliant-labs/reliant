package obsquery

import (
	"strconv"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// Span exceptions as issue records: a failure an app records ONLY on its span
// (Go's span.RecordError, Python's record_exception, the exception event an
// auto-instrumentation writes for an unhandled exception), with no log record
// that reports it, is still an issue.
//
// Such an event is projected into a row shaped like an otel_logs row, so the
// fingerprint, title, culprit and cause expressions (ServerFingerprintSQL and
// the rest) read it unchanged and it groups by the same sfp rules:
//
//	otel_logs column     from the span and its exception event
//	Timestamp            the event's time
//	TraceId, SpanId      the span's
//	ServiceName          the span's
//	ScopeName            SpanName: the span name stands where a logger's
//	                     scope does, the culprit when no code.function.name
//	Body                 exception.message: the message is the event's
//	                     message template
//	SeverityNumber       17 (ERROR): only a failed span's exception is one
//	LogAttributes        exception.type, .message, .stacktrace from the event;
//	                     code.function.name (else code.function),
//	                     code.file.path (else code.filepath), error.group and
//	                     the affected units (user.id, ...) from the span;
//	                     procedure = "/<rpc.service>/<rpc.method>", else
//	                     http.route; issue.input = span_exception
//	ResourceAttributes   the span's
//
// No fingerprint version moves: these records were never grouped before, and
// every log record's fingerprint is byte-identical.
//
// # Which exception events are issue records
//
// An exception event is one when ALL of these hold. Each exists because the
// same failure is otherwise counted twice, or a handled one counted at all:
//
//  1. Its span FAILED (status ERROR) and is not a browser session's. An
//     exception recorded on a span that succeeded was handled.
//  2. The service's work in that trace failed: the trace holds a failed span
//     of the same service that is an entry (SERVER or CONSUMER kind, or a
//     root). forge's database tracer fails a query span on every error, the
//     unique violation a handler turns into AlreadyExists included; the
//     request's own span says whether the failure escaped.
//  3. It is the innermost: no descendant span of the same service also failed
//     with an exception, even across spans without exception events.
//     An exception propagating out through nested spans is
//     recorded on each (Python's start_as_current_span does), and a wrapped
//     error is recorded again by each layer that wraps it (Go); the innermost
//     record is where it began.
//  4. The log record wins: the service logged no failure in that trace — no
//     record IssueRecordsCoverSQL selects carrying the same TraceId and
//     ServiceName. The key is the trace and the service, not the span and the
//     exception type: forge's interceptor logs the server span's failure with
//     the INNERMOST error's type while the span events carry each layer's own
//     type, on child spans, so a (TraceId, SpanId, exception.type) key would
//     miss the very duplicate it exists for. A log record with a SpanId but
//     no exception.type covers the trace like any other: it is the service's
//     own report of the failure. Whether that report is an issue (ERROR, a
//     WARN server failure, a caller's deadline that is not) is the log
//     policy's call, never re-decided from the span.
//  5. Not a release probe's trace (a span carrying forge.probe = true).
//
// The cost of the trace-wide key is precision: a trace in which the service
// logged one failure and recorded an unrelated one only on a span shows the
// logged one. A failure reported at all is never lost; one is only folded.
//
// Neither half is complete without the other's records, so the rule is
// evaluated at query time over both tables (ServerIssueRecordsSQL): an
// insert-time view cannot see a log or child span that has not arrived yet.

// Attribute keys a span exception record reads or writes.
const (
	// SpanEventException is the name of the event an OpenTelemetry SDK records
	// an exception as.
	SpanEventException = "exception"
	// LogKeyIssueInput says where a record came from when it is not a log
	// record: IssueInputSpanException for a span's exception event.
	LogKeyIssueInput = "issue.input"
	// IssueInputSpanException marks a record projected from a span's
	// exception event.
	IssueInputSpanException = "span_exception"
	// LogKeyExceptionStacktrace is the exception's stack, as the SDKs write it.
	LogKeyExceptionStacktrace = "exception.stacktrace"
)

// SpanException is the part of a span and one of its exception events a span
// exception record reads.
type SpanException struct {
	ServiceName string
	SpanName    string
	// SpanAttributes are the span's attributes.
	SpanAttributes map[string]string
	// EventAttributes are the exception event's attributes.
	EventAttributes map[string]string
}

// spanCopied are the span attributes a span exception record carries over
// under the same key: the issue's pinned group, and the units AffectedSQL
// counts.
func spanCopied() []string {
	keys := []string{LogKeyErrorGroup}
	for _, k := range AffectedKeys {
		keys = append(keys, k.Attribute)
	}
	return keys
}

// SpanExceptionRecord is the Go reference for the row ServerIssueRecordsSQL
// projects from a span exception event. Attributes holds only non-empty
// values.
func SpanExceptionRecord(e SpanException) ServerErrorRecord {
	sa, ea := e.SpanAttributes, e.EventAttributes
	attrs := map[string]string{
		LogKeyCodeFunction:        firstNonEmpty(sa[LogKeyCodeFunction], sa["code.function"]),
		LogKeyCodeFile:            firstNonEmpty(sa[LogKeyCodeFile], sa["code.filepath"]),
		LogKeyProcedure:           spanProcedure(sa),
		LogKeyExceptionType:       ea[LogKeyExceptionType],
		LogKeyExceptionMessage:    ea[LogKeyExceptionMessage],
		LogKeyExceptionStacktrace: ea[LogKeyExceptionStacktrace],
		LogKeyIssueInput:          IssueInputSpanException,
	}
	for _, k := range spanCopied() {
		attrs[k] = sa[k]
	}
	for k, v := range attrs {
		if v == "" {
			delete(attrs, k)
		}
	}
	return ServerErrorRecord{ServiceName: e.ServiceName, ScopeName: e.SpanName, Body: ea[LogKeyExceptionMessage], Attributes: attrs}
}

// spanProcedure is the procedure of a span: a Connect/gRPC rpc's
// "/<service>/<method>", the spelling forge's interceptor logs, else the HTTP
// route.
func spanProcedure(sa map[string]string) string {
	if sa["rpc.service"] != "" && sa["rpc.method"] != "" {
		return "/" + sa["rpc.service"] + "/" + sa["rpc.method"]
	}
	return sa["http.route"]
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// IssueRecordsCoverSQL selects, over otel_logs, the records that report a
// failure on the service's behalf: every issue failure record
// (ServerFailureOrCrashFilterSQL), and every record forge's error-class policy
// classed (a caller's deadline at WARN, which is deliberately no issue). A
// service that wrote one in a trace has reported that trace's failure; its
// span exception events in that trace are not issue records (rule 4 above).
const IssueRecordsCoverSQL = `(` + ServerFailureOrCrashFilterSQL + `) OR LogAttributes['` + LogKeyErrorClass + `'] != ''`

// issueLookupSlack widens the range the rules above look up their evidence
// in: a log record or child span of a failure just inside the range can lie
// just outside it, and a span starts before the exception it records.
const issueLookupSlack = 15 * time.Minute

// SQL fragments over otel_traces.
const (
	sqlSpanFailed = statusExpr + ` = 'error'`
	// sqlSpanFailedWithException selects a failed span carrying an exception
	// event.
	sqlSpanFailedWithException = sqlSpanFailed + " AND has(`Events.Name`, '" + SpanEventException + "')"
	// sqlSpanEntry selects a span that starts a service's work in a trace.
	sqlSpanEntry = `(ParentSpanId = '' OR lower(replaceOne(SpanKind, 'SPAN_KIND_', '')) IN ('server', 'consumer'))`
)

// issueRecordColumns are the otel_logs columns every server-issue statement
// reads, in the order both halves of the records select them.
const issueRecordColumns = "Timestamp, TraceId, SpanId, ServiceName, ScopeName, Body, SeverityNumber, SeverityText, LogAttributes, ResourceAttributes"

// ServerIssueRecordsSQL is a SELECT of every record an issue may be built from
// in [from, to): the rows of the logs table, and the span exception records of
// the traces table (see above), with otel_logs' columns Timestamp, TraceId,
// SpanId, ServiceName, ScopeName, Body, SeverityNumber, SeverityText,
// LogAttributes and ResourceAttributes. Read it as a subquery in place of
// otel_logs and keep the filters an otel_logs query applies
// (IssueRecordOrCrashFilterSQL and the rest): a span exception record is an
// ERROR record with no issue source, so it passes every error filter and no
// source's.
//
// logs and traces are table names; from and to are DateTime64(9)
// expressions. All four are spliced verbatim: pass names and bound
// parameters, never caller input.
func ServerIssueRecordsSQL(logs, traces, from, to string) string {
	return issueRecordsSQL(logs, traces, from, to, false)
}

// issueRecordsSQL is ServerIssueRecordsSQL; with envID the rows also carry the
// tables' EnvId column (Scope.EnvIDColumn).
func issueRecordsSQL(logs, traces, from, to string, envID bool) string {
	cols, spanCols := issueRecordColumns, ""
	if envID {
		cols += ", EnvId"
		spanCols = ", EnvId"
	}
	slack := "toIntervalSecond(" + strconv.Itoa(int(issueLookupSlack/time.Second)) + ")"
	wideFrom, wideTo := "("+from+" - "+slack+")", "("+to+" + "+slack+")"
	lookup := "Timestamp >= " + wideFrom + " AND Timestamp < " + wideTo
	return "SELECT " + cols + " FROM " + logs + " WHERE Timestamp >= " + from + " AND Timestamp < " + to + "\n" +
		"UNION ALL\n" +
		"SELECT ev.1 AS Timestamp, TraceId, SpanId, ServiceName, SpanName AS ScopeName,\n" +
		"       ev.3['" + LogKeyExceptionMessage + "'] AS Body, toUInt8(17) AS SeverityNumber, 'ERROR' AS SeverityText,\n" +
		"       " + spanExceptionAttrsSQL + " AS LogAttributes, ResourceAttributes" + spanCols + "\n" +
		"FROM (\n" +
		"  SELECT TraceId, SpanId, ServiceName, SpanName, SpanAttributes, ResourceAttributes" + spanCols + ",\n" +
		"         arrayFilter(e -> e.2 = '" + SpanEventException + "' AND (e.3['" + LogKeyExceptionType + "'] != '' OR e.3['" + LogKeyExceptionMessage + "'] != ''),\n" +
		"                     arrayZip(`Events.Timestamp`, `Events.Name`, `Events.Attributes`)) AS exceptions\n" +
		"  FROM " + traces + "\n" +
		"  WHERE Timestamp >= " + wideFrom + " AND Timestamp < " + to + "\n" +
		"    AND " + sqlSpanFailedWithException + " AND ResourceAttributes['rum.sessionId'] = ''\n" +
		// 2: the service's work in the trace failed.
		"    AND (TraceId, ServiceName) IN (SELECT TraceId, ServiceName FROM " + traces + " WHERE " + lookup + " AND " + sqlSpanFailed + " AND " + sqlSpanEntry + ")\n" +
		// 3: walk every parent link, not just exception-bearing spans. Keep a
		// path so malformed cyclic telemetry cannot recurse indefinitely.
		"    AND (TraceId, SpanId, ServiceName) NOT IN (\n" +
		"      WITH RECURSIVE exception_ancestors AS (\n" +
		"        SELECT TraceId, ParentSpanId AS SpanId, ServiceName, [seed.SpanId] AS path FROM " + traces + " AS seed WHERE " + lookup + " AND " + sqlSpanFailedWithException + " AND ParentSpanId != ''\n" +
		"        UNION ALL\n" +
		"        SELECT p.TraceId, p.ParentSpanId AS SpanId, p.ServiceName, arrayPushBack(a.path, p.SpanId) AS path\n" +
		"        FROM (SELECT TraceId, SpanId, ParentSpanId, ServiceName FROM " + traces + " WHERE " + lookup + ") AS p\n" +
		"        INNER JOIN exception_ancestors AS a ON (p.TraceId, p.SpanId, p.ServiceName) = (a.TraceId, a.SpanId, a.ServiceName)\n" +
		"        WHERE p.ParentSpanId != '' AND NOT has(a.path, p.SpanId)\n" +
		"      ) SELECT TraceId, SpanId, ServiceName FROM exception_ancestors)\n" +
		// 4: the log record wins.
		"    AND (TraceId, ServiceName) NOT IN (SELECT TraceId, ServiceName FROM " + logs + " WHERE " + lookup + " AND TraceId != '' AND (" + IssueRecordsCoverSQL + "))\n" +
		// 5: no release probe's.
		"    AND TraceId NOT IN (SELECT TraceId FROM " + traces + " WHERE " + lookup + " AND SpanAttributes['" + release.ProbeAttr + "'] = 'true')\n" +
		") ARRAY JOIN exceptions AS ev\n" +
		"WHERE ev.1 >= " + from + " AND ev.1 < " + to
}

// spanExceptionAttrsSQL is SpanExceptionRecord's Attributes over the span
// columns and its exception event ev (a (Timestamp, Name, Attributes) tuple),
// typed as otel_logs' LogAttributes.
var spanExceptionAttrsSQL = func() string {
	sa := func(k string) string { return "SpanAttributes['" + k + "']" }
	either := func(a, b string) string { return "if(" + sa(a) + " != '', " + sa(a) + ", " + sa(b) + ")" }
	ev := func(k string) string { return "ev.3['" + k + "']" }
	pairs := "'" + LogKeyCodeFunction + "', " + either(LogKeyCodeFunction, "code.function") +
		", '" + LogKeyCodeFile + "', " + either(LogKeyCodeFile, "code.filepath") +
		", '" + LogKeyProcedure + "', if(" + sa("rpc.service") + " != '' AND " + sa("rpc.method") + " != '', concat('/', " + sa("rpc.service") + ", '/', " + sa("rpc.method") + "), " + sa("http.route") + ")" +
		", '" + LogKeyExceptionType + "', " + ev(LogKeyExceptionType) +
		", '" + LogKeyExceptionMessage + "', " + ev(LogKeyExceptionMessage) +
		", '" + LogKeyExceptionStacktrace + "', " + ev(LogKeyExceptionStacktrace) +
		", '" + LogKeyIssueInput + "', '" + IssueInputSpanException + "'"
	for _, k := range spanCopied() {
		pairs += ", '" + k + "', " + sa(k)
	}
	return "CAST(mapFilter((k, v) -> v != '', map(" + pairs + ")), 'Map(LowCardinality(String), String)')"
}()
