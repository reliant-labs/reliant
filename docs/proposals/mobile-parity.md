# Plan: production mobile apps with forge (Expo / React Native)

Status: DRAFT roadmap. First written 2026-12-17; updated 2026-12-23 after
forge v1.51.0 and the control-plane v1.75.0-rc.1 rollout. Paths are relative to
the forge repo root; line numbers are from the first draft and may have moved.

Tags: **[v]** checked in the tree; **[u]** unverified, the slice must confirm it
before building on it.

## Goal

Anyone can build, ship and run a production mobile app with forge the way they
build a production web app: scaffold it, sign users in, see its errors, release
it to staging and production, and recover when a release is bad.

**forge is a general product.** No single app is the spec. A feature belongs in
forge only if unrelated kinds of app need it (a shop, a booking app, an internal
tool). Anything one app or one kind of app needs stays in that app, or becomes a
skill that shows how to add it. A Reliant mobile app is an expected later
consumer: useful proof, and a source of bug reports, not a source of forge
requirements.

| In forge                                                                                                                 | Opt-in or a skill                                                                       | Not forge's                                                               |
| ------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| Errors, crashes and sessions; per-stage config; store releases; retiring old versions; deleting an account forge created | Push notifications; over-the-air updates; photo and file upload; resuming a live stream | Chat screens, message rendering, Live Activities, one product's workflows |

**What proves it.** Each phase passes on three different apps, none of them
Reliant's:

1. a fresh scaffold with sign-in and a few entities;
2. an app with no sign-in and no forge login broker;
3. an existing Expo app adopted into forge with its own auth provider and its own
   native config.

## Decisions (owner)

1. **Sign-in is an explicit opt-in** (`ClientApp.sign_in`, default off). Shipped.
2. **Codemods ship with the template change they cover.** Shipped.
3. **One env per stage, holding both platforms**, with releases tracked per app.
4. **Staging and production follow standard mobile practice** (2026-12-22): see
   "Stages and releases".
5. **forge mobile is for everyone** (2026-12-22): see "Goal".

## Stages and releases

| Stage     | App ID                 | Backend    | Who gets it                                             |
| --------- | ---------------------- | ---------- | ------------------------------------------------------- |
| `dev`     | `com.acme.app.dev`     | local      | developers, as a dev build                              |
| `staging` | `com.acme.app.staging` | staging    | the team, through TestFlight or Play internal testing   |
| `prod`    | `com.acme.app`         | production | testers first, then the stores, **with the same build** |

- **A separate app per stage.** All three install side by side, and staging can
  never replace a user's production app. iOS and Android share the ID within a
  stage. This is Expo's "app variants" setup. It replaces the earlier rule of one
  ID per app across every stage.
- **A staging build is never promoted to production.** Its ID and API address are
  compiled in, so it is a different app. This differs from forge web releases,
  where one build moves through every env.
- **The production build that testers approve is the one users get.** `prod` first
  uploads it to TestFlight or Play's internal track. Releasing it to the store is
  a second, recorded step on the same build, with no rebuild.
- **Staged rollout by default:** Apple's phased release and a Play rollout
  percentage, watched with `forge obs check --client`.
- **No rollback.** A phone cannot be moved back to an older build. Recovery is to
  pause the rollout and ship a fix with a higher build number.
- **Build numbers only go up,** per app ID and platform, and one number names
  exactly one build.
- **"Uploaded", "in review", "available" and "proven good" are different states.**
  A store upload is never reported as a finished release.

