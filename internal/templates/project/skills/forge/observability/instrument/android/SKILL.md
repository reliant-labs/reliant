---
name: observability/instrument/android
description: Instrument an Android app (Kotlin, Java) for `forge obs` — the OpenTelemetry Android agent (io.opentelemetry.android:android-agent via opentelemetry-android-bom, OpenTelemetryRumInitializer with httpExport to the publishable app key `forge obs client-key` prints for a forge.ClientApp on Reliant Cloud (a relay elsewhere), resource overrides for service.name, service.version = versionName+versionCode, app.build = versionCode and deployment.environment.name), the agent's session.id and built-in crash instrumentation (app.crash, an issue and a crashed session), OkHttp client spans, caught errors as ERROR records with exception.* and error.group, ApplicationExitInfo, crash-free sessions and users per build (`forge obs builds --client`) and a verdict per build (`forge obs check --client`), product events, and what forge cannot do for an app.
emit: both
applies: any
---

# Android

The contract and the tiers are in `observability/instrument`. An app is a
client: **the ingest token never goes in the APK**. On Reliant Cloud, declare
the app as a `forge.ClientApp` and build the endpoint of its publishable key
into it:

```bash
forge obs client-key prod corewake-android   # forge.ClientApp {name = "corewake-android", platform = "android", app_id = "com.corewake.app"}
```

