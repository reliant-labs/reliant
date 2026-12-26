---
name: app-links
description: Sign a mobile app in through an https universal link (iOS) / App Link (Android) instead of a private-use scheme — the ClientApp fields that declare it, the two association files forge renders per env from them (apple-app-site-association, assetlinks.json), how each deploy target must serve them (hosted spec.wellKnown, OnBucket, OnFirebase, your own CDN), the Expo plugin, the iOS 17.4 and unverified-link fallbacks, debug and release signing keys, the dev loop, and every refusal with its fix.
---

# https universal links / App Links for native sign-in

Native sign-in (`auth/handoff`, `deploy/managed-identity/mobile`) returns the system browser to the app through a redirect. By default it is the private-use scheme `<app_id>:/auth/handoff/callback`. **Any app on the device can claim a private-use scheme** (RFC 8252 §8.6); an https link on a host you own is bound to **your signed app** by two association files that host serves. PKCE protects the one-time code either way, so this is defence in depth, and it is opt-in: nothing changes until a `ClientApp` declares a `universal_link`. The link is **independent of `sign_in`**: any app that declares one gets its association files (it is also a plain deep-link target), but sign-in returns through the https link only for an app that also sets `sign_in = True` (that is what puts the link in `HANDOFF_NATIVE_REDIRECTS`); an app without it is told nothing to sign in through.

## Declare it once, on the ClientApp

`forge.ClientApp` on `Bundle.client_apps` is the one declaration. The bundle identifier, the Android package and the redirect scheme are all its `app_id` (one id per app); nothing is read from `app.json` and nothing is declared on an identity application or a frontend.

```python
client_apps = [forge.ClientApp {
    name = "acme-mobile", platform = "react-native", app_id = "com.acme.mobile", frontend = "mobile"
    universal_link = "https://links.acme.dev/auth/handoff/callback"   # the host the files are served from + the ONE path claimed
    apple_team_id = "23P64LQTZD"                                      # the team that signs the iOS build
    android_cert_fingerprints = ["debug"]                             # dev: this machine's debug keystore
    associated_site = "web"                                           # opt into forge-managed publication on this site
}]
```

`android_cert_fingerprints` is **per env** because each env's `ClientApp` is its own declaration: list the certificates that sign THAT env's builds.

| env | list | why |
|---|---|---|
| dev | `["debug"]` | the machine's `<frontend>/android/app/debug.keystore` (a prebuild signs with it; it is per checkout). forge reads it with the real `keytool` when it renders the files, so run `expo prebuild` once first. `"debug"` needs `frontend` |
| release | the SHA-256 fingerprint of the **Play App Signing** key | Play Console → App integrity (or `eas credentials`). Not the upload key; add the upload key as well only if you sideload upload-signed builds |

A fingerprint is 32 colon-separated hex bytes. `apple_team_id` is ten upper-case letters and digits. **`associated_site` explicitly enables forge-managed publication**, not just site selection. Without it, existing links and signing metadata remain accepted; the broker allowlist and native callback selection are unchanged, no keystore is read, and association files are yours to serve.

**Managed-publication validation** (only with `associated_site` set; the render fails, naming the fix): the link is an exact https URL with **no port, wildcard or IP address** (the platforms fetch `https://<host>/.well-known/…` on the default port; a wildcard host cannot serve `webcredentials`), and **names a path** (the app claims one callback path, never its whole host); `apple_team_id`/`android_cert_fingerprints` need a link and a platform that has that side (`ios`/`react-native`, `android`/`react-native`).

## What forge renders

Two files, at the **host root**, per env:

```
/.well-known/apple-app-site-association      # no extension
/.well-known/assetlinks.json
```

- AASA: `applinks` (a `details` entry per claimed **path**, listing the app ids that claim it: an app is never listed under another app's path) and `webcredentials` (what the auth-session callback and password AutoFill are checked against; both are declared so either reading of Apple's requirement holds), with `<apple_team_id>.<app_id>`.
- assetlinks: `delegate_permission/common.handle_all_urls` for package `<app_id>` with every fingerprint of the **current env** (an env that lists no fingerprint renders only the AASA, one with no team only assetlinks).

The bytes are sorted and de-duplicated, so a re-render is identical. They are facts about the binary, so they are **per env and never baked into the build**: a promoted site release stays byte-identical and each env serves its own fingerprints. They are attached at deploy to the static site that serves the host (the explicit `associated_site` opt-in), and apps on one host share one AASA. Apps on **different hosts cannot share a site** (a site serves the same files on every host bound to it), and one host cannot be served by two sites: both are refused, naming the fix (give the other host its own site).

## Serving requirements, on every target

Both platforms fetch from the host root over https with a valid certificate: **`Content-Type: application/json`**, **no redirect** (no apex/www, trailing-slash or `.html` rewrite), the AASA with **no extension**, at most 128 KiB. A host cannot infer the type of an extensionless file, so each target sets it:

| target | how |
|---|---|
| hosted (`forge.OnHosted`) | the files are `StaticSite.spec.wellKnown` (a sibling of `runtimeConfig`: file name → exact contents, at most 8 files of 128 KiB). The platform serves them at the host root after every sync. **A control plane must advertise `static-site-well-known` in `GetCapabilities.resourceFeatures`** (not `bundleDocumentFeatures`) or forge refuses, before anything is published, sealed or promoted, with upgrade guidance. forge never drops the files |
| `forge.OnBucket` | uploaded as their own pass, `application/json` and `no-cache` |
| `forge.OnFirebase` | `Content-Type` pinned in `firebase.json` `headers`; only the generated files are uploaded from `.well-known` (other dot entries stay excluded) |
| your own CDN or server | set the type in **your** header config; forge never emulates another tool's header file |