The earlier release proposals worked these rules out in more detail and stay the
reference for them:
[release target](https://github.com/reliant-labs/forge/blob/bc82180bd/docs/proposals/mobile-release-target.md)
and
[production readiness](https://github.com/reliant-labs/forge/blob/bc82180bd/docs/proposals/mobile-production-readiness.md).
Their new top-level `MobileApp` schema and builder fleet are **not** adopted here:
`forge.ClientApp`, `forge.ShellBuild` and the TestFlight and Google Play presets
already exist. Add a new schema only if B2 shows those cannot express a rule above.

## Shipped

| Item                                                                                                     | Where                                                                         |
| -------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Expo SDK 58 scaffold, device dev loop, app logs beside the backend's                                     | #3871 (relands #3659)                                                         |
| Codemods for the owned templates, including the web dev-log fix                                          | #3871                                                                         |
| Native sign-in through the login broker, `ClientApp.sign_in`, the sign-in callback and not-found screens | #3676                                                                         |
| Hosted environments accept declared apps                                                                 | #3687, control-plane #5277 (merged)                                           |
| Universal-link support                                                                                   | #3691, control-plane #5276 (merged)                                           |
| iOS and Android sign-in device automation (warn-only; present in the merged tree)                        | `scripts/mobile-device/run.sh`, `.github/workflows/mobile-device.yml` **[v]** |
| Trace headers on every RPC the app sends                                                                 | the `/interceptors` runtime entry **[v]**                                     |

The merged code is in forge v1.50.0 or later; the control-plane release board
records v1.75.0-rc.1 on prod, containing both control-plane changes. That is
release evidence, not proof that a hosted mobile app signs in. `associated_site`
is the explicit opt-in to forge-managed association file publication; declaring
`universal_link` and signing identities alone leaves publication to the app owner.
The control-plane capability remains off until the operator attests that the
StaticSite CRD, workspace-controller and workspace-proxy all support it. Enable
`STATIC_SITE_WELL_KNOWN_READY` only after that verification, then test real
hosted association-file fetches, protected paths and sign-in on both platforms.

Left over: a custom `redirect_path` has no screen of its own, so a stray link to it
shows "not found". Size **S**, on its own PR.

## Order of work

1. **Telemetry.** Without it, no release can be judged.
2. **Stages, shipping and store requirements.** The first point where someone can
   run a real production app on forge.
3. **Opt-in capabilities:** push, over-the-air updates, uploads, live streams.
4. **Native components, generated screens, mock data.** These speed up building an
   app; nobody is blocked from shipping without them.

Architectural stance:

- EAS, Xcode, Gradle and fastlane stay the user's tools. forge declares the work in
  KCL, runs the user's command and records the exact bytes. **No new verb** for
  building or shipping.
- Logic goes in the versioned runtime package. Files in the app stay thin and owned,
  so fixes arrive as a dependency bump and not a codemod.
- Registries (nav, mocks) become generated static index files, because Metro has no
  `import.meta.glob`.

---

## Phase 1 — Telemetry: crashes, errors, sessions, traces

**What web gets today [v].**

- HyperDX `@hyperdx/otel-web` driven by `@reliantlabs/forge-web-runtime/telemetry`
  (`initBrowserTelemetry`), wired by the generated `src/lib/otel_gen.ts`.
  It captures errors and rejections, console, fetch/XHR spans, web vitals,
  masked replay and page views.
- It sends to the same-origin `/_otel`. Dev relays exist: Next
  `startOtelRelay`, Vite `forgeOtelProxy()`. On hosted, the platform routes it.
  No secret ships, only the placeholder key `forge-browser-public`.
- Config comes from runtime `config.js` (`skills/forge/frontend-runtime/telemetry/SKILL.md`).
- Source maps are pushed as an OCI artifact and symbolicated by the control
  plane (`pkg/release/sourcemaps.go:9-40`).
- Browser RED feeds `obs check` (`pkg/obsquery/release_signals.go`).

**What mobile has.**

- `forge.ClientApp` with `release_health` (`kcl/schema.k:9747-9776`).
- `forge obs client-key` (`internal/cli/obs_client_key.go`), which mints a
  publishable write-only key and prints the OTLP endpoint.
- `obs check --client <app> --build N`, which judges crash-free sessions and
  users by adoption cohort (`internal/cli/obs_check_client.go`).
- A hand-written recipe skill, `observability/instrument/react-native`.
- **The scaffold sends nothing.** The only related item is the
  `@opentelemetry/api` dependency (`react-native/package.json.tmpl:26`). The
  `obs check --client` gate therefore has no data for a forge-scaffolded app.
- Rule: "the token never ships in an app"
  (`skills/forge/observability/instrument/SKILL.md:115-118`). Only the
  publishable key may be embedded.

**Design.**

- **Logic in a versioned package.** Add a new entry,
  `@reliantlabs/forge-web-runtime/native-telemetry`. It is DOM-free, like
  `/interceptors`, so Metro never pulls browser code. It implements the skill's
  recipe as a library:

  - an OTLP/HTTP-JSON log and trace exporter over `expo/fetch`, batched, with a
    flush on `AppState` background;
  - `ErrorUtils.setGlobalHandler` for ERROR or FATAL, plus unhandled
    rejections;
  - one `session.start` per launch with `session.id`, which is what
    crash-free sessions counts;
  - resource attributes `service.version` = `<version>+<build>` and
    `app.build`, read from `expo-application`;
  - an optional `identify(user)`.

  Fixes then reach users as a dependency bump, not a codemod.

- **Thin owned wiring.** Add a scaffold-once `src/lib/telemetry.ts`, called
  first in `app/_layout.tsx`. It is skipped in Jest and enabled unless the
  endpoint is empty.
- **Trace context.** Already sent: the scaffold's interceptors attach a W3C
  `traceparent` to every RPC **[v]**. What is missing is the app's own span, so a
  trace starts at the API today.
- **Endpoint and key per env.**
  - Dev: Metro's `enhanceMiddleware` (already used for `/__forge/log`) gains an
    `/_otel` relay to the local collector (`OTEL_EXPORTER_OTLP_ENDPOINT`,
    default 127.0.0.1:4318), mirroring `forgeOtelProxy()`. The device sends to
    its Metro origin and nothing secret is involved.
  - Hosted: the build env carries `EXPO_PUBLIC_FORGE_OTEL_ENDPOINT`, which is
    the endpoint+key URL `forge obs client-key` prints (Phase 2 C1 wires it
    from KCL).
  - Off Reliant Cloud: the user's relay URL.
- **Guard.** A Go test asserts that the RN template and the runtime entry never
  read `OTEL_EXPORTER_OTLP_HEADERS` or any ingest-token variable, and that
  nothing named `*TOKEN*` is `EXPO_PUBLIC_*`.

**Later slices.**

- **T3: Hermes source maps.** A `BuildOutput` for the bundle's `.map` is pushed
  like web's `<frontend>-sourcemaps:<build id>`, keyed by `app.build`, and the
  control-plane symbolicator learns it. This is cross-repo: the CP PR ships
  first.
- **T4: native (non-JS) crashes.** An Expo config plugin plus a small native
  module reports iOS MetricKit diagnostics (`ClientAppReleaseHealth` already
  counts MetricKit exits **[v]** docstring) and Android `ApplicationExitInfo` on
  next launch.

**Alternatives argued.**

- (A) **Full OpenTelemetry JS SDK** (`sdk-trace-base` + OTLP exporters).
  - For: standard.
  - Against: heavy for Hermes, partial RN support, and it still needs our own
    session/crash semantics. The data contract is OTLP either way, so it stays
    swappable.
- (B) **A vendor SDK** (Sentry/`sentry-expo`).
  - For: mature native crash capture and symbolication.
  - Against: the data leaves forge's pipeline, so `obs check --client` and
    issues tied to releases go blind, and it makes forge choose a vendor for the
    user. It stays a documented path: the user owns it and points it at their
    own vendor.
- (C) **Recommended:** a small forge exporter in the runtime package over
  OTLP/JSON.
  - It is production from day 0 and drops into the existing ClientApp, client
    key and `obs check --client` contract, with no new backend surface.
  - The cost is owning a small exporter. It deliberately mirrors the skill's
    recipe, which already defines the semantics `obs check` needs.

**Semver.** A minor web-runtime release (new entry). New owned templates. No
KCL change: `Frontend.telemetry` stays refused for `rn`
(`kcl/schema.k:6083`), because the mobile app's telemetry declaration is
`forge.ClientApp`.

**Slices.** T1 is split across the runtime publication boundary (T1a and
T1b); dependencies below that name T1 mean both. The runtime version and
published scaffold floor are maintained by the release train, never bumped by
hand to refer to an unpublished dependency.

| ID  | Content                                                                                                                      | Size    | Depends       |
| --- | ---------------------------------------------------------------------------------------------------------------------------- | ------- | ------------- |
| T1a | Runtime `/native-telemetry` (errors, fatal, sessions, bounded flush); publish through the existing web-runtime release train | M       | —             |
| T1b | Owned `telemetry.ts` + `_layout` call + Metro `/_otel` dev relay + token guard test; device proof                            | M       | T1a published |
| T2  | the app's own span for each RPC; a `forge obs` trace shows app → API                                                         | S       | T1            |
| T3  | Hermes source-map BuildOutput + push + CP symbolication                                                                      | M (+CP) | T1, B2        |
| T4  | native crash plugin (MetricKit / ApplicationExitInfo)                                                                        | M       | T1            |

**Verify.**

- **T1:**
  - Jest for exporter batching, flush, fatal path and session id.
  - Device: `forge env up dev`. Throw from a button on the iOS sim and the
    Android emulator. Confirm the ERROR appears in local ClickStack
    (`forge obs issues dev --platform react-native`) and that a
    `session.start` is counted. Force a fatal, relaunch, and confirm
    `obs check dev --client <app>` counts a crashed session (INCONCLUSIVE
    `low_adoption` is expected at n=1).
  - Bundle check: `npx expo export --platform ios` and assert no `@hyperdx`
    and no DOM telemetry strings in the bundle.
- **T2:** one trace id across the app span and the API span.
- **T3:** symbolicated stack in `obs issues` for a release build.
- **T4:** a native `abort()` reported on next launch.

---

## Phase 2 — Stages, shipping and store requirements

### A1. A separate app per stage

**Today [v].** The scaffold writes one ID, `com.<project>.<frontend>`, into a static
`app.json` and into every env's `ClientApp`. Staging and production are therefore the
same app to a phone and to the stores.

**Design.**

- New scaffolds declare the stage's ID on each env's `ClientApp`: `.dev`, `.staging`,
  and the bare ID for `prod`. `ClientApp` is already per env, so there is no new field.
- `app.json` becomes `app.config.ts`, which reads the ID, name and icon for the stage
  from the build environment that C1 fills from the `ClientApp`. KCL is the one source.
- The sign-in redirect and the association files already derive from `app_id`, so they
  follow the stage.
- **Existing apps keep their ID.** Changing a shipped ID makes a new app, so nothing
  rewrites it. A guide covers adding a staging ID beside it. `app.json` keeps working.

**Size and verify.** **M**. Device: dev and staging installed together, each signing in
to its own backend.

### C1. Per-env native build config, declared once in KCL

**Today [v].**

- RN reads build-time `EXPO_PUBLIC_*`:

  - `EXPO_PUBLIC_API_URL` beats the generated `DEV_API_URL`
    (`src/lib/connect.ts.tmpl:13`, `apiurl_gen.ts.tmpl`);
  - `EXPO_PUBLIC_FORGE_HANDOFF_REDIRECT` and `FORGE_UNIVERSAL_LINK`
    (`auth/context.tsx.tmpl:43-44`);
  - `MOCK_API`, `USE_RN_FETCH` and `FORGE_DEVLOG_ORIGIN`.

  Nothing per env sets them for a store build.

- Web gets `runtime_config` resolved per env (`forge.WorkloadURL`,
  `kcl/schema.k:5085-5131`) into `config.js` (`window.__FORGE_CONFIG__`,
  `pkg/deploy/runtimeconfig.go:12-33`). It is written after the build, so one
  release is promoted by digest across envs.

**Design.**

- An `rn` Frontend's per-env values are declared in KCL with the primitives that
  already exist: `env_vars` with `forge.EnvVar{frontend_url|…}`, and a
  `WorkloadURL` for the API.
- Forge resolves them at **build** time into the `EXPO_PUBLIC_*` environment of:
  - the dev Metro process (`forge env up`);
  - the app's `ShellBuild` (B2).
- forge derives these keys when they are unset, the same "derive only if unset"
  rule as `_handoff_env`:
  - `EXPO_PUBLIC_API_URL` (API WorkloadURL);
  - `EXPO_PUBLIC_FORGE_UNIVERSAL_LINK` and the handoff redirect (from the
    ClientApp);
  - `EXPO_PUBLIC_FORGE_OTEL_ENDPOINT` (Reliant Cloud: from the client-key
    endpoint; else from a declared relay).

**Why not runtime config.**

- (A) **Runtime document fetched at launch.** Serve a JSON twin of `config.js`
  from the site or the broker, so a binary is promoted across envs like web.
  Rejected as the default:
  - it is a chicken-and-egg problem (the app needs a URL to fetch its URL);
  - store binaries are per env anyway (different signing, store tracks, and a
    ClientApp per env, `kcl/schema.k:9811` "This declaration is per env");
  - it adds a launch-time network dependency and an offline failure mode.
- (B) **expo-updates channels per env.** That is the user's tool for "change
  without a store rebuild". forge records it (P3) and does not replace it.
- (C) **Recommended:** declared per env, resolved at build. It is declarative,
  has one source of truth with web (`WorkloadURL`), and invents no mode.
- A JSON runtime document (A) stays an additive option for values that must
  change without a release (feature flags, a maintenance banner). It is
  deferred to an open question.

**Semver.**

- Additive: forge only derives keys the author left unset.
- **[u]** Confirm whether `frontendBuildEnv` (`internal/cli/deploy.go:3232`) or
  `forge env up` already passes `env_vars` for `type = "rn"`. If not, applying
  declared `env_vars` to rn frontends is new behaviour on an existing field.
  It is benign, because they were declared to be used.

**Size and verify.**

- Size **M**.
- KCL render fixtures per env.
- Device: point the staging ClientApp at a staging API and confirm the app calls
  it with no hand-set env.

### B0. Release one app on its own

iOS and Android ship different builds on different days, so one env must be able to
release one of them. `forge env deploy --target <app>` does this and records the scope
**[v]**. A release cut with `forge release compose` refuses `--target`
(`internal/cli/release_compose_deploy.go`) **[v]**. Decide in this slice how those
releases ship one app, and make `forge env status` show each app's own build. Size
**M**, and it comes before B2. The `adopt/mobile-app` skill's "one env per platform"
advice is rewritten here.

### B1–B2. forge orchestrates EAS/Xcode/Gradle; it never replaces them

**What web gets [v].**

- `forge env deploy` builds the frontend (`buildFrontend`,
  `internal/cli/build.go:2783`).
- Static trees are staged at `<bucket>/releases/<digest>/`, and promotion
  re-points `live/` (`internal/deploytarget/staticsite.go:28-45`).
- Hosted bundles are OCI by digest (`pkg/hostedbundle`).
- Every deploy is a release judged by `obs check`.

**What already exists for mobile [v].**

- `forge.platforms.testflight.Upload` (`xcrun altool --upload-package
$FORGE_ARTIFACT_FILE …`, `kcl/platforms/testflight.k`).
- `forge.platforms.googleplay.Upload` (`fastlane supply --aab=…`,
  `kcl/platforms/googleplay.k`).
- `forge.ShellBuild` + `forge.BuildOutput{path, version_cmd, uri_cmd,
sbom_from}` (`kcl/schema.k:3895-3985`): forge hashes the `.ipa`/`.aab`,
  records it in the release and uploads exactly those bytes.
- `forge release record` (`internal/cli/release_record.go`) for version-only
  records (EAS Update: `ver+build.updateid`).
- There is no `eas.json`, `expo-updates` or `runtimeVersion` anywhere in
  templates or code (rg).

**Design.**

- **B1 — owned build config and a version contract.**
  - The RN scaffold writes an owned `eas.json` with build profiles named after
    the project's envs, each `"distribution": "store"`.
  - Each profile sets `"env"` only for what C1 does not inject.
  - The version of record is `<expo.version>+<ios.buildNumber |
android.versionCode>`, read by `version_cmd = ["npx", "expo", "config",
"--json", "--type", "public"]` through a tiny owned script. That is Expo's
    own tool, so forge does not parse `app.json` itself.
  - The **same string** is what `native-telemetry` stamps as
    `service.version`. One forge test asserts the two derivations agree,
    because `obs check --client` joins on it.
- **B2 — the app as a workload.**
  - `forge scaffold frontend --kind rn` (or a flag on it **[u]** naming TBD)
    writes, per env, a `tool` workload for each platform. Its
    `build = forge.ShellBuild{cwd = "frontends/<app>", cmd = "eas build
--local --non-interactive --platform ios --profile <env> --output
build/<app>.ipa", outputs = [forge.BuildOutput{path, version_cmd,
sbom_from}]}` is bound to `forge.platforms.testflight.Upload` /
    `googleplay.Upload`.
  - It is written commented out or in non-dev envs only, so `env up dev` never
    runs a store build.
  - `forge env deploy <env>` then builds with the user's EAS/Xcode/Gradle,
    records the bytes and uploads them.
  - Afterwards: `forge obs check <env> --client <app> --build N --wait`.
- **Where builds run.** An iOS build needs macOS; Android builds on Linux. A Linux CI
  job cannot deploy the iOS app, so the scaffold's CI example runs that step on a macOS
  runner, and Expo's cloud build stays a supported choice for teams without a Mac. The
  deploy refuses early, naming both options, when neither is available.
- **B2 is two steps for `prod`:** upload to testers, then release that same build to
  the store with a staged rollout. The upload presets cover the first step **[v]**. How
  the second is recorded is B2's first design question **[u]**.
- Over-the-air updates are P3, in Phase 3.

**Alternatives argued.**

- (A) **A `forge mobile build|submit` verb wrapping EAS.**
  - Rejected: it stands in for EAS, adds a permanent public surface (verb,
    flags, exit codes, `--json`), and duplicates `ShellBuild`/presets that
    already record and upload bytes.
- (B) **EAS cloud builds + `eas submit`.**
  - Allowed, but not the default. forge can only record bytes it holds. A
    cloud build is wired as `cmd = "eas build --wait --json … && ./scripts/fetch-artifact.sh"`,
    which downloads into the `BuildOutput` path.
  - `eas submit` can replace the upload preset with an `OnExternal` deploy
    command. The choice of upload tool stays the user's.
- (C) **Recommended:** `eas build --local` in a `ShellBuild` and the existing
  upload presets. The bytes are local and hashed, the release names exactly what
  shipped, and nothing new enters the public surface beyond scaffold output.

**Semver.** New scaffold output and owned files, plus possibly one additive
scaffold flag (golden `internal/cli/testdata/command_surface.txt` updated). No
new verb, and no change to presets or `release record`.

**Slices and size.**

- B1 **S**: `eas.json`, the version script and the agreement test.
- B2 **M**: scaffold, KCL, skill updates (`adopt/mobile-app` "Rung 2", `deploy/external`).

**Dependencies.** A1 → C1 → B2 (a store build needs its stage's ID and API URL). B0,
B1 → B2.
B2 → T3.

**Verify.**

- KCL fixtures render the workload and preset per env.
- `forge env deploy <env> --plan-only` shows the build and upload.
- Machine check with real tools, macOS with Xcode:
  - `forge env deploy staging --target <ios app>` runs `eas build --local`;
  - the release ledger lists the `.ipa` sha256 and version;
  - the upload is pointed at a TestFlight sandbox app, or stubbed with
    `--plan-only` if no Apple account is available. Report which.
- Android: the same with an `.aab` against Play's internal track.
- Device: install the store build on a physical phone from TestFlight or Play internal
  testing (a signed `.ipa` does not run on a simulator). Confirm the app
  talks to the env's API, and that its telemetry carries `service.version` equal
  to the recorded version.

### V1. Retiring old versions

People keep an old app version for months, so a backend has to support it or ask for
an update. Web already has this: `skew.min_client_release` refuses a caller older than
the floor (`pkg/serverkit/release.go`) **[v]**. The app's interceptors include that
handshake, but the app is given no release to send **[v]**, and a caller that names no
release is never refused.

- C1 gives the build its release and sequence, and the app sends them. The app and its
  API are different origins, and the handshake is same-origin by default **[v]**, so the
  scaffold turns on sending it cross-origin.
- A refusal shows an owned "Update required" screen linking to the store.
- The floor is raised only once the stores offer the newer build, and the screen must
  never trap a user who is offline or whose store has not caught up.
- API changes stay compatible with every version above the floor. A blocking screen is
  not a substitute for that.
- **[u]** whether one floor can serve web and mobile releases together, or each app
  needs its own.

Size **M**. Depends on C1 and B1. Verify with an old build against a raised floor, on
both platforms.

### P1. Store requirements

What a store checks before it accepts any app, so forge should not leave each team to
discover it at review:

- **Account deletion.** Apple requires an app that supports account creation to let
  people start deleting the account inside the app. The login broker has no such route
  **[v]**, so forge cannot currently meet this for its own sign-in. Add a broker route
  and an owned screen, with a hook for the project to delete its own data. An app with
  its own auth provider handles this itself.
- **App icon and splash screen.** The scaffold configures neither **[v]**. Add neutral
  placeholders per stage, and refuse a `prod` build that still uses them.
- **Other social sign-in.** An app offering social sign-in on iOS may also have to offer
  Sign in with Apple. Document it, and confirm the current guideline **[u]**.
- **Privacy declarations.** T1 collects data, so its privacy manifest entries ship with
  it. The store forms stay the developer's.
- **A checklist skill** for what forge cannot do: store records, export compliance,
  review notes and a demo account.

Size **M**. The broker route is security-sensitive and is its own PR.

**Exit for Phase 2:** the fresh app and the adopted app each reach TestFlight and Play
internal testing for staging and for production through `forge env deploy`, and the
production build that testers used is the one released. This needs real Apple and Google
test accounts.

---

## Phase 3 — Opt-in capabilities

Common across many kinds of app, but not all. Each is off by default and adds no
dependency or permission until it is turned on.

| ID  | Capability                                                                                                                                                                                            | Size | Depends |
| --- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---- | ------- |
| P2  | **Push notifications.** A `forge/pkg/push` sender for Apple and Google, device registration tied to the signed-in user, and removal on sign-out. Payloads carry IDs, not content.                     | L    | A1      |
| P3  | **Over-the-air updates.** The user's `expo-updates` tool. Updates are signed, only reach a build with matching native code, roll out in stages, and are recorded with `forge release record`.         | M    | B2, T1  |
| P4  | **Photo and file upload.** A skill and example using `forge/pkg/blobstore` uploads with Expo's pickers.                                                                                               | S    | —       |
| P5  | **Live streams that survive backgrounding.** Today a dropped stream is not resumed (`src/lib/query-lifecycle.ts`) **[v]**. Add a small reconnect helper; replaying missed events stays the API's job. | S    | —       |
| P6  | **Other auth providers on native.** The runtime has Auth0, Clerk, Firebase and Supabase adapters. Test and document each on React Native **[u]**.                                                     | M    | —       |

Live Activities, widgets and chat interfaces are left to the app.

---

## Phase 4 — Native component set

**Web [v].**

- 56 Tailwind v4 components in `pkg/components/components/ui`, copied per
  frontend (`installCoreComponents`, `internal/generator/frontend_gen.go:563`).
- Tested by type-contract, lint/a11y and visual tests (`pkg/components/library_*_test.go`).
- CRUD pages import alert_banner, button, filter_bar, input, key_value_list,
  label, modal, page_header, select, skeleton_loader and textarea, plus
  shared-web entity-name, entity-picker and status-badge.

**Native [v].**

- 10 primitives (`pkg/components/native/library.go:41-52`) with hand-copied hex
  tokens (`tokens.ts:9-12`).
- Copied into `packages/ui-native` **only in the workspaces layout**
  (`internal/generator/frontend_workspaces.go:894-918`). A non-workspace RN app
  uses raw `react-native` (`app/index.tsx.tmpl:33`).
- The tests are Go embed tests only.
- The `ui-native-package` skill says "It is not a design system" and lists
  DataTable, FilterBar, Modal and others as **not ported**.

**Design.**

- **N1 — one install path and a test harness (refactor first).**
  - Copy the native library into a non-workspace app too (`src/components/ui/`),
    through the same function that writes `packages/ui-native`, so generated
    screens have one import surface in both layouts.
  - Add a Jest + `@testing-library/react-native` render test per primitive,
    plus a type-contract test like web's.
  - Add a **token drift test**: native `tokens.ts` values equal the web
    `@theme` values in the shipped CSS templates. This uses one table in
    `pkg/components` as the oracle. A test is chosen over generating both
    files because generating them would change two owned web templates and need
    codemods for no user gain.
- **N2 — the CRUD minimum set.** It needs no new native dependencies; every
  component is RN core + safe-area:

  - AlertBanner;
  - Textarea (Input `multiline`);
  - Select (RN `Modal` + `FlatList` sheet);
  - EnumSelect;
  - EntityPicker (searchable sheet over the referent's List hook);
  - EntityName;
  - StatusBadge / Badge;
  - KeyValueList;
  - SkeletonLoader;
  - EmptyState;
  - SearchInput / FilterBar;
  - ListRow;
  - ConfirmationDialog;
  - Toast host (subscribes to the shared `emitToast` bus).

  Each gets accessibility props (role, label, hitSlop ≥ 44pt) asserted in its
  test. Date and time fields use an ISO text input first. A platform picker
  (`@react-native-community/datetimepicker`, in the Expo matrix **[u]**) is an
  opt-in follow-up.

- **N3 — rewrite the `ui-native-package` skill.** It becomes "the primitives
  plus the CRUD set; FlatList, not DataTable; Tabs/Drawer are expo-router's;
  outgrow to Tamagui/Unistyles/NativeWind when you need a design system".

**Alternatives argued.**

- (A) **Grow forge's own primitives (recommended).**
  - No dependencies, copy-in and owned like web. forge keeps withholding a
    visual identity, and nothing churns per SDK.
- (B) **NativeWind (+ react-native-reusables, shadcn-style copy-in).**
  - For: the same `className` idiom as web, and tokens shared through Tailwind.
  - Against: Babel/Metro integration that breaks across SDK bumps (the pinned
    Expo matrix makes this a recurring cost), and it imposes a styling system
    on every app.
- (C) **Tamagui/Unistyles.**
  - A real design system, but a mode decision forge should not make for the
    user. The skill keeps pointing at it as the outgrow path.

**Semver.**

- `pkg/components/native` is Go `pkg/`, a public surface. Only additions are
  made: new registry entries, and `Primitives()` keeps its contents.
- The copied components are owned. New ones are written if missing, so adding
  them to existing projects is opt-in through `forge project rescaffold` or
  `forge component add` **[u]** (confirm a native add path exists; otherwise
  N1 adds it to the existing component verb).

**Slices.**

- N1 **M**.
- N2 **L** (~14 components with tests), splittable in two PRs:
  - inputs (Select, EnumSelect, EntityPicker, Textarea);
  - display (the rest).
- N3 **S**.

**Verify.**

- Jest render and a11y tests per component.
- `task test -- ./pkg/components/...`.
- Device: a dev-only `app/__forge/components.tsx` gallery (`__DEV__`-guarded,
  so it is dropped from production bundles, the same precedent as devlog,
  `_layout.tsx.tmpl:12-17`). Check it on the iOS sim and the Android emulator
  in light and dark mode, with the largest dynamic-type setting and with
  VoiceOver/TalkBack focus order.

---

## Phase 5 — Generated CRUD screens and nav

**Web [v].**

- `generateFrontendPages` (`internal/cli/generate_frontend_pages.go:99`) takes
  the proto CRUD entities (`codegen.ExtractCRUDEntities` filtered by real entity
  definitions, FK referents, and the `routes` allowlist).
- It is gated to `nextjs`/`vite-spa` (`:130-133`) and switched by
  `pageLayoutForKind` (`~:536-596`). The templates are
  `internal/templates/frontend/pages/*.tmpl` and `vite-spa-pages/*.tmpl`.
- Pages are **scaffold-once**.
- Nav is `generateFrontendNav` (`generate_frontend_nav.go:45`). It writes
  Tier-1 per-entity `src/lib/nav-routes/<slug>_gen.ts` and
  `dashboard-tiles/<slug>_gen.tsx`, gathered by `import.meta.webpackContext` /
  `import.meta.glob`.
- RN gets generated hooks already (`isHookFrontendType`,
  `generate_frontend_hooks.go:326`) but only `apiurl_gen.ts` from nav
  (`generateReactNativeFrontend`, `:438-461`, "RN scaffolds carry no
  nav/dashboard/runtime").

**Design.**

- **R1 — refactor first: static registries and a per-kind page layout.**
  - Nav (and mocks, K1) registries become a generated **static barrel**
    (`nav-routes/index_gen.ts` importing each `<slug>_gen.ts`). The generator
    already knows the entity set, so no bundler glob is needed.
  - Metro has no `import.meta.glob`. `require.context` exists in Expo's Metro
    because expo-router uses it **[u]**, but it is a bundler-specific
    experimental feature.
  - Recommendation: static barrels for **all** kinds. The web Tier-1 registry
    files keep their export shape, so the owned `nav.tsx`/`dashboard.tsx` are
    untouched, and one mechanism replaces three.
  - Alternative: static barrels for RN only. That is less churn, but keeps two
    mechanisms.
  - Also turn `pageLayout` into the one per-kind table (templates + path funcs
    - component import base), and route the scattered kind checks through `config` frontend-kind helpers where touched. Do not rewrite the
      rest.
- **R2 — list and detail screens.**
  - Templates in a new `internal/templates/frontend/react-native-pages/`:
    - `app/(app)/<slug>/index.tsx`: FlatList over the List hook, pull to
      refresh, infinite scroll on `page_token`, SearchInput, StatusBadge,
      EntityName;
    - `app/(app)/<slug>/view.tsx?id=…`: KeyValueList, Edit and Delete with a
      ConfirmationDialog.
  - **Route shape `view?id=`**, not `[id]`:
    - the scaffold's `build` script is an Expo web static export
      (the native-sdk migration guide), and `[id]` needs `generateStaticParams`
      there, exactly the Next.js trap;
    - query-id routes are also what Next uses
      (`src/lib/entity-routes.ts`), so a universal link can deep-link the same
      path on web and mobile;
    - move `entity-routes.ts` into `shared/` so both kinds import it.
  - Alternative: `[id]`, which is native-idiomatic. Rejected for those reasons.
- **R3 — create and edit screens.**
  - Forms from the entity's fields with the native Input, Textarea, Switch,
    Select, EnumSelect and EntityPicker.
  - Validation reuses the zod schema dialect the web pages use (frontend
    package.json `forge` block, `generate_frontend_pages.go:161`).
  - Evaluate reusing `mocks/entity-descriptor.ts.tmpl` as a platform-neutral
    field model in `shared/` rather than duplicating field logic in two template
    sets (refactor-first; decide in R1).
  - Read-only and computed fields render read-only, matching the web
    templates' masks (`frontend_pages_mask_test.go`).
- **R4 — nav and home.**
  - The owned `app/(app)/_layout.tsx` is a Stack with a "Browse" home that lists
    the registry's entities. It uses no new native dependencies: Tabs and Drawer
    pull in gesture-handler/reanimated, and choosing them is the user's starter
    rewrite.
  - Sign-in (`app/sign-in`) and the callback stay outside the `(app)` group's
    AuthGate.

**Existing apps.**

- Pages are scaffold-once, so births in an existing RN app would add routes
  unasked on the next `forge generate`. They could also collide with the user's
  own `app/` tree.
- **New** RN frontends get pages by default.
- **Existing** ones get none until they opt in: set `routes` in the frontend's
  package.json `forge` block or KCL `Frontend.routes`. This reuses the existing
  allowlist primitive (`routeFilterFor`, `:148`) with an absent-means-none
  default for RN frontends born before the feature. Read the birth ledger in
  `.forge/scaffolded/`; do not invent a new flag.
- The generator also refuses to write into a route path a user file already
  claims, and reports it the way `reportStaleFrontendRouteDirs` does.

**Semver.**

- Additive templates and generation.
- The existing-app default keeps today's behaviour.
- `routes` semantics are unchanged for web.

**Slices.**

| ID  | Content                                                                              | Size | Depends          |
| --- | ------------------------------------------------------------------------------------ | ---- | ---------------- |
| R1  | static registry barrels (all kinds), per-kind `pageLayout`, `entity-routes` → shared | M    | —                |
| R2  | RN list + detail templates, gate lifted for `react-native`                           | M    | R1, N2 (display) |
| R3  | RN create + edit, field model, zod                                                   | L    | R2, N2 (inputs)  |
| R4  | `(app)` group, Browse home, nav registry consumption                                 | S    | R1, R2           |

**Verify.**

- Mirror the web tests for RN: `generate_frontend_pages_test.go`,
  `_routes_test.go`, `_fk_test.go`, `_fields_test.go`,
  `frontend_pages_mask_test.go`, `frontend_pages_guards_test.go` and
  `page_scaffold_prettier_test.go`.
- Plus an RN `tsc --noEmit` and `expo export --platform ios,android` over a
  generated multi-entity fixture project, run in `task test` (gated with
  `testkit.Slow`).
- Device: on a scaffolded project with two entities and an FK, on the iOS sim
  and the Android emulator, run list → detail → edit → save → back.
  Then create with the FK picker, delete with confirm, pull to refresh, and
  infinite scroll past one page (with seeded data, `forge db seed apply`).
  Also open a universal link to `view?id=` from cold start.

---

## Phase 6 — Mock data and scenarios

**Web [v].**

- `EmitFrontendMockSurface` (`internal/generator/frontend_mocks.go`) writes
  `src/mocks/<entity>_gen.ts`, scenarios and the Connect mock transport
  (`src/lib/mock-transport_gen.ts`, no MSW), gathered by bundler globs.
- Production exclusion is an env flag plus a literal dynamic `import()`, so the
  bundler makes a lazy chunk (`vite-spa/src/lib/connect.ts.tmpl:105-166`,
  `nextjs/.../connect.ts.tmpl:109-185`).
- The per-env runtime `fixtures` field is web-only (`kcl/schema.k:6068`).
- RN is excluded by `frontendKindHasMockSurface` (`frontend_gen.go:73-79`).
  The reason given is that its `connect.ts` never references the mock
  transport and Metro would bundle the fixtures.

**Design (K1).**

- The mock surface's registries become static barrels (R1).
- RN `connect.ts` gains a mock branch,
  `if (process.env.EXPO_PUBLIC_MOCK_API === "true" || … "hybrid") { const { createMockTransport } = require("./mock-transport_gen"); … }`.
  `babel-preset-expo` inlines `EXPO_PUBLIC_*` at build and the minifier drops
  the dead branch **[u]: verify with an export**. This is the same pattern as
  the `__DEV__` devlog require.
- **Belt and braces:** the Metro `resolveRequest` (already customised) maps
  `mock-transport_gen` and `src/mocks/**` to `{type: "empty"}` whenever
  `NODE_ENV === "production"` and the flag is off. Fixtures cannot ship even if
  a user imports them elsewhere.
- **The guard that matters:** a forge test exports a production bundle of the
  template app with mocks off and asserts that no fixture marker string appears
  in it. It exports again with mocks on and asserts that the marker is present.
- **K2 — scenarios on device.**
  - `EXPO_PUBLIC_FIXTURES_SCENARIO` picks a scenario at build.
  - A `__DEV__`-only `app/__forge/scenarios.tsx` switches scenarios live in dev
    builds (it resets the query cache).
  - The KCL `fixtures` check stays web-only: a store binary has no runtime
    config document. Relaxing it would be additive later if C1's deferred
    runtime document ever lands.

**Alternatives argued.**

- (A) **Platform extensions** (`mock-transport.native.ts` stub).
  - Does not separate dev from prod, so it is rejected.
- (B) **A separate dev entry point/app variant.**
  - Doubles the app config and fights expo-router's single entry.
- (C) **Recommended:** build-time flag + DCE + an empty-module resolver guard +
  a bundle-absence test.

**Semver.**

- Additive.
- `FrontendTypeHasMockSurface` is internal, so widening it is free.
- `connect.ts` is owned, so existing apps get the branch through
  `forge project rescaffold`, and the playbook explains it. This is a new
  feature, not a fix, so no codemod.

**Slices.**

- K1 **M** (depends on R1).
- K2 **S** (depends on K1).

**Verify.**

- The bundle-absence test above.
- `generate_frontend_mocks_test.go` RN cases.
- Device: `EXPO_PUBLIC_MOCK_API=true forge env up dev` with no backend. The
  CRUD screens (R2) render default-scenario data on both simulators, and
  switching to an "empty" scenario shows EmptyState.

---

## Dependency graph

```
T1 ─> T2, T4
A1 ─> C1 ─┐
B0 ───────┼─> B2 ─> T3 (+ control-plane), P3
B1 ───────┘
C1, B1 ─> V1
A1 ─> P2
N1 ─> N2 ─┬─> R2 ─> R3
R1 ───────┴─> R2 ─> R4
R1 ─> K1 ─> K2
```

- **To "a real production app"**: T1, then A1 → C1 → B2 with B0 and B1, plus V1 and P1.
- **Can start together:** T1, A1, B0 and P1's broker route touch different areas.

## How the work lands

- **One PR per slice, from `main`.** Start a dependent slice after the one below it
  merges. Never put these PRs in a GitHub Stack: the pipeline cannot merge them.
- **Changes needing the control plane ship there first.** forge refuses a control plane
  without the capability.
- **Each slice names its upgrade path** for existing apps: a codemod, a guide, or a
  statement that nothing changes. The guide goes under the release that will ship it.

## Testing

- **While working:** only the packages, tests or KCL fixtures the slice touches.
- **Full suites** only for a change that reaches across many packages or a shared
  generator, or as the last check before merging, and say why.
- **Device checks [v, merged tree]:** Maestro flows live in
  `scripts/mobile-device/flows/`; `scripts/mobile-device/run.sh ios|android`
  scaffolds a fresh app, starts its dev stack, builds a Debug client and runs them.
  `.github/workflows/mobile-device.yml` schedules both platforms nightly at 08:47 UTC
  and on demand; Android also runs on pull requests matching its explicit path
  filter (RN templates, dev IdP, login broker template, KCL render and device lane).
  These files were absent at the reviewed PR head and arrived with the merge from
  main. The lane is warn-only, not a required regression gate; its presence is not
  evidence of a passing run. Before relying on it for a slice, record a successful
  run on both platforms and extend the flows for that slice's device assertions.
  The existing flows cover sign-in, session persistence after relaunch, sign-out
  and fresh credentials, plus Android force-stop during sign-in. Debug them on a
  local simulator first.
- **Not covered by simulators:** release builds, store uploads, push, camera and
  performance need a physical phone and real accounts. Record who ran each and on what.

## Recovery

- KCL changes are additive, and existing apps keep their ID and their `app.json`.
- Telemetry logic is in the runtime package, so a defect is fixed by a patch release.
- Codemods leave edited files alone, so a bad one is fixed by a corrected one.
- A bad store release: pause the rollout, then ship a fix with a higher build number.

## Open questions

1. **Accounts:** which Apple and Google test accounts can Phase 2 use? Its exit cannot be
   proven without them.
2. **Feature flags in an installed app:** is a small runtime config document wanted, or is
   an over-the-air update enough?
3. **Registries:** move web to static index files too (recommended), or only native?
4. **Control-plane work** for source maps and native crashes (T3, T4): who owns it, and
   when?
