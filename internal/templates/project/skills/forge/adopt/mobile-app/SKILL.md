---
name: adopt/mobile-app
description: Adopt forge on an iOS (Swift), Android (Kotlin) or React Native / Expo app that ships through the App Store and Google Play — crash and error telemetry with a publishable app key per forge.ClientApp on Reliant Cloud (a relay elsewhere; never the ingest token in the binary), crash-free sessions and a verdict per build (obs builds / obs check --client), one env per platform, a version-only forge release record per store release or EAS Update with an SBOM from Podfile.lock / gradle.lockfile / the JS lockfile, CI gates on forge vuln scan, how obs check --client judges a build by its adoption, hosting the backend, and Expo frontends forge scaffolds. Rung by rung, with what each costs.
emit: both
applies: any
---

# Adopt: a mobile app

A mobile release is a binary a store distributes, adopted by users over days,
with many versions live at once. forge never builds, signs or submits it;
fastlane, Xcode, Gradle or EAS keep doing that. What forge adds is the same
ladder as for any app (`adopt/any-stack`), with three differences: telemetry
goes to a **publishable app key** (or a relay), a release is a
**version-only** record judged per build by its adoption, and the backend is
where most of forge's deploy features apply.

Survey: the platforms, the build tool (fastlane lanes, `eas.json`,
`build.gradle`), where crash reporting goes today, the CI job that uploads
to the stores, whether the app uses OTA updates (EAS Update), and the backend
it calls (adopt that through its own playbook).

## Rung 0: crashes and errors as issues

**The ingest token never goes in the app.** Anyone can unpack a binary, and
`EXPO_PUBLIC_*` values are public by design. On Reliant Cloud, declare each
app as a `forge.ClientApp` on its env and build the endpoint of its
publishable key into it:

```python
# deploy/kcl/ios/main.k (an env document takes the same under observability.client_apps)
observability = forge.Observability {
    client_apps = [forge.ClientApp {name = "ios-app", platform = "ios", app_id = "com.example.app"}]
}
```

```bash
forge obs client-key ios ios-app      # the endpoint; CI may run it before each build (same key every time)
```

The key is publishable, like a Sentry DSN: it writes only into that env,
under the app's own `service.name`, which the platform stamps whatever the
app sends. Revoke a leaked one in the console. Where there is no app key (your
own OTLP backend, a control plane that predates them: the verb says so), the
app sends to a relay the team runs, an OpenTelemetry Collector that holds the
token from `forge obs init` and forwards (`observability/instrument`).

| App | Guide |
|---|---|
| Swift (iOS) | `observability/instrument/swift` |
| Kotlin / Java (Android) | `observability/instrument/android` |
| React Native, Expo | `observability/instrument/react-native` |

forge's browser telemetry does not run in React Native or Expo: there is no
DOM, and `@reliantlabs/forge-web-runtime/telemetry` does not resolve there.

What makes the data useful to forge:

- **Crashes are issues and crashed sessions.** Crash reports from
  OpenTelemetry Android (`app.crash`), MetricKit and KSCrash arrive with no
  severity; forge counts a record of unspecified severity with
  `exception.type` as a crash (the issue locally now, on Reliant Cloud once
  its control plane adopts it). Caught errors are ERROR records.
- **`session.id` on every record** (the Android agent and opentelemetry-swift's
  `Sessions` add it; the React Native guide makes one per launch): crash-free
  sessions count it.
- **One env per platform.** `forge obs init ios android` declares both. Each
  env has one current release, and iOS and Android ship different builds on
  different days. Keep the app's own envs apart from the backend's `prod`.
- **`service.version`** is the store version and build (`2.4.0+412`), the
  same string you will record; **`app.build`** is the build alone (`412`),
  what `forge obs builds` and `obs check --client` key on.

## Rung 1: record each store release

Declare the app as an external workload in each platform's env document:

```yaml
# deploy/envs/ios.yaml (below the lines obs init wrote)
workloads:
  - name: ios-app
    kind: tool
    runtime: {type: external}
```

Then, after the step that releases the build (`fastlane deliver`,
`fastlane supply`, `eas submit`, or a manual release in App Store Connect),
with `FORGE_CONTROL_PLANE_TOKEN` (scope `deploy:write`) in CI:

```bash
forge release record --env ios --version "2.4.0+412" --sbom-source .
```

It records a **version-only** release (no image), the commit detected from
CI, and an SBOM of the dependencies read from the tree's lockfiles: CocoaPods'
`Podfile.lock`, Gradle's `gradle.lockfile` (Gradle writes one once dependency
locking is on: `./gradlew dependencies --write-locks`), and the npm, yarn or
pnpm lockfile of a React Native app. `forge obs changes ios` lists the
marker.

- **Record when users can get it**, not when the upload finishes: a build in
  review is not deployed. A phased release is recorded when it starts.
