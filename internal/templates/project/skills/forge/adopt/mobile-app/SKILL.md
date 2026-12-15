---
name: adopt/mobile-app
description: Adopt forge on an iOS (Swift), Android (Kotlin) or React Native / Expo app that ships through the App Store and Google Play — crash and error telemetry through a relay the team runs (never the ingest token in the binary), one env per platform, a version-only forge release record per store release or EAS Update with an SBOM from Podfile.lock / gradle.lockfile / the JS lockfile, CI gates on forge vuln scan, what obs check can and cannot judge for a client app, hosting the backend, and Expo frontends forge scaffolds. Rung by rung, with what each costs.
emit: both
applies: any
---

# Adopt: a mobile app

A mobile release is a binary a store distributes, adopted by users over days,
with many versions live at once. forge never builds, signs or submits it;
fastlane, Xcode, Gradle or EAS keep doing that. What forge adds is the same
ladder as for any app (`adopt/any-stack`), with three differences: telemetry
goes through a relay, a release is a **version-only** record, and the
backend is where most of forge's deploy features apply.

Survey: the platforms, the build tool (fastlane lanes, `eas.json`,
`build.gradle`), where crash reporting goes today, the CI job that uploads
to the stores, whether the app uses OTA updates (EAS Update), and the backend
it calls (adopt that through its own playbook).

## Rung 0: crashes and errors as issues

**The ingest token never goes in the app.** Anyone can unpack a binary, and
`EXPO_PUBLIC_*` values are public by design. The app sends OTLP to a relay
the team runs, an OpenTelemetry Collector or its own backend, and the relay
holds the token from `forge obs init` and forwards to its endpoint.

| App | Guide |
|---|---|
| Swift (iOS) | `observability/instrument/swift` |
| Kotlin / Java (Android) | `observability/instrument/android` |
| React Native, Expo | `observability/instrument/react-native` |

forge's browser telemetry does not run in React Native or Expo: there is no
DOM, and `@reliantlabs/forge-web-runtime/telemetry` does not resolve there.

What makes the data useful to forge:

- **Issues come from log records at ERROR or above.** Crash reports from
  OpenTelemetry Android (`app.crash`) and from MetricKit arrive with no
  severity; the relay must set it, or no crash becomes an issue. The
  instrument guides show the processor.
- **One env per platform.** `forge obs init ios android` declares both. Each
  env has one current release, and iOS and Android ship different builds on
  different days; the relay forwards each platform with its env's token.
  Keep the app's own envs apart from the backend's `prod`.
- **`service.version`** is the store version and build (`2.4.0+412`), the
  same string you will record.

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
  build: record it with a version of its own (`2.4.0+412-ota.3`) and report
  that string as `service.version` from the updated bundle.
- **A version names one release**: recording the same version at another
  commit is refused as a conflict, never overwritten.

## What `obs check` can judge here

`obs check` judges a release's requests from **server** spans. A mobile app
sends client spans, so its own env is INCONCLUSIVE (`no_request_telemetry`,
exit 2): report "not proven", never "passed". Read the new version's errors
directly instead (`forge obs issues ios --service ios-app`). A store release
also reaches users over days, so short before/after windows say little even
with server spans. What `obs check` judges well is the **backend** release
that ships beside an app release; record and check that one in its own env.

## Rung 2: forge uploads the build, and gates

A TestFlight upload can be forge's: the app is a workload whose
`forge.ShellBuild` builds the `.ipa` and declares it in `outputs` with
`version_cmd` (the build number), bound to `forge.platforms.testflight.Upload`
(`deploy/external`, "Platform presets"). `forge env deploy ios` cuts the
release and uploads exactly its `.ipa`; an env with no image deploys this
way. Review, external testing and the store release stay in App Store
Connect, and a build cannot be un-shipped. Run it on the macOS machine that
builds. A Google Play upload is the same shape: the `.aab` declared with its
versionCode as `version_cmd`, bound to `forge.platforms.googleplay.Upload`,
which uploads exactly the release's bundle with `fastlane supply` to the
`internal` track by default and leaves promotion to Play Console. Gate the
pipeline on exit codes as well:

| Before | Command | Blocks on |
|---|---|---|
| the upload | `forge vuln scan .` | exit 1: a known-exploited or fixable critical vulnerability in a lockfile |
| widening a phased release | your crash-free threshold, read from `forge obs issues ios --json` | the app's new issues |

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
without a token in the binary; a marker and an SBOM per store release or OTA
update; a vulnerability gate before upload.

**What the next rung adds:** rung 3 hosts the backend with build-once
releases, and its server spans give real `obs check` verdicts for the half of
each release that forge can judge.

**What staying here costs:** forge judges the app's releases only through
the issues you read; the relay is one more service to run; forge records
store releases but cannot refuse one.
