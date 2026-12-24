---
name: services/release-handshake
description: The release handshake between a browser and the services it calls (version skew) — every response names the service's release (x-forge-release), the caller's release is recorded on the server span and the forge.rpc.release_skew counter, and a tab older than the service's declared floor (Workload.skew.min_client_release) is refused client_outdated so its runtime reloads. FORGE_RELEASE* env the render injects, release order (cut time, from the env's release ledger at deploy), serverkit's Release chain slot, when the floor is and is not enforced.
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
| `FORGE_RELEASE_SEQ` | that release's sequence (`release_seqs` render option, below) | stamped as `x-forge-release-seq` |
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

**Reading it back.** `forge obs skew <env>` is the env's callers by
release, from these spans (the control plane's `GetReleaseSkew`; a control
plane that does not serve it says so, exit 2), and the built-in alert
`ReleaseSkewSustained` (`release-skew`) watches the counter: 5% or more of a
service's attributed calls skewed or outdated, from 30 minutes after a
promotion (`observability/alerts`).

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

**Release order.** Release ids are not orderable, so the service decides
"older" on sequences. A release's sequence is its **cut time** in Unix
milliseconds, read from the env's release ledger — the order rollback floors
use (`deploy/rollback-floor`): fixed once per release, the same in every env,
and defined for a release this env was never promoted to. forge binds it
(the `release_seqs` render option) for the release being shipped and for
every floor the env's workloads declare, wherever it renders a release:

- `forge env deploy <env> [<version>]` on a self-managed env (cluster, host);
- the bundle a `--release` build or a hosted deploy seals, which is what
  Reliant Cloud runs — so a hosted workload enforces its floor too;
- `forge env render` and `forge env diff`, so they show what the deploy
  applies instead of a phantom change to every workload.

**When the floor is not enforced.** A render that names no release (`forge
env up`, a deploy without one), a ledger that cannot be read, or a floor the
ledger does not hold (a typo, a release cut in another project) leaves
`FORGE_MIN_CLIENT_RELEASE_SEQ` unset. The deploy prints a warning naming the
floor and its workloads; the service logs once that it is not enforcing it,
and every call is still recorded. An env declared as an env document
(`deploy/envs/<env>.yaml`) gets no `FORGE_RELEASE*` at all yet.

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
