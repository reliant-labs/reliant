---
name: migration-v1.49.0-native-sign-in
description: Give an existing Expo app native sign-in through the login broker's PKCE handoff — declare the app once as a forge.ClientApp, add the new broker config fields and the three owned-file changes (mountHandoff, the bearer branch of accessToken and logout), then the Expo side (handoff client, secure storage, a sign-in screen and guard, a transport that presents the session), the app.json scheme and bundle id, and the checks that prove each step.
relevance: migration
---

# v1.49.0 — Native sign-in for an Expo app

**Use when** an Expo frontend still ships the mock session (`src/lib/auth/session-provider.ts`
holding a fixture user) and the project's API has the login broker
(`internal/app/login_broker.go`, `forge skill load auth`). New scaffolds include all of
this; an existing app owns every file below and adapts it by hand.

**A project with no login broker** (born with no `--frontend`, so no `idp_*`/`oidc_*` config
fields, no `deploy/kcl/identity.k`) is given one when you scaffold its first Expo frontend
(`forge scaffold frontend <name> --kind mobile`): the broker's config fields, `identity.k`,
`idp-steps.yaml` and the identity in every env are written, and `forge generate` births
`login_broker.go`, wires the Sessions provider into `providers.go` (only while that file is still
the one forge birthed; an edited one is left alone, run `forge project rescaffold
internal/app/providers.go` after moving it aside) and writes the `auth_sessions` migration. With no
web frontend the broker then serves the built-in sign-in pages. Nothing is added to a project
created with `--auth-mode none` or `--disable sign_in`, one that pins its own `jwt_issuer`/`jwt_jwks_url`,
or one that already declares its users or the broker's fields: the scaffold says so and
`forge skill load auth/no-sign-in` is the by-hand path. A project that ALREADY has Expo
frontends but no broker follows `auth/no-sign-in` too: forge grows the broker only at the moment
the Expo frontend is scaffolded. Nothing here changes
the identity provider: no native application is registered, and no token the issuer
minted reaches the device.

**How it works.** The app asks the broker to start a PKCE handoff, opens the broker's
sign-in and consent pages in the system browser, and redeems the one-time code that comes
back for an opaque `fs_…` bearer session. The server renews the tokens behind it. Depth:
`forge skill load auth/handoff`.

## 1. Declare the app

Declare it once, on the Bundle (`deploy/kcl/<env>/main.k`). `app_id` is the app's iOS
bundle identifier, Android package **and** its sign-in redirect scheme, and **`sign_in = True`
is what signs the app in**: native sign-in is an explicit opt-in, so neither where the app
is declared nor its platform turns it on.

```
client_apps = [
    forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.mobile", frontend = "mobile", sign_in = True}
]
```

A frontend scaffolded as `--kind mobile` writes this declaration itself, in every env
(`_<frontend>_app`, `app_id` = `com.<project>.<frontend>`, the id its `app.json` carries,
`sign_in = True`). An Expo app scaffolded before v1.49.0 has none: add it by hand, with the
`app_id` equal to the `scheme` in `app.json`, or the handoff answers 404.

A `ClientApp` without `sign_in = True` is telemetry-only (and a deep-link target, with
`universal_link`): forge allowlists no redirect for it, serves no sign-in pages for it and
does not record it with a hosted identity. `redirect_path` without `sign_in = True` is a load
error. `Observability.client_apps` still works and is read too, with the meaning it always
had (telemetry only, unless the app sets `sign_in = True`); move it to `Bundle.client_apps`,
which does not depend on telemetry being on. Moving an app between the two lists never
changes whether it signs in.
Optional fields: `redirect_path` (default `/auth/handoff/callback`), `universal_link` (an
exact https URL the app claims; independent of `sign_in`), `apple_team_id`,
`android_cert_fingerprints`.

For an app with `sign_in = True`, `forge env up` then derives, for the identity's broker workload, `HANDOFF_REDIRECTS`
(`<app_id lower-cased, '_' as '-'>:<redirect_path>`), `HANDOFF_NATIVE_REDIRECTS` (the
universal links) and, when the env has no web frontend, `BUILTIN_AUTH_PAGES=true`. A value
you set on the workload wins. For the derivation to see `BUILTIN_AUTH_PAGES` unset, its config
field is `optional: true` (a project scaffolded earlier declares it without, and config_gen.k
then always sets it to `false`: add `optional: true` to the field, or set it on the workload). With `--device-host <ip>` it also sets `HANDOFF_BASE_URL` so
the device's browser reaches the broker.

## 2. The broker (owned: `internal/app/login_broker.go`, config proto)

Add to the config message the three optional fields (numbers 53–55; use the next free
ones if taken): `string handoff_native_redirects` (`HANDOFF_NATIVE_REDIRECTS`),
`string handoff_base_url` (`HANDOFF_BASE_URL`) and `bool builtin_auth_pages`
(`BUILTIN_AUTH_PAGES`); then `forge generate`. In `login_broker.go`:

- `mountHandoff(mux, redirects, nativeRedirects, baseURL string, builtinPages bool)`:
  pass `NativeRedirects: devidp.SplitHandoffRedirects(nativeRedirects)` to
  `devidp.HandoffConfig`, use `baseURL` as `AppBase` when set, and mount
  `devidp.NewAuthPages(name, base)`'s `HandleSignIn` at `devidp.SignInPagePath` and
  `HandleConsent` at `devidp.ConsentPagePath` when `builtinPages`. Skip the pages when the
  project has a web frontend serving `/auth/sign-in` and `/auth/handoff`.
