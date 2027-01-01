---
name: observability/destination/span-contents
description: What a database span records — the statement with every literal replaced by ? (never bind values), and for a failed statement only its SQLSTATE (error.type, db.response.status_code) and condition ("UniqueViolation (SQLSTATE 23505)"), or a fixed kind for errors that are not from Postgres; never the error's text or the identifiers it names. The one-time re-key of issues that come only from a failed database span, and which spans and logs still hold an error's full text.
---

# What a database span records

Telemetry leaves the process. This is what the driver tracer (`pkg/observe/dbtrace`: `dbtrace.Open`, `dbtrace.OpenDB`, `serverkit.OpenDB`, and `dbtrace.NewPgxTracer()` for a native pgx pool) puts on a span, and what it leaves off.

**The statement.** `db.query.text` (and `db.statement`) is the statement with every literal replaced by `?`; bind arguments are never read. The span name, `db.operation.name` and `db.collection.name` come from that text: the operation and the table it targets. Identifiers in the text (table and column names) are kept, so a table named per tenant is recorded as named. The ORM's own spans record the statement with `?` placeholders; a literal you write into SQL text by hand reaches an ORM span on a pool that is not driver-traced.

**A failed statement.** A Postgres error's message, DETAIL, HINT and WHERE can quote the values the statement carried (`invalid input syntax for type uuid: "…"`, `Key (email)=(…) already exists`), and the schema, table, column, data type and constraint it names can be chosen per tenant. None of them, nor the internal query, is recorded. The span records:

| What | Where |
|---|---|
| the SQLSTATE | `error.type` and `db.response.status_code` (`23505`) |
| the condition | the status description and the exception event's `exception.message`: `UniqueViolation (SQLSTATE 23505)`; `PostgresError (SQLSTATE …)` for a code with no condition name; `PostgresError`, with `error.type` `_OTHER`, for a code that is not five characters of `[0-9A-Z]` |
| the error's Go type | the exception event's `exception.type` (`*pgconn.PgError`) |

An error that is not from Postgres is a fixed kind in `error.type`, the status and `exception.message`: `connection_unavailable` (the dial failed), `context_canceled`, `context_deadline_exceeded`, `connection_lost` (the connection broke or was closed), `timeout`, or `_OTHER`. A driver's own error can quote an argument it could not encode, so `_OTHER` carries no text either. The error your code gets back is unchanged.

A driver or hook that reaches the statement's span through its context (`trace.SpanFromContext`) gets the same safe span: its `RecordError` records the same description and drops the event options it is passed. That span is a wrapper, not an SDK `ReadWriteSpan`, so a type assertion to an SDK span type fails on it.

Find failed statements by kind: `forge obs traces <env> --errors --filter error.type=23505`. The issue a failed statement becomes is titled by its condition, and its cause is still the SQLSTATE.

**Issues that re-key once.** An issue that comes only from a failed database span's exception event (no log record reports the failure in that trace) is grouped by that event's message. The message is now the condition, not the error's text, so each such issue gets a new signature once, on the release that brings this tracer. The old issue stops receiving events and a new one opens, so a new-issue alert or `forge obs check` can report it as new for that release. Stored history is not migrated. A failure that also has a log record (most RPC failures: the RPC log interceptor logs them) groups as before.

**What still holds an error's full text.** Only the driver tracer's spans are described this way. A span your own code fails with the error (`observe.RecordSpanError`, an instrumented component's span, the RPC interceptors' server span, the ORM's `orm.*` spans) records `err.Error()`, and a log line that carries the error (the RPC and component log middleware log every failure with it) holds its text and `exception.message`.
