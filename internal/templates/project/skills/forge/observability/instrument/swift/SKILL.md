---
name: observability/instrument/swift
description: Instrument an iOS or macOS app (Swift) for `forge obs` — opentelemetry-swift-core + opentelemetry-swift (2.6.0: OpenTelemetryApi, OpenTelemetrySdk, OpenTelemetryProtocolExporterHTTP, ResourceExtension, URLSessionInstrumentation, MetricKitInstrumentation) exporting to a relay that holds the ingest token, service.version = CFBundleShortVersionString+CFBundleVersion, caught errors as ERROR log records with exception.* and error.group, MetricKit crash diagnostics made issues by the relay, MetricKit exit counts per app version as aggregate figures with `forge obs query`, product events, and what forge cannot do for an app today (no symbolication, no crash-free-sessions metric, obs check windows shorter than a rollout).
emit: both
applies: any
---

# Swift: iOS and macOS apps

The contract and the tiers are in `observability/instrument`. An app is a
client: **the ingest token never goes in the binary**. Export to a relay you run
(`observability/instrument`, "Clients: the token never ships in an app"),
which also turns crash reports into issues. Estimate: 1-2 hours, half of it the
relay.

`forge obs init --lang swift --write` writes `Telemetry.swift`: the tier 0 and
tier 1 code below (`Telemetry.start()`, `AppLog.error`), reading the relay URL
and env name from Info.plist.

## Packages

Swift Package Manager, at an exact version (2.6.0 was current when this was
written; read the releases page and pin what you test):

| Package URL | Products |
|---|---|
| `https://github.com/open-telemetry/opentelemetry-swift-core` | `OpenTelemetryApi`, `OpenTelemetrySdk` |
| `https://github.com/open-telemetry/opentelemetry-swift` | `OpenTelemetryProtocolExporterHTTP` (module `OpenTelemetryProtocolExporterHttp`), `ResourceExtension`, `URLSessionInstrumentation`, `MetricKitInstrumentation` |

## Tier 0: traces and the resource

```swift
import OpenTelemetryApi
import OpenTelemetrySdk
import OpenTelemetryProtocolExporterHttp
import ResourceExtension

enum Telemetry {
  static let relay = URL(string: "https://otel-relay.example.com")!   // your relay, never the ingest edge

  static func start(environment: String) {
    let info = Bundle.main.infoDictionary ?? [:]
    let version = "\(info["CFBundleShortVersionString"] ?? "0")+\(info["CFBundleVersion"] ?? "0")"
    let resource = DefaultResources().get().merging(other: Resource(attributes: [
      "service.name": .string("ios"),
      "service.version": .string(version),                 // 1.4.0+412: one release per build
      "deployment.environment.name": .string(environment),
      "service.namespace": .string("shop"),
    ]))
    OpenTelemetry.registerTracerProvider(tracerProvider: TracerProviderBuilder()
      .with(resource: resource)
      .add(spanProcessor: BatchSpanProcessor(spanExporter:
        OtlpHttpTraceExporter(endpoint: relay.appendingPathComponent("v1/traces"))))
      .build())
    OpenTelemetry.registerLoggerProvider(loggerProvider: LoggerProviderBuilder()
      .with(resource: resource)
      .with(processors: [BatchLogRecordProcessor(logRecordExporter:
        OtlpHttpLogExporter(endpoint: relay.appendingPathComponent("v1/logs")))])
      .build())
  }
}
```

Call `Telemetry.start` first in `application(_:didFinishLaunchingWithOptions:)`
(or the `App` initializer). `URLSessionInstrumentation` adds CLIENT spans for
network calls and propagates `traceparent`, so a request your backend serves
joins the app's trace. An app sends no SERVER spans, so its own requests are
never "endpoints" in forge; your backend's spans are.

## Tier 1: issues from caught errors

