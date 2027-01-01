---
name: mobile
description: A mobile app (forge.ClientApp) signing in through a HOSTED managed identity — no identity-provider application is registered for it, the broker's allowlist comes from Bundle.client_apps, what the control plane records and reports (GetIdentityStatus only), the mobile-only env's sign-in origin, https universal links (`app-links`), and every refusal (an app that cannot be honoured fails the render, an old control plane is refused before any write) with its fix.
---

# A mobile app on a hosted identity

A mobile app signs in through **your project's own login broker** (the PKCE sign-in handoff, `auth/handoff`), in the system browser, and holds an opaque `fs_…` session. It is **not** an OIDC client of the identity provider: no `native` application is registered at Zitadel, on the host-run dev IdP or on a hosted instance, so there is nothing to register for the app and nothing for a hosted control plane to refuse.

What a hosted identity adds is small, and all of it follows from one declaration, `forge.ClientApp` on `Bundle.client_apps` with **`sign_in = True`** (see `auth/handoff`):

```python
client_apps = [forge.ClientApp {name = "acme-mobile", platform = "react-native", app_id = "com.acme.app", frontend = "mobile", sign_in = True}]
```

Sign-in is an explicit opt-in. A `ClientApp` without `sign_in = True` is telemetry-only: it is not in the allowlist, not recorded with the identity, never makes the env need a sign-in origin and is never refused below, whatever its platform or list (`Bundle.client_apps` or the deprecated `Observability.client_apps`). `universal_link` is independent: managed association publication requires the explicit `associated_site` opt-in.

| what | where it comes from | where it lands |
|---|---|---|
| the broker's redirect allowlist | each app's `<app_id lower-cased, _ as ->:<redirect_path or /auth/handoff/callback>` and `universal_link` | `HANDOFF_REDIRECTS` / `HANDOFF_NATIVE_REDIRECTS` on the broker workload, **on any runtime** (hosted included). A value you set on the workload wins, and must then contain every declared app's redirect |
| the apps the control plane records | the same list, resolved | `Shape.identity.client_apps`, read back by `forge cloud identity status` and `forge env status` |
| the association files of a universal link | explicit `associated_site` opt-in, `universal_link`, `apple_team_id`, `android_cert_fingerprints` | a hosted site's `spec.wellKnown`, per env (`app-links`) |
| the sign-in origin of a mobile-only env | the broker workload | `application.login_origin_workload`: the control plane resolves that hosted workload's public origin for the broker's sign-in URI. An env with a web frontend (or a `login_uri` you declare) names none |

## Outputs come only through `GetIdentityStatus`

`forge cloud identity status <env>` prints, per app, `Mobile app: <name> (redirects …; universal links …)`, and `Mobile sign-in page: <url>`. A control plane that cannot honour an app reports a per-app `problem`; the identity is then **degraded** and `forge env deploy`'s wait names the app instead of calling the env ready. Nothing is written into the app: its API origin is a build-time value (`EXPO_PUBLIC_API_URL`).

## Refused, never skipped

A declared app that a hosted identity cannot honour **fails the render** (or the deploy), naming the fix. forge never drops the app and warns, because a deploy that reads as converged while the app cannot sign in is the worst answer.

| refusal | fix |
|---|---|
| `forge.ClientApp [..] … app_id gives no valid private-use redirect scheme` | an `app_id` that is a reverse-domain name starting with a letter (`com.acme.app`), or drop `sign_in = True` if the app should not sign in |
| `… sign in through [api], and this env has no web frontend …` | bind the broker to `forge.OnHosted {}` with an exposed port, declare `login_uri` on the identity's application, or add a web frontend that serves `/auth/sign-in` |
| `HANDOFF_REDIRECTS set by hand on a broker does not allow what forge.ClientApp declares` | add the missing entries, or drop the env var and let forge derive it |
| `… sign in through the identity's broker, but … has no native_broker application` | declare `applications`, or bind a service workload named `api` to a runtime that can reach the instance |
| `this control plane cannot honour that (it does not advertise "shape-identity-client-apps" / "converges-identity-client-apps")` | upgrade the control plane, or drop `sign_in = True` from the app (or remove it from `Bundle.client_apps`) until it is. Nothing is sent in the meantime |

Apps are declared to a control plane only when it names **both** `shape-identity-client-apps` (it decodes the keys) and `converges-identity-client-apps` (it records and reports them); one that decodes without converging would record apps it never reports. An env that declares no app carries neither key and needs nothing of the control plane.

## Not hosted-specific

The dev loop (`forge env up`) derives the same allowlist for the host-run broker.

**Universal links.** A `ClientApp` that explicitly sets `associated_site` (plus `universal_link` and `apple_team_id` and/or per-env `android_cert_fingerprints`) opts into forge-managed publication of its association files (AASA, assetlinks) rendered per env and served from the project's site, whether or not it signs in; with `sign_in = True` the Expo app also signs in through the https link on Android and iOS 17.4+ with the scheme as the fallback: `forge skill load deploy/managed-identity/mobile/app-links`. A hosted control plane must advertise the `static-site-well-known` resource feature to serve them.
