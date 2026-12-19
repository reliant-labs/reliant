---
name: services/release-handshake
description: The release handshake between a browser and the services it calls (version skew) — every response names the service's release (x-forge-release), the caller's release is recorded on the server span and the forge.rpc.release_skew counter, and a tab older than the service's declared floor (Workload.skew.min_client_release) is refused client_outdated so its runtime reloads. FORGE_RELEASE* env the render injects, serverkit's Release chain slot, what is enforced today.
---

# The release handshake (version skew)

A deploy replaces the backend under every open tab. A tab loaded from release
N keeps running N's JavaScript while its calls reach N+1, and during a
rollout a tab already on N+1 reaches pods still on N. `buf breaking` refuses
wire breaks; the handshake is how the rest — an rpc one side does not have
yet, a field now required, a changed enum — is seen and recovered from.

## What runs with no setup

`serverkit.NewChain` (and `NewChainV2`) installs a **Release** slot by
default, between rate-limit and your `Extras`. It reads what the workload
render injects into every process-running workload:

| Variable | Source | Used for |
|---|---|---|
| `FORGE_RELEASE` | `Bundle.release`, the release the deploy ships | stamped on every response as `x-forge-release` |
| `FORGE_RELEASE_SEQ` | that release's sequence (`release_seqs` render option) | stamped as `x-forge-release-seq` |
| `FORGE_MIN_CLIENT_RELEASE` | `skew.min_client_release` on the workload | named in a refusal |
| `FORGE_MIN_CLIENT_RELEASE_SEQ` | the floor's sequence (`release_seqs`) | the comparison that refuses |

A process with none of them (a dev process, a render no release names)
stamps nothing and enforces nothing. Your own `env` value for any of them
wins.

On each call the slot:

- sets `x-forge-release` (and `x-forge-release-seq`) on the response,
  errors included;
- reads the caller's `x-forge-release` / `x-forge-release-seq` (the browser
  runtime sends the release its runtime config was rendered for);
- records `forge.release`, `forge.client_release` and `forge.release.skew`
  (`same` | `skewed` | `outdated` | `unknown`) on the server span, and counts
  the call on the built-in `forge.rpc.release_skew` counter by
  `forge.release.skew` (release ids stay on the span, never on the metric);
- refuses a caller whose sequence is below the floor's with
  FailedPrecondition, `x-forge-error-reason: client_outdated` and
  `x-forge-min-client-release: <floor>`. The browser runtime reloads the tab
  on that reason.

A caller that names no release or no sequence (an older runtime, curl,
another service) is never refused, and neither is one on the floor release
itself or on the service's own release. The CORS defaults admit and expose
both headers (`middleware.DefaultCORSAllowHeaders` / `DefaultCORSExposeHeaders`).

## Declaring a floor

```kcl
api = fw.Workload {
    name = "api"
    skew = forge.WorkloadSkew {min_client_release = "20261216.211217-ee274516d5d8"}
    # ...
}
```

`min_client_release` is a forge release id: the version `forge env deploy`
cut (or the `--release` you named). Raise it when you retire a contract
that older tabs still call — after `proto-breaking`'s deprecation steps.

**Enforced vs declared today.** Release ids are not orderable, so the
service decides "older" on sequences. The render passes
`FORGE_MIN_CLIENT_RELEASE_SEQ` only when the `release_seqs` option names the
floor, and forge does not bind `release_seqs` from the release ledger at
deploy yet. Until it does, the floor is named to the service (it logs that
it is not enforcing it) and every call is recorded, but no tab is refused.
The handshake itself — the release on every response, the skew span
attributes and counter, the browser's reload prompt — works now.

## Opting out, or wiring by hand

- `ChainDeps{Release: serverkit.NoRelease}` (v2: `NoRelease: true`) drops
  the slot.
- `ChainDeps{Release: serverkit.ReleaseInterceptor(cfg)}` supplies your own
  `serverkit.ReleaseConfig` (a release read from elsewhere, a test).
- A hand-built chain: `serverkit.ReleaseInterceptor(serverkit.ReleaseConfigFromEnv())`
  inside the trace interceptor, so the span it annotates is the server's.

The browser half — sending the release, the update prompt, the reload on
`client_outdated` — is `frontend-runtime/skew`; the per-frontend policy is
`forge.FrontendSkew` (`deploy/frontends`, "Stale tabs: version skew").