```swift
enum AppLog {
  static let logger = OpenTelemetry.instance.loggerProvider.get(instrumentationScopeName: "app")

  static func error(_ message: String, _ error: Error, group: String? = nil) {
    var attributes: [String: AttributeValue] = [
      "exception.type": .string(String(reflecting: type(of: error))),
      "exception.message": .string(String(describing: error)),
    ]
    if let group { attributes["error.group"] = .string(group) }
    logger.logRecordBuilder()
      .setSeverity(.error)
      .setBody(.string(message))          // a template: ids go in attributes
      .setAttributes(attributes)
      .emit()
  }
}

AppLog.error("sync failed", error, group: "sync.workouts")
```

The group key is the scope (`app`) plus the message plus `exception.type`, so
pass `group` for anything that should be one issue whatever its message.

## Crashes: MetricKit

```swift
import MetricKit
import MetricKitInstrumentation

final class AppDelegate: NSObject, UIApplicationDelegate {
  private let metricKit = MetricKitInstrumentation()   // MXMetricManager holds it weakly: keep this reference

  func application(_ application: UIApplication,
                   didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool {
    Telemetry.start(environment: "prod")
    MXMetricManager.shared.add(metricKit)
    return true
  }
}
```

iOS delivers MetricKit payloads about once a day, for the previous day, on a
later launch. The instrumentation turns each **diagnostic** (crash, hang, CPU
or disk-write exception) into a log record carrying `exception.type`,
`exception.message` and the call-stack tree as `exception.stacktrace`, and
each daily **metric payload** into one span named `MXMetricPayload` whose
attributes are pre-aggregated counts (`metrickit.app_exit.foreground.abnormal_exit_count`,
`…bad_access_exit_count`, `metrickit.latest_application_version`, …).

The diagnostic records carry **no severity**, so forge would not make issues of
them; the relay's `transform/crashes` sets FATAL on them. Their stacks are
unsymbolicated addresses, so a crash groups by exception type and message,
not by your function names.

**Aggregate counts per version**, no user or device identity involved:

```bash
forge obs query prod --service ios --since 168h --sql "
SELECT SpanAttributes['metrickit.latest_application_version'] AS app_version,
       sum(toFloat64OrZero(SpanAttributes['metrickit.app_exit.foreground.abnormal_exit_count'])) AS abnormal_exits,
       sum(toFloat64OrZero(SpanAttributes['metrickit.app_exit.foreground.normal_app_exit_count'])) AS normal_exits
FROM otel_traces
WHERE Timestamp >= {from:DateTime64(9)} AND Timestamp < {to:DateTime64(9)}
  AND SpanName = 'MXMetricPayload'
  AND (empty({services:Array(String)}) OR has({services:Array(String)}, ServiceName))
GROUP BY app_version ORDER BY app_version"
```

Use `metrickit.latest_application_version` here, not `service.version`: a
payload describes yesterday, and may arrive after an update.

## Tier 2: release health

`service.version` is `<CFBundleShortVersionString>+<CFBundleVersion>`. Record
each build your CI uploads: `forge release record --env prod --version
1.4.0+412` (no `--image`; `deploy/record`). Then `forge obs issues prod
--service ios --since-release 1.4.0+412` lists what that build introduced.
`forge obs check` judges a window of hours around a promotion and requests from
SERVER spans; an app has none, and a store rollout takes days, so for an app
it is INCONCLUSIVE (`no_request_telemetry`) unless a new issue fails it. Read
it as "no new crash issue yet", not as a pass.

## Tier 3: product events

```swift
AppLog.logger.logRecordBuilder()
  .setSeverity(.info)
  .setBody(.string("workout logged"))
  .setAttributes(["event.name": .string("product.workout_logged"), "product.kind": .string("strength")])
  .emit()
```

For health or other sensitive data, send counts and categories only: no
`user.id`, nothing typed by the user.

## What forge does not do for an app today

No dSYM upload or symbolication, no crash-free-sessions or crash-free-users
metric, no app-store build tracking beyond what `release record` stores, and
no publishable ingest key for native apps (hence the relay). Say so when
quoting; do not promise a Crashlytics replacement.