- **An EAS Update is a release too.** It changes what runs without a store
  build: record it with a version of its own (`2.4.0+412.<update id>`) and report
  that string as `service.version` from the updated bundle.
- **A version names one release**: recording the same version at another
  commit is refused as a conflict, never overwritten.

## What `obs check` can judge here

A store build has no promotion: it reaches users over days, beside the build
before it. `forge obs check <env> --client <app> [--build B]` judges a build
by its **adoption** over `--window` (default 7d): its crash-free sessions
(and its crash-free exits: MetricKit's on iOS, ApplicationExitInfo's on
Android) and users against the app's
`release_health = forge.ClientAppReleaseHealth {...}` (crash-free sessions
0.99 by default) and against the previous build (at most one point lower),
each of sessions and exits on its own. Builds are ordered by marketing
version (the version before any `+`, so `2.4.0+412` and MetricKit's `2.4.0`
match), then build (`app.build`, else the part after `+`), compared as
numbers (`CFBundleShortVersionString`/`CFBundleVersion`,
`versionName`/`versionCode`). An OTA update's id after a `.`
(`2.4.0+412.<update id>`) makes it newer than build 412 and older than 413;
updates of one build, and identifiers with no number, are ordered by when each
was first seen (up to 90 days back, whatever `--window`). With no `--build`,
the newest is judged. Keep build numbers increasing. It also reports each
crash issue the build introduced (`new_crash_issue`: none of the builds older
than it by that order had it), failing the build from
`new_crash_issue_min_events`.
Same exit codes as any check: 0 PASS, 1 FAIL, 2 INCONCLUSIVE. Fewer than
`min_sessions` sessions is `low_adoption`, which is **not final**: check
again later, or `--wait --timeout 24h`. `forge obs builds <env> --client
<app>` shows the figures per build.

Plain `forge obs check` (no `--client`) judges a promotion's requests from
**server** spans; an app sends client spans, so it is INCONCLUSIVE
(`no_request_telemetry`) there. What it judges well is the **backend**
release that ships beside an app release; record and check that one in its
own env.

## Rung 2: forge uploads the build, and gates

A TestFlight upload can be forge's: the app is a workload whose
`forge.ShellBuild` builds the `.ipa` and declares it in `outputs` with
`version_cmd` (the build number), bound to `forge.platforms.testflight.Upload`
(`deploy/external`, "Platform presets"). `forge env deploy ios` cuts the
release and uploads exactly its `.ipa`; an env with no image deploys this
way. Review, external testing and the store release stay in App Store
Connect, and a build cannot be taken back: the preset is `irreversible`, so
rolling the env back to an earlier release is refused for the app (the rest of
the env rolls back with `--target`). Run it on the macOS machine that
builds. A Google Play upload is the same shape: the `.aab` declared with its
versionCode as `version_cmd`, bound to `forge.platforms.googleplay.Upload`,
which uploads exactly the release's bundle with `fastlane supply` to the
`internal` track by default and leaves promotion to Play Console. Gate the
pipeline on exit codes as well:

| Before | Command | Blocks on |
|---|---|---|
| the upload | `forge vuln scan .` | exit 1: a known-exploited or fixable critical vulnerability in a lockfile |
| widening a phased release | `forge obs check ios --client ios-app --build "$BUILD"` | exit 1: the build's crash-free rate is below the bar or fell from the previous build; exit 2: not enough adoption yet (wait, do not widen) |

An `.ipa` or `.aab` you only want hashed per release can be a
`forge.BuildOnly` workload whose `forge.ShellBuild` runs the build and lists
it in `outputs`: the release records its sha256 and size (`deploy/build`).

## Rung 3: host the backend

The app's API is an ordinary service: `adopt/deploy` (its Dockerfile),
`adopt/rails-django-node`, or `adopt/supabase`. An Expo web build or a
marketing site is a static site (`deploy/static-site`). The app reads the
backend's URL from its build config, never a token.

## Rungs 4 and 5: forge-native

A new backend service in forge's Go stack (`adopt/strangler`) gives the app
generated Connect clients. A new app can start inside a forge project:
`forge scaffold frontend <name> --kind mobile` writes an Expo app wired to
the project's API (`frontend`); `frontend-workspaces` shares TypeScript
between it and the web frontend. Porting an existing native app into it is a
rewrite: do it only for a new app.

## Where you stand

**What you have now:** crashes and errors from each platform as issues,
without a token in the binary; crash-free sessions per build and a verdict
per build a phased release can gate on; a marker and an SBOM per store
release or OTA update; a vulnerability gate before upload.

**What the next rung adds:** rung 3 hosts the backend with build-once
releases, and its server spans give real `obs check` verdicts for the half of
each release that forge can judge.

**What staying here costs:** a crash groups by exception type and message
until CI files each build's dSYMs, R8 mapping (and unstripped NDK
libraries) or source map (`forge obs client-symbols upload`, in the platform
guides); without an app key the relay is one more
service to run; forge records store releases and judges their builds but
cannot refuse one.
