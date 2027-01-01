---
name: observability/instrument/dotnet
description: Instrument a .NET service (ASP.NET Core, a worker) for `forge obs` — OpenTelemetry.Extensions.Hosting + OpenTelemetry.Exporter.OpenTelemetryProtocol + the AspNetCore/Http instrumentations, AddOpenTelemetry().WithTracing/WithMetrics/WithLogging().UseOtlpExporter() reading the obs init variables, ILogger records exported with the message template as the body and exception.* from the logged exception, error.group through log scopes or state, service.version, product events, the zero-code OpenTelemetry.AutoInstrumentation alternative, and verification.
emit: both
applies: any
---

# .NET

The contract and the tiers are in `observability/instrument`. Estimate: 15-30
minutes per service.

## Tier 0 and 1: the SDK in the host

```bash
dotnet add package OpenTelemetry.Extensions.Hosting
dotnet add package OpenTelemetry.Exporter.OpenTelemetryProtocol
dotnet add package OpenTelemetry.Instrumentation.AspNetCore
dotnet add package OpenTelemetry.Instrumentation.Http
```

```csharp
// Program.cs
builder.Services.AddOpenTelemetry()
    .WithTracing(t => t.AddAspNetCoreInstrumentation().AddHttpClientInstrumentation())
    .WithMetrics(m => m.AddAspNetCoreInstrumentation().AddHttpClientInstrumentation())
    .WithLogging()          // ILogger records → OTLP logs (tier 1)
    .UseOtlpExporter();     // one OTLP exporter for all three, configured from OTEL_EXPORTER_OTLP_*
```

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=orders
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
```

The ASP.NET Core instrumentation creates one SERVER span per request named by
the route template (`GET orders/{id}`); check names with
`forge obs traces <env> --service orders`.

**No code change possible?** The zero-code `OpenTelemetry.AutoInstrumentation`
distribution (its install script sets the CLR profiler variables) reads the
same `OTEL_*` variables and covers traces, metrics and `ILogger` logs. It is a
runtime install, not a package reference: follow its own README for the
version you pin.

## Tier 1: issues from `ILogger`

Every `ILogger` record goes over OTLP with the **message template** as the body
(`"Charge failed for order {OrderId}"`, unformatted; leave
`IncludeFormattedMessage` off for that) and the logger's category as its
scope, which forge uses when there is no `code.function.name`. A record logged
with an exception carries `exception.type` (the exception's type name),
`exception.message` and `exception.stacktrace`:

```csharp
catch (PaymentException ex)
{
    _logger.LogError(ex, "Charge failed for order {OrderId}", order.Id);
    throw;
}
```

So templated messages plus the exception argument already group well. To pin
a group, add `error.group` as a log attribute; a structured-logging template
parameter is exported as an attribute of that name:

```csharp
_logger.LogError(ex, "Ledger drift {error.group}", "billing.ledger_drift");
```

ASP.NET Core logs an unhandled request exception through
`Microsoft.AspNetCore.Diagnostics` (with `UseExceptionHandler`) or the server's
own logger, with the exception attached: it arrives as an issue unchanged.

Only one log path: with `WithLogging()` exporting, do not also ship the
console output into the same env.

## Tier 2: release health

`service.version` from CI in `OTEL_RESOURCE_ATTRIBUTES`, or in code with
`.ConfigureResource(r => r.AddService("orders", serviceVersion: version))` on
the builder. Then `forge obs check <env> --wait`; `forge release record` after
the deploy makes the marker exact (`deploy/record`).

## Tier 3: product events

```csharp
_logger.LogInformation("Order placed {event.name} {product.items} {user.id}",
    "product.order_placed", order.Items.Count, userId);
```

Each template parameter becomes an attribute of its name; `event.name` must be
`product.<name>` for forge's events table to pick the record up.

## Verify

`observability/instrument`, "Verify". Specifically: `forge obs logs <env>
'service:orders' --severity error --json` shows the template as the body and
`exception.type` among the attributes, and `forge obs issues <env> --service
orders` lists a deliberate failure once.
