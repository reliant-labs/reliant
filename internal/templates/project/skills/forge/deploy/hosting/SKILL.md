---
name: deploy/hosting
description: Reliant Cloud for Reliant Forge projects: the scaffolded staging/prod envs are hosted on Reliant Cloud — what `_hosted` / `_hosted_frontend` wire, why the API is one workload (`_api`, the binary's `server`) so the browser reaches every service at one origin, rebinding to a cluster you operate or a frontend to your own bucket, hosted cron jobs and their bounds, envs sleeping when idle only where the control-plane sleep switch is enabled, the kind hosting refuses (operator), and how an existing cluster-bound project adopts hosting.
keywords:
  - managed postgres
  - database hosting
  - hosted database
---

# Hosted by default

`forge project new` scaffolds `staging` and `prod` hosted on the forge control
plane (Reliant cloud). `dev` stays local (`forge.OnHost` + `forge.HostInfra`).

<!-- @benefits glance app -->

| In the env | What it is |
|---|---|
| `control_plane = forge.ControlPlane {}` | Reliant cloud; set `endpoint` for another control plane |
| `_db = forge.ManagedDatabase {runtime = forge.OnHosted {}}` | a dedicated Postgres, `deletionPolicy` RETAIN |
| `_hosted(_api)` | THE API: the binary's `server` — every service and worker — as one workload |
| `_hosted(wl.<name>)` | a workload `server` does not run (a job such as `migrate`; one you split out) |
| `_hosted_frontend(_web_frontend)` | the static export on platform static hosting: the platform owns the bucket, the CDN and the hostname |
| `secret_provider = forge.HostedSecrets {}` | write-only store: `forge secret set --env <env> <KEY>`; who may use a secret: `forge secret allow` (below) |

`_hosted` also:

- sets `image` to the declared image minus its registry host — the platform
  pulls only from its own registry, and forge composes
  `<registry>/<org>/<project>/<name>` from your credential (`deploy/hosted-registry`);
- sets `DATABASE_URL = forge.DatabaseRef {name = _db.name}` on every workload
  listing it in `config_secrets`;
- sets a service's `CORS_ORIGINS = forge.WorkloadURL {workload = "<site>"}`
  and `CORS_ALLOW_CREDENTIALS = "true"` when the project was born with a
  frontend (`forge scaffold frontend` later prints the line to add). They
  serve a browser that calls the API's own host (a literal `API_URL`, below):
  there the site and the API are different origins, and without credentials
  allowed `/auth/login` answers 200 and every call after it 401s.

`_hosted_frontend` sets the bare `image` and `runtime_config = _api_config`
(`{API_URL = forge.WorkloadURL {workload = "api"}}` once `_api` is bound): the
control plane writes config.js after every sync, so one release promotes
unchanged.

**The browser reaches the API on the site's own origin.** An `API_URL` that
references a workload is written into config.js as `"/_api"`, and the platform
serves that workload at `/_api/*` on every host of the site — its platform
name and every custom domain — stripping the prefix (`/_api/acme.v1.Svc/Get`
reaches the API as `/acme.v1.Svc/Get`). It is the path `forge env up` proxies in
dev, so the bundle behaves the same in both. Native sign-in's host-only
`SameSite=Lax` cookie is therefore first-party to the site, whatever the
Public Suffix List says about the two hostnames, and no CORS is involved.

- The API sees a direct call: `X-Forwarded-Host` is its own hostname, so
  redirect URIs and absolute URLs it builds stay on that host, which keeps
  serving CLIs, mobile apps and servers.
- A `Set-Cookie` scoped to the API's host becomes host-only on the site; a
  `Path` below `/` moves under `/_api`. API responses are never cached by the
  platform's CDN (`Cache-Control` becomes `private`).
- `/_api` is reserved on hosted sites: with no API it answers 404, not the
  SPA fallback.
- More backends of the same env go beside it as NAMED APIs
  (`Frontend.apis = {billing = "billing-api"}`), each at `/_api/@<name>/*`
  with the same rules, and published in config.js as `apis.<name>`. The
  control plane must advertise `serves-named-site-apis`, or the deploy is
  refused. See `frontend/serving`, "Several APIs on one origin".
- To have the browser call the API's own host instead, set the URL as a
  literal (`API_URL = "https://<api host>"`): a literal is never rewritten,
  and the CORS settings above make it work while the two hosts are same-site.

The frontend must be a static export (`output: static`, which the
scaffold writes). A frontend scaffolded by forge ≤ v0.1.43 has no `output:`
(it is standalone) and dynamic `[id]` pages: set `output: static` and convert
the pages as `frontend/serving` shows.

## Shipping it: `forge env deploy prod`

Signed in to Reliant (`reliant forge …`, or a Reliant agent's shell) there is no
`forge login`: forge mints a token from your session. Standalone forge uses
`forge login`; CI sets the env's token variable. Deploy `staging` first, then
promote the same release to `prod`; check with `forge env status <env>`.

To make that order binding, declare it in `deploy/kcl/prod/main.k`:
`delivery_policy = forge.DeliveryPolicy {health_gate = forge.HealthGate {after
= ["staging"]}}`. The control plane then refuses to promote a release to prod
until its own release-health verdict for the release on staging is PASS
(`health_gate_pending` exit 4 while the window is open: `forge obs check
staging --release <v> --wait`; `health_gate_regressed` exit 1 on a FAIL;
`health_gate_unproven` exit 4 otherwise). `--override-health-gate "<why>"` is
the recorded incident override. A new project declares no order, so its first
`forge env deploy prod` is never gated. See `deploy/delivery-policy`.

### No account: `--claimable`

An agent with no Reliant account (standalone forge, nothing signed in) can still
publish:

```bash
forge env deploy prod --claimable
```

forge gets an anonymous identity from the control plane, deploys as it, and
exits **0** with the live URL and a `claim` block: the claim link, when the
deploy goes offline (72h; then deleted 7 days later) and an instruction for you.
**Show the claim link to your user and tell them it expires.** Opening it signs
them up for free and makes the deploy theirs, with nothing to copy. It is a
one-time link (whoever claims first owns the deploy), so it goes in your reply
to the user who asked for the deploy and nowhere else: never in a commit, a
repo file, a log, an issue or anywhere public.
`forge env status <env> --claimable` prints it again; `--json` carries
it as `claim` (`state`, `published`, `last_attempt`, `url`, `api_url`,
`claim_url`, `expires_at`, `purge_after`, `agent_instructions`). A site whose
`API_URL` references its hosted backend also prints `API: <site>/_api`
(`api_url`): the backend's address on the site's own host. Signed in,
`forge env deploy <env>` and `forge env status <env>` print the same line under
the site's URL (`hosted_api_urls` in status `--json`).

The claim and its 72h clock start with the **first attempt**, not the first
success, and a redeploy does not extend them. So `state: "live"` means only that
the unclaimed window is open. **`published: false` means nothing is deployed**:
every attempt failed (`last_attempt.error` says why). Do not give the claim
link to your user then. Claiming signs them up for an empty deploy and revokes
the token you deploy with. Fix the failure and deploy again.

| Rule | Detail |
|---|---|
| Adopts a bare app | In a directory with no `forge.yaml` that holds a Vite or Next.js static export at its root (or an app with its own Dockerfile), `--claimable` first runs `forge project new --in-place` for it (`--kind site`, or `--kind app --claimable`), prints one line saying it added `forge.yaml` and `deploy/kcl/` and left the app's own files untouched, then deploys. A Go module with no Dockerfile, or a directory with no app, is refused with the command to run instead. Only `--claimable` adopts: a plain `forge env deploy` needs an existing project. `npx -y @reliantlabs/forge env deploy prod --claimable` is the whole procedure for a fresh `npm create vite` app |
| Only with the flag | There is no auto-detection. With no credential, a plain `forge env deploy` fails and its error names `--claimable` |
| Signed in? Refused (exit 1) | A user with a login or `$FORGE_CREDENTIAL_HELPER` deploys to their own org: drop the flag. To test the anonymous path on a signed-in machine, the refusal prints the command that drops every credential (e.g. `env -u FORGE_CREDENTIAL_HELPER forge env deploy prod --claimable`) |
| Fits | one static site, or one service (1 replica, at most 125m / 256 MiB, request and limit, no burst) with one managed database (256 MiB of data on a 1 GiB volume) and that service's migration job (a gating `before = [fw.BEFORE_ALL]` job, or a standalone pre-rollout one). No workers, cron, second service or database, custom domains or remote builds: exit 4, naming each with its KCL fix |
| **No outbound internet** | An unclaimed **service** (not a static site) serves requests and uses its own database, but every call out of it fails: a payment, an LLM, a webhook, a package download, and any DNS lookup of a name outside the cluster (its resolver answers only the cluster's own names, such as its database's). That is the platform, not a bug in the app, so do not debug it or work around it; it ends once the deploy is claimed **and** billing is set up, not with the claim alone: the platform then restarts the backend on the normal hosted network (TCP 80/443 to the public internet). Plan for it: an app that needs an external API at startup will not come up before that. Do not assume Reliant's gateway is available unclaimed: `deploy/llm` documents that credentials may stay blank until its in-cluster route is enabled. Disable the LLM feature when credentials are absent, or claim and set up billing first; never weaken networking to work around this. The claim block, `--json` (`claim.no_outbound_internet`, and `claim.agent_instructions`) and `--plan-only` all say so |
| Not the shape band | The billed 4 GiB-per-vCPU band does not apply (never billed); the caps do. `forge env shape <env> --claimable` judges that way |
| Preview first | `forge env deploy <env> --claimable --plan-only` checks the caps and hosted plan locally and asks whether the platform takes anonymous deploys now; creates nothing, exit 0 when it fits |
| No commit needed | An anonymous deploy applies the migrations in the working tree as they are, committed or not, and says so in one line: its env is a throwaway preview no team's `main` races. A signed-in deploy of a shared env refuses a migration the default branch does not hold (`db/release-guard`) |
| Sized by the plan | A workload or database with no `resources` / `storageGiB` (every new prod) runs at the caps: any prod deploys anonymously unedited, and signed in at the billed defaults. A size you declare is judged as written (exit 4 names it, the cap and the KCL fix). `project new --claimable` also adds `claimable = True` (a signed-in deploy is refused until removed) and `_claimable_resources` |
| Unavailable: exit 4 `claimable_unavailable` | The platform cannot take it: `disabled by operator`, an `unavailable dependency (<component>)`, `not supported yet` (a cause the platform reserves for a capability it lacks), or `not deployed` (no ClaimableService). Checked before any build; `--json` carries `unavailable_cause` and `unavailable_component`. Not your project: retry later, or deploy to your own account |
| Never queued | An unclaimed deploy is refused (exit 4), never held for billing; **exit 7 does not occur** |
| Throttled: exit 4 `claimable_throttled` | Our rate limits or the platform's anonymous sign-up limit. The block prints a scope (`network`, `device`, `platform`), a retry-after and the `forge login` alternative; `--json` carries `retry_after_seconds`, `retry_at`, `throttle_scope`. **forge never retries on its own, and neither should you in a loop**: wait, or `forge login` |
| Claimed: exit 4 `claimable_claimed` | A human claimed it. Deploy as them: `forge login`, then `forge env deploy <env>` without the flag |
| Redeploys | Re-running reuses this machine's deploy and its claim link and does not extend the expiry |

The anonymous token is stored beside your logins under its own credentials-file
client id (`forge-cli-claimable/<project>/<env>`), so it can never pass for a
`forge login` and `forge logout` leaves it alone. It carries only
`deploy:read` and `deploy:write`.

### Gates: what holds a deploy, and how each clears

| Gate | What happens | Clear it |
|---|---|---|
| **Billing** — a hosted workload or database, or a static site outside the person's one free hosting organization, and the org has no pay-as-you-go Reliant Cloud billing (a machine plan is not it) | The deploy is **queued, not refused**: built, recorded, promoted, held (rollout phase `HELD`). `env deploy` prints waiting-on/why/do/link and **exits 7**; `env status` also exits 7; `--json` carries the same facts | Someone who can manage billing for the org enables it in Reliant → Settings → Billing (the printed link goes there). Nothing to re-run: the Stripe webhook releases it. Block with `forge env deploy --wait` or `env status <env> --wait`; then `forge env smoke <env>` |
| **Over the ceiling** or **monthly budget**, **billing unknown**, **spend cap reached** | Refused, not queued (a spend cap is deliberate: it can clear unattended) | Reduce resources, retry, or raise the budget or cap |

Exit 7 is a person's turn, not a failure: relay the link to the user, do not
retry in a loop. A newer deploy to the same env supersedes a queued one. An
older control plane (no holds) still refuses with the billing reason.

A hosted deploy at a terminal (not CI or `--json`) prints the launcher's
`FORGE_HOST_CONNECT_HINT` (how to connect this machine for agents) before
`RESULT`. forge only prints it.

### What hosting provides and refuses

| Provides | Refuses (bind to a cluster you operate) |
|---|---|
| kinds `service`, `worker`, `job`, `cron` (`deploy/hosting/cron`); `replicas`, `resources`, `command`/`args`, `probes`, `storageGiB`, `activeDeadlineSeconds`, `backoffLimit` (jobs), `strategy`, `preStopSeconds` | `operator`, `namespacedRBAC`, `clusterRBAC`, `configRead`, `crds`, ServiceAccount fields: no Kubernetes API on shared nodes |
| `ports` (the `expose = True` one is routed) | `volumes`, `securityContext`, `terminationGracePeriodSeconds`, `podAnnotations`: the platform composes the pod |
| `sidecars`, plain or `native` (see below) | |
| env from a literal, `forge.ManagedSecret`, `forge.DatabaseRef`, `forge.WorkloadURL`; a config-projected `forge.SecretRef` lowers to a ManagedSecret | `nodeSelector`, `tolerations`, `priorityClassName`: the platform decides placement |
| a managed Postgres (`forge.ManagedDatabase`) | `ports.domains` (use `forge domain`); raw `secretRef`/`configMapRef`/`fieldRef` env; a hostless or unpinned image |
| static frontends on Reliant Cloud static hosting (static export only) | |

Each hosted pod's `resources` (sidecars summed) sit on the shape band: CPU in
125m steps, memory exactly 4 GiB per vCPU. The smallest is 125m / 512 MiB, the
default 250m / 1 GiB; an off-band shape (125m / 128 MiB) is refused at render
and deploy. Unclaimed deploys run 125m / 256 MiB instead.

A port can also restrict which client addresses reach it (`allowedSourceCIDRs`): `deploy/domains`. Who may load a URL: `deploy/protection`.

**Sidecars** run hosted; load `deploy/hosting/sidecars` for their pod contract,
resource accounting, native job/cron lifecycle and claimable-plan restriction.

`preStopSeconds` is newer than the other fields: a control plane still on an
older forge refuses it as an unknown field when you deploy (it decodes the
spec strictly; nothing is dropped silently). Leave it unset there; it is
honoured once the platform runs a forge that has it.

`autoscale` (`deploy/model`) passes the hosted profile, but `forge env deploy`
refuses an autoscaled hosted workload until the control plane advertises the
`autoscales-workloads` capability: an older one would run it at one replica.
Until then, set `replicas`.

## The API is one workload

A browser reaches the API at ONE origin: the frontend's Connect transport has
one base URL (a call is `/<package>.<Service>/<Method>`, so one origin serves
every service), and sign-in answers with an HttpOnly session cookie the browser
returns to that origin only. The platform gives every workload its own hostname
and routes no paths between them. So a hosted env does not host each service
as its own workload — the frontend could call only one of them, and would be
signed in to none of the others — it declares `_api`:

```kcl
_api = fw.Workload {
    name = "api"
    kind = "service"
    image = "ghcr.io/acme/shop"
    build = forge.GoBuild {cmd = "./cmd/shop", output_name = "shop"}
    args = ["server"]        # every service on one Connect mux, every worker beside it
    ports = [fw.Port {name = "http", port = 8080, expose = True}]
    config_secrets = ["DATABASE_URL"]
}
_workloads = [
    _hosted(wl.migrate)
    _hosted(_api)
]
```

- workloads.k still declares each service and worker; **dev** runs the same
  `_api`, as a host process under air (hot reload).
- `forge scaffold service|worker` adds no line to a hosted env — `server`
  already runs it — and binds `_api` if it was not bound yet (a project born
  with no service declares `_api` unbound, so it pays for no idle workload).
  A job, an operator and a tool bind on their own line as before.
- `server` runs no operator on hosted: with no Kubernetes API it logs
  `operators disabled` and serves on. The operator runs `_on_cluster`.
- **Splitting one out** — a service no browser calls, a worker that needs its
  own capacity: bind it on its own line, `_hosted(wl.<name>)`, AND give it a
  root of its own that `server`'s root no longer holds (a `//forge:root`
  struct in internal/app; `architecture`, "Roots and commands"), or it runs
  twice. A split-out service the browser does call needs an
  origin the frontend can reach — which hosting does not give it.
- `forge env new <env> --from prod --bind api=cluster` moves the whole API;
  `--bind <service>=…` is refused there, naming `_api`.

## Secrets a Reliant workflow uses: access lists

Hosted secrets are write-only. To grant a workflow access with `forge secret
allow`, inspect it or revoke it, load `deploy/hosting/workflow-secrets`.

## Hosting elsewhere

The cluster and bucket binders are declared beside the hosted ones, unused,
with what to fill in shown in a comment:

```kcl
_cluster = forge.ClusterTarget {          # was: _cluster = None
    cluster = "gke_acme_us-central1_prod" # its kubectl context
    connected_cluster = "acme-prod"       # forge cloud cluster connect acme-prod --context <ctx> --env prod
    namespace = "acme-prod"
    platform = "amd64"
}
_workloads = [
    _hosted(wl.migrate)
    _on_cluster(_api)                     # rebound
]
```

The env still has a control plane, which deploys to the cluster too, so the
cluster is registered once (`forge cloud cluster connect`) and named in
`connected_cluster`; the render refuses an unconnected one, naming the
command. An `_on_cluster` workload pulls the image workloads.k declares (push
it: `forge env build <env> --push`), gets the env's capacity floor, and reads
`DATABASE_URL` from key `database_url` of the `<project>-secrets` Secret you
provision in its namespace and list in the Bundle's `required_secrets` (a
`forge.ExternalSecret`, which the deploy preflight checks; the managed
database is reachable from the platform only). Moving
a whole env? Also add the commented `cluster_target`, `network_policy` and
gateway lines at the bottom of the Bundle; leaving hosting altogether, drop
`control_plane`, `_db`/`databases` and use `forge.ExternalSecrets {}` (then
no `connected_cluster`). A frontend: `_bucket = forge.OnBucket {bucket =
"..."}` and `_on_bucket(_web_frontend)`. Compose: `wl.<name> | {runtime =
forge.OnCompose {}}`.

