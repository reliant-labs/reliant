---
name: observability/instrument/swift
description: Instrument an iOS or macOS app (Swift) for `forge obs` — opentelemetry-swift-core + opentelemetry-swift (2.6.0: OpenTelemetryApi, OpenTelemetrySdk, OpenTelemetryProtocolExporterHTTP, ResourceExtension, URLSessionInstrumentation, MetricKitInstrumentation, Sessions) exporting to the publishable app key `forge obs client-key` prints for a forge.ClientApp on Reliant Cloud (a relay elsewhere), service.version = CFBundleShortVersionString+CFBundleVersion and app.build = CFBundleVersion, session.id on every record, caught errors as ERROR log records with exception.* and error.group, MetricKit crash diagnostics as issues, crash-free sessions, users and MetricKit exits per build (`forge obs builds --client`), a verdict per build (`forge obs check --client`), product events, and what forge cannot do for an app (no symbolication).
emit: both
applies: any
---

# Swift: iOS and macOS apps

The contract and the tiers are in `observability/instrument`. An app is a
client: **the ingest token never goes in the binary**. On Reliant Cloud,
declare the app as a `forge.ClientApp` and build the endpoint of its
publishable key into it:

```bash
forge obs client-key prod corewake-ios       # forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}
```

Elsewhere (your own OTLP backend, a control plane without app keys), export
to a relay you run (`observability/instrument`, "Clients: the token never
ships in an app"). Estimate: about an hour with an app key, half a day more
with a relay.

`forge obs init --lang swift --write` writes `Telemetry.swift`: the tier 0 and
tier 1 code below (`Telemetry.start()`, `AppLog.error`), reading the endpoint
(`OTEL_EXPORTER_OTLP_ENDPOINT`: the client-key endpoint, or your relay) and the
env name from Info.plist. Add the session processors below to it.

## Packages

Swift Package Manager, at an exact version (2.6.0 was current when this was
written; read the releases page and pin what you test). 2.6.0 needs **Xcode
16.3 or later (Swift 6.1)**: both manifests declare swift-tools 6.0, and
opentelemetry-swift pulls grpc-swift 1.27.6, whose manifest declares 6.1, so
an older Xcode fails to resolve the packages ("incompatible tools version").

| Package URL | Products |
|---|---|
| `https://github.com/open-telemetry/opentelemetry-swift-core` | `OpenTelemetryApi`, `OpenTelemetrySdk` |
| `https://github.com/open-telemetry/opentelemetry-swift` | `OpenTelemetryProtocolExporterHTTP` (module `OpenTelemetryProtocolExporterHttp`), `ResourceExtension`, `URLSessionInstrumentation`, `MetricKitInstrumentation`, `Sessions` |

## Tier 0: traces and the resource

```swift
import OpenTelemetryApi
import OpenTelemetrySdk
import OpenTelemetryProtocolExporterHttp
import ResourceExtension

import Sessions

enum Telemetry {
  // `forge obs client-key prod corewake-ios` prints it (publishable: no
  // authorization header); elsewhere your relay. Never the ingest token.
  static let endpoint = URL(string: "https://ingest.reliantlabs.dev/k/rbk_...")!

  static func start(environment: String) {
    let info = Bundle.main.infoDictionary ?? [:]
    let build = "\(info["CFBundleVersion"] ?? "0")"
    let version = "\(info["CFBundleShortVersionString"] ?? "0")+\(build)"
    let resource = DefaultResources().get().merging(other: Resource(attributes: [
      "service.name": .string("corewake-ios"),             // the forge.ClientApp's name
      "service.version": .string(version),                 // 1.4.0+412: one release per build
      "app.build": .string(build),                         // the build obs builds / obs check --client key on
      "deployment.environment.name": .string(environment),
    ]))
    // session.id on every span and record: what crash-free sessions count.
    let sessions = SessionManager()
    SessionManagerProvider.register(sessionManager: sessions)
    SessionEventInstrumentation.install()
    OpenTelemetry.registerTracerProvider(tracerProvider: TracerProviderBuilder()
      .with(resource: resource)
      .add(spanProcessor: SessionSpanProcessor(sessionManager: sessions))
      .add(spanProcessor: BatchSpanProcessor(spanExporter:
        OtlpHttpTraceExporter(endpoint: endpoint.appendingPathComponent("v1/traces"))))
      .build())
    OpenTelemetry.registerLoggerProvider(loggerProvider: LoggerProviderBuilder()
      .with(resource: resource)
      .with(processors: [SessionLogRecordProcessor(
        nextProcessor: BatchLogRecordProcessor(logRecordExporter:
          OtlpHttpLogExporter(endpoint: endpoint.appendingPathComponent("v1/logs"))),
        sessionManager: sessions)])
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

The diagnostic records carry **no severity**; forge counts a record of
unspecified severity with `exception.type` as a crash and an issue (locally
now, on Reliant Cloud once its control plane adopts it; a relay's
`transform/crashes` makes them FATAL for any other backend). Their stacks are
unsymbolicated addresses, so a crash groups by exception type and message,
not by your function names.

MetricKit's crash diagnostics arrive a day late and carry **no session**, so
they never mark a session crashed. `forge obs builds` and `obs check --client`
therefore read MetricKit's daily exit counts per build as well (the
`MXMetricPayload` span: abnormal, bad-access, illegal-instruction and watchdog
exits are crashes; memory-pressure and resource-limit kills are the
system's), by the payload's own `app_build_version`, not `service.version`: a
payload describes yesterday and may arrive after an update.

**Crashes in their session**: opentelemetry-swift 3.0's `Crash` product
(KSCrash, behind the `CrashReporting` package trait) reports each crash on the
next launch as a `device.crash` event carrying the session it happened in,
which is what makes crash-free sessions exact. Pin it only once you test 3.0;
with 2.6.0 the session rate counts no crash and MetricKit's exits are the
crash-free figure to read.

## Tier 2: release health per build

`service.version` is `<CFBundleShortVersionString>+<CFBundleVersion>`;
`app.build` is `CFBundleVersion`, the build `forge` keys an app's health on.

```bash
forge obs builds prod --client corewake-ios                   # per build: sessions, crash-free sessions and users, crashes, MetricKit exits
forge obs check prod --client corewake-ios --build 412 --json # PASS 0 / FAIL 1 / INCONCLUSIVE 2
```

`obs check --client` judges a build by its adoption over `--window` (default
7d): crash-free sessions and MetricKit's crash-free exits against
`crash_free_sessions_min` (0.99), crash-free users against
`crash_free_users_min` (off by default), and its rate against the previous
build's (`max_drop`, one point), set on the app's
`release_health = forge.ClientAppReleaseHealth {...}`. Fewer than
`min_sessions` (100) is INCONCLUSIVE `low_adoption`, which is **not final**:
a store rollout takes days, so check again, or `--wait --timeout 24h`. Gate a
phased-release step in CI on its exit code.

Record each build your CI uploads, for the release ledger:
`forge release record --env prod --version 1.4.0+412` (no `--image`;
`deploy/record`). Then `forge obs issues prod --platform ios --since-release
1.4.0+412` lists what that build introduced (`--platform ios` is the env's
iOS `forge.ClientApp`s). Plain `forge obs check` (no `--client`) judges a
promotion by SERVER spans; for an app it stays INCONCLUSIVE
(`no_request_telemetry`).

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

## What forge does not do for an app

No dSYM upload or symbolication (a crash counts, and groups by exception type
and message, whatever its stack), no app-store build tracking beyond what
`release record` stores, and no proof that telemetry sent with the app's
publishable key came from your app (it is a public credential: rate limits,
the stamped identity and revocation bound it). Say so when quoting; do not
promise a Crashlytics replacement.
