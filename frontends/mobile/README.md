# Reliant Mobile

Reliant's native Agents client. This frontend uses Forge's Expo scaffold, the
same Reliant API as the web app, and the TypeScript SDK's chat session. Metro
builds the SDK client from source against this app's generated descriptors; it
does not require a web build or a separate SDK release.

## Generated descriptors and resolution

Mobile's checked-in `src/gen` descriptors come from `buf.gen.yaml` in this
frontend, using the app's protoc-gen-es with relative `.js` import specifiers.
Forge generates the app-local hooks in `src/hooks`. Web has its own descriptor
and hook projection, including a separate control-plane tree. Metro resolves
`@reliantlabs/sdk/client` to `sdk/ts/src/client/index.ts` and the SDK source's
`#gen/` imports to mobile's `src/gen`; it does not use the SDK's published
`dist` or its standalone generated subset. That subset is intentionally filtered
and is not a parity target. The shared hooks also depend on each host's aliases,
transport and QueryClient, so matching source does not make them interchangeable.

For an optional, read-only source diagnostic from the repository root:

```sh
python3 scripts/check-mobile-descriptor-parity.py
python3 scripts/test-mobile-descriptor-parity.py
```

The reporter compares mobile descriptors by relative path against web excluding
`controlplane/`, and compares only overlapping hooks byte-for-byte. It reports
missing descriptors and content drift; host-only hook sets are expected. For
descriptors it ignores only the protoc-gen-es version/parameter header,
`// @ts-nocheck`, and `.js` on relative `from` imports. A match is not a
semantic compatibility or runtime-resolution guarantee. It never regenerates
or changes files, and is not part of the build or CI.

## Run on an iOS simulator

**Known limitation:** the current server's `/auth/session` accepts browser
cookies, not the native handoff bearer. Local Forge sign-in cannot currently
restore or validate a native session; the steps below do not resolve that server
limitation. The separately opt-in cloud preview uses a different authority.

From the Reliant checkout, with Xcode and CocoaPods installed:

```sh
env -u RELIANT_CONTROL_PLANE_URL task dev-up -- --device-host 127.0.0.1 -D mobile_sign_in=1
```

This starts the checkout's own local Reliant, Zitadel, web consent page and
Metro. The render option enables the Forge login broker on the dev web page
used for consent; the normal web dev default and hosted configuration are
unchanged. Use the **mobile Metro port** printed by `env up` below:

```sh
cd frontends/mobile
LANG=en_US.UTF-8 RCT_METRO_PORT=<metro-port> pnpm exec expo run:ios --no-bundler
```

If the native build still connects to port 8081, set `RCTMetroPort` on the
built simulator app's `Info.plist`, ad-hoc sign the app again, and reinstall it
with `xcrun simctl install`. Do not check in simulator builds, credentials,
or local ports. Stop only this checkout's stack with `task dev-down`.

Use a local account to sign in. Starting a chat needs a model available to
that account, and a connected machine for projects with a checkout. Check a
regular iPhone, iPhone Duo in both widths, and an iPad. The chat list and
conversation are separate at compact widths and side by side when both panes
fit, including when the window changes size. Verify that a selected chat stays
selected when the width changes and that the composer is reachable with the
keyboard up.

```sh
pnpm run typecheck
pnpm exec jest --runInBand
```

## Exercise questions, approvals, and notification taps

Answer a question in the conversation and check that its card clears. Approval
cards open the chat in the system browser, where the normal Reliant sign-in and
approval checks still apply. Forge supplies the local web origin as
`EXPO_PUBLIC_RELIANT_WEB_URL` when Metro starts. Hosted-auth builds pointed at
`https://api.reliantapi.com` default to `https://app.reliantlabs.io` when no web
origin is set. The app does not give the browser its native session.

The no-push pilot disables iOS remote notification entitlements. To exercise
simulator notification taps in a separate local test build, enable remote
notifications in the Expo plugin configuration first; do not use that override
for the pilot. In that debug build, open **Inbox → Allow simulator
notifications** and send a simulator notification while the app is in the
background. Use an existing chat ID that the signed-in account can open:

```sh
printf '%s\n' '{"aps":{"alert":{"title":"Reliant test","body":"Open chat"}},"body":{"path":"/c/CHAT_ID"}}' |
  xcrun simctl push booted com.reliant.mobile -
```

When more than one simulator is booted, use the target simulator's UDID in place
of `booted`. Tap once with the app in the background and once after terminating
it. An external URL in `body.path` must not navigate. This checks tap routing,
not remote delivery: Reliant's current push service sends browser Web Push,
not native iOS notifications.