A snapshot freezes the per-env bytes with the recipe, so a promotion never re-reads the checkout or the debug keystore.

## The app

`forge env up` hands the running app `EXPO_PUBLIC_FORGE_UNIVERSAL_LINK`, and the Expo config plugin `plugins/with-forge-links.js` (in `expo.plugins` of a new scaffold) `FORGE_UNIVERSAL_LINK` and `FORGE_APP_LINK_MODE`. Because `expo prebuild` is your command, not a child of forge, the plugin also reads them from `.forge-app-links.json`, which `forge env up` writes beside the app and removes when the link goes; an environment variable wins. At prebuild the plugin adds:

- `ios.associatedDomains`: `applinks:<host>` and `webcredentials:<host>`; in a **local** env only, `?mode=developer` on both, so a dev-signed device fetches the file from the host and not Apple's CDN (which can lag by hours). forge never emits it for a deployed env.
- `android.intentFilters`: a VIEW filter with `autoVerify`, https, the host and the link's **exact path**. An intent filter the app already owns, even on the same host, is kept.

**A release build is yours to feed:** forge builds and ships no mobile app, so `forge env up` is the only thing that sets these. For a store build, export the env's `ClientApp.universal_link` as both `EXPO_PUBLIC_FORGE_UNIVERSAL_LINK` (inlined into the bundle) and `FORGE_UNIVERSAL_LINK` (read at prebuild) in your build (EAS secrets, CI), and leave `FORGE_APP_LINK_MODE` unset: developer mode is for dev-signed builds only.

With no link the plugin does nothing, so a link-less app ships no claim it cannot verify. Entitlements and intent filters are native config: **rebuild the dev client** after changing them. On iOS, Associated Domains must be enabled on the App ID (Xcode automatic signing for the team does it).

**Which redirect the app uses** (`src/lib/auth/redirect.ts`, chosen once per attempt, used for the start and the redeem): the https link on **Android and iOS 17.4+**, the private-use scheme everywhere else. `openAuthSession` passes `preferUniversalLinks: true` for an https redirect (iOS 17.4+ then builds the `ASWebAuthenticationSession` with `.https(host:path:)`, which completes without loading the page; Android ignores it and delivers a verified App Link to the app), beside `createTask: false`. **Below iOS 17.4 an https callback never completes**, so the scheme stays the fallback there, and in a build with no link. The broker allowlists both (`HANDOFF_REDIRECTS` and `HANDOFF_NATIVE_REDIRECTS`, derived from the ClientApp when it sets `sign_in = True`).

On Android the OS delivers the https URL to the app only for a **verified** App Link: `adb shell pm get-app-links <package>` must say `verified` (`pm verify-app-links --re-verify <package>` re-runs it). An unverified link loads the page in the Custom Tab, and sign-in is cancelled.

## Dev loop

Both platforms need a public host with a CA-trusted certificate: not localhost, a LAN IP or a self-signed certificate. Use a Reliant-hosted dev static site (a stable host and a real certificate), serving the files per the table above, and the dev env's `ClientApp` with `["debug"]`. The broker can stay the local dev one: it only allowlists the https redirect. `forge env up dev`, `expo prebuild`, then a dev build signed by your team.

## Refusals

| refusal | fix |
|---|---|
| `… bind the app to the host of its universal_link, so set universal_link` | declare the link, or drop `apple_team_id`/`android_cert_fingerprints`/`associated_site` |
| `… has a port` / `… bare lowercase hostname` | an association file is fetched from the default https port of a real DNS name |
| `… names no path` | name the callback path the app claims, e.g. `/auth/handoff/callback` |
| `nothing binds the app to it in env …` | set `apple_team_id` and/or `android_cert_fingerprints` on that env's ClientApp |
| `… lists "debug" … names no frontend` / `run expo prebuild once` | set `frontend`, and prebuild once so `android/app/debug.keystore` exists, or list the SHA-256 yourself |
| `no static site in this env serves its link's host` | add a site on that host (`forge.OnHosted`/`OnBucket`/`OnFirebase`), or serve the files yourself |
| `N static sites could serve its link's host` | set `associated_site` |
| `would serve the association files of two hosts` / `is served by two sites` | one site per host |
| `control plane does not advertise resourceFeatures "static-site-well-known"` | upgrade the control plane; forge will not publish a site whose association files it would drop |

## What is and is not proven

Unit-tested: the exact bytes of both files, the per-env resolution and every refusal above, the upload, firebase.json and hosted spec carriage, the refusal of an old control plane before any write (publish, seal and promote), the frozen snapshot, the plugin's output from a fresh scaffold's `expo config`, and the client's redirect choice.

**Not proven here:** that an iOS device or simulator completes sign-in through the https link, that Android verifies the link, and that a hosted site serves the files as `application/json` with no redirect. Those need a signed build, a public host and a control plane that serves `wellKnown`. Until you have fetched both URLs (`curl -sI https://<host>/.well-known/apple-app-site-association`: 200, `content-type: application/json`, no `location`) and signed in on a device, treat the link as unverified; the private-use fallback is what works today.
