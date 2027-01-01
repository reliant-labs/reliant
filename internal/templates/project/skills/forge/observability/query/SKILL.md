---
name: observability/query
description: The feedback loop from the CLI — forge obs status for what is wrong now, forge obs check after a deploy, then issues, traces, logs, endpoints, ops, blast radius and metrics; forge env releases for what was live when; forge db query for the rows. Backends (local ClickStack, the control plane), the JSON contract, suggested next commands, and the exit codes a CI gate branches on.
keywords:
  - logs
  - search logs
  - tail logs
  - production logs
  - traces
  - distributed tracing
  - slow endpoints
  - slow requests
  - apm
---

# Querying the running system: `forge obs`

Did it work, what broke, what is slow? `forge obs` reads the env's telemetry; `forge env releases` says what was live when. For database rows, use `forge db query` (`db/query`).

For real-user page speed (Core Web Vitals: LCP, INP, CLS p75 per page), use `forge obs vitals <env> --class human`, not Lighthouse. It reads browser SDK telemetry, excluding bots (`observability/site-speed`, including the raw `forge obs query` fallback).

## The loop

```bash
forge env deploy prod
forge obs check prod --wait --json          # 0 PASS · 1 FAIL · 2 cannot tell (incl. low traffic) · 8 check again later (wait timed out, quota spent)
# on FAIL, the document's findings[] and suggested[] name the next commands:
forge obs issue ISS-7f3a prod --json        # culprit, latest event, trace id, suspect commits, the release live
forge obs trace 0af7651916cd43dd8448eb211c80319c prod
forge obs logs prod --trace 0af7651916cd43dd8448eb211c80319c
forge db query prod "select count(*) from jobs where crew_id is null" --confirm-env prod --reason ISS-7f3a
# fix, deploy, check again; then
forge obs issue resolve ISS-7f3a prod --in next
```

No deploy to judge, just "something is wrong"? Start with `forge obs status prod`: the services, the new and regressed issues, the alerts, the suspended or unhealthy workloads, whether telemetry is arriving and the release in force, in one document. Since yesterday, rather than now: `forge obs digest prod` (`observability/digest`).

## Backends

`[env]` defaults to `dev`. The env's KCL decides where telemetry lives:

| Env declares | Backend |
|---|---|
| no destination (host processes, the local ClickStack) | **local**: queries the ClickStack `forge env up` started. Down: exit 2 with `forge env up <env>` |
| hosted workloads, `destination.token_from_control_plane`, or cluster-only workloads with a declared `control_plane` | **cloud**: the env's control plane's ObservabilityService / IssuesService, with your credential (under Reliant, the Reliant sign-in and no other; a stored `forge login` is not used). A cluster runtime remains self-managed, not hosted |
| a third-party destination | exit 2: forge queries only the local ClickStack or the control plane |
| a local env whose `forge env up` sent telemetry to the hosted store (`dev_telemetry`, recorded in `.forge/obs/backend-<env>.json`) | **cloud**, bound to the record's org, env and instance |
| observability off | exit 2, naming the KCL to add |

Choose the env, not a backend: env names are arbitrary (`prod` does not imply hosting). A missing runtime/remote endpoint, or mixed local and cluster workloads without a destination or explicit local/ephemeral lifecycle, exits 2 rather than guessing local. A local lifecycle with host processes and local k3d workloads keeps using the local ClickStack. `--backend local|cloud` remains a diagnostic override. Every document names `scope.env`, `scope.backend` and, for cloud, `scope.env_id`.