There is no production build or App Store submission in this dev loop.

## First-party person sign-in prototype (local, review only)

This is a separate, explicit build-time choice: set
`EXPO_PUBLIC_RELIANT_PERSON_AUTH=true`, `EXPO_PUBLIC_API_URL=https://api.reliantapi.com`,
`EXPO_PUBLIC_SUPABASE_URL` to the trusted production Supabase HTTPS origin, and
`EXPO_PUBLIC_SUPABASE_PUBLISHABLE_KEY` to that project's `sb_publishable_` key.
These values are public client configuration, not service-role credentials. They
are fixed in the native bundle; changing the issuer changes the secure-store
namespace. Do not ship an unreviewed issuer or key. Person mode takes precedence
if both cloud flags are set; unset it to retain the existing read-only preview.
Local Forge handoff remains the default when neither flag is set.

Google sign-in opens the system browser and exchanges the returned code using
S256 PKCE. The Supabase project's redirect allowlist must separately include the
exact `com.reliant.mobile://auth/oauth/callback` URI (two slashes, unlike the
read-only broker callback). Registration is managed in Supabase. The
refresh token is held in device-only secure storage, isolated from Forge and
read-only preview sessions. Refresh rotates credentials, and sign-out removes
local state immediately with bounded best-effort server logout. Browser cookies
are not signed out. The app sends the person access token to the pinned Reliant
API; it does not grant access to arbitrary personal access tokens.

On iOS, Sign in with Apple uses the native sheet and exchanges Apple's identity
token and a one-time nonce with Supabase, with no browser or client secret. It
needs `com.reliant.mobile` in the Supabase Apple provider's client IDs, the Sign
in with Apple capability on the App ID, and a new native build.

Google, GitHub and Apple sign-in can create an identity even when Reliant setup is incomplete.
Mobile checks the control plane's existing onboarding status before opening the
workspace. Incomplete users finish setup on the web; unavailable checks can be
retried. No active machine is required to sign in.

## Internal store releases

Use the manual [Mobile internal release workflow](../../dev-docs/mobile-internal-release.md)
for signed TestFlight and Play internal builds from merged `main`. Start with
check mode; store credentials and signing are provisioned on dedicated runners.

## iOS export compliance

`app.json` sets `ios.config.usesNonExemptEncryption: false` so Expo prebuild
writes `ITSAppUsesNonExemptEncryption = NO` into the iOS app. The app relies on
Apple’s system APIs for HTTPS, Keychain, and the native cryptography used by
Expo. Revisit this declaration if iOS dependencies or encryption use change.
For a release check, inspect the app’s `Info.plist` in the archive rather than
editing the generated `ios/` directory.

## Reliant Cloud sign-in preview (review only)

The native preview is off by default. Local Forge sign-in continues to use
`/auth/handoff/*`; pointing a local build at the production API is not enough.
The preview uses the existing system-browser consent page with the public
`reliant-mobile` OAuth client, S256 PKCE, and the exact callback
`com.reliant.mobile:/auth/oauth/callback`. It does not require Associated
Domains, a client secret, or a native identity-provider SDK.

After a separately approved rollout, a native preview build needs
`EXPO_PUBLIC_RELIANT_CLOUD_AUTH=true` and
`EXPO_PUBLIC_API_URL=https://api.reliantapi.com`. The issuer is pinned to
`https://admin.reliantapi.com`. Roll out the additive Forge scope and database
constraint expansions before enabling the control-plane grant and the Reliant
API/web consent changes. Older API builds need not recognize the mobile grant;
keep the preview build off until all required services are in place.

The credential only reads chats, their history and live updates, and projects
visible to the signed-in person in the selected organization. The preview has
no writes, Inbox, native approval decisions, or native push. It validates the
session with the authority on restore, keeps the bearer in device-only secure
storage, and signs out the app without signing out the system browser. The
credential expires within 24 hours without refresh; offline sign-out removes
it locally and server revocation is best effort.

**First smoke test, only after approval and rollout:** install directly with
Xcode on the designated iPhone (no App Store/TestFlight submission). Verify
approve, deny and cancel in the real iOS system browser, including callback
return and app relaunch. Read the owner's existing projects and chats in the
chosen org (including history and a live update); check that switching orgs
never shows cached data from the previous org. Confirm sign-out and that a
revoked or expired grant cannot reopen chats. Use a designated test chat only
if a later change separately enables writes.