Elsewhere (your own OTLP backend, a control plane without app keys), export
to a relay you run (`observability/instrument`, "Clients: the token never
ships in an app"). Estimate: about an hour with an app key, half a day more
with a relay.

`forge obs init --lang android --write` writes `Telemetry.kt`: the agent set-up
and `AppLog.error` below, as `Telemetry.start(...)` and `Telemetry.error(...)`.

## Tier 0: the agent

```kotlin
// app/build.gradle.kts — 1.9.0 was current when this was written; pin what you test
dependencies {
    implementation(platform("io.opentelemetry.android:opentelemetry-android-bom:1.9.0-alpha"))   // the BOM carries -alpha; android-agent resolves to 1.9.0
    implementation("io.opentelemetry.android:android-agent")
}
```

The agent 1.9.0 needs `compileSdk = 37` (its AAR declares `minCompileSdk=37`);
it was run on an emulator with AGP 9.5.3, Gradle 9.9.4 and JDK 17. The
`BuildConfig` fields below exist only with `buildFeatures { buildConfig = true }`
(off by default since AGP 8).

```kotlin
class App : Application() {
    lateinit var rum: OpenTelemetryRum

    override fun onCreate() {
        super.onCreate()
        val info = packageManager.getPackageInfo(packageName, 0)
        val versionCode = if (Build.VERSION.SDK_INT >= 28) info.longVersionCode else @Suppress("DEPRECATION") info.versionCode.toLong()
        rum = OpenTelemetryRumInitializer.initialize(
            context = this,
            configuration = {
                httpExport {
                    // `forge obs client-key prod corewake-android` prints it (publishable:
                    // no authorization header); elsewhere your relay. Never the ingest token.
                    baseUrl = BuildConfig.OTEL_ENDPOINT
                }
                resource {
                    put("service.name", "corewake-android")       // the forge.ClientApp's name
                    put("service.version", "${info.versionName}+$versionCode")
                    put("app.build", versionCode.toString())   // the build obs builds keys on
                    put("deployment.environment.name", BuildConfig.DEPLOY_ENV)
                    put("service.namespace", "shop")
                }
            },
        )
    }
}
```

By default the agent names the service after the app's label and sets
`service.version` to `versionName` alone; override both as above, so each
build is its own release. It stamps `session.id` on every span and record
(what crash-free sessions count). It records activity and fragment lifecycles, ANRs,
slow and frozen frames, network changes, startup, and crashes, buffers to disk
while offline and batches exports. OkHttp calls made through this call
factory become CLIENT spans that carry `traceparent` to your backend; it needs
`implementation("io.opentelemetry.instrumentation:opentelemetry-okhttp-3.0")`
(no version: the agent brings the instrumentation BOM that pins it):

```kotlin
val client = OkHttpTelemetry.builder(rum.openTelemetry).build()
    .createCallFactory(OkHttpClient.Builder().build())
```

**A dev relay on plain http** (the emulator reaches the host as `10.0.2.2`)
is refused by Android's default network security policy, and every export
fails with `CLEARTEXT communication to 10.0.2.2 not permitted`. Permit it in
the debug build only: `src/debug/res/xml/network_security_config.xml` with
`<domain-config cleartextTrafficPermitted="true"><domain>10.0.2.2</domain></domain-config>`,
referenced by `android:networkSecurityConfig` in `src/debug/AndroidManifest.xml`.
The agent's manifest already adds `INTERNET`. Exports leave in batches,
about 20 seconds apart.

An app sends no SERVER spans, so its own requests are never "endpoints" in
forge; your backend's spans are.

## Crashes

The crash instrumentation (on by default with the agent) writes each uncaught
exception as a log record with event name `app.crash`, `exception.type` (the
class), `exception.message`, `exception.stacktrace` and the session it ended.
The process is dying, so the record is written to disk and sent at the next
launch. The class is the outermost exception's: a throw in `Activity.onCreate`
arrives as `java.lang.RuntimeException` ("Unable to start activity ...") with
the cause in the message and stack. It sets **no severity**; forge counts such
a record as a crash, a crashed session and an issue (the issue locally now, on
Reliant Cloud once its control plane adopts it; a relay's `transform/crashes`
makes it FATAL for any other backend). Crashes group by exception class and
message. A release build obfuscated by R8 reports obfuscated class and method
names; forge does not deobfuscate, so keep the mapping file per build and read
stacks with it.

## Tier 1: issues from caught errors

```kotlin
object AppLog {
    private val logger by lazy {
        (applicationContext as App).rum.openTelemetry.logsBridge.loggerBuilder("app").build()
    }

    fun error(message: String, t: Throwable, group: String? = null) {
        val attributes = Attributes.builder()
            .put("exception.type", t.javaClass.name)
            .put("exception.message", t.message ?: "")
            .put("exception.stacktrace", t.stackTraceToString())
        if (group != null) attributes.put("error.group", group)
        logger.logRecordBuilder()
            .setSeverity(Severity.ERROR)
            .setBody(message)                   // a template: ids go in attributes
            .setAllAttributes(attributes.build())
            .emit()
    }
}
```

(`applicationContext` stands for however your app reaches its `Application`.)
`io.opentelemetry.api.logs.Severity` and `io.opentelemetry.api.common.Attributes`
come with the agent's dependencies.

**Process deaths the crash handler never sees** (the system killed the app for
memory, an ANR, a native crash): on API 30+, read
`ActivityManager.getHistoricalProcessExitReasons(packageName, 0, 10)` at the
next launch, and log each `ApplicationExitInfo` you have not reported yet
(remember the last timestamp) as an ERROR record with `error.group` =
`exit.<reason>` and `app.exit.reason`, `app.exit.importance` as attributes.

## Tier 2: release health per build

`app.build` is the `versionCode`, the build forge keys an app's health on:

```bash
forge obs builds prod --client corewake-android                    # per build: sessions, crash-free sessions and users, crashes
forge obs check prod --client corewake-android --build 412 --json  # PASS 0 / FAIL 1 / INCONCLUSIVE 2
```

`obs check --client` judges a build by its adoption over `--window` (default
7d): crash-free sessions against `crash_free_sessions_min` (0.99), crash-free
users against `crash_free_users_min` (off by default), and its rate against
the previous build's (`max_drop`, one point), set on the app's
`release_health = forge.ClientAppReleaseHealth {...}`. Fewer than
`min_sessions` (100) is INCONCLUSIVE `low_adoption`, which is **not final**:
a Play rollout takes days, so check again, or `--wait --timeout 24h`. Gate a
staged-rollout step in CI on its exit code. Process deaths the crash handler
never sees (the ApplicationExitInfo records above) are ERROR issues, not
crashes.

Record each build your CI uploads, for the release ledger:
`forge release record --env prod --version 1.4.0+412` (no `--image`;
`deploy/record`). Then `forge obs issues prod --platform android
--since-release 1.4.0+412` lists what that build introduced. Plain
`forge obs check` (no `--client`) judges a promotion by SERVER spans; for an
app it stays INCONCLUSIVE (`no_request_telemetry`).

## Tier 3: product events

```kotlin
logger.logRecordBuilder()
    .setSeverity(Severity.INFO)
    .setBody("workout logged")
    .setAllAttributes(Attributes.of(
        AttributeKey.stringKey("event.name"), "product.workout_logged",
        AttributeKey.stringKey("product.kind"), "strength"))
    .emit()
```

## What forge does not do for an app

No R8 deobfuscation or native symbolication (a crash counts, and groups by
class and message, whatever its stack), and no proof that telemetry sent with
the app's publishable key came from your app (a public credential: rate
limits, the stamped identity and revocation bound it). Say so when quoting.
