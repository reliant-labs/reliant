---
name: observability/instrument/go
description: Instrument a Go service forge did not generate for `forge obs` — forge/pkg/observe as a plain library (observe.Setup reading the obs init variables, OTLPLogs, observe.NewLogHandler for slog with code.function.name and exception.* on every ERROR record, observe.ErrorGroup, observe.Track product events), otelhttp per-route SERVER spans, svcerr stacks for Connect services, the plain-OpenTelemetry alternative (otelslog bridge), service.version, and verification.
emit: both
applies: any
---

# Go, outside a forge project

A Go service forge did not generate can use forge's own observability library
as an ordinary dependency: `forge/pkg/observe` writes exactly the records
forge's issue grouping reads, because forge's generated servers use it. The
contract and the tiers are in `observability/instrument`; the library in an
existing module is `adopt/libraries`. Estimate: 15-30 minutes.

```bash
go get github.com/reliant-labs/forge@latest   # raises the go directive to forge's: say so before adding it
forge project libraries observe               # every exported signature
```

## Tier 0 and 1: `observe.Setup` and the slog handler

```go
cfg := observe.Config{
	ServiceName:    "orders",  // OTEL_SERVICE_NAME wins
	ServiceVersion: version,   // -ldflags "-X main.version=$GIT_SHA"
	OTLPLogs:       true,      // tier 1: logs over OTLP (like OTEL_LOGS_EXPORTER=otlp)
}
shutdown, metricsHandler, err := observe.Setup(ctx, cfg)
if err != nil {
	return err
}
defer shutdown(context.Background())

logger := slog.New(observe.NewLogHandler(slog.NewJSONHandler(os.Stdout, nil), cfg))
slog.SetDefault(logger)
mux.Handle("GET /metrics", metricsHandler)
```

`Setup` reads the `forge obs init` variables (`OTEL_EXPORTER_OTLP_ENDPOINT`,
`_HEADERS`, `_PROTOCOL`, `OTEL_RESOURCE_ATTRIBUTES`), installs the W3C
propagator and exports traces and metrics. `NewLogHandler` adds `trace_id` and
`span_id`, and on every record at ERROR or above `code.function.name`,
`code.file.path` and, for a record carrying an error, `exception.type` and
`exception.message`: the issue group key. Both remove known credential formats
from error text and cut it to 1 KiB, a backstop rather than a guarantee
(`observability/destination/span-contents`). With `OTLPLogs` it also ships the
records over OTLP; stdout is still written, so do not collect stdout into the
same env as well.

**SERVER spans.** Name each one by its route:

```go
handle := func(pattern string, h http.Handler) {
	mux.Handle(pattern, otelhttp.NewHandler(h, pattern))   // span name = "GET /orders/{id}"
}
handle("GET /orders/{id}", http.HandlerFunc(getOrder))
```

(`go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp`.) Wrapping
the whole mux in one `otelhttp.NewHandler` names every span the same, and
forge keys endpoints on the name. A Connect service gets recovery, request id,
logging, tracing and metrics from `observe.DefaultMiddlewares`, and errors
returned through `svcerr.Wrap` carry a stack whose innermost application frame
becomes `code.function.name` (`adopt/monitoring`, `observability/error-stacks`).

## Tier 1: errors that group

```go
logger.ErrorContext(ctx, "charge failed", "err", err, "order_id", order.ID)  // template message; ids as attributes
logger.ErrorContext(ctx, "ledger drift", observe.ErrorGroup(ctx, "billing.ledger_drift"))  // pin the group
```

## Tier 2: release health

`ServiceVersion` (or `service.version` in `OTEL_RESOURCE_ATTRIBUTES`) is what
the deploy ships, stamped at build time. Then `forge obs check <env> --wait`;
`forge release record` after the deploy makes the marker exact
(`deploy/record`).

## Tier 3: product events

```go
observe.Track(ctx, "order_placed", slog.Int("items", len(order.Items)))   // event.name product.order_placed
```

`observability/product-events` has the attribute rules and who the actor is.

## Without forge's library

Plain OpenTelemetry works too: the SDK with `otlptracehttp`, `otlpmetrichttp`
and `otlploghttp` exporters, and slog bridged with
`go.opentelemetry.io/contrib/bridges/otelslog`. Pass `otelslog.WithSource(true)`
so each record carries `code.function.name`. The bridge does not derive
`exception.type` from an error attribute: add it (the error's type name,
`fmt.Sprintf("%T", err)`) on ERROR records yourself, or an `error.group`
attribute, or every failure logged from one function with one message is one
issue.

## Verify

`observability/instrument`, "Verify". Specifically: `forge obs logs <env>
'service:orders' --severity error --json` shows `code.function.name` on a
deliberate failure, and it appears once in `forge obs issues <env> --service
orders`.