A binding to `_on_cluster` / `_on_bucket` before its target is declared fails
the render, naming the workload and the fix. It is never a silent no-op.

## Hosted cron jobs

A `kind = "cron"` workload runs hosted as a CronJob in the env's own namespace,
each run a pod billed per second, bound `_hosted(wl.<name>)` like any kind.
Hosting holds it to bounds (UTC unless `timeZone`, no overlapping runs, a 1-hour
run limit by default and 24 hours at most), and the env's control plane must
have switched hosted cron on (Reliant's production hosting has). Its pod is on
the shape band, at least 125m / 512 MiB. Load `deploy/hosting/cron` for the
sizes and a minimal example.

## Free env sleep (where enabled)

Sleep is rolling out behind control-plane switches; where it is not enabled,
free envs keep running. Only where enabled, services and workers of a free env
(an unclaimed `--claimable` deploy, or an org with no paid plan) scale to zero
after 15 minutes with no request and wake on the next one (held up to 25
seconds); a paid env only if it declares `sleep = forge.Sleep {}`. A managed database sleeps
when every app that uses it does (or nothing connected for its idle window),
keeps its storage and backups, and wakes before its apps in about a minute;
`forge db query` waits for it. Load `deploy/hosting/sleep`.

## Kinds hosting refuses

An operator (no Kubernetes API on shared nodes) cannot run hosted.

`forge scaffold operator` binds the new workload `_on_cluster` in every
deployed env — the only binding that can run it — and warns, naming the envs,
that they refuse to render until `_cluster` is declared. (Its `crds = []` is
fine: an operator may own no CRD yet; `forge scaffold crd <Kind>` adds each
kind to that list, which is what its derived ClusterRole covers.) The ways
out:

1. declare `_cluster` — the env becomes mixed (hosted + your cluster);
2. drop the line from an env that should not run it (dev runs it on k3d).

The scaffold does not refuse the workload: its code is useful in dev, and a
render error at the binding is where the fix is made. Every other new
workload binds where the env's `migrate` job runs, so an env scaffolded on a
cluster keeps binding there.

## Adopting hosting in an existing project

A project scaffolded before hosting was the default keeps its `_on_cluster` envs.
To move one onto Reliant Cloud, load `deploy/hosting/adopt`.
