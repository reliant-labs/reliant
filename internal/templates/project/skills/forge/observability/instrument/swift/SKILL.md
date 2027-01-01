---
name: observability/instrument/swift
description: Instrument an iOS or macOS app (Swift) for `forge obs` — opentelemetry-swift-core + opentelemetry-swift (2.6.0: OpenTelemetryApi, OpenTelemetrySdk, OpenTelemetryProtocolExporterHTTP, ResourceExtension, URLSessionInstrumentation, MetricKitInstrumentation, Sessions) exporting to the publishable app key `forge obs client-key` prints for a forge.ClientApp on Reliant Cloud (a relay elsewhere), service.version = CFBundleShortVersionString+CFBundleVersion and app.build = CFBundleVersion, session.id on every record, caught errors as ERROR log records with exception.* and error.group, MetricKit crash diagnostics as issues, crash-free sessions, users and MetricKit exits per build (`forge obs builds --client`), a verdict per build (`forge obs check --client`, new crash issues included), dSYM upload (`forge obs client-symbols upload`) so crashes group by and show symbolicated frames, product events, and what forge cannot do for an app.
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

## Attestation (optional): proving the batches are your app's

The app key is public: anyone who lifts it from the binary can post as the
app. Declare `attestation` on the `forge.ClientApp` and the platform checks,
once per install, that the sender is your genuine build on a genuine device
(App Attest), then admits the install's batches on a 12-hour session:

```kcl
forge.ClientApp {
    name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"
    attestation = forge.ClientAppAttestation {
        mode = "audit"                                   # then "enforce"
        ios = forge.ClientAppAttestationIOS {team_id = "ABCDE12345"}   # environment = "production" by default
    }
}
```

Run `forge obs client-key` again after declaring it: it sends the declaration
with the key, prints the two attestation routes, and exits 2 on a control plane
that does not verify attestation (no `verifies-client-attestation`). Start with
`audit`: every batch is still admitted and stamped
`forge.client_app.attested` = `true` or `false`, so you can see what `enforce`
would refuse before switching (under `enforce` a batch without a valid session
is answered 401 and dropped).

Add the App Attest capability (the `com.apple.developer.devicecheck.appattest-environment`
entitlement, `production` for App Store and TestFlight builds, matching
`environment`). The first session of an install is an attestation; every later
one an assertion by the same key (cheap, and its counter defeats replays):

```swift
import CryptoKit
import DeviceCheck

actor Attestation {
  static let shared = Attestation()
  // An id for this install, never a device id: generate once, keep it.
  private let installID: String = {
    if let id = UserDefaults.standard.string(forKey: "attest.install") { return id }
    let id = UUID().uuidString
    UserDefaults.standard.set(id, forKey: "attest.install")
    return id
  }()
  private var token: String?
  private var expires = Date.distantPast
  private var renewal: Task<Void, Never>?

  // Start once at launch, not just on foreground. An actor serializes the
  // renewal loop; foreground calls can wake it early after suspension.
  func startRenewal() {
    guard renewal == nil else { return }
    renewal = Task {
      while !Task.isCancelled {
        await refreshExportHeaders()
        do { try await Task.sleep(nanoseconds: 60_000_000_000) }
        catch { return }
      }
    }
  }

  func refreshExportHeaders() async {
    let next = await session()
    Telemetry.attestationHeaders.replace(next, expires: expires)
  }

  /// The session to send as X-Reliant-Attestation, or nil (no App Attest on
  /// this device, e.g. the simulator: audit labels such batches false).
  func session() async -> String? {
    if let token, expires.timeIntervalSinceNow > 600 { return token }
    let service = DCAppAttestService.shared
    guard service.isSupported else { return nil }
    do {
      let challenge: String = try await post("attest/challenge", ["install_id": installID])["challenge"] as? String ?? ""
      let clientDataHash = Data(SHA256.hash(data: Data(challenge.utf8)))
      var body: [String: Any] = ["install_id": installID, "challenge": challenge, "platform": "ios"]
      let savedKey = UserDefaults.standard.string(forKey: "attest.key")
      if let keyID = savedKey {
        body["key_id"] = keyID
        body["assertion"] = try await service.generateAssertion(keyID, clientDataHash: clientDataHash).base64EncodedString()
      } else {
        let keyID = try await service.generateKey()
        body["key_id"] = keyID
        body["attestation"] = try await service.attestKey(keyID, clientDataHash: clientDataHash).base64EncodedString()
      }
      let reply = try await post("attest/session", body)
      if savedKey == nil, let keyID = body["key_id"] as? String { UserDefaults.standard.set(keyID, forKey: "attest.key") }
      token = reply["token"] as? String
      expires = Date().addingTimeInterval(reply["expires_in"] as? TimeInterval ?? 0)
    } catch PostError.refused(let status, let error) where status == 403 && error == "attestation_refused" {
      // The platform does not know this key (a restored device, a new app
      // key): forget it, and attest a fresh one next time.
      UserDefaults.standard.removeObject(forKey: "attest.key")
    } catch {}
    return expires > Date() ? token : nil
  }

  enum PostError: Error { case refused(Int, String) }

  private func post(_ path: String, _ body: [String: Any]) async throws -> [String: Any] {
    var request = URLRequest(url: Telemetry.endpoint.appendingPathComponent(path))
    request.httpMethod = "POST"
    request.setValue("application/json", forHTTPHeaderField: "Content-Type")
    request.httpBody = try JSONSerialization.data(withJSONObject: body)
    let (data, response) = try await URLSession.shared.data(for: request)
    let json = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any] ?? [:]
    let status = (response as? HTTPURLResponse)?.statusCode ?? 0
    guard status == 200 else { throw PostError.refused(status, json["error"] as? String ?? "") }
    return json
  }
}
```

