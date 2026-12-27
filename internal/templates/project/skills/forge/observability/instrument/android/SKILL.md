---
name: observability/instrument/android
description: Instrument an Android app (Kotlin, Java) for `forge obs` — the OpenTelemetry Android agent (io.opentelemetry.android:android-agent via opentelemetry-android-bom, OpenTelemetryRumInitializer with httpExport to the publishable app key `forge obs client-key` prints for a forge.ClientApp on Reliant Cloud (a relay elsewhere), resource overrides for service.name, service.version = versionName+versionCode, app.build = versionCode and deployment.environment.name), the agent's session.id and built-in crash instrumentation (app.crash, an issue and a crashed session), OkHttp client spans, caught errors as ERROR records with exception.* and error.group, ApplicationExitInfo (native crashes with their tombstone's backtrace, symbolicated from the build's unstripped NDK libraries), crash-free sessions and users per build (`forge obs builds --client`) and a verdict per build (`forge obs check --client`), product events, optional Play Integrity attestation (forge.ClientApp attestation: StandardIntegrityManager, a session per install sent as X-Reliant-Attestation), and what forge cannot do for an app.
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

## Attestation (optional): proving the batches are your app's

The app key is public: anyone who lifts it from the APK can post as the app.
Declare `attestation` on the `forge.ClientApp` and the platform checks, once per
install, that the sender is your genuine build on a genuine device (Play
Integrity), then admits the install's batches on a 12-hour session:

```kcl
forge.ClientApp {
    name = "corewake-android", platform = "android", app_id = "com.corewake.app"
    attestation = forge.ClientAppAttestation {
        mode = "audit"                                   # then "enforce"
        android = forge.ClientAppAttestationAndroid {
            cloud_project_number = "123456789012"        # Play Console › App integrity › linked Cloud project
            credential_secret = "PLAY_INTEGRITY_SA"      # forge secret set: a service account key of that project
            certificate_sha256 = ["<base64url SHA-256 of the app signing certificate>"]   # optional
            device_integrity = "device"                  # none | basic | device | strong
        }
    }
}
```

Play Integrity's standard tokens can only be decrypted by Google, so the
platform decodes them (`decodeIntegrityToken`) with the service account whose
JSON key you store as the env secret `credential_secret` (enable the Play
Integrity API in that project). Run `forge obs client-key` again after
declaring it: it sends the declaration, prints the two attestation routes, and
exits 2 on a control plane that does not verify attestation. Start with
`audit`: every batch is still admitted and stamped `forge.client_app.attested`
= `true` or `false`; under `enforce` a batch without a valid session is
answered 401 and dropped. A sideloaded or debug build is not
`PLAY_RECOGNIZED`, so it is unattested.

```kotlin
// app/build.gradle.kts — 1.4.0 was current when this was written; pin what you test
implementation("com.google.android.play:integrity:1.4.0")
```

