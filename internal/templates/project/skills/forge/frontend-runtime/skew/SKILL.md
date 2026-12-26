---
name: frontend-runtime/skew
description: Version skew in the browser — the release handshake (a tab sends the release it loaded as x-forge-release and reads the service's), what a tab does when they differ (skew.reload prompt / navigation / off; an update-available toast with a Reload button through RuntimeShell in both the Next.js and Vite scaffolds, never a silent reload), the reload on a client_outdated refusal (enforced from the release ledger on forge-deployed envs), chunk-load recovery, forge.release on spans, the runtime config keys that carry the policy, what an app wires by hand, and reading it back: `forge obs skew <env>` (which releases tabs still run, the share on the live release) and the ReleaseSkewSustained default alert.
---

# Version skew in the browser

A tab keeps running the release it loaded for as long as it stays open; a
deploy replaces the backend under it. The runtime makes the two sides tell
each other which release each runs, and recovers the tab when they differ.
It is on by default: an app gets it by being on a runtime that ships it, with
nothing to edit.

## What happens with no setup

`buildRuntimeInterceptors` adds a **release** stage directly inside
error-normalize (`frontend-runtime/transport`). On every same-origin RPC it:

- sends `x-forge-release` (and `x-forge-release-seq`): the release this tab
  loaded, read from the runtime config's `FORGE_RELEASE` (forge renders it per
  deploy, beside every other per-env key; a dev env has none, and then
  nothing is sent);
- reads the service's `x-forge-release` from the response or the error
  (`services/release-handshake` is the server half);
- when they differ — and the service is not simply a pod the rollout has not
  replaced yet (its sequence is lower) — applies the frontend's policy, once
  per release per page:

| `skew.reload` | What the tab does |
|---|---|
| `prompt` (default) | Announces it: `onUpdateAvailable` listeners and a `forge:update-available` window event. `RuntimeShell` (mounted by both the Next.js and the Vite scaffold's `providers.tsx`) shows it through your toast renderer: "A new version of this app is available. Reload the page to update.", with a **Reload** button the scaffolded `ToastNotification` renders; a toast with an action stays until it is used or dismissed. Nothing reloads on its own, so a half-filled form survives. |
| `navigation` | Reloads on the next client-side route change, landing on the page the user asked for, on the new release. Unsaved state on the page being left is lost. |
| `off` | Nothing; the mismatch is only recorded. |

A call the service refuses as **`client_outdated`** (the tab is older than the
service's `skew.min_client_release`; enforced wherever forge renders the
release order from the env's ledger, `services/release-handshake`) always
reloads the page — once per release
per tab session, guarded in `sessionStorage`, so a stale cached entry document
cannot loop it. If the reload lands on the same release, the tab is told
instead (`reason: "client_outdated"`, and RuntimeShell's toast says the page is
out of date).

**Chunk-load recovery** is installed by the same call: a code-split chunk that
fails to load (`vite:preloadError`, webpack/Next.js `ChunkLoadError`, the
browsers' "Failed to fetch dynamically imported module") reloads the page once
per release, with the same guard.

**Telemetry**: every rpc span carries `forge.release` (what the tab sent) and
`forge.backend_release` (what the service answered), and the page's resource
carries `forge.release` beside `service.version` (the bundle's build id).

## Seeing how many tabs are behind

`forge obs skew <env>` (hosted envs: the control plane computes it from the
server spans the handshake annotates) lists the releases the callers ran over
`--since` (default 1h, at most 7d): sessions, requests and share per release,
how many releases behind the live one each is, the share on the live release,
on older ones and refused `client_outdated` by a floor, and the release each
service answered with. `--json` is `forge.obs.skew/v1`; its `state` is
`unattributed` when no caller named a release (no handshake in the frontends)
and `no_requests` when no service records it. A local env has no figures
there: `forge obs traces dev --filter span.attr.forge.release.skew=skewed`
reads the same attributes.

Skew right after a deploy is expected. The default alert
`ReleaseSkewSustained` (id `release-skew`, `observability/alerts`) fires when
a service's mismatched share stays at 5% or more from 30 minutes after a
promotion: tabs that never reload (`reload = "off"`) or a pod on an old
release. Turn it off or retune its `for` like any default:
`defaults = {"release-skew": forge.AlertDefault {enabled = False}}`.

## Declaring the policy

The policy is the frontend's, in KCL, so one build behaves per env as declared:

```kcl
web = forge.Frontend {
    # ...
    skew = forge.FrontendSkew {reload = "navigation", reload_on_chunk_error = True}
}
```

forge renders it into the runtime config (`SKEW_HANDSHAKE = "false"`,
`SKEW_RELOAD` when not `prompt`, `SKEW_CHUNK_RELOAD = "false"`; only what
differs from the defaults) next to `FORGE_RELEASE` / `FORGE_RELEASE_SEQ`. A
hosted frontend publishes them in its StaticSite spec; every other runtime
writes them into `config.js`. An explicit `runtime_config` entry for the same
key wins.

## Cross-origin APIs

The header goes on same-origin calls only by default (Reliant Cloud's `/_api`,
a dev proxy). A cross-origin API answers a CORS preflight first, and a server
on a forge that predates the handshake would refuse the header there — and
with it every call. Once every API the app calls runs a forge server that
admits it (`DefaultCORSAllowHeaders` includes it from the release that ships
the handshake), opt in:

```ts
buildRuntimeInterceptors({ release: { crossOrigin: true }, onError });
```

The service's release is read either way, so the prompt works cross-origin
as soon as the server exposes the header.

## Wiring by hand

| You want | Do |
|---|---|
| Your own prompt UI | `onUpdateAvailable((u) => …)` (a late subscriber gets the last announcement at once), or listen for `forge:update-available`. Pass `updateToast={false}` to `RuntimeShell` to drop its toast, or a function returning your own `RuntimeToastPayload`. |
| A toast that shows the Reload button | The scaffolded `ToastNotification` renders `toast.action`. Your own toast component: render it too; the message already says what to do when it does not. |
| An app without RuntimeShell | Subscribe with `onUpdateAvailable` where you mount your toasts; until then the announcement is a window event only. A Vite SPA scaffolded before the shell was mounted gets it from `forge fix vite-runtime-shell` (or `forge project upgrade`), the Reload button from `forge fix toast-action-button`. |
| No handshake at all | `skew = forge.FrontendSkew {handshake = False}` in KCL, or `buildRuntimeInterceptors({ release: false })` (also drops chunk-load recovery). |
| A chain you assemble yourself | `releaseInterceptor()` directly inside your error stage, outside the rpc span stage, and `installChunkRecovery()` once at startup. |
