---
name: adopt/any-stack
description: The adoption ladder for an app in ANY stack, and the router to the playbook for its shape — six rungs (0 Observe with forge obs init, 1 Record & secure: deploys recorded with forge release record, SBOMs and forge security scan, 2 Gate & drive their own deploy tool with forge.OnExternal, env verify and DeliveryPolicy, 3 Host on Reliant Cloud, 4 Grow beside with new forge-native services, 5 Native), each additive, each a valid place to stop; what works today for shapes forge has no primitive for (non-image deploys, mobile binaries, schedules forge does not run). Load it first for Supabase, mobile, Rails/Django/Node, strangler or data/ML-job repos.
emit: both
applies: any
---

# Any stack: the adoption ladder

`adopt` is the menu: every piece forge offers an existing repo, start
anywhere. This skill is that menu's journey made explicit, as **rungs**, and
the router to the playbook for the repo's shape. The rules do not change:

- **Every rung is additive.** Nothing on a lower rung is undone by the next.
- **Every rung can be the last.** Each one is complete; stopping is a choice,
  not an unfinished migration.
- **No rung requires a rewrite.** Only rung 5 moves code, and only the code
  that pays for the move.

Skipping is allowed: a static site enters at rung 3 (`deploy/static-site`),
and a team that only wants deploy markers starts at rung 1.

## The ladder

| Rung | You get | First command | Load |
|---|---|---|---|
| **0 Observe** | dashboards, issues from ERROR logs, an `obs check` verdict per `service.version` (an inferred marker) | `forge obs init prod` | `observability/monitoring-only`, `adopt/monitoring`, `observability/instrument` |
| **1 Record & secure** | an exact deploy marker per release, a Releases page, an SBOM per recorded image (or per source tree), vulnerability findings; `forge security scan`'s one report for any tree (vulnerable packages, committed secrets, licenses, unpinned Actions) | `forge release record --env prod --version "$V"` | `deploy/record`, `vuln` |
| **2 Gate & drive** | forge builds, cuts and promotes; your Helm, Fly, Cloud Run, ECS, Argo or script deploys the frozen digest; `env verify` proves parity first; promotions refused without staging's PASS, your CI's checks, or a clean `vuln_gate` | `forge env verify prod` | `deploy/external`, `deploy/delivery-policy` |
| **3 Host** | Reliant Cloud from the app's own Dockerfile, or with none from the one forge maintains for its stack: envs, build once and promote by digest, managed Postgres, secrets | `forge project new --in-place --kind app --dry-run` | `adopt/deploy`, `deploy/hosting` |
| **4 Grow beside** | new code forge-native (generated API, ORM, typed hooks) in the same envs, releases and dashboards as the legacy app | `forge project new <name> --service <entity>` | `adopt/strangler` |
| **5 Native** | the old code ported, one service per PR, only where it pays | `forge project new --in-place --kind service` (a Go server) | `migration/port-go`, `greenfield` |

`adopt/deploy`'s tiers are the same journey seen from rung 3: its Tier 1
(Ship it) is rung 3, Tier 2 (See it) is rung 0 for an app forge hosts, Tier 3
(Harden it) is rung 2's gates, Tier 4 (Move in) is rungs 4 and 5. Use the
ladder from outside in; use the tiers once forge hosts the app.

