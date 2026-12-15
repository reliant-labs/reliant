---
name: observability/instrument/jvm
description: Instrument a JVM service (Java, Kotlin, Scala; Spring Boot, Quarkus, Micronaut, Ktor) for `forge obs` with the OpenTelemetry Java agent — -javaagent:opentelemetry-javaagent.jar and the obs init variables, Logback/Log4j records exported over OTLP by default with exception.* from the logged Throwable, code.function.name via the appender's capture-code-attributes setting, SLF4J key-values for error.group and product events, service.version, and verification.
emit: both
applies: any
---

# Java, Kotlin and the JVM

The contract and the tiers are in `observability/instrument`. The Java agent
covers tiers 0 and 1 with no code. Estimate: 10-20 minutes per service.

`forge obs init --lang java --write` writes `otel-java.sh`, a launcher that
does everything below: run `./otel-java.sh -jar app.jar` with the agent jar
beside it (or `OTEL_JAVAAGENT`), and the variables `forge obs init <env>`
printed.

## Tier 0 and 1: the agent

Download `opentelemetry-javaagent.jar` from the
`open-telemetry/opentelemetry-java-instrumentation` GitHub releases, pinned to
one version and checked into the image build (never `latest` at runtime), then:

```bash
java -javaagent:/otel/opentelemetry-javaagent.jar -jar app.jar   # or JAVA_TOOL_OPTIONS="-javaagent:/otel/opentelemetry-javaagent.jar"
```

```bash
OTEL_EXPORTER_OTLP_ENDPOINT=...   OTEL_EXPORTER_OTLP_HEADERS=...   # from forge obs init: the header is a secret
OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf
OTEL_SERVICE_NAME=orders
OTEL_RESOURCE_ATTRIBUTES=deployment.environment.name=prod,service.namespace=shop,service.version=$GIT_SHA
OTEL_INSTRUMENTATION_LOGBACK_APPENDER_EXPERIMENTAL_CAPTURE_CODE_ATTRIBUTES=true   # Logback: code attributes
OTEL_SEMCONV_STABILITY_OPT_IN=code                                               # ...named code.function.name
OTEL_INSTRUMENTATION_LOGBACK_APPENDER_EXPERIMENTAL_CAPTURE_KEY_VALUE_PAIR_ATTRIBUTES=true   # SLF4J key-values
```

What it gives, with no code change:

- one SERVER span per request, named by the route template (Spring MVC,
  WebFlux, JAX-RS, Servlet, Ktor and others); check names with
  `forge obs traces <env> --service orders`;
- HTTP server and client metrics, JVM metrics;
- **logs over OTLP** (the agent's logs exporter is `otlp` by default): every
  Logback, Log4j 2 or `java.util.logging` record, in the active trace. A record
  logged with a `Throwable` carries `exception.type` (the class),
  `exception.message` and `exception.stacktrace`.

`code.function.name` is the first key of forge's issue grouping; the
capture-code-attributes setting above stamps it as `<class>.<method>` of the
logging call site (it costs a stack walk per record, which is why it is off by
default). Without `OTEL_SEMCONV_STABILITY_OPT_IN=code` the agent (2.34.0,
checked) writes the older `code.namespace` + `code.function` pair instead,
which forge does not read. The Log4j appender has the same setting under
`OTEL_INSTRUMENTATION_LOG4J_APPENDER_EXPERIMENTAL_CAPTURE_CODE_ATTRIBUTES`.
Without it, the logger name (the instrumentation scope) stands in.

Only one log path: once logs go over OTLP, stop any agent that also ships
the same lines from stdout or files (or set `OTEL_LOGS_EXPORTER=none` and keep
yours, losing tier 1 in forge).

## Tier 1: log errors so they group

```java
try {
  payments.charge(order);
} catch (PaymentException e) {
  log.error("charge failed for order {}", order.id(), e);   // the Throwable last: exception.* from it
  throw e;
}
```

The body is the formatted message, which forge normalises (numbers, UUIDs,
quoted strings masked) before grouping. To pin a group, SLF4J 2's key-value
API becomes a log attribute once the key-value setting above is on (the agent
leaves it off by default):

```java
log.atError().setCause(e).addKeyValue("error.group", "billing.ledger_drift").log("ledger drift");
```

Spring Boot logs an unhandled controller exception through its own logger with
the `Throwable`, so it arrives as an issue unchanged.

## Tier 2: release health

`service.version` from CI in `OTEL_RESOURCE_ATTRIBUTES`. Then `forge obs check <env> --wait`; `forge release record`
after the deploy makes the marker exact (`deploy/record`).

## Tier 3: product events

```java
log.atInfo()
   .addKeyValue("event.name", "product.order_placed")
   .addKeyValue("product.items", order.items().size())
   .addKeyValue("user.id", userId)
   .log("order placed");
```

Use the key `event.name`, which forge's events table reads, not
`otel.event.name` (the agent turns that one into the record's event name and
drops it from the attributes).

## Verify

`observability/instrument`, "Verify". Specifically: a deliberate exception in
one endpoint appears once in `forge obs issues <env> --service orders`, and
`forge obs logs <env> 'service:orders' --severity error --json` shows
`code.function.name` and `exception.type` among its attributes.