A hosted-dev env is shared by every `forge env up` stack of it (your worktrees, your teammates'), so its reads default to THIS checkout's instance: `scope.instance {id,label,user}`. `--instance <id|label>` reads another (an id is the control plane's `scope.instance.id`; a label resolves only through the records `forge env up` wrote on this machine), `--all-instances` the whole env, `--user <user>` every instance of one user (`--instance-user` on `sessions`). `suggested[]` repeats a non-default choice. A control plane that does not acknowledge the narrowing is exit 2, never the whole env shown as the instance. Raw SQL (`query --sql`, sql panels) cannot be narrowed: it is refused until you pass `--all-instances`, and `status` lists the env-wide alerts and deliveries under `not_evaluated`. `obs changes dev` still reads the local ledger.

Local and cloud compile through ONE query compiler (`forge/pkg/obsquery`), so a query that works locally means the same against prod. Local issues are grouped at query time with the same fingerprint (sfp2) the control plane computes at ingest. They carry no state: resolve and ignore exist only on cloud, and `--since-release` / `--since-deploy` need a hosted env.

## Verbs

| Verb | Answers |
|---|---|
| `forge obs status [env]` | What is wrong right now: per-service rate, errors and p95; new and regressed issues; alerts firing or pending (cloud); the workloads suspended or needing a look, and how many there are (cloud: a suspended env serves no traffic and emits no telemetry, so this is what tells it from a quiet one; suggests `forge env start`); when the newest log and span arrived, and whether the telemetry token reached the cluster (cloud); the release in force and the last 5 changes |
| `forge obs digest [env]` | How did the env do since yesterday: `healthy` (0), `regressed` (1) or `not_enough_signal` (2), with the issues first seen and regressed in the range (default 24h), the firing alerts, the workloads needing a look and the release in force's check, as markdown (default) or `--json`. `--workflow` prints the Reliant workflow that files it on GitHub every morning (`observability/digest`) |
| `forge obs workloads [env]` | Restarts, crash loops, last termination reason (OOMKilled, Error, ...), ready/desired replicas and the latest Kubernetes warning per workload, plus failed Job runs — the cluster state a hosted user has no kubeconfig for (cloud; `--all`, `--jobs failed\|all\|none`, default 24h, max 7d). Suggests the `obs logs` command narrowed to the worst workload |
| `forge obs check [env]` | Did the deploy work? Before/after the promotion: error rate, p95 (server spans, else platform ingress), browser errors and page loads, new and regressed issues, alerts, restarts. `--client <app> [--build B]` judges a mobile app's build instead, by its adoption over `--window` (default 7d): crash-free sessions/users/exits against the `forge.ClientApp`'s `release_health` and the previous build; same exit codes, and `low_adoption` (2) is not final, so `--wait` polls through it |
| `forge obs changes [env]` | What changed: promotions, rollbacks, failed deploys and activity, newest first (locally: this machine's ledger and `forge env up` starts) |
| `forge events list\|tail` | The org's typed platform events across envs (releases, verdicts, gates, alerts, issues, test runs, scans), the ones Reliant automations trigger on; `tail` follows them (`observability/events`) |
| `forge obs issues [env]` | Grouped server failures: ERROR records, WARN ones with `error_class=server` (not `deadline=caller`), crashes a client reports with no severity (unspecified severity + `exception.type`: OpenTelemetry Android `app.crash`, MetricKit; local now, hosted once the control plane adopts it), and a failed request's span exception that no log record reports (the innermost failed span's exception event, when the service's entry span failed and the service logged no failure in that trace; titled `exception.type: message`, culprit `code.function.name` else the span name; local now, hosted once the control plane adopts it) (`--status`, `--since-release`, `--since-deploy`, `--platform server\|browser\|ios\|android\|react-native`: a mobile platform is the issues of the env's `forge.ClientApp`s of it, labelled with it in both backends, `--assignee <user-id\|me\|none>`, `--sort last\|first\|events`, `--page-token`). Issues that share a cause and first fired together are one INCIDENT and collapse under the first (`+N related`); `--expand-incidents` lists them all, `--incident-window` sets how close "together" is (default 10m). Nothing is merged | Cloud rows carry `assignee`, `incident_key`, `related_count`.
| `forge obs issue <id> [env]` | Everything needed to fix one issue: culprit, frames, latest event and its trace, events per version, co-occurring issues, the other issues of its incident, the release live when it was last seen, suspect commits from local git (`--events N`); on a cloud env also its assignee and the newest `--timeline-limit N` (default 10) timeline entries, oldest first: status changes, comments, assignment, linked chats |
| `forge obs issue resolve\|ignore\|unresolve <id> [env]` | Triage (cloud; needs `obs:triage`): `resolve --in next\|<version>`, `ignore --until 72h` |
| `forge obs issue comment <id> <text> [env]` | Add a comment (cloud; needs `obs:triage`) |
| `forge obs issue edit-comment <id> <comment-id> <text> [env]` | Replace one of your comments (cloud; needs `obs:triage`) |
| `forge obs issue delete-comment <id> <comment-id> [env]` | Remove a comment: its author, or an org owner or admin (cloud; needs `obs:triage`) |
| `forge obs issue assign <id> <user-id\|me\|none> [env]` | Set or clear the assignee (cloud; needs `obs:triage`); sends the version it read, exits 1 `changed since you read it` if the issue moved, never retries |
| `forge obs maintenance declare\|list <env>` | Declare planned maintenance (`--from`, `--to`, at most 24h, `--reason`; `--all-envs`), so server errors seen only inside it open or reopen no issue; it silences no alert and cannot be withdrawn (cloud; declare needs `obs:triage`, list `obs:read`). `observability/query/issues` |
| `forge obs statuspage incident open\|update\|resolve\|list <env>` | Draft the incidents an env's status page shows (cloud; drafts need `status:write`, list `obs:read`); a person publishes them in the console, never forge. `observability/status-page` |
| `forge obs statuspage maintenance schedule\|update\|cancel\|list <env>` | Draft an env's status page maintenance windows (cloud; writes need `status:write`, list `obs:read`); a person publishes them, and only a person changes or cancels a published one, in the console. `cancel` only before the start; `update --end now` ends one. `observability/status-page` |
| `forge obs sessions [env]` | Real-user browser sessions that started in the range, newest first (`--has-error`, `--has-replay` (any recorded replay, including incomplete snapshots), `--replay-playable` (a replay the console can play), `--exclude-bots`, `--user`, `--path`, `--since` up to 30d, `--limit`, `--page-token`); `--json` gives each recording's own span (`replay_offset_ms`, `replay_duration_ms`) and `replay_playable`. Hosted envs only |
| `forge obs users [env]` | Users over the range (`--since`, default 7d, up to 90d) and the one before: active, new, returning, per env, with `--series N` daily counts and `--seen-total`. Hosted envs only |
| `forge obs builds [env] --client <app>` | A mobile app's (`forge.ClientApp`'s) release health per build, newest first (`--since`, default 7d): sessions and crash-free sessions, users (`app.installation.id`, else `user.id`) and crash-free users, crash and error records, and its process exits and crash-free exits (MetricKit on iOS, ApplicationExitInfo `app.exit` records on Android). A build is `app.build`, else `service.version`; a crash is FATAL, no severity with `exception.type`, or the `app.crash` / `device.crash` event. A rate is `-` when there is nothing to divide |
| `forge obs client-symbols upload <env> <app> --build <b> <files>` | File a mobile app build's dSYMs (a `.dSYM`, or an archive's `dSYMs` folder), R8 / ProGuard `mapping.txt`, unstripped NDK libraries (`.so`, or Gradle's `merged_native_libs` folder; native frames resolve by build-id) or JavaScript source maps: in the platform registry for a hosted env, in `.forge/client-symbols/<env>/` otherwise. A release cut files the ones a `forge.BuildOutput` declares with a debug `kind` and a `client_app`. The app's issues then group by symbolicated frames (`csfp1-` ids locally) and `obs issue` shows them. `list <env> [app]` shows what is filed. Exit 1 not a debug file, 2 could not file |
| `forge obs session <id> [env]` | One session as a text timeline: pages, clicks on masked selectors, failed requests, errors with their issue, custom events, trace ids (`--limit`, `--page-token`). No replay bytes. Exit 1 not found, 2 could not look |
| `forge obs logs [env] [query]` | Search and tail (`--trace`, over the trace's own time range; `--severity`, `--oldest`, `--page-token`; `--follow` polls, every `--interval`, default 2s) |
| `forge obs traces [env]` | Find traces (`--slow`, `--min-duration`, `--errors`, `--route`, `--page-token`) |
| `forge obs trace <trace-id> [env]` | One trace as a capped tree; error spans and the critical path are always expanded (`--full` lifts the caps; `--logs N` linked log lines); carries the release live when it started. Each span line shows how it ended (`rpc=CANCELED`, `http=403`, `error.type`, a statement's summary, ClickHouse `read_rows` and `query_id`) and a failed span's exception; a log that warns, fails or carries an `error` is printed under its span with its error and cause; a component call that failed with a server fault or ran slow (and a failed browser RPC) shows its recorded arguments, `↳ arguments (error): orderID=ord_7 note=[len=42]` (`forensics{reason,arguments,truncated}` on `errors[]`, beside `function` and `file`, and on the tree; redacted: `observability/component-chain`); a span whose children cover little of it gets `⋯ uninstrumented 9.99s of 10.00s`: the time went to code that emitted no span, so look there. Past 10,000 spans the read stops and says so (`158,864 spans (10,000 read)`): time past it is `⋯ not read`, runs carry the whole trace's count, and its spans by name follow. `--transcript` prints its GenAI steps instead (workflow → node → agent → model / tool call, each with model, tokens, reported cost, latency, TTFT, retries and error.type; metadata only unless you hold the hosted env's `obs:content:read` grant and it captures content, then each step's audited messages too; `transcript.content` says which), and `--json` adds them as `transcript{}` |
| `forge obs endpoints [env]` | Busiest, slowest or most failing endpoints (`--sort requests\|p95\|errors\|rate`, `--top`, default 10); CLIENT P95 (`client_p95_ms`, `client_calls`) is the browser's view of the rpc, from `forge.rpc.client` spans, `client_note` when unreadable |
| `forge obs ops [env]` | Component ops (`<pkg>.<Method>`) and RPCs by traffic, with each op's code location (`--sort calls\|p95\|errors\|rate`, `--top`, default 20, `--kind rpc,endpoint,component`, `--name <op>` for named ops only) |
| `forge obs blast-radius [env]` | The diff (`--base`, default the merge-base with origin/main; `--head`, default the working tree) mapped to the ops it changes, with their traffic (`--since`, default 7d); no env: the mapping alone. Which to run when: `observability/query/ops` |
| `forge obs removed-rpcs <env>` | May this change remove its rpcs? Exit 0 nothing called them (`--since`, default 14d, at most 30d), 1 still called, 2 cannot tell (`observability/query/ops`) |
| `forge obs metrics list [env]` | The metric catalog (`--contains`): kind, monotonic, temporality, services, last seen, series estimate; locally, merged with the declared schema (`declared`, `seen`) |
| `forge obs metrics describe [env] <metric>` | One metric: interval, attribute keys with value counts, suggested breakdowns, the declared spec |
| `forge obs metrics query [env] <metric>` | A metrics panel, as the console explorer runs it: `--agg`/`--quantile`, `--query NAME=metric[:agg[:q]]`, `--where NAME:key=value`, `--filter`, `--group-by` (repeatable), `--formula`, `--kind line\|number\|table\|bar`, `--top`, `--compare 24h\|prev-release`, `--step`, `--panel-out FILE` |
| `forge obs metrics exemplars [env] <metric>` | Sampled observations with their traces (`--at T`, `--from/--to`, `--min-value`, `--where`, `--group KEY=VALUE` for one series of a grouped panel); `trace_stored` says whether `forge obs trace` will find the trace |
| `forge obs metrics declared` | The metrics the project's code declares |
| `forge obs traffic [env]` | A hosted static site's edge traffic from the CDN's request logs: totals and top pages split into humans, agents and crawlers; `--by page\|status\|agent\|referrer\|country`, `--class` (a UA class or `human`, `agent`, `crawler`, `ai`, `bot`), `--site`. Reliant Cloud only (`observability/edge`) |
| `forge obs vitals [env]` | Real-user Core Web Vitals: the p75 of LCP, INP, CLS, FCP and TTFB per frontend, then per route or `--by release`, each with its samples and a good / needs-improvement / poor grade. It counts bots and says how many; `--class human` is the visitors alone (default 7d, at most 30d; `observability/site-speed`) |
| `forge obs query [env] --sql "…"` | Anything else: raw SQL behind the read-only guard (`--sql-file`, `--panel FILE`, `--param name=value`, `--step`) |
| `forge obs profile`, `forge obs alerts check`, `forge obs dashboards check` | Flamegraphs, alerts-as-code and dashboards (`observability/profiles`, `observability/alerts`, `observability/dashboards`) |

Common flags of the telemetry verbs: `--since 2h` (or `--from/--to`), `--service` (repeatable), `--filter k=v` / `k!=v` (repeatable; `k` is an allowlisted key such as `http.route`, or any attribute named by its map: `span.attr.<k>` on traces, `log.attr.<k>` on logs, `resource.attr.<k>` anywhere, so `forge obs traces prod --filter span.attr.chat.id=<id>` finds every trace one of whose spans carries that chat), `--backend local|cloud`, `--limit` (list verbs), `--json`, `--fields a,b.c`, and `--explain` (alias `--print-sql`), which adds the compiled `statements[]{purpose,sql,params}` to the document instead of running them. Copy a statement into `forge obs query --sql` when the structured verbs can't express what you need. `FORGE_OBS_DEBUG=1` logs each raw query's literal-free shape to stderr. `status` and `changes` take the time, backend and output flags but not `--filter` or `--explain`; `check` has its own (below).

**Which ops, when** (`observability/query/ops`): before editing a component or handler, `forge obs ops <env>` or `forge obs blast-radius <env>` says how hot and fragile the code is; reviewing a PR, `forge obs blast-radius <env> --json`; after a deploy, `forge obs check` (its `changed_op_*` findings).

## Issue assignment filters

`forge obs issues <env> --assignee me|none|<user-id>` and `forge obs issue assign <id> me|none|<user-id> <env>`. `me` is the verified credential's person (an organization automation token is refused, exit 2); how each value reaches the API and the local behaviour: `observability/query/issues`.

## What is wrong now: `forge obs status`

Each section is read on its own and concurrently. A section the backend cannot answer is **absent**, named in `unread`, with the reason in `warnings`; a section the backend does not have (alerts and workloads, locally) is named in `not_evaluated`. A section that was read and is empty is `[]`: "none", not "unknown". The exit status is **2** (`ok: false`) when any evidence could not be read, including partial sections reported in `warnings`; readable sections and the release are preserved. A complete read exits **0**: status reports, it does not judge health. Gate a release with `check`, not `status`.

## Release health: `forge obs check`

`forge obs check <env> --wait --json` after every deploy proves the release good (exit 0), regressed (1), not proven (2) or not yet judgeable (8). Its flags, the `release_health` policy (`fail_on`, `warn_on`), the exit codes and the INCONCLUSIVE `reason_code`s are in **`observability/check`**; how each finding is judged is in `observability/release-health`.

## Investigate a user session

"A user hit a bug": `forge obs sessions <env> --has-error`, then `forge obs session <id> <env>` for what they did, in order. Reading the timeline and following its ids is `observability/sessions`.

## What was live when: `forge env releases`

List promotions, inspect a release or find the release live at a timestamp or trace: `observability/query/releases` covers the commands, health polling costs and live-release fields.

## The JSON contract

- **One document on stdout.** It has `ok`, `exit_code` and `error`, computed from the same error the process exits with, plus `schema`: `forge.obs.<verb>/v1` (`status`, `digest`, `check`, `changes`, `issues`, `issue`, `sessions`, `session`, `logs`, `traces`, `trace`, `endpoints`, `ops`, `blast_radius`, `removed_rpcs`, `metrics_list`, `metrics_query` (v2), `metric` (describe), `metric_exemplars`, `query`; `maintenance`; `statuspage.incident`, `statuspage.incidents`, `statuspage.maintenance` and `statuspage.maintenances`). A failure is `{schema, ok: false, exit_code, error, suggested[]}`. Progress and warnings go to stderr. `logs --follow --json` is NDJSON and ends with an envelope line.
- **`query_mode`** is `structured` or `raw` on every document: which path answered.
- **`scope`** echoes env, backend, env id, time range and services.
- **Bounded by default.** Lists carry `truncated`, `next_page_token`, and `omitted` where a cap cut items.
- **`suggested`:** up to 3 complete, runnable next commands. Run them; don't paraphrase them.
- **`--fields`** projects the document (dotted paths) to save tokens. Each verb's `--help` lists its schema's fields; a misspelled one is refused with the real list.
- **No placeholders.** A missing key means unknown.

Exit codes are shared by every verb: **1** = you asked for something wrong (bad query, guard refused, policy refused); **2** = forge could not look (unreachable, auth, quota, telemetry off, the control plane does not serve the call yet). A gate must treat 2 as "not proven good". Except in `obs check`, where a spent quota is **8** (above).

## Machine credentials

CI tokens read telemetry with `obs:read`; a person mints the CI token in the web app (Settings → API tokens, https://app.reliantlabs.io/settings/tokens). Triage needs `obs:triage`, and `forge env releases` against a cloud env also needs `deploy:read`. Under Reliant, the credential helper grants these from the person's own authority.

## One cause, many issues

The fingerprint (sfp2) folds a normalized error class into records with no `exception.type`, and issues that share a cause and first fired together collapse into one incident without being merged: `observability/query/incidents`.