The exporters' headers are fixed when they are built, so wrap each in an
exporter that rebuilds it when the session changes (the same for
`OtlpHttpLogExporter`; check `OtlpConfiguration`'s initializer against the
version you pin):

```swift
// Add `static let attestationHeaders = AttestationHeaders()` to Telemetry.
// Shared by trace, log AND metric exporters; no unsynchronized global token.
final class AttestationHeaders: @unchecked Sendable {
  private let lock = NSLock()
  private var token: String?
  private var expires = Date.distantPast
  func replace(_ token: String?, expires: Date) {
    lock.lock(); defer { lock.unlock() }
    self.token = token; self.expires = expires
  }
  func current() -> String {
    lock.lock(); defer { lock.unlock() }
    return expires > Date() ? (token ?? "") : ""
  }
}

final class AttestedTraceExporter: SpanExporter {
  private let lock = NSLock()
  private let url: URL
  private var token = ""
  private var inner: OtlpHttpTraceExporter
  init(url: URL) { self.url = url; inner = OtlpHttpTraceExporter(endpoint: url) }

  func export(spans: [SpanData], explicitTimeout: TimeInterval?) -> SpanExporterResultCode {
    lock.lock(); defer { lock.unlock() }
    let current = Telemetry.attestationHeaders.current()
    if current != token {
      token = current
      _ = inner.flush(explicitTimeout: explicitTimeout)
      inner.shutdown(explicitTimeout: explicitTimeout)
      inner = OtlpHttpTraceExporter(endpoint: url, config: OtlpConfiguration(headers: current.isEmpty ? nil : [("X-Reliant-Attestation", current)]))
    }
    return inner.export(spans: spans, explicitTimeout: explicitTimeout)
  }
  func flush(explicitTimeout: TimeInterval?) -> SpanExporterResultCode {
    lock.lock(); defer { lock.unlock() }
    return inner.flush(explicitTimeout: explicitTimeout)
  }
  func shutdown(explicitTimeout: TimeInterval?) {
    lock.lock(); defer { lock.unlock() }
    inner.shutdown(explicitTimeout: explicitTimeout)
  }
}
```

and pass `AttestedTraceExporter(url: endpoint.appendingPathComponent("v1/traces"))`
to the `BatchSpanProcessor` above. Apply the same locked delegate replacement
to `OtlpHttpLogExporter` and your metric exporter: all signals read the shared
expiry-checked header store on **each export**, rebuild on token change, and
flush/shut down the old delegate. Preserve any other configured headers. Start
`Task { await Attestation.shared.startRenewal() }` once at launch and call
`Task { await Attestation.shared.refreshExportHeaders() }` on foreground. The
minute loop renews in the last ten minutes of the server's `expires_in`, even
if the app stays active past twelve hours. On failure it retries next minute;
the header store clears expired tokens at export time even after suspension.
Under enforce, buffer/pause exports with a bounded queue until renewal succeeds
rather than knowingly sending unauthenticated batches. Test all three signals
across expiry with a short test TTL without restarting or foregrounding.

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
addresses (binary UUID and offset). Until the build's dSYMs are filed, a crash
groups by exception type and message, so every Swift trap of the app is one
`EXC_BREAKPOINT` issue; once they are, it groups by where it crashed (below).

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

## Symbols: upload each build's dSYMs

File the dSYMs of every build you ship, from the archive CI makes, before the
build reaches users:

```bash
xcodebuild archive -scheme CoreWake -archivePath build/CoreWake.xcarchive ...
forge obs client-symbols upload prod corewake-ios --build "$CURRENT_PROJECT_VERSION" \
  build/CoreWake.xcarchive/dSYMs
```

`--build` is the `app.build` the app reports (`CFBundleVersion`). Every `.dSYM`
in the folder is filed by its UUIDs (the app, its frameworks, its extensions);
Swift names are demangled with Xcode's `swift-demangle` where it runs. A hosted
env files them in the platform registry (`<app>-symbols:<build>`); any other
env keeps them in `.forge/client-symbols/<env>/` (check `.forge/` stays out of
git; the files are yours to back up). `forge obs client-symbols list prod
corewake-ios` lists what is filed.

With a build's dSYMs filed, its crashes and caught errors that carry a stack
(MetricKit call stack trees, crash-report frames, `Thread.callStackSymbols`)
resolve to source frames, and an issue groups by its first in-app frames (file
and function, never a line, so it survives the next build): two traps in
different places are two issues. `forge obs issue <id>` shows the frames and
names any dSYM the stack needed that was not filed. A record with an
`error.group` keeps that group, and a stack no dSYM resolves keeps the issue it
had. On a local stack this applies when issues are read; on Reliant Cloud it
needs a control plane that reads the filed dSYMs (until then they are filed and
kept, and the issues group as before).

`forge obs check prod --client corewake-ios --build 412` also reports each
crash issue the build introduced (`new_crash_issue`: crashes no earlier build
had) as a warning, or fails the build from
`release_health.new_crash_issue_min_events`.

## What forge does not do for an app

No dSYM upload from Xcode itself (run the upload in CI), no app-store build
tracking beyond what `release record` stores, and, unless the app declares
`attestation` (above), no proof that telemetry sent with its publishable key
came from your app (it is a public credential: rate limits, the stamped
identity and revocation bound it). Say so when quoting; do not
promise a Crashlytics replacement.
