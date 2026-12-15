---
name: observability/instrument/react-native
description: Instrument a React Native or Expo app for `forge obs` — what exists today (no forge SDK for React Native; forge-web-runtime's browser telemetry does not run there), JavaScript errors via ErrorUtils.setGlobalHandler sent as ERROR log records with exception.* through the fetch-only OTLP/JSON sender to a relay that holds the ingest token, release identity from expo-application or react-native-device-info, native crashes through the Swift and Android guides, product events, and the limits.
emit: both
applies: any
---

# React Native and Expo

The contract and the tiers are in `observability/instrument`. Be plain with the
user about where this stands:

- forge has **no React Native SDK**. `@reliantlabs/forge-web-runtime`'s
  telemetry needs a DOM and does not run in React Native; a forge-scaffolded
  Expo frontend gets no telemetry either (`frontend-runtime/telemetry`).
- OpenTelemetry has no official React Native SDK. What follows uses only
  `fetch` and the OTLP/JSON wire format, so it depends on nothing that might
  not run on Hermes.
- The app is a client: **the ingest token never goes in the bundle**. Send to
  a relay you run (`observability/instrument`, "Clients: the token never ships
  in an app").

Estimate: about an hour for JavaScript errors and events, plus the native
guides if you want native crashes.

## Tier 1: JavaScript errors as issues

Copy the fetch-only sender from `observability/instrument` ("A fetch-only
OTLP/JSON log sender") into the app as `telemetry.ts`, set its `resource`
from the app's identity, and point `flush` at the relay:

```ts
import * as Application from "expo-application";          // bare React Native: react-native-device-info
import { AppState } from "react-native";
import { flush, logError, resource } from "./telemetry";

const RELAY = "https://otel-relay.example.com";            // your relay, never the ingest edge
resource["service.name"] = "mobile";
resource["service.version"] = `${Application.nativeApplicationVersion}+${Application.nativeBuildVersion}`;
resource["deployment.environment.name"] = "prod";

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
  logError(isFatal ? "fatal js error" : "js error", error, errorGroup(error));
  void flush(RELAY, {});                                   // best effort before the app may die
  previous(error, isFatal);                                // keep React Native's own handling
});

AppState.addEventListener("change", (state) => {
  if (state !== "active") void flush(RELAY, {});          // flush when backgrounded
});
setInterval(() => void flush(RELAY, {}), 15_000);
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

JavaScript stacks from a release bundle are minified; forge does not apply
source maps for React Native. Keep the bundle's source map per build.

## Native crashes

A crash in native code (or the JS engine itself) never reaches `ErrorUtils`.
Add the native SDKs in the native projects and send them to the same relay:
`observability/instrument/swift` (MetricKit) and
`observability/instrument/android` (the agent's crash instrumentation). With
Expo, that needs a development build (`expo prebuild` or a config plugin),
not Expo Go. Use the same `service.name` and `service.version` on all three
layers so one build reads as one release.

## Tier 0: traces

Skip it at first. An app sends no SERVER spans, so it has no endpoints in
forge; a `traceparent` header you add to API calls (W3C format,
`00-<32 hex trace id>-<16 hex span id>-01`) lets the backend's spans carry a
trace id you can log on the client, which is most of the value.

## Tier 2: release health

Record each build CI uploads: `forge release record --env prod --version
1.4.0+412` (`deploy/record`). An over-the-air update (EAS Update, CodePush)
changes the JavaScript without changing the native build: append the update
id to `service.version` (`1.4.0+412.<update id>`) if you ship them, or the
issues of two bundles share one release. Then `forge obs issues prod --service
mobile --since-release <version>`. `forge obs check` stays INCONCLUSIVE for an
app (no SERVER spans; rollouts take days) unless a new issue fails it.

## Tier 3: product events

```ts
log("INFO", "workout logged", { "event.name": "product.workout_logged", "product.kind": "strength" });
```

Counts and categories only for sensitive data: no `user.id`, nothing the user
typed.

## What forge does not do for React Native today

No SDK, no source-map or native symbolication, no session or crash-free
metrics, no publishable ingest key. The recipe above is the honest minimum.
