<!-- Generated from internal/benefits/benefits.yaml (tiers) by `task docs:benefits`; edit the YAML, not this file.

The source for reliantlabs.io/cloud/what-you-get. A rung states no claim of
its own: it cites benefits, and its status is computed from theirs.
-->

# What you get on Reliant, rung by rung

Reliant meets an app where it is. Each rung below is one thing you do and
what it unlocks, from monitoring an app forge never built to a project
forge generates. Start at any rung that helps and stop at any rung:
nothing above it is required, and nothing below it is taken away.
`forge why --cloud` prints the same ladder in a terminal.

<a id="how-this-page-stays-true"></a>

**How this page stays true.** Every item under "What you get" is an entry
in [benefits.md](../benefits.md), where a test resolves its evidence
against the forge binary and this repository. A rung is _Shipped_ when
everything it cites ships, _Partly shipped_ when some of it is still in
progress, and _Coming_ when none of it ships yet: these words follow the
registry, never a plan. This page renders the registry of the forge source
it was built from, and a released forge can lag it: `forge why --cloud` on
the binary you run is authoritative for that binary. _(hosted)_ marks a
benefit that needs Reliant Cloud, _(Reliant)_ one that needs the Reliant
agent harness.

| Rung               | What you do                                                                                                                                                                                                       | What you get                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                   | Status  |
| ------------------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------- |
| 0. Observe         | Send the app's telemetry with `forge obs init <env>` (any language, any host; `--lang <lang>` prints the bootstrap file), and check scheduled jobs in with `forge obs checkin`.                                   | [Monitoring for any app](../benefits.md#monitoring-any-language) _(hosted)_, [OpenTelemetry bootstrap per language](../benefits.md#otel-bootstrap-any-language), [Prove each deploy is good](../benefits.md#obs-check), [A daily health digest](../benefits.md#obs-health-digest), [Heartbeats for unseen scheduled jobs](../benefits.md#heartbeats-external-jobs), [Error issues tied to releases](../benefits.md#issues-triage)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                              | Shipped |
| 1. Record & secure | Add `forge release record` after the deploy step your CI already runs (`forge project new --in-place --kind any` or `--kind observe` declares what the repo ships), and scan the repo with `forge security scan`. | [Record deploys from existing CI](../benefits.md#record-deploys), [Adopt any stack in place](../benefits.md#adopt-any-stack), [Declare an env in YAML](../benefits.md#env-document), [Release timeline per environment](../benefits.md#release-ledger), [DORA metrics from the ledger](../benefits.md#dora-metrics) _(hosted)_, [One security scan, any repo](../benefits.md#security-scan-any-repo)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                           | Shipped |
| 2. Gate & drive    | Give each workload a deploy hook or a `forge.platforms` preset, turn your checks into gates with `forge gate run`, and deploy through `forge env deploy`, your platform still doing the shipping.                 | [Keep your deploy tool](../benefits.md#external-deploy-tooling), [Deploy presets for your tools](../benefits.md#deploy-presets), [Any check becomes a gate](../benefits.md#gate-run-any-check), [Pre-deploy parity verification](../benefits.md#env-verify-parity), [Required checks and your approvals](../benefits.md#promotion-required-gates-approval-hook), [Rollback floors per environment](../benefits.md#rollback-floors)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                             | Shipped |
| 3. Host            | Bind the env to Reliant Cloud: `forge project new --in-place --kind app` for an app with a Dockerfile (`--kind site` for a static site), then `forge env deploy prod`.                                            | [Adopt an existing app](../benefits.md#adopt-existing-project), [Services, workers, jobs and crons hosted](../benefits.md#hosted-workloads) _(hosted)_, [A live URL on deploy](../benefits.md#live-hostname) _(hosted)_, [Static hosting with a CDN](../benefits.md#static-hosting-cdn) _(hosted)_, [Custom domains with automatic HTTPS](../benefits.md#custom-domains-tls) _(hosted)_, [Managed Postgres](../benefits.md#managed-postgres) _(hosted)_, [Managed object storage](../benefits.md#managed-buckets) _(hosted)_, [Write-only hosted secrets](../benefits.md#hosted-secrets) _(hosted)_, [Telemetry wired with no keys](../benefits.md#hosted-otel-injection) _(hosted)_, [Uptime and certificate probes](../benefits.md#uptime-cert-probes) _(hosted)_, [Prod gated on staging's verdict](../benefits.md#release-health-gate) _(hosted)_, [LLM access without a key](../benefits.md#llm-no-key) _(hosted)_, [Deploy with no account](../benefits.md#claimable-deploys) _(hosted)_ | Shipped |
| 4. Grow beside     | Start a forge project around the legacy app with `forge project new --kind service --beside <dir>` and write new features forge-native next to it.                                                                | [New services beside a legacy app](../benefits.md#grow-beside-legacy), [Proto in, full stack out](../benefits.md#proto-to-everything), [Every request traced and measured](../benefits.md#edge-telemetry), [SQL migrations are the schema](../benefits.md#sql-first-schema)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                    | Shipped |
| 5. Native          | Port the rest of the app onto forge, one service at a time and only where it pays, with the Move to Forge workflow or by hand.                                                                                    | [Move to Forge workflow](../benefits.md#move-to-forge-workflow) _(Reliant)_, [One marker, a whole entity](../benefits.md#entity-from-one-marker), [Dashboards derived from code](../benefits.md#generated-dashboards), [CRUD tests come free](../benefits.md#entity-lifecycle-tests), [Auth that fails closed](../benefits.md#auth-fail-closed)                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                | Shipped |

---

<a id="observe"></a>

## 0. Observe

Send the app's telemetry with `forge obs init <env>` (any language, any host; `--lang <lang>` prints the bootstrap file), and check scheduled jobs in with `forge obs checkin`.

**Start:** `forge obs init prod` · **Playbook:** `forge skill load observability/monitoring-only` · **Status:** Shipped

**What you get:**

- [Monitoring for any app](../benefits.md#monitoring-any-language) _(hosted)_: An app forge never built — any language, any CI, any infrastructure — sends its traces, logs and metrics to Reliant with the standard `OTEL_*` variables, and `forge obs` reads its issues, logs and release health.
- [OpenTelemetry bootstrap per language](../benefits.md#otel-bootstrap-any-language): `forge obs init --lang <lang>` prints the bootstrap file that sends an app's traces and logs over OTLP, with exceptions as ERROR records, for Go, Node, Python, Ruby, .NET, Java, Deno (Supabase Edge Functions), Swift and Android, offline and with no sign-in; `--write` writes it and never overwrites an existing file without `--force`.
- [Prove each deploy is good](../benefits.md#obs-check): `forge obs check <env>` compares the window after a promotion with the equal window before it, per service, lists what the release opened, and exits pass, fail, could not tell or timed out.
- [A daily health digest](../benefits.md#obs-health-digest): `forge obs digest <env>` reports an env's health over a range (a day by default) as one markdown or JSON report: healthy, regressed or not_enough_signal, with the new and regressed issues, firing alerts, workloads needing a look and the release in force, and exits like `forge obs check`, so an agent reads it before it works and a scheduled job files it.
- [Heartbeats for unseen scheduled jobs](../benefits.md#heartbeats-external-jobs): A scheduled job forge does not run (a pg_cron job, a GitHub Actions schedule, a Supabase cron, a nightly script) checks in with `forge obs checkin` or one OTLP log record, and a `forge.Heartbeat` on the env raises HeartbeatMissed when a run is late or reports an error.
- [Error issues tied to releases](../benefits.md#issues-triage): Errors group into issues with culprit, frames, trace, events per version and suspect commits, and `resolve --in next` ties a fix to the next release: events from what is live stay quiet, and an event from a release promoted after the resolve reopens the issue as a regression.

---

<a id="record"></a>

## 1. Record & secure

Add `forge release record` after the deploy step your CI already runs (`forge project new --in-place --kind any` or `--kind observe` declares what the repo ships), and scan the repo with `forge security scan`.

**Start:** `forge release record --env prod --version "$V"` · **Playbook:** `forge skill load deploy/record` · **Status:** Shipped

**What you get:**

- [Record deploys from existing CI](../benefits.md#record-deploys): One `forge release record` step after the deploy job your pipeline already runs gives monitoring a deploy marker per release, in any repo and any language, with no deploy/kcl and nothing built or applied by forge.
- [Adopt any stack in place](../benefits.md#adopt-any-stack): One detector (`forge project detect`) names each build unit of a repo (a Dockerfile; a Next.js, Astro, Vite, SvelteKit, Remix, Nuxt, Eleventy, Hugo or plain HTML site; a Node, Django, FastAPI, Flask, Rails, Ruby, Go or Rust service; Supabase, Xcode, XcodeGen, Tuist, Swift package, Gradle or Deno) with the build forge suggests and how it runs, saying which ports and start commands are guesses and whether Reliant Cloud runs the unit with no further config today (each claim backed by a test that builds that stack: see deploy-any-repo), with a monorepo's workspace members (npm, pnpm, yarn, Cargo, go.work, Nx, Lerna) as units of their own. `forge project new --in-place --kind any` declares each unit as a record-only workload, and `--kind observe` writes only the env documents monitoring and recorded deploys read, so a repo forge does not build gets releases, health checks and gates without a rewrite.
- [Declare an env in YAML](../benefits.md#env-document): An environment is declared in KCL or in a plain YAML/JSON env document (`deploy/envs/<env>.yaml`) that IS what KCL renders to, validated against a generated, versioned JSON Schema with errors that name the path and the field, and every forge command reads either one the same way.
- [Release timeline per environment](../benefits.md#release-ledger): Every promotion is an append-only ledger entry, so `forge env releases` answers what was live at any moment (or for any trace id) and what changed: commits, PRs, shape diff, migrations, gates, health.
- [DORA metrics from the ledger](../benefits.md#dora-metrics) _(hosted)_: Change-failure rate and time to restore are computed from the release ledger and alert history, not hand-reported.
- [One security scan, any repo](../benefits.md#security-scan-any-repo): `forge security scan` scans any source tree, forge project or not, for vulnerable packages in every manifest and lockfile syft reads, committed secrets, package licenses and GitHub Actions not pinned to a commit, and prints one report with a suggested fix per finding.

---

<a id="gate-and-drive"></a>

## 2. Gate & drive

Give each workload a deploy hook or a `forge.platforms` preset, turn your checks into gates with `forge gate run`, and deploy through `forge env deploy`, your platform still doing the shipping.

**Start:** `forge env verify prod` · **Playbook:** `forge skill load deploy/external` · **Status:** Shipped

**What you get:**

- [Keep your deploy tool](../benefits.md#external-deploy-tooling): A workload bound to `forge.OnExternal` is built, released and promoted by forge and then shipped by your own Helm, Fly.io, Cloud Run, ECS or Argo CD through four optional argv hooks, so adopting forge does not mean replacing the pipeline that deploys today.
- [Deploy presets for your tools](../benefits.md#deploy-presets): Presets in `forge.platforms` (`fly.App`, `supabase.Functions`, `testflight.Upload`) bind a workload to its own tool's deploy command and credentials, in place of hand-written `forge.OnExternal` hooks.
- [Any check becomes a gate](../benefits.md#gate-run-any-check): `forge gate run <name> -- <command>` runs any check (a test runner in any language, a script, a simulation suite) and writes its result as a gate document that `forge env deploy <env> <version> --gate` carries, so an env that requires the gate refuses a promotion without a passing one.
- [Pre-deploy parity verification](../benefits.md#env-verify-parity): `forge env verify <env>` compares, per workload, the digest the env's promotion pins against the digest running and runs your tool's own dry run, while building, recording and deploying nothing, so forge's first deploy of an existing project is known to change nothing.
- [Required checks and your approvals](../benefits.md#promotion-required-gates-approval-hook): An env refuses a promotion that does not carry its required checks as passed, or that your own approval system did not approve, enforced where the env's ledger lives so no client can skip it.
- [Rollback floors per environment](../benefits.md#rollback-floors): A rollback floor refuses every deploy of a release older than it to one environment before anything is built: set one by hand or with `forge env deploy --floor`, and promoting a release that carries a `forge:breaks-rollback` migration or a `deploy/rollback-floors/<id>.yaml` declaration raises one on its own.

---

<a id="host"></a>

## 3. Host

Bind the env to Reliant Cloud: `forge project new --in-place --kind app` for an app with a Dockerfile (`--kind site` for a static site), then `forge env deploy prod`.

**Start:** `forge project new --in-place --kind app --dry-run` · **Playbook:** `forge skill load deploy/hosting` · **Status:** Shipped

**What you get:**

- [Adopt an existing app](../benefits.md#adopt-existing-project): An app that already exists, in any language, keeps its code: one command, `forge project new --in-place --kind app`, reads its Dockerfile(s) and compose file (ports, Postgres, migration command, credentials) — or, with no Dockerfile, builds a Next.js, Remix, SvelteKit, Nuxt, Astro, Node, Django, FastAPI, Flask, Python, Rails, Rack, Go or Rust app from the Dockerfile forge maintains for its stack — and writes only `forge.yaml` and `deploy/kcl/` (dev, staging and prod envs with a managed Postgres and a pre-rollout migration job), printing what it detected and what it assumed (`--dry-run` prints the files instead). `--claimable` sizes prod for a deploy with no account. Then work in tiers you can stop after (ship it, see it with OpenTelemetry, harden it with gated promotion and CI, and move pieces onto forge's Go stack only when that pays). `forge project new --in-place` and `forge project migrate import` bring an existing Go repository onto forge without a rewrite, with migration skills for service, CLI and library projects.
- [Services, workers, jobs and crons hosted](../benefits.md#hosted-workloads) _(hosted)_: Services, workers and gating jobs run hosted under a restricted profile (read-only root filesystem, no service-account token, restricted pod security, quota and egress containment), sidecars included, and so do cron jobs where the env's control plane has switched them on, each run its own pod billed per second; operators need a cluster you run.
- [A live URL on deploy](../benefits.md#live-hostname) _(hosted)_: Every hosted app and site gets its own platform hostname the moment it deploys.
- [Static hosting with a CDN](../benefits.md#static-hosting-cdn) _(hosted)_: A static site is served from a platform-owned bucket behind a CDN, invalidated on release, with per-env runtime config without a rebuild and old releases retained.
- [Custom domains with automatic HTTPS](../benefits.md#custom-domains-tls) _(hosted)_: Claim a hostname, publish the DNS records forge prints, and the platform verifies it, issues and renews the certificate and serves it, with bind and rebind between envs and no spec edit.
- [Managed Postgres](../benefits.md#managed-postgres) _(hosted)_: An environment on Reliant Cloud gets Postgres the platform provisions and operates, each database its own server in your (org, environment) namespace, so no other tenant shares it and staging can never get a credential for prod's data.
- [Managed object storage](../benefits.md#managed-buckets) _(hosted)_: A declared `forge.Bucket` becomes a platform-owned bucket in hosted envs (MinIO in dev), with credentials and CORS origins managed for you.
- [Write-only hosted secrets](../benefits.md#hosted-secrets) _(hosted)_: Hosted secrets are stored in an OpenBao-backed store, write-only (set once, never read back), scoped to one (org, env), with per-workflow access grants.
- [Telemetry wired with no keys](../benefits.md#hosted-otel-injection) _(hosted)_: The platform injects the OTLP endpoint and a per-env telemetry token into every hosted pod, so logs, traces and metrics flow with nothing to configure.
- [Uptime and certificate probes](../benefits.md#uptime-cert-probes) _(hosted)_: The platform probes a hosted env's public frontends and routes from outside on a schedule with no declaration, and alerts on failing checks and on certificates expiring within 14 and 3 days.
- [Prod gated on staging's verdict](../benefits.md#release-health-gate) _(hosted)_: A declared `HealthGate` makes the control plane refuse a prod promote until staging holds a PASS for that release, inside the promotion's transaction, with an audited override for incidents.
- [LLM access without a key](../benefits.md#llm-no-key) _(hosted)_: Declare `forge.LLM { runtime = forge.OnHosted {} }` and give a workload `forge.llm_env()`, and the platform puts a per-env, capped, billed key in the pod for the official OpenAI and Anthropic SDKs, unmodified, so the app never holds a provider key.
- [Deploy with no account](../benefits.md#claimable-deploys) _(hosted)_: `forge env deploy <env> --claimable` publishes one static site, or one service with one database, with no signup and prints a live URL plus a claim link valid 72 hours.

---

<a id="grow-beside"></a>

## 4. Grow beside

Start a forge project around the legacy app with `forge project new --kind service --beside <dir>` and write new features forge-native next to it.

**Start:** `forge project new --in-place --kind service --beside legacy --dry-run` · **Playbook:** `forge skill load adopt/strangler` · **Status:** Shipped

**What you get:**

- [New services beside a legacy app](../benefits.md#grow-beside-legacy): `forge project new --kind service --beside <dir>` scaffolds a forge Go project around an app it does not replace yet: the legacy app's Dockerfile or compose workloads are declared beside the new API in every env, hosted on Reliant Cloud with the env's managed database, so new features are written forge-native while the old app keeps running.
- [Proto in, full stack out](../benefits.md#proto-to-everything): One proto definition generates Connect handlers, CRUD wiring, typed frontend hooks and tests, so API, server and UI cannot disagree.
- [Every request traced and measured](../benefits.md#edge-telemetry): Each RPC is one span, one metric sample and one log record at the edge with a W3C trace and request id, and every component call and ORM query is a child span — no hand-written tracing.
- [SQL migrations are the schema](../benefits.md#sql-first-schema): You write plain SQL migrations; forge applies them to a real ephemeral Postgres and projects the entity structs, typed ORM, per-entity stores and CRUD wiring from the result, so the code cannot disagree with the database.

---

<a id="native"></a>

## 5. Native

Port the rest of the app onto forge, one service at a time and only where it pays, with the Move to Forge workflow or by hand.

**Start:** `forge project new --in-place --kind service --dry-run` · **Playbook:** `forge skill load migration/port-go` · **Status:** Shipped

**What you get:**

- [Move to Forge workflow](../benefits.md#move-to-forge-workflow) _(Reliant)_: A built-in workflow migrates an existing codebase into a forge project, gated on forge's exit codes with approval steps.
- [One marker, a whole entity](../benefits.md#entity-from-one-marker): Mark a proto message `// forge:entity` and one `forge scaffold` writes the create-table migration, the CRUD rpcs, the managed fields, the ORM projection, a lifecycle test, the list, detail, create and edit pages, nav and mock data.
- [Dashboards derived from code](../benefits.md#generated-dashboards): Process and role dashboards are generated from the deployed commands and the composition graph, and `forge obs dashboards audit` replays an empty panel to say why it is empty.
- [CRUD tests come free](../benefits.md#entity-lifecycle-tests): Scaffolding an entity also writes its CRUD lifecycle test, so new tables are tested from their first commit.
- [Auth that fails closed](../benefits.md#auth-fail-closed): Every rpc needs a valid credential unless its proto says `auth_required: false`, so a forgotten annotation never publishes an endpoint and there is no second allow-list to drift.