```kotlin
object Attestation {
    // All provider state, callbacks and blocking HTTP run on this worker,
    // including Task listeners (their default executor is the MAIN thread).
    private val worker = Executors.newSingleThreadScheduledExecutor()
    private var provider: StandardIntegrityManager.StandardIntegrityTokenProvider? = null
    private var token: String? = null
    private var expiresAt = 0L
    private var busy = false
    @Volatile private var current: Pair<String, Long>? = null
    val session: String?
        get() = current?.takeIf { SystemClock.elapsedRealtime() < it.second }?.first

    // Implement this adapter for ALL signals: see below. It must atomically
    // replace fixed-header exporters, or clear their headers on expiry.
    lateinit var replaceExporterHeaders: (Map<String, String>) -> Unit

    // Call once with applicationContext, after installing the adapter.
    fun prepare(context: Context) {
        worker.scheduleWithFixedDelay({ renew(context) }, 0, 60, TimeUnit.SECONDS)
    }

    // Also call on foreground: Android may suspend the worker in background.
    fun refresh(context: Context) { worker.execute { renew(context) } }

    private fun failed(e: Exception) {
        busy = false
        Log.w("Attestation", "Session renewal failed; retrying on next tick", e)
    }

    private fun renew(context: Context) {
        val now = SystemClock.elapsedRealtime()
        if (token != null && now >= expiresAt) {
            current = null
            token = null
            replaceExporterHeaders(emptyMap())
        }
        if (busy || (token != null && expiresAt - now > 600_000)) return
        busy = true
        try {
            val p = provider
            if (p == null) {
                IntegrityManagerFactory.createStandard(context)
                    .prepareIntegrityToken(PrepareIntegrityTokenRequest.builder().setCloudProjectNumber(123456789012L).build())
                    .addOnSuccessListener(worker) { provider = it; busy = false; renew(context) }
                    .addOnFailureListener(worker) { failed(it) }
                return
            }
            val install = installId(context) // persisted UUID, never a device id
            val challenge = post("attest/challenge", JSONObject().put("install_id", install)).getString("challenge")
            p.request(StandardIntegrityTokenRequest.builder().setRequestHash(challenge).build())
                .addOnSuccessListener(worker) { response ->
                    try {
                        val reply = post("attest/session", JSONObject()
                            .put("install_id", install).put("challenge", challenge)
                            .put("platform", "android").put("integrity_token", response.token()))
                        val next = reply.getString("token")
                        val ttl = reply.getLong("expires_in")
                        require(next.isNotEmpty() && ttl > 0)
                        replaceExporterHeaders(mapOf("X-Reliant-Attestation" to next))
                        expiresAt = SystemClock.elapsedRealtime() + ttl * 1000
                        token = next
                        current = next to expiresAt
                        busy = false
                    } catch (e: Exception) { failed(e) }
                }
                .addOnFailureListener(worker) { failed(it) }
        } catch (e: Exception) { failed(e) }
    }
}
```

`post` is your blocking JSON HTTP helper against the publishable endpoint;
make it throw on non-200 responses and use bounded connect/read timeouts.
Import `Executors`, `TimeUnit`, `SystemClock` and `Log`. The worker checks the
server's `expires_in` every minute and renews ten minutes early, even while
the app remains active overnight. Failed requests retry on the next tick; an
expired session is never returned. Do not log tokens or integrity proofs.

Send `X-Reliant-Attestation` on **every trace, log and metric batch**. For
exporters with per-export header suppliers, install the supplier on all three:

```kotlin
val headers = java.util.function.Supplier {
    Attestation.session?.let { mapOf("X-Reliant-Attestation" to it) } ?: emptyMap()
}
val traces = OtlpHttpSpanExporter.builder().setEndpoint("$endpoint/v1/traces").setHeaders(headers).build()
val logs = OtlpHttpLogRecordExporter.builder().setEndpoint("$endpoint/v1/logs").setHeaders(headers).build()
val metrics = OtlpHttpMetricExporter.builder().setEndpoint("$endpoint/v1/metrics").setHeaders(headers).build()
Attestation.replaceExporterHeaders = { /* suppliers read the new session per batch */ }
Attestation.prepare(applicationContext)
```

Check these APIs against the versions you pin. If your agent's `httpExport`
only takes fixed headers at startup, **do not keep the initial exporters**.
Implement `replaceExporterHeaders` in your telemetry owner: build replacement
trace, log and metric exporters with the supplied headers, atomically swap
all three delegates under the same lock used by export/flush/shutdown, then
flush and shut down the old delegates after in-flight calls finish. Preserve
other configured headers and processors; an empty map removes only the
attestation header. Invoke this adapter on every renewal and expiry, not just
startup. If the agent cannot replace exporters safely, use configurable OTLP
exporters with the suppliers above instead of its fixed-header path. Do not
repeatedly initialize the global RUM agent. Under enforce, pause/buffer exports
until a valid session is available, with a bounded queue; audit can export
unattested. Test renewal with a short test TTL, for all three signals, without
restarting or foregrounding the process.

## Crashes