Each rung's checked benefits, and whether each ships today: `forge why
--cloud` (`--at <rung>` for one rung and the next; `cloud/what-you-get`
says when to quote it).

## Route by shape

| The repo is mostly… | Playbook |
|---|---|
| a Supabase app: Postgres migrations, Auth, Edge Functions, pg_cron | `adopt/supabase` |
| an iOS, Android, React Native or Expo app | `adopt/mobile-app` |
| a Rails, Django or Node (Express, Nest, Fastify) app with background workers | `adopt/rails-django-node` |
| a legacy app you will not rewrite, with new features to build | `adopt/strangler` |
| batch, scheduled, pipeline, simulation or ML jobs | `adopt/data-ml-jobs` |
| any other server, with a Dockerfile or without | `adopt/deploy` |
| a static site from any generator (Vite, Next.js export, Astro, SvelteKit, Nuxt, Eleventy, Hugo, plain HTML) | `deploy/static-site` |
| a Go server | `migration/port-go` |
| several repositories | `deploy/polyrepo` |

Survey first (`adopt`, Survey) and run `forge project benefits`: it lists
what applies to this repo, with estimates. `forge project detect` (read-only,
no forge.yaml; `--json` is the `forge.detect/v1` document) names each build
unit: a Dockerfile; a Next.js, Astro, Vite, SvelteKit, Remix, Nuxt, Eleventy,
Hugo or plain HTML site; a Node, Django, FastAPI, Flask, Rails, Ruby, Go or
Rust service; Supabase, Xcode, XcodeGen, Tuist, a Swift package, Gradle or
Deno. A monorepo's workspace members (package.json workspaces,
`pnpm-workspace.yaml`, Cargo `[workspace]`, `go.work`, Nx, Lerna) are units of
their own at any depth (`apps/web`), and a member that is only a library is
named and left out. Each unit comes with the build forge suggests and how it
runs. A port or start command it did not read from the repo is labelled a
guess, and `hosted` is true only where a test builds that stack: a Dockerfile;
a Vite app or Next.js static export; a static site from Astro, SvelteKit,
Nuxt, Eleventy, Hugo, Remix or React Router SPA mode, or plain HTML (build
kind `frontend`, type `static`); or a server with no Dockerfile that builds
from forge's maintained Dockerfile for its stack (build kind `template`:
Next.js, Remix, SvelteKit, Nuxt, Astro, Node, Django, FastAPI, Flask, Python,
Rails, Rack, Go, Rust). A workspace member that builds from a template is not
hosted: the template's context is the member alone.

## Each rung, briefly

**0 Observe.** Sign in, `forge obs init <env>`, set three `OTEL_*`
variables where the app runs. Issues are built from OTLP **log records at
ERROR or above**, not from span events: an app that only records exceptions
on spans has traces but no issues. `obs check` judges requests from
**SERVER spans**, keyed on `service.version`; without server spans it says
INCONCLUSIVE (`no_request_telemetry`). The ingest token is a server-side
secret: never put it in a browser bundle or a mobile binary.

**1 Record & secure.** One step after the deploy job your CI already has. A record
with `--image <ref>@sha256:…` pins what ran and gets an SBOM generated from
the image; a **version-only** record (no `--image`) fits anything that is not
a container (a mobile build, a migration push, a function bundle), and
`--sbom-source <dir>` gives it an SBOM from the tree's lockfiles. Set
`service.version` to the same string as `--version`, or the verdict cannot
tell the new release's traffic from the old. `forge vuln scan <dir>` or
`forge vuln scan --image <ref@digest>` scans without recording anything, and
`forge security scan` at the repo root adds committed secrets, licenses and
unpinned GitHub Actions to the vulnerabilities, with no forge.yaml.

**2 Gate & drive.** A KCL env (`deploy/kcl/<env>/main.k`) binds each
workload to `forge.OnExternal` with `status`, `plan`, `deploy` and `health`
hooks that run the team's own tool. `forge env verify` changes nothing and
says match, drift or unverified per workload. Then `forge env deploy` drives,
and `forge.DeliveryPolicy` on the env (`health_gate`, `required_gates`,
`vuln_gate`) decides what may be promoted. A rung-1 team can gate in CI today
without KCL: branch on the exit codes of `forge obs check` (0 / 1 / 2 / 8)
and `forge vuln scan` (0 / 1 / 2).

**3 Host.** `forge project new --in-place --kind app` reads the Dockerfile,
compose file and dependencies and writes `forge.yaml` plus `deploy/kcl`. With
no Dockerfile, each server builds from `forge.DockerBuild {stack = "<stack>"}`,
which forge renders at every build (`forge project detect --dockerfile` prints
it; `--write-dockerfile` writes it into the repository to own). A static site
is `--kind site`.
Hosted workloads and databases need billing (`env deploy` exits 7 with the
link); one static site per organization is free.

**4 Grow beside, 5 Native.** New code in forge's Go stack next to the old,
under one project: `adopt/strangler`. Porting is per service, never all at
once.

## What works today where forge has no primitive

| You have | What works today | What does not, yet |
|---|---|---|
| a deploy that ships no container image (a store build, a function bundle, a DAG folder) | rung 0 and 1: a version-only `forge release record` after it, `--sbom-source .` for the SBOM. Rung 2: declare the file as the workload's `forge.ShellBuild` output (with `version_cmd`) and bind it to `forge.OnExternal`; `forge env deploy` cuts the release and the hook ships that file (`FORGE_ARTIFACT_FILE`), even in an env with no image at all. Supabase Edge Functions and TestFlight have presets (`deploy/external`, "Platform presets") | `supabase db push` as a hook: migrations are a deploy step of their own (`deploy/external`) |
| a file you build and publish (an installer, an archive, an `.aab`) | a `forge.BuildOnly` workload with no `image` whose `forge.ShellBuild` lists `outputs`: each release records the file's sha256 and size (`deploy/build`); bound to `forge.OnExternal`, a hook publishes it, as above | — |
| a schedule forge does not run (pg_cron, an orchestrator, a CI schedule) | log an ERROR with `exception.*` when a run fails, so it becomes an issue. In an env `forge env deploy` deploys (rung 2 up), a `forge.Heartbeat` per job raises `HeartbeatMissed` when its check-in does not arrive (`observability/heartbeats`) | on rungs 0 and 1, any alert: watch the scheduler for a run that never starts |
| a schedule forge runs (`kind = "cron"` / `"job"`) | `obs check` judges an env of crons and jobs alone by its runs (`observability/check`) | — |
| a mobile app | telemetry through a relay the team runs, which holds the token; version-only records per store release | forge browser telemetry for React Native / Expo |

## Rules for the agent

1. Name the rung the user is on and the one you propose, and say the next
   rung is optional.
2. Never skip a rung's verification: rung 0 is proven by `forge obs status`,
   rung 1 by `forge obs changes`, rung 2 by `forge env verify` exiting 0.
3. Quote the estimate with `adopt`'s rubric: agent time and user time, apart.
4. Every command here ships. If one disagrees with `forge <cmd> --help`,
   trust the binary and report the skill (`forge report-bug`).

## Where you stand

**What you have now:** a map: which rung the repo is on, which playbook fits
its shape, and which rung each piece of `adopt`'s menu belongs to.

**What the next rung adds:** from nothing, rung 0: the app's errors as
issues and a verdict per version, with no change to how it deploys (~30–60
min of agent time, ~10 of the user's).

**What staying here costs:** nothing breaks. Without rung 0 a bad release is
found by users; without rung 1 every verdict rests on an inferred marker;
without rung 2 nothing stops a release your telemetry already called bad.
