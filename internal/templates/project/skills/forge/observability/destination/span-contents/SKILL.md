---
name: observability/destination/span-contents
description: What a database span records — the statement with every literal replaced by ? (never bind values), and for a failed statement only its SQLSTATE (error.type, db.response.status_code) and condition ("UniqueViolation (SQLSTATE 23505)"), or a fixed kind for errors that are not from Postgres; never the error's text or the identifiers it names. The one-time re-key of issues that come only from a failed database span, and what every other span and log line does to error text (known credential formats removed, cut to 1 KiB), with what that misses.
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

**Every other span and log line keeps the error's text**, with known credential formats removed.

# Error text on spans and logs

A span failed with an error (`observe.RecordSpanError`, `span.RecordError` in your code, otelconnect, Temporal, the ORM's `orm.*` spans) and a log line that carries one hold `err.Error()`. Before it leaves the process, two things happen to it, in this order:

1. **Known credential formats become `[redacted]`** (`pkg/redact`, `redact.ErrorText`): URL userinfo and driver DSNs, `password=`-style pairs, bearer and basic credentials, cookies, JWTs, PEM private keys, presigned-URL signatures, the key prefixes of common providers, and unbroken runs of 40+ characters.
2. **It is cut to 1 KiB** (`observe.MaxExceptionMessage`), ending in `…`.

| Text | Redacted | Cut |
|---|---|---|
| span status description, `exception.message`, `error.message` and other attributes named for an error | yes | 1 KiB |
| a log line's error (any key), and strings under `error`, `err`, `cause`, `panic`, `*_error` | yes | 1 KiB |
| the message and error copied onto a span as `log.warn` / `log.error` | yes | 512 bytes |
| the log message; `exception.stacktrace`, `stack` | yes | 64 KiB |

It is done where telemetry leaves (`Setup`'s and the span relay's exporters, `NewLogHandler`, `NewTraceHandler`), so whoever wrote the text is covered. For a provider you build yourself, wrap its exporter in `observe.NewRedactSpanExporter` or `observe.NewRedactLogExporter`. The error your code gets back, `errors.Is`/`errors.As` and svcerr classes are unchanged.

**This is a backstop, not a guarantee. Do not put a credential in an error.** It misses:

- a credential in a format it does not know: a password in prose (`tried hunter2`), a short or custom token with no key name beside it;
- one that reads like an ordinary word: letters alone after `token: ` or `secret: `, a one-word password followed by more text (`password: letmein was refused`), a long run of letters alone;
- the rest of a quoted password after its first space (`password="two words"`);
- one that is encoded (base64 shorter than 40 characters, percent-encoded) or split across fields;
- a span's name and links, and every attribute that is not error text: a request field, a URL or a statement your code logs under its own key; and personal data anywhere;
- spans an edge relays through `TraceForwarder` from a forge that did not do this yet: they are forwarded as they came;
- lines that do not go through these handlers: another `slog` handler, `fmt.Println`, an unrecovered panic, a CLI's `cmdkit.Logger`.

**What it costs when debugging.** An opaque run of 40+ letters and digits (a digest without its `sha256:`) is taken for a key; commit ids, UUIDs, trace ids, `sha256:` digests, paths and long identifiers are kept. In an error over 1 KiB the end is gone: later errors of an `errors.Join`, or a `(SQLSTATE …)` after a very long message, which an incident's cause is read from. A log message is not cut, so an error formatted into it (`"failed: " + err.Error()`) is there up to 64 KiB. Log such detail in fields of its own.

**Issues that re-key once.** Grouping reads the recorded text only when the error has no type of its own (`errors.New`, `fmt.Errorf`), and for the log message. Text that held a credential, or an opaque run of 40+ characters, outside a URL now reads `[redacted]`, so that issue gets a new signature once, and errors that differed only by it become one issue. The cut changes a signature only in rare cases, because a signature reads at most the first 200 bytes of the normalized text: a quoted string or URL that runs past 1 KiB, or a SQLSTATE past it in an error logged as a string.