The crash instrumentation (on by default with the agent) writes each uncaught
exception as a log record with event name `app.crash`, `exception.type` (the
class), `exception.message`, `exception.stacktrace` and the session it ended.
The process is dying, so the record is written to disk and sent at the next
launch. The class is the outermost exception's: a throw in `Activity.onCreate`
arrives as `java.lang.RuntimeException` ("Unable to start activity ...") with
the cause in the message and stack. It sets **no severity**; forge counts
such a record as a crash, a crashed
session and an issue (the issue locally now, on Reliant Cloud once its
control plane adopts it; a relay's `transform/crashes` makes it FATAL for any
other backend). Crashes group by exception class and message until the
build's R8 mapping is filed; a release build obfuscated by R8 reports renamed
classes and methods (`a.b.c`). File the mapping of every build you ship:

```bash
./gradlew :app:bundleRelease
forge obs client-symbols upload prod corewake-android --build "$VERSION_CODE" \
  app/build/outputs/mapping/release/mapping.txt
```

`--build` is the `versionCode` the app reports as `app.build`. With it filed,
Java and Kotlin stacks retrace to the original classes, methods, files and
lines (inlined frames included, as R8's `retrace` prints them), the exception
type is deobfuscated, and an issue groups by its first in-app frames: crashes
in different places are different issues. `forge obs issue <id>` shows the
frames. A hosted env files the mapping in the platform registry, any other env
in `.forge/client-symbols/<env>/`; on Reliant Cloud the grouping needs a
control plane that reads it.

An app with NDK code files its **unstripped** native libraries too, in the
same upload: the APK ships them stripped, and a native frame names its
library by the build-id both copies carry. Gradle keeps the unstripped ones
per ABI under `merged_native_libs`; name the directory (a stripped library in
it, such as the NDK's `libc++_shared.so`, is skipped with a warning):

```bash
forge obs client-symbols upload prod corewake-android --build "$VERSION_CODE" \
  app/build/outputs/mapping/release/mapping.txt \
  app/build/intermediates/merged_native_libs/release   # AGP 8: …/release/mergeReleaseNativeLibs/out/lib
```

Native frames then resolve like llvm-symbolizer's (`ndk-stack`): function,
file, line and column, inlined functions as their own frames. C++ names are
demangled at upload when `llvm-cxxfilt` (the NDK's
`toolchains/llvm/prebuilt/<host>/bin`) or `c++filt` is on the PATH; without
one a frame reads its DWARF name (`shop::Cart::total`, no parameters).

### From the release cut

A project that cuts its releases with forge declares the debug files beside
the bundle instead, and `forge env build prod --release <v>` files them, the
same way, under the build the bundle's `version_cmd` prints:

```python
build = forge.ShellBuild {
    cwd = "android"
    cmd = "./gradlew :app:bundleRelease"
    outputs = [
        forge.BuildOutput {
            path = "app/build/outputs/bundle/release/app-release.aab"
            client_app = "corewake-android"
            version_cmd = ["./scripts/version-code.sh"]   # prints the versionCode
        }
        forge.BuildOutput {path = "app/build/outputs/mapping/release/mapping.txt", kind = "mapping", client_app = "corewake-android"}
        forge.BuildOutput {path = "app/build/intermediates/merged_native_libs/release", kind = "elf", client_app = "corewake-android"}
    ]
}
```

A debug output that cannot be filed refuses the cut; it is filed, never
recorded as a release artifact.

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

## Exits: ApplicationExitInfo

The crash handler never sees a native crash, an ANR, or the system killing the
app. Android records every exit; report each one at the next launch and forge
counts **crash-free exits** per build. The code (`AppExits`, and `Tombstone`
for a native crash's backtrace) is in `observability/instrument/android/exits`.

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
staged-rollout step in CI on its exit code. The exits above are judged
beside the sessions: crash-free exits against the same
`crash_free_sessions_min`, once a build has `min_sessions` of them, so native
crashes and ANRs the sessions never see still fail a build.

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

No native stack for a crash on Android 11 and older (no tombstone: it stays
an `exit.crash_native` issue), and, unless the app declares `attestation`
(above), no proof that telemetry sent with its publishable key came from your
app (a public credential: rate limits, the stamped identity and revocation
bound it). Say so when quoting.