- `accessToken`: accept `Authorization: Bearer fs_…` when there is no cookie (so
  `GET /auth/session` answers for a native client).
- `handleLogout`: after `b.revokeAtIssuer(ctx, tokens)`, when
  `info.Channel == session.ChannelHandoff && info.Approver != ""`, call
  `b.sessions.RevokeHandle(ctx, info.Subject, info.Approver)`: the app's sign-out also ends
  the browser session that approved it.

A scaffolded `login_broker.go` has all three; copy from one.

## 3. The Expo side (owned files)

Copy these from a freshly scaffolded Expo frontend, then adapt:

- `src/lib/auth/handoff.ts`, `browser.ts`, `pkce.ts`, `redirect.ts`, `session-token.ts`,
  `session-store.ts`, `guard.ts`: the protocol, the system-browser binding, PKCE over `expo-crypto`, the choice between
  the scheme and a universal link, the in-memory session the transport reads, the
  per-origin secure storage, and the sign-in route guard.
- `src/lib/auth/context.tsx` and `use-auth.ts`: `signIn()`, `logout()` and an `Identity`
  from the server; any change of account clears the query cache.
- `src/lib/connect.ts`: export `apiBaseUrl`, default the token getter to
  `getSessionToken()`, and emit `auth:expired` from `buildRuntimeInterceptors`' `onError`
  for `Code.Unauthenticated`.
- `app/sign-in.tsx` and the `AuthGate` in `app/_layout.tsx`; a Sign out button.
- Dependencies at the SDK 58 matrix: `npx expo install expo-crypto expo-secure-store expo-web-browser`.
- `app.json`: `"scheme"`, `ios.bundleIdentifier` and `android.package` all equal the
  `ClientApp.app_id`; add `"expo-secure-store"` and `"expo-web-browser"` to `plugins`.
  Changing a shipped app's bundle id makes it a different app in the stores: only do it
  before release, or keep the old id as `app_id` (and a `scheme` of its lower-cased form).

### Android: the Custom Tab stays in the app's task

`browser.ts` opens the sign-in with `openAuthSessionAsync(url, redirect, { createTask: false })`
(iOS ignores the option). expo-web-browser's default puts the Custom Tab in a separate
task that JS cannot close (Android has no `dismissBrowser`), so a tab left behind by an
app reopened from its launcher mid-sign-in, or killed while the tab was up, comes back
to the front on the next sign-in instead of loading the new authorize URL; the person
finishes the stale request and every retry fails with "The sign-in did not match this
request". In the app's task the redirect clears the tab (`MainActivity` is `singleTask`)
and each sign-in gets a fresh one. Trade-off: reopening the app from its launcher icon
mid-sign-in closes the tab and the sign-in reports cancelled; the recents screen keeps it
open. An existing app passes `{ createTask: false }` where it calls `openAuthSessionAsync`.

### Android: cleartext is Debug-only

A Debug build may talk to the dev stack's `http://` origin (the broker, the sign-in pages
and the API alike); the prebuilt `usesCleartextTraffic` is debug-only and must stay so.
An Android **Release** build refuses every `http://` origin (`CLEARTEXT communication to
<host> not permitted by network security policy`), so `--device-host` sign-in on Android
is a Debug-build loop; a Release build needs an `https://` origin. `forge env up` says so
when it prints the Release-build hint for an `http://` origin.

## 4. Checks

- `forge env up --device-host <lan-ip>`, then open the app: it opens the browser on
  `http://<lan-ip>:<port>/auth/sign-in`, then the consent page; **Continue** returns to
  the app signed in. Sign out, and the browser is signed out too.
- On physical iOS and Android devices, repeat against the deployed HTTPS API with
  a development build and the release build: start sign-in, consent, verify the OS
  opens this app and an authenticated API call succeeds. Sign out and repeat with
  another account; the previous account's data must disappear.
- On Android, abandon the Custom Tab via the launcher, retry sign-in, then repeat
  after killing/relaunching the app with a tab open. Also return via recents. A
  cancelled attempt must not install a session; the next attempt must open a fresh
  request and complete without a stale-tab/state mismatch.
- If either device check fails, stop distributing the affected build. Keep the API
  and broker running; do not widen the callback allowlist or disable state/PKCE
  checks. Confirm the installed build's scheme/app id (or verified universal link)
  matches its ClientApp and redirect allowlist; fix the app config, rebuild with
  `npx expo prebuild` and distribute a corrected binary (native link changes cannot
  be repaired by an OTA JS update). For Android stale tabs, retain
  `createTask: false` and `MainActivity`'s `singleTask`, close the abandoned tab,
  force-stop/relaunch the app and start a new attempt, never reuse the old callback.
  Re-run every device check before resuming distribution. Existing users can keep
  using the last verified build while the replacement rolls forward.
- Public apps must have no AuthGate or sign-in screen and use a no-op auth context:
  remove the gate and its imports from `app/_layout.tsx`, delete `app/sign-in.tsx`,
  and replace the provider in `src/lib/auth/context.tsx` with an AuthContext value
  whose identity is `{ authenticated: false }`, `isAuthenticated` and `isLoading`
  are false, and `refresh`, `signIn`, and `logout` are async no-ops. Remove its
  broker/storage imports and effects. Do not add a broker
  merely to make a public screen reachable.
- `pnpm typecheck && pnpm lint && pnpm test` in the frontend.
- A start the broker refuses (`redirect_uri is not allowed`) means the app id is not
  declared or `forge env up` has not been re-run since declaring it.
