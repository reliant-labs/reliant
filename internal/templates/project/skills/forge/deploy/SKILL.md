---
name: deploy
description: Ship anything with Reliant Forge — static sites, SPAs, services, workers: declare each workload once, bind it to a runtime per env (host, cluster, hosted), build, deploy, verify, roll back or forward. A frontend-only site: deploy/static-site.
---

# Ship It

**New projects ship to Reliant Cloud by default** — `staging` and `prod` bind
everything to it, and `forge env deploy prod` is the whole procedure. What it
provides, what it refuses, and the gates (billing, unset secrets):
`deploy/hosting`. A cluster you operate is the secondary path, below.

<!-- @benefits glance app -->

**No Reliant account yet?** `forge env deploy <env> --claimable` publishes
anyway and prints a live URL plus a claim link for your user (see
`deploy/hosting`, "No account: `--claimable`"). That first deploy needs no
`forge login`. An unclaimed backend has no outbound internet, and its LLM
gateway credentials may be blank, so do not promise gateway access: degrade the
feature, or have your user claim the deploy and set up billing first (`deploy/llm`). Claiming signs
them in, and everything after it (setting managed secrets, redeploying) runs
signed in.

## The model: declare once, bind per env

Everything that runs is a `fw.Workload`, declared ONCE in
`deploy/kcl/workloads.k`. Each env's `deploy/kcl/<env>/main.k` BINDS every
workload to one runtime — `forge.OnHost`, `forge.OnCluster`, `forge.OnHosted`,
`forge.OnCompose`, `forge.BuildOnly`, or `forge.OnExternal` (your own deploy
tool, driven by forge: `deploy/external`) — and states only its own values; one
env may mix runtimes, and a workload with no runtime is a render error.
`output = forge.render(bundle)` is the ONE entrypoint, so always go through
`forge env render` / `forge env deploy`. The scaffolded `dev` runs on the
host; `staging` and `prod` are hosted on Reliant Cloud, and hosting elsewhere is a
one-line rebind. Runtimes, binders, `forge env new --from`, what forge writes
into every spec, the restricted profile, per-env config: load `deploy/model`.

## Code forge has no kind for: the escape hatches

Forge has no per-framework workload type, and does not need one. Anything that
is not a forge service or frontend — a job runner, a desktop app, a CLI you
publish, an image built by another tool — is declared with the same generic
primitives every project uses:

| What you have | Declare it with |
|---|---|
| a process of your Go binary that is not the API server (a queue consumer, a scheduler) | a `//forge:root <name> command=…` struct in `internal/app` (`architecture`), run by a workload whose `args` name that command |
| a workload no built-in kind describes | `fw.Workload.kind` is a free string (`"service"`, `"worker"`, `"job"`, `"tool"`, or your own); the runtime binding decides how it runs |
| a build forge cannot express | `forge.ShellBuild {cmd, cwd, env, inputs, built_images}` — any command, in any checkout; or `forge.DockerBuild` for any Dockerfile, its `context` a path or a pinned `forge.GitSource` (`deploy/build-contexts`, `deploy/polyrepo`) |
| something built and shipped but never run (a CLI download, an installer, an image others pull) | `runtime = forge.BuildOnly {}`; one Go binary per OS/arch with `build_variants` (`binaries`) |

Reach for a hatch before hand-rolling a script beside forge: what
forge builds is recorded in the release and promoted by digest; a script
beside it is invisible to both.

## The commands

Environment is a positional arg — `forge env deploy dev`, not `forge env deploy --env dev`.

```
forge env up dev                  # the local loop: build + cluster apply + host launch + frontend dev
forge build <env>                 # what <env> declares (host workloads need no image)
forge env render prod             # every object, and the cluster it lands on — changes nothing
forge env shape prod              # what the env IS, not its objects — see deploy/shape
forge env deploy prod             # SHIP THIS CHECKOUT: build → push → cut → plan → confirm → apply → wait
forge env deploy prod --yes       # the same, in CI: "I read the plan" (no TTY to prompt on)
forge env deploy prod v1.7.1      # deploy a release that already exists; builds nothing
forge env deploy prod --dry-run   # render/print without applying
forge env status prod             # verify: bound release, running digests, rollout, health
forge env verify prod             # would a deploy change anything? read-only parity, per workload
forge obs check prod --wait --json   # judge the release: 0 PASS, 1 FAIL, 2 not proven, 8 check later
```

