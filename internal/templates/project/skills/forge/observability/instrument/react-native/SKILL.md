---
name: observability/instrument/react-native
description: Enable opt-in Expo and React Native telemetry for forge obs — the DOM-free native runtime, publishable ClientApp logs URL, JS errors and sessions, app build identity, adoption for existing apps, and what still needs native crash instrumentation.
emit: both
applies: any
---

# React Native and Expo

The contract and tiers are in `observability/instrument`. Expo scaffolds wire
`@reliantlabs/forge-web-runtime/native-telemetry` for launch sessions and
JavaScript errors. This entry does not load the browser SDK and does not record
native crashes, traces, replay, or console output. Collection is off until you
configure a logs endpoint.
- The app is a client: **the ingest token never goes in the bundle**
  (`EXPO_PUBLIC_*` values are public). On Reliant Cloud, declare it as a
  `forge.ClientApp` with `platform = "react-native"` and send to its
  publishable key's endpoint (`forge obs client-key prod mobile`); elsewhere,
  to a relay you run (`observability/instrument`, "Clients: the token never
  ships in an app").

Estimate: about an hour for JavaScript errors and events, plus the native
guides if you want native crashes.

## Expo scaffold: enable and verify

1. In the app's Expo build environment, set `EXPO_PUBLIC_FORGE_OTEL_LOGS_URL`
   to the **full logs URL** (`/v1/logs` included) from
   `forge obs client-key <env> <app>`, or to your relay's equivalent. Empty or
   `off` disables collection. Rebuild to change a published app's endpoint.
2. Set `EXPO_PUBLIC_FORGE_CLIENT_APP_NAME` when the declared app's name differs
   from the frontend's scaffolded name, and `EXPO_PUBLIC_ENVIRONMENT` to your
   environment name if the build does not already set it.
3. Launch the app and trigger a known JavaScript error on a test device. Check
   `forge obs issues <env> --platform react-native` and
   `forge obs builds <env> --client <app>` for the error and the installed
   build's session. A small test cohort can still be `low_adoption`.

**Existing Expo apps:** `forge fix native-telemetry-opt-in` lists the adoption
steps without changing owned files. Use runtime 0.14.10 or later and install
`expo-application` with `npx expo install expo-application`. Copy the small
`src/lib/telemetry.ts` adapter from a fresh scaffold, set its fallback service
name to your app name, and import and call `initNativeTelemetry()` in your root
layout after any dev-log setup. If you already own a global error handler,
report into the runtime from that handler rather than installing a second one.
The runtime README shows the lifecycle calls, default privacy behavior and
how to report rejections explicitly.

### Try it with local ClickStack

Use a disposable dev environment with the local collector running. Set
`EXPO_PUBLIC_FORGE_OTEL_LOGS_URL` to the Metro URL the device can reach, plus
`/__forge/otel/v1/logs`. Start `FORGE_NATIVE_OTEL_RELAY=1 forge env up dev --telemetry=local` with the
appropriate `--device-host` (iOS simulator: `127.0.0.1`; Android emulator:
`10.0.2.2`). Use the actual Metro port, not a guessed `8081`. This route
forwards only native JSON logs to the local collector, never to hosted dev
telemetry. It does not authenticate a device: use loopback or a trusted
network, not a public Metro tunnel. Existing apps adopting the local route
also need `forge-native-otel-relay.cjs` and its middleware hook from the
scaffold's `metro.config.js`; keep any middleware you already use.

Verify events in `forge obs`, not only in Metro's console. For a smoke test,
use a synthetic exception and an explicit, non-sensitive group when calling
the runtime; the default record does not include the exception message.

## Tier 1: manual sender for apps not using the runtime

Copy the fetch-only sender from `observability/instrument` ("A fetch-only
OTLP/JSON log sender") into the app as `telemetry.ts`, set its `resource`
from the app's identity, and point `flush` at the endpoint:

```ts
import * as Application from "expo-application";          // bare React Native: react-native-device-info
import { AppState } from "react-native";
import { flush, log, logError, resource } from "./telemetry";

// `forge obs client-key prod mobile` prints it (publishable: no authorization
// header); elsewhere your relay. Never the ingest token.
const ENDPOINT = process.env.EXPO_PUBLIC_OTEL_ENDPOINT!;
resource["service.name"] = "mobile";                       // the forge.ClientApp's name
resource["service.version"] = `${Application.nativeApplicationVersion}+${Application.nativeBuildVersion}`;
resource["app.build"] = `${Application.nativeBuildVersion}`;  // the build obs builds keys on
resource["deployment.environment.name"] = "prod";
// One session per launch: what crash-free sessions count.
resource["session.id"] = `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
// Every launch sends a record, the healthy ones too: a session is counted only
// when a record carries its id, and everything else below is an error.
log("INFO", "session start", { "event.name": "session.start" });
void flush(ENDPOINT, {});

function errorGroup(error: Error): string {
  // Adapt this predicate to your bundle's stack format; verify on a release build.
  const frame = error.stack?.split("\n").slice(1).find((line) =>
    /(?:src\/|app\/|index\.android\.bundle|main\.jsbundle)/.test(line)
    && !/node_modules\/|telemetry\./.test(line));
  // No usable frame: retain the failure identity, not one blanket "js error" group.
  // If messages contain ids or user input, replace this fallback with an app-owned
  // classifier of known failures before shipping.
  return `mobile.js:${error.name}:${frame?.trim() ?? error.message}`;
}
const previous = ErrorUtils.getGlobalHandler();
ErrorUtils.setGlobalHandler((error, isFatal) => {
  logError(isFatal ? "fatal js error" : "js error", error, errorGroup(error), isFatal);  // FATAL is a crash
  void flush(ENDPOINT, {});                                // best effort before the app may die
  previous(error, isFatal);                                // keep React Native's own handling
});

AppState.addEventListener("change", (state) => {
  if (state !== "active") void flush(ENDPOINT, {});          // flush when backgrounded
});
setInterval(() => void flush(ENDPOINT, {}), 15_000);
```

The explicit `error.group` above separates failures by type and application
frame, even though the log body is fixed. Verify that unrelated ordinary
`Error`s produce different groups; `exception.message` alone does not separate
them. Render-error boundaries should pass a meaningful failure-specific group
to `logError`, not a blanket group for the whole boundary.
Unhandled promise rejections do not reach `ErrorUtils` on every engine; wrap
async entry points (`useEffect` bodies, event handlers) or report from your
data layer's error callback.

**A fatal error may kill the app before the request finishes.** If losing
those matters, persist the queue (AsyncStorage) and send it on the next
launch; the sender's queue is in memory only.

JavaScript stacks from a release bundle are minified. File the bundle's
source map for each build, and its errors resolve to your source files and
functions and group by them:

```bash
npx react-native bundle --platform android --dev false --entry-file index.js \
  --bundle-output index.android.bundle --sourcemap-output index.android.bundle.map
forge obs client-symbols upload prod mobile --build "$BUILD" index.android.bundle.map
```

For Hermes, upload the composed map (`compose-source-maps.js`, which Expo and
the React Native Gradle plugin write for a release build) so bytecode offsets
resolve. The map's name says which bundle it is for (`index.android.bundle`,
`main.jsbundle`); upload both platforms' maps under the build. On Reliant Cloud
the grouping needs a control plane that reads them.

## Attestation and renewal

If the app declares attestation, `{}` in the `flush` calls above is **not**
sufficient under enforce. Expose the native Swift/Android attestation manager
through a native module. At every flush, await its expiry-aware session getter
and pass `{ "X-Reliant-Attestation": session }`; do not cache the first token
in JavaScript. If no valid session is available, keep a bounded persisted
queue under enforce rather than draining it into 401 responses. The native
manager must renew while the app remains active (and on foreground after
suspension), following the renewal loops in those guides. Native trace, log
and metric exporters must likewise replace headers when the session changes;
renewing only the JavaScript sender leaves native telemetry broken. Verify
both layers across expiry without a process restart.

## Native crashes

A crash in native code (or the JS engine itself) never reaches `ErrorUtils`.
Add the native SDKs in the native projects and send them to the same endpoint
(the app's one key, so every layer is stamped as the same app):
`observability/instrument/swift` (MetricKit) and
`observability/instrument/android` (the agent's crash instrumentation). With
Expo, that needs a development build (`expo prebuild` or a config plugin),
not Expo Go. Use the same `service.name`, `service.version` and `app.build`
on all three layers so one build reads as one release.

**One launch is one session only if every layer sends the same
`session.id`.** The native SDKs start sessions of their own, so with both
layers counting, each launch is two sessions and a crash marks only the one of
the layer it happened in: crash-free sessions read better than they are. Mint
the id once, in native code at launch, and hand it to JavaScript (a native
module, or the root view's initial props) to set as `resource["session.id"]`
instead of the random one above. If your native SDK cannot be given that id,
let the native layer own sessions: drop the JavaScript `session.id` and the
session-start record. JavaScript errors still arrive as issues; the native
crash instrumentation is then what marks a session crashed.

## Tier 0: traces

Skip it at first. An app sends no SERVER spans, so it has no endpoints in
forge; a `traceparent` header you add to API calls (W3C format,
`00-<32 hex trace id>-<16 hex span id>-01`) lets the backend's spans carry a
trace id you can log on the client, which is most of the value.

## Tier 2: release health per build

```bash
forge obs builds prod --client mobile                    # per build: sessions (one per launch), crash-free sessions, crashes
forge obs check prod --client mobile --build 412 --json  # PASS 0 / FAIL 1 / INCONCLUSIVE 2
```

A fatal JavaScript error (logged FATAL above) and a native crash (the native
guides) mark the launch's session crashed. `obs check --client` judges a
build by its adoption over `--window` (default 7d) against the app's
`release_health = forge.ClientAppReleaseHealth {...}` (crash-free sessions
0.99 and at most one point below the previous build, by default); fewer than
`min_sessions` (100) is INCONCLUSIVE `low_adoption`, which is not final:
check again, or `--wait`.

An over-the-air update (EAS Update, CodePush) changes the JavaScript without
changing the native build: put the update id in `app.build` and
`service.version` (`412.<update id>`, `1.4.0+412.<update id>`) if you ship
them, or two bundles read as one build. Keep the id after a `.`: builds are
ordered by marketing version (before the `+`), then build number, an update
after its binary and before the next binary, and updates of one binary by
when each was first seen, so `obs check --client` judges the newest update
against the one before it. Record each build or update CI ships,
for the release ledger: `forge release record --env prod --version
1.4.0+412` (`deploy/record`); then `forge obs issues prod --platform
react-native --since-release <version>`. Plain `forge obs check` (no
`--client`) stays INCONCLUSIVE for an app (no SERVER spans).

## Tier 3: product events

```ts
log("INFO", "workout logged", { "event.name": "product.workout_logged", "product.kind": "strength" });
```

Counts and categories only for sensitive data: no `user.id`, nothing the user
typed.

## What forge does not do for React Native

No SDK (the sender above is the honest minimum), no native symbolication for
the React Native layer beyond the native guides', and, unless the app declares
`attestation` (made from native code: the Swift and Android guides'
"Attestation" sections), no proof that telemetry sent with its publishable key
came from your app (a public credential: rate limits, the stamped identity and
revocation bound it).