After a deploy, `forge obs check <env> --wait --json` judges the release by its
traffic. A quiet env (too few requests before the promotion to compare
against) is not waited on: the check answers at once, exit 2 with `reason_code`
`thin_baseline` or `no_request_telemetry`, and `serving.state: serving` when it
verified the env serves the release (pinned workloads on their digests, static
sites' release markers through the CDN). Report that as live and verified, not
proven by traffic; `serving.state: not_serving` is exit 1
(`observability/check`).

Nothing is written until the plan is confirmed: with no terminal and no
`--yes`, deploy exits **5** having built, pushed and cut. Rolling back is
deploying an earlier release (`direction BEHIND`), allowed down to the env's
rollback floor (`deploy/rollback-floor`); rolling forward is deploying the fix.
The whole procedure: `deploy/release`.

## Declare an env without KCL

KCL is one of TWO first-class ways to declare an env. The other is an **env
document**: `deploy/envs/<env>.yaml` (or `.json`), the document
`forge.render(bundle)` evaluates to, written by hand. Its JSON Schema is the
API — generated from the Go types forge decodes an env with, versioned
(`apiVersion: forge.dev/env/v1`), printed by `forge project schema env`, and
published at every release tag. Point an editor at it for completion
(`# yaml-language-server: $schema=<url>`). Every command reads a document env
exactly as it reads a rendered KCL one: `env render`, `env status`,
`env deploy`, `env verify`, `obs`, `release record`, `build`. `forge env validate
[<env>|<file>]` checks one offline (schema, lowering, the render's refusals, hosted
admission) with no forge.yaml and no control plane: exit 0 valid, 1 not, with each
error's field path. An env named only by forge.yaml's legacy `envs:` is checked as
well.

```yaml
apiVersion: forge.dev/env/v1
project: shop
env: prod
control_plane: {}                       # Reliant's; defaults filled in
observability: {destination: {token_from_control_plane: true}}
workloads:
  - name: api
    runtime: {type: external, deploy: ["./scripts/deploy.sh"], status: ["./scripts/status.sh"]}
  - name: web                           # a prebuilt image on a cluster you run
    runtime: {type: cluster, cluster: gke_acme_prod, namespace: shop}
    spec: {image: "ghcr.io/acme/web:1.4.2", ports: [{name: http, port: 8080}]}
  - name: worker                        # built by forge; the cluster pulls it pinned per release
    image: ghcr.io/acme/worker
    build: {type: go, cmd: ./cmd/worker}
    runtime: {type: cluster, cluster: gke_acme_prod, namespace: shop}
```

- An env is declared in ONE place: a document, `deploy/kcl/<env>/main.k`, or
  (legacy shorthand) forge.yaml `envs:`. Two for one env is a load error naming
  both.
- The loader fills what Go can derive the way KCL does — the control-plane and
  observability defaults, `OTEL_SERVICE_NAME` / `OTEL_RESOURCE_ATTRIBUTES`,
  `GOMEMLIMIT`, default probes for a built service, the Workload record of a
  cluster workload — and refuses what a runtime cannot honour, with KCL's own
  reasons. A document states the rest (the wire form of `spec.env`, URLs, raw
  `manifests`).
- A cluster workload forge **builds** names the repository it pushes to in
  `image` (registry included; `…/api:e2e` pins the build's tag) beside its
  `build`, and leaves `spec.image` unset: forge pins it per release exactly as
  a KCL render does — the env's tag, then the digest the push captured, then a
  recorded release's exact reference on a promotion. A prebuilt image is stated
  in full in `spec.image`.
- Errors name the path and the field: `workloads[0].runtime.prot: unknown
  field (did you mean "port"?)`. Every decision and the full lowering table:
  forge's `docs/design/env-document.md`.

Reach for KCL when the env has real topology to compose (shared
`workloads.k`, several envs from one base, computed values); reach for a
document when the env is a short list of facts, or is generated by another
tool.

## Where to go next

| You need… | Load |
|---|---|
| runtimes, the scaffolded envs and binders, `forge env new`, probes/grace/PDB/strategy forge writes, per-env config, cross-references, derived features | `deploy/model` |
| pre-flight checks, `forge env build <env> --push` and `forge build <env>` with their flags, the project image, registry login, the config check, Docker build contexts | `deploy/build` |
| the two deploy forms, the confirm gate, scoped deploys, the ledger, preflight, pre-rollout migrations, verify + recover | `deploy/release` |
| an existing app in any language, deployed from its own Dockerfile (templates, then tiers) | `adopt/deploy` |
| keep Helm / Fly.io / Cloud Run / ECS / Argo CD and let forge drive it; prove parity first with `forge env verify` | `deploy/external` |
| the local loop: `forge env up` flags, host runners, `--target` | `dev` |
| Reliant Cloud: what it wires, refuses, bills; `--claimable` | `deploy/hosting`, `deploy/hosted-capacity`, `deploy/hosted-registry`, `deploy/lifecycle` |
| stop, start or delete a hosted env; list or purge kept databases (`forge env retained`); stop, tear down or delete the whole app (`forge app stop\|teardown\|delete`) | `deploy/lifecycle` |
| a frontend's runtime (`OnHost`, `OnHosted`, `OnBucket`, `OnFirebase`), runtime config; a site alone | `deploy/frontends`, `deploy/static-site` |
| a custom hostname | `deploy/domains` |
| declare who may load a hosted URL (team sign-in, bypass tokens, a password), why not to rely on it yet, and how to keep a preview's URL open | `deploy/protection` |
| reading the plan; release gates (`health_gate_*`, signing) | `deploy/plan`, `deploy/delivery-policy` |
| gate a promotion on any command's exit (`forge gate run <name> -- <cmd>`, then `--gate`) | `deploy/gate-run` |
| what an env declares, and who applies it (`applier`, `hub_converges`) | `deploy/shape`, `deploy/flux`, `deploy/flux-safe`, `deploy/delivery-units` |
| routes and per-route traffic policy | `deploy/routes` |
| extra Kubernetes objects (`Bundle.manifests`), your own chart or YAML | `deploy/byo-yaml` |
| changing one field of an object forge renders (`Bundle.overrides`) | `deploy/overrides` |
| a workload's ServiceAccount, Role and ClusterRole; narrowing its default Secret/ConfigMap read (`configRead`) | `deploy/rbac` |
| another cluster's API server; letting the control plane deploy into yours | `deploy/cluster-access`, `deploy/cluster-connect` |
| secrets beyond `config_secrets` | `deploy/control-plane-secret`, `deploy/external-secrets`, `deploy/openbao` |
| users and sign-in declared in KCL | `deploy/managed-identity` |
| let operators run an app's admin rpcs against an env (`Bundle.admin_actions`, off by default) | `deploy/admin-actions` |
| a Redis-protocol store (Valkey): a job queue (Sidekiq, BullMQ, Celery), a cache, sessions | `deploy/key-value-store` |
| a replica range scaled on CPU (`forge.Autoscale`); why a hosted deploy refuses it | `deploy/autoscale` |
| early access: declare a GPU cluster's ML components (`forge.MLStack`, `forge.Adopt`, `forge.Install`) | `deploy/ml-stack` |
| PDBs, priority classes, StatefulSet volume growth | `deploy/pdb`, `deploy/pod-priority`, `deploy/statefulset-volumes` |
| a KCL value from a script; another project's `workloads.k` | `deploy/kcl-eval`, `deploy/kcl-imports` |
| several repos, any language: a shared infra/envs repo, or one deploy repo building N app repos at pinned refs | `deploy/polyrepo` |
| "never deploy older than X"; a `below_rollback_floor` refusal; declaring an API/feature/data change that cannot be rolled back past | `deploy/rollback-floor` |
| "no deploys this weekend / until Monday"; a `deploy_frozen` refusal; `forge env freeze`, `--override-freeze` | `deploy/delivery-policy/freeze` |
| a refusal that the control plane "does not advertise" or judge a declared setting | `deploy/unsupported-setting` |
| a cut that died mid-push; control plane unreachable; the k3d registry mirror | `deploy/interrupted-cut`, `deploy/offline-ledger`, `deploy/k3d-registry` |
| your own CI deploys; forge only records each deploy (`forge release record`) for monitoring | `deploy/record` |
| what a release is known to be vulnerable to: its SBOMs, `forge vuln list`, the `vuln_gate` | `vuln` |
| not a deploy: releasing the project as a Go library (tag `gen/vX.Y.Z`, pin it, then tag `vX.Y.Z`) | `migration-cli/go-sdk` |

## Rules

- Declare a workload once, in `workloads.k`. An env file that re-states a
  workload's command, ports or build is a second copy that will drift.
- Never `kubectl apply` a hand render — everything through `forge env deploy`.
  To read a VALUE KCL declares, `forge kcl eval`; see `deploy/kcl-eval`.
- Deploying another forge project's workloads? Import its `workloads.k`
  (`[forge_projects]` in kcl.mod: at the go.mod pin, or by a git pin for a
  repo that is not a Go dependency) instead of copying it; see
  `deploy/kcl-imports`. Code in another repo is a pinned `forge.GitSource`,
  never a `../sibling` path: `deploy/polyrepo`.
- Image tags are immutable — commit SHA by default, digest-pinned on deploy.
- An env that builds nothing (published images only) deploys like any other:
  its release records each declared image, a tag resolved to its digest when
  the release is cut, so a later re-push of the tag changes nothing until the
  next release. Each image needs a tag or a digest there, one per repository.
- Secrets never live in KCL — it is checked in. Reference them
  (`config_secrets`, `forge.SecretRef`, `forge.ManagedSecret`).
- EVERY image on a CLUSTER or COMPOSE workload names its registry host
  (`ghcr.io/acme/api`). A hostless one is refused at render, naming the
  workload: no env registry exists to complete it. A `forge.OnHosted` workload
  may name a bare image — forge composes the address from the env.
- A hosted env never accepts raw objects (`Bundle.manifests`): the platform
  owns the render.
- Nothing reverts on its own: a failed deploy leaves the previous release
  serving. Recover by deploying the fix, or an earlier release above the env's
  rollback floor; never by a provider's own undo, which the ledger cannot see.
