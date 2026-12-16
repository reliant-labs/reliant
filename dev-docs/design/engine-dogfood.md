# Reliant Engine dogfood: PR review on Engine

**Status:** plan, with the code prepared. Nothing is switched on. Every prod change is in
[Cutover](#9-cutover-owner-approved-steps) and waits for the owner.

**Decision (owner, 2026-12-01):** dogfood Reliant Engine on one real internal automation before
an external design partner does. The goal is slice 1's exit criterion
([reliant-engine.md §11](reliant-engine.md#11-rollout)): a production workflow running for real
end users for two weeks, with every run's cost attributed, no end user able to read another's
run, and no approval ever decided by an app key.

**Stack:** the code here builds on reliant #4160 (`engine/1-integration`), the last PR of the
Engine slice 1 stack. Its merge order is in #4160's body. None of it is on main yet.

## TL;DR

- **Recommended: PR review**, an advisory reviewer published to Engine as `pr-review`. The
  **end user is the repository** (`github:reliant-labs/forge`, …). A reviewer with nothing
  blocking posts its COMMENT at once. One that would request changes asks the repository's
  maintainers first: an **Engine approval decided with the repository's end-user session token**,
  minted after a `/engine approve` comment from an org member.
- **Runner-up: on-call alert triage** (`autopilot-oncall`). It has the best end-user story (one
  end user per alert source) and a natural approval, but today it needs a machine in three places,
  and two weeks of our alerts may be too few runs.
- **Prepared, no prod change:** the published workflow plus 7 runtime scenarios, a Go test that
  it passes the real publish gate with **no machine**, and the caller, a small TypeScript backend
  written only against `@reliantlabs/engine`, with tests on the SDK's in-process fake Engine. The
  caller is also a forge app bound to Reliant hosting (`prod`, `forge.OnHosted`), rendered and
  built locally but never deployed ([§11](#11-the-caller-as-a-forge-app)). All of it is in
  `sdk/ts/engine/examples/pr-review/`.
- **Owner decisions, 2026-12-01** ([§10](#10-owner-decisions)): Reliant hosting for the caller, a
  $0.005 node rate, and 25% sampling after the smoke test. **2026-12-15:** reviews are posted
  as the org's **Reliant GitHub App installation** (`controlplane:github-app:<installation id>`),
  not a bot account's token: no account, no token, no rotation. This supersedes the 2026-12-01
  bot-account decision.
- **Depends on a control-plane change in flight:** a service account may mint tokens through its
  org's App installation, with no push check, capped at `pull_requests: write`, `issues: write`
  and `contents: read`, and only for the repositories on its allowlist ([§3](#3-the-app-and-its-end-users)).
  Until it lands, every GitHub step of a run fails.
- **Cutover needs the owner's go:** enable `engine` and `service_accounts` for our org
  (`55949942-3ee9-4cfc-bb7c-817bdba75186`), set its Engine node rate, create the service account and keys, set
  its repository allowlist, look up the org's App installation id, deploy the caller, and point
  GitHub and Engine webhooks at it. All of it is in [§9](#9-cutover-owner-approved-steps).

## 1. Candidates

Every internal automation that runs on Reliant today, scored against the six criteria. "No
machine" is judged against `internal/workflow/runtime/machine_requirements.go`: no `run`,
`create_worktree`, `git_publish`, daemon-placed action, preloaded machine tool or `daemon:`.

| Automation | Where | No machine | Headless | End user | Approval | Volume (2 wks) | Blast radius | Verdict |
|---|---|---|---|---|---|---|---|---|
| **PR review** (`autopilot-pr-review`) | reliant builtin | **yes** | yes | **repo** | add one | **~3,500 PRs** | **low** (a review, never approve) | **recommended** |
| On-call triage (`autopilot-oncall`) | builtin | no: lease `sleep`, `dir` run `:353`, shell/view tools `:426` | yes (alert webhook) | **alert source / env** | natural to add | low: depends on alerts | low–medium (issues) | **runner-up** |
| Security review (`autopilot-security-review`) | builtin | no: `dir` run `:216`, shell/view/code tools `:264` | yes | repo | add one | as PR review | low | possible; dropping its tools weakens it |
| `pr-reviewer` | control-plane | no: `view` of its brief `:337` | yes | repo | no | as PR review | **high**: its verdict gates merge | shadow only |
| `pr`, `main-red*`, `main-revert`, `rc-*`, `prod-*`, `cp-ci-full`, `e2e-nightly`, `forge-release`, `forge-canary`, `pgo-refresh`, `pipeline-health/slo`, `pr-sweep-daily` | control-plane | no: `run`, `daemon: cicd`/`cp-gate-1`, shell agents | yes | repo / RC | `rc-train` `:1020`, `prod-hotfix` `:259` | high | **high**: merge, revert, release, deploy | poor |
| `run-watchdog`, `disk-janitor`, `sync-checkouts` | control-plane | no: the machine is their subject | yes | none | no | high | medium | poor |
| `autopilot-issue-worker`, `-review-responder`, `pipeline-pr*` | builtin | no: worktree, `git_publish` | yes | repo / PR | no | medium | medium (pushes) | BYOC only |
| `vuln-patch`, `fix-flaky-test` | builtin | no: worktree, `run` | partly (manual) | repo | **yes** | too rare | medium (a PR) | BYOC only; too rare |
| GTM | `internal/gtm/library` | n/a | n/a | n/a | n/a | none | n/a | nothing runs internally |
| Pin bumps | agent PRs + `pin-drift.yml` Actions | no (git, go) | no | repo | no | low | medium | not a Reliant workflow |

The full inventory, with triggers and file:line references, was a read-only survey of
`control-plane/.reliant/workflows/`, `internal/workflow/builtin/`, the GTM library and each repo's
`.github/workflows/`. No workflow that has an approval today runs without a machine, so the chosen
one needed an approval added either way.

### What "moving" means here

Two internal reviewers exist today:

- control-plane's `pr-reviewer` runs inside `pr` on every PR head, and its verdict gates merge.
  It is the live one.
- The builtin Autopilot PR review is the reviewer for customer repos. It last reviewed our PRs
  on 2026-10-21 to 24 (search: "Autopilot pr-review" in reliant, forge and control-plane), and
  none of the last 15 PRs in each repo carries one, so it is not activated on our repos now.

The dogfood moves the **advisory reviewer** onto Engine: Autopilot PR review's job and contract
(one review, never approve, never merge), rebuilt for slice 1's constraints (§2). `pr-reviewer`
keeps gating, untouched. Its verdicts become the dogfood's quality baseline (§8). Moving
`pr-reviewer` itself would put Engine in the merge path. That is the wrong blast radius for a
first production workload.

### Why not on-call triage

It would show Engine's end-user model best: an alert source, env or customer project is a real
"customer's customer". But it needs a machine in three places. A port that only reads (GitHub and
`http/request` reads in place of `dir` and shell) is moderate work and changes how good the
investigation is. Our prod alert volume over two weeks may also give tens of runs, not thousands.
It is the right **second** dogfood, once BYOC is exercised: run it on a cicd daemon owned by the
app's service account.

## 2. What is published

One workflow, `pr-review`, from `sdk/ts/engine/examples/pr-review/pr-review.yaml`:

- **Root `approval: {decider: end_user}`.** Its one approval is decided through Engine with the
  repository's end-user session token. The app key is refused (`end_user_session_required`), and
  so is a person in the Reliant app.
- **Nodes:**
  1. `check`: refuses a run with no repo, PR or connection.
  2. `pr`, `files`: GitHub reads, each naming the org's App installation explicitly. Each mints a
     `pull_requests: read` token for its one repository (`ghdelegated`'s `actionPermissions`).
     There is no "who am I" read: an installation token cannot call `GET /user`, so the bot's
     login is the input `github_login`, default `reliant-labs[bot]`.
  3. `diff`: a compute step that renders the diff, lists generated files and lockfiles by name
     only, and cuts the diff at `max_patch_chars`.
  4. `review`: `builtin://autopilot-agent` with **no tools** and `max_turns: 3`.
  5. `decide`.
  6. When the reviewer would request changes, `ask` (a PR comment naming how to decide) and then
     `confirm` (the approval, 8h timeout).
  7. `event`, then `post` (`github/pr.review.create@1`).
- **It never approves.** `event` is one of two literals, REQUEST_CHANGES only after an `approved`
  confirm, and the model's verdict cannot add a third. The `reviewer_never_approves` scenario
  pins this.
- **It never gates.** Its review carries no `<!-- review-` marker, the token `pr` and the
  review gate read verdicts from (`TestDogfoodPRReviewCarriesNoPipelineMarker`).
- **It says so first.** It posts as the same App bot as the PR pipeline, so the review and the
  `ask` comment both open with **"Engine dogfood — advisory only, does not affect merging."**
  (`TestDogfoodPRReviewWritesOpenWithTheAdvisoryHeader`). After the body, the App appends its
  own signature footer naming the automation (`…, an automation of @<login>`, `ghdelegated.Footer`).
- **Needs no machine.** `TestDogfoodPRReviewPublishesAndNeedsNoMachine` runs the real publish gate
  (`workflowcatalog.Prepare`) and requires `MachineRequirements` to be empty. With `compute` unset,
  `StartRun` runs it with no machine (#4160 §1).

### Why it differs from `autopilot-pr-review` (slice 1 constraints found while preparing this)

1. **An agent's integration tools would not work for an app.** An agent is offered
   `github__*` tools only when the run's **owner** has a usable credential. That is their default
   connection, or the delegated GitHub broker (`internal/llm/tools/integration_tools.go`,
   `connauth`). A service account has neither. An **org** connection is never a default, because
   "an integration alone names the actor's own default and nothing else"
   (`internal/connections/resolver.go`, `lookup`), and a tool call cannot name one. So the
   workflow reads the PR with **action nodes that name the org's App installation**
   (`connection:`, §3), and
   the reviewer gets the diff in its prompt and **no tools**. The cost: it reviews the diff alone,
   without reading the surrounding code. The prompt says so, and tells it not to report what it
   could not confirm. For a partner, this gap matters too. Slice 2's end-user connections (reliant-engine.md §4.3)
   is where an agent gets connection-bound tools.
2. **No `builtin://autopilot-set-labels` / `-ensure-labels` / `-failure-note`.** Fewer writes and
   less blast radius. A failed run is reported by the caller from the `run.failed` webhook.
3. **It is not triggered by GitHub inside Reliant.** The caller starts each run through
   `EngineRunService.StartRun`, the slice 1 path a partner uses. A `triggers:` block would start
   it as a Reliant automation of whoever enabled it, which is not Engine.

## 3. The app and its end users

- **App (service account):** `engine-dogfood-pr-review` in org `55949942-3ee9-4cfc-bb7c-817bdba75186` ("sean's workspace"), created by an
  org admin through `ServiceAccountService.CreateServiceAccount` (control-plane #4361).
- **Keys:** two keys, both `rlat_` (owner decision, 2026-11-30):
  - **Runtime key** (`runs:start`, `runs:read`, `billing:read`): the caller's only credential.
    `runs:start` also covers `UpsertEndUser` and `CreateSessionToken`. `billing:read` reads usage
    for the report.
  - **Setup key** (`triggers:manage`, `runs:read`, expiring in 24h): publishes the workflow and
    registers the webhook endpoint once, and is then revoked. The runtime key cannot republish or
    re-point webhooks.
- **End users:** one per repository, `github:reliant-labs/reliant`, `github:reliant-labs/forge`
  and `github:reliant-labs/control-plane` (display name `owner/repo`), upserted at setup and on
  first use. A repository is the natural "customer's customer": its maintainers decide its
  approvals, and its runs are isolated from the other repositories'. A session token for `forge`
  cannot read or decide a `reliant` run. That is the cross-end-user check, and it is exercised on
  real data.
- **GitHub identity: the org's Reliant GitHub App installation** (owner decision, 2026-12-15).
  Every GitHub step names it by its connection id, `controlplane:github-app:<installation id>`
  (`github_connection` input; `ghdelegated.OrgAppConnectionID`). `connauth` routes that id to the
  org's installation: it checks the run belongs to the org and its owner, the service account, is
  a live member, and control-plane mints a token for the one repository the step names, through
  the installation linked to the org. There is no bot account, no token to store, and nothing
  to rotate. Reviews appear as `reliant-labs[bot]`, never as `reliant-01` or a person.
  - **Permissions.** The App already holds `pull_requests`, `issues` and `contents` on the
    three repositories (the PR pipeline mints and writes with them every day). Each step asks for
    only what it needs: `pr.get` and `pr.list_files` `pull_requests: read`, `issue.comment`
    `issues` and `pull_requests: write`, and `pr.review.create` `pull_requests: write`.
  - **What a service account may mint (control-plane, in flight).** Today a mint checks that the
    run's owner can push to the repository with their own GitHub account. A service account has
    none, so that check would refuse every step. The control-plane change exempts a service account
    of the installation's org from the push check, caps its tokens at `pull_requests: write`,
    `issues: write` and `contents: read`, and allows only the repositories on the service
    account's allowlist (§9 step 5). **The dogfood depends on it.**
  - **Trade-off.** The comments come from the same App identity the PR pipeline's verdicts come
    from. The advisory header (§2) is what tells a reader apart, and the review still carries no
    pipeline marker, so it cannot gate.
- **Funding:** the LLM gateway at cost from the wallet of org `55949942-3ee9-4cfc-bb7c-817bdba75186`
  (D8). Each node is charged at the org's Engine rate (§9 step 3) to the same wallet. That is our
  money moving to ourselves, which is exactly what makes cost per node observable. The org's
  hosting exemption (`grants.prod.yaml`) does **not** waive this. Engine metering (control-plane
  `internal/enginemetering`, `internal/db/engine_node_charge.go`, #4412) charges the wallet, and
  "a paid plan does not exempt the org". Admission also needs the wallet to hold one node's worth.

## 4. How runs start: the caller

The caller is `sdk/ts/engine/examples/pr-review/`, a design partner's backend in miniature. It
uses only the public SDK, so whatever it needs and lacks is an SDK gap we find before a partner
does.

| File | What |
|---|---|
| `app.ts` | Fetch-style handlers `github(req)` and `engineWebhook(req)`, with injected dependencies (no network in tests). |
| `server.ts` | The `node:http` entry: `POST /github`, `POST /engine`, `GET /healthz`. Logs NDJSON to stdout. |
| `config.ts` | Configuration from environment variables; a missing one is named. |
| `github.ts` | Verifies `X-Hub-Signature-256` (WebCrypto, constant-time). |
| `setup.ts` | The one-time cutover script: publish, upsert the end users, register the webhook endpoint. |
| `report.ts` | The two-week report (§8). |

Start rules:

- **What starts a run:** a `pull_request` event `opened`, `ready_for_review`, or `labeled` with
  `agent:re-review`, on an allowlisted repository, for a non-draft PR, **when the PR is sampled**.
- **Sampling:** `PR_REVIEW_SAMPLE_PERCENT` decides deterministically per PR, by a hash of
  `owner/repo#n`. The three repositories opened ~3,500 PRs in the 14 days to 2026-12-01
  (~250/day), more than a dogfood needs.
- **The call:** `engine.runs.start({ workflow: "pr-review", endUser: "github:<repo>", inputs,
  metadata: { repo, pr, sha, reason, source }, idempotencyKey: "pr-review:<repo>#<n>@<sha>" })`.
- **One review per head.** GitHub's redelivery of an event returns the same run.
- **`compute` is left unset,** so the run gets no machine.

Rejected alternative: a Reliant workflow, triggered by GitHub, that calls `StartRun` through
`http/request@1`. It needs no hosting. But Reliant would be starting Reliant, the run would
exercise no SDK, no session tokens and no webhooks out, and failures would blur between the old
engine and the new.

## 5. Where webhooks go

- **GitHub → caller `/github`.** One org webhook for the three repositories, with events
  `pull_request` and `issue_comment` and a shared secret (`GITHUB_WEBHOOK_SECRET`).
- **Engine → caller `/engine`.** One `EngineWebhookEndpointService` endpoint with event types
  `run.started`, `run.completed`, `run.failed`, `run.canceled`, `approval.requested` and
  `approval.decided`, verified with `verifyWebhook`.
  - Each delivery is logged as one NDJSON line (`kind: engine_event`, webhook id, run id, type,
    seq). That makes webhook delivery itself a measured path: every terminal run must have its
    terminal delivery (§8).
  - During a secret rotation, `RELIANT_WEBHOOK_SECRETS` holds both secrets.

**Hosting the caller** (it is a new public endpoint). **Decided (owner, 2026-12-01): option A**,
prepared as a forge app (§11):

| Option | For | Against |
|---|---|---|
| **A. Reliant hosting, as a forge app** (recommended) | Dogfoods hosting too, with deploys, obs check and logs in one place. The Dockerfile is the only new file. | Needs a home: a new forge project or a workload in control-plane; the owner picks. |
| B. A Cloudflare Worker or Vercel function | `app.ts` is already fetch-style, so it runs there unchanged. | Outside our stack. A partner might do this, we would learn less about ours. |
| C. A cicd machine behind the gateway | No new hosting. | A machine becomes load-bearing for a no-machine dogfood, and an inbound port is needed. |

## 6. How approvals are decided

**End-user session, not `org_member`.** The exit criterion is that no approval is ever decided by
an app key. Only the end-user path tests the D4 rule on real traffic. `org_member` (decided in the
Reliant app by a member) would never touch Engine's `Decide`.

The flow:

1. The run comments on the PR: the reviewer would request changes; reply `/engine approve` or
   `/engine deny`.
2. Its `confirm` approval is pending: `approval.requested`.
3. A maintainer replies.
4. GitHub signs the `issue_comment` delivery. The caller verifies the signature, the allowlisted
   repository, and the commenter's `author_association` (`OWNER` or `MEMBER`; `PR_REVIEW_DECIDERS`).
   Anyone else's command is ignored, and no token is minted.
5. The caller mints **one** session token for `github:<repo>` (`runs:read`, `approvals:decide`,
   60s TTL).
6. With that token it lists the PR's pending approvals and `decide`s each one. The comment is
   `by @<login> via <comment url>`, and the idempotency key is `gh-comment-<comment id>-<approval id>`.
7. If nobody decides within 8h, the review is posted as a COMMENT saying it was not confirmed.
   An unattended or timed-out approval never blocks a review.

Considered and rejected for the dogfood: `org_member`. It would be right for a higher-risk step
(a merge, a deploy), and the design keeps it for those.

## 7. Side by side, and rollback

**Side by side.** Nothing old is switched off:

- `pr` and its `pr-reviewer` keep reviewing, gating and merging every PR. The dogfood reviews a
  sample of the same PRs, with no marker and no labels.
- On the three repositories, the PR thread shows both, each from `reliant-labs[bot]`: the
  pipeline's verdict comment and a review opening "Engine dogfood — advisory only, does not
  affect merging." Contributors are told once (cutover step 9) to treat the second as advisory.

**Rollback.** Each step undoes the one above it and stands alone:

1. `PR_REVIEW_SAMPLE_PERCENT=0`: no new runs. In-flight runs finish.
2. Disable the GitHub org webhook. Nothing reaches the caller.
3. `engine.runs.cancel` the in-flight runs (the report lists them).
4. Revoke the runtime key (`RevokeServiceAccountKey`), or take the three repositories off the
   service account's allowlist (§9 step 5): its runs can then mint no GitHub token for them.
5. Revoke `engine` for org `55949942-3ee9-4cfc-bb7c-817bdba75186` (`RevokeOrgEntitlement`). Every Engine RPC fails closed with
   `FEATURE_NOT_ENTITLED` within the cache window (seconds). Revoking `service_accounts` also
   stops every app key of the org.

None of this touches `pr`, `rc-train` or any person's runs: Reliant's own product paths never
depend on Engine (reliant-engine.md §11).

## 8. What to measure over the two weeks

`report.ts` produces this (run it with the runtime key; `formatReport` prints a markdown table),
per end user and in total:

| Measure | Source | What it validates |
|---|---|---|
| Runs, completed / failed / canceled, failure rate | `runs.listAll({ workflow })` | Engine runs a real workload; a failure is classified Engine vs workflow vs GitHub from the run's `node.failed` events |
| Start-to-complete latency p50 / p95 (COMMENT path), and time waiting on approval (REQUEST_CHANGES path) separately | `createdAt` → `completedAt`; `approval.requested` → `approval.decided` | No-machine runs need no wake; latency is the LLM plus GitHub |
| **LLM cost per end user** | `usage.get({ groupBy: ["end_user"] })` `llmCostUsdNanos` | Gateway stamping attributes every LLM call (exit criterion) |
| **Node executions and billed node cost per end user** | `nodeExecutions`, `nodeExecutionCostUsdNanos` | The `engine_node_execution` meter; the rate is ours, so billed = rate × nodes |
| **Our cost per node** | see below | D9's hypothesis: ~$0.001 cost vs $0.005 price per node |
| Attribution completeness | runs with zero usage rows; `GetUsage(group_by RUN)` vs `ListRuns` | "every run's cost is attributed" |
| Webhook delivery | the caller's `engine_event` lines vs `run.*` terminal statuses; `ListWebhookDeliveries` failures | every terminal run delivered at least once, and signatures verify |
| Isolation | cutover step 10's check, re-run weekly | a session for repo A gets NotFound on repo B's run and an empty list |
| Approvals | `Decide` calls by credential (the caller logs it); the server audit | **zero** decisions by the app key; `end_user_session_required` refusals counted |
| Review quality (secondary) | the Engine verdict vs `pr-reviewer`'s verdict on the same head | the advisory review is worth keeping after the dogfood |

**Our cost per node.** `GetUsage` reports what Engine **charges**, not what a node **costs us**.
Reliant runs its own Temporal (`temporal-pg`), so the cost of a node is worker, Temporal and
Postgres time:

1. **Per-node work.** For the dogfood's runs, read the worker's activity spans tagged with the
   run id: CPU-seconds and wall time per activity type, from forge obs traces. Read the Temporal
   history length of the same runs: events per node.
2. **Unit prices.** The month's cost of the reliant worker, Temporal and Postgres workloads, from
   the GKE and Cloud SQL invoice lines, divided by their CPU-seconds and history events.
3. **Cost per node** = (1) × (2), by node type: action, call_llm, approval, sub-workflow.
   Engine-only overhead counts in: the metering local activity, the webhook delivery workflow and
   the event-log projection.

A rough expectation, to be replaced by the measurement: a run makes about **10–15 metered nodes**:

- the actions `pr`, `files` and `post` (plus `ask` on the REQUEST_CHANGES path);
- the sub-workflow start `review`, with 1–3 agent turns of `call_llm` and `execute_tools`;
- the approval, when one is asked.

At $0.005 a node, that is ~$0.05–0.08 a run before LLM cost. With ~25% sampling (~60 runs a day),
that is ~$3–5 a day billed against ~$0.6–1 of node cost if D9's $0.001 holds. The LLM cost will
dominate: at a 120k-character cap (~30k tokens in), plan on $0.05–0.30 per review, depending on
the model the `powerful` tag resolves to.

**Exit:** two weeks with zero cross-end-user reads, zero app-key decisions, every terminal run
attributed and delivered, and an Engine-attributable failure rate the owner accepts.

## 9. Cutover: owner-approved steps

Nothing below has been done. Each step is a prod change or creates a credential. Each needs the
owner's go-ahead, and the stack must be merged and released first (#4160's merge order, both
repos), together with control-plane's service-account installation mints (§3): without them
step 5 has no allowlist to set and every GitHub step of a run is refused.

1. **Grant `service_accounts` to org `55949942-3ee9-4cfc-bb7c-817bdba75186` (prod).** This is an operator action:
   ```bash
   control-plane ops call --env prod DeployAdminService/GrantOrgEntitlement \
     '{"org_id":"55949942-3ee9-4cfc-bb7c-817bdba75186","feature":"service_accounts","reason":"Engine dogfood: PR review (reliant dev-docs/design/engine-dogfood.md)"}'
   ```
2. **Grant `engine` to org `55949942-3ee9-4cfc-bb7c-817bdba75186` (prod).** The same call with `"feature":"engine"`.
3. **Set the org's Engine node rate (prod).** Without it, `AdmitEngineRun` refuses every start
   with `RATE_NOT_CONFIGURED` (control-plane #4412). The call is
   `BillingAdminService/SetEngineRate {"org_id":"55949942-3ee9-4cfc-bb7c-817bdba75186", "node_execution_rate_usd_nanos": 5000000, "reason":"Engine dogfood at D9's hypothesised $0.005/node"}`.
   Check that the org wallet holds at least two weeks of expected spend (§8).
4. **Create the service account and the two keys.** An org admin calls
   `ServiceAccountService/CreateServiceAccount {"name":"engine-dogfood-pr-review"}` and then
   `CreateServiceAccountKey` twice, with the scopes in §3: the setup key with a 24h `expires_at`,
   the runtime key with no expiry. Store both secrets in the caller's secret store. They are
   shown once.
5. **Point the service account at the org's GitHub App installation.** Needs the control-plane
   change in §3 (service-account installation mints) released to prod.
   - **Set its repository allowlist.** An org admin calls the new `ServiceAccountService` RPC
     that sets a service account's GitHub repository allowlist (its final name is in that
     control-plane PR), for `engine-dogfood-pr-review`, with `reliant-labs/reliant`,
     `reliant-labs/control-plane` and `reliant-labs/forge`. A mint for any other repository is
     refused.
   - **Find the installation id, read-only.** The org's linked installations are rows of
     control-plane's `controlplane.org_github_installations`. Read them with a SELECT, never a
     write:
     ```bash
     # in ../control-plane; needs the org's db:query grant
     reliant forge db query prod --confirm-env prod --reason "Engine dogfood: the org's GitHub App installation id" \
       "SELECT installation_id, account_login, suspended_at FROM controlplane.org_github_installations
        WHERE org_id = '55949942-3ee9-4cfc-bb7c-817bdba75186'"
     ```
     Take the row whose `account_login` is `reliant-labs` and whose `suspended_at` is null. With
     no such row, an org admin links it first in Settings › Organization GitHub. The installation
     id is also in the URL of the App's settings page under the `reliant-labs` GitHub org
     (`…/settings/installations/<id>`); Settings › Organization GitHub shows the account, not the
     id.
   - **Record it.** Set `_github_installation = "<id>"` in the caller's `deploy/kcl/prod/main.k`.
     The caller passes `controlplane:github-app:<id>` as `PR_REVIEW_GITHUB_CONNECTION`.
6. **Deploy the caller, dark, to Reliant hosting** (§10 decision 1): set its two secrets and
   `_github_installation`, then `reliant forge env deploy prod` with `_sample = "0"`. The commands
   are in §11.
7. **Run `setup.ts` once with the setup key.** It publishes `pr-review` (v1), upserts the three
   end users, and registers the Engine webhook endpoint at the caller's `/engine` (it prints the
   secret once; put it in `RELIANT_WEBHOOK_SECRETS`). Then revoke the setup key.
8. **Add the GitHub org webhook** → the caller's `/github`, with events `pull_request` and
   `issue_comment` and the shared secret. Check the first `ping` delivery shows as 2xx.
9. **Smoke test on one PR, then ramp.**
   - Set `PR_REVIEW_SAMPLE_PERCENT=100` with `PR_REVIEW_REPOS=reliant-labs/forge`. Open a
     throwaway PR with an obvious defect, so the REQUEST_CHANGES path asks.
   - Check four things: the run is attributed (`GetUsage`), the webhooks arrive, an app-key
     `decide` is refused, and a `forge` session cannot read a `reliant` run (step 10).
   - **This smoke is also the first proof of three things the end-to-end test does not cover.** A
     service account's run must be able to read and post through the **org's App installation
     named by id** (`connauth`'s org-installation path → `authz.OrgMemberDenial` for the SA →
     control-plane's service-account mint). A mint for a repository off the allowlist must be
     refused. The `call_llm` funding for a service account must resolve. If any fails, stop and
     fix it before ramping.
   - Then ramp to all three repositories at 25%, and post one note to contributors.
10. **The isolation check, as run weekly.** Mint a `runs:read` session for `github:reliant-labs/forge`
    and call `GetRun` on a `reliant` run: it must answer NotFound. `ListRuns` must be empty of other
    repositories' runs.

Day 14: run `report.ts` over the window, attach the report to the slice 1 exit review, and decide
with the owner whether to keep the reviewer, widen it, or roll back (§7).

## 10. Owner decisions

**Decided (owner, 2026-12-01).** The owner accepted all four recommendations. Do not re-ask.

1. **The caller is hosted on Reliant hosting, as a forge app** (§5, option A). It is adopted in
   place at `sdk/ts/engine/examples/pr-review/` (§11), with one env, `prod`, bound
   `forge.OnHosted`.
2. ~~**A dedicated GitHub bot account posts the reviews**, through the org connection (§3, step 5).
   It is not `reliant-01` and not a person. The owner creates the account; it is a to-do in the
   owner's inbox, and step 5 waits for it.~~ **Superseded by decision 5 (2026-12-15).**
3. **The Engine node rate of org `55949942-3ee9-4cfc-bb7c-817bdba75186` is $0.005** (`node_execution_rate_usd_nanos:
   5000000`, step 3): D9's hypothesised price, so the report measures the price as well as the
   cost.
4. **Sampling is 25% after the smoke test**, about 60 reviews a day (step 9). The re-review label
   is never sampled out.

**Decided (owner, 2026-12-15).** Do not re-ask.

5. **The org's Reliant GitHub App installation posts the reviews**, not a bot account (supersedes
   decision 2). The workflow names it as `controlplane:github-app:<installation id>` (§3, step 5).
   There is no account to create, no token to store, and no 90-day rotation. The comments come
   from the same App identity as the PR pipeline's, so each one opens with an advisory header (§2).
   A service account has no GitHub account for the push check, so control-plane gains an
   exception: a service account of the installation's org mints with no push check, capped at
   `pull_requests: write`, `issues: write` and `contents: read`, for the repositories on its
   allowlist only. The other options were testing the push access of the service account's
   creator, or keeping the bot account. The dogfood depends on that control-plane change.

None of these is a go-ahead for §9. The cutover still waits for the Engine stack to merge and for
the owner's go.

## 11. The caller as a forge app

The caller is a forge project of its own, adopted in place (`reliant forge project new --in-place
--kind app --name engine-dogfood`, then edited) in `sdk/ts/engine/examples/pr-review/`. It is
ready for cutover and has never been deployed.

| File | What |
|---|---|
| `forge.yaml` | `name: engine-dogfood`, pinned to a published forge release. There is no Go module. |
| `Dockerfile` | Builds `@reliantlabs/engine` from this checkout (`scripts/build.mjs`, the published `dist/`) with dependencies installed from `frontends/web/pnpm-lock.yaml`, then compiles the server against it with Node's own module resolution (`nodenext`). The runtime is `node:24-alpine` by digest, as `node` (non-root), running `server.js`. |
| `deploy/kcl/workloads.k` | One `service`, `pr-review`: port 8080 exposed, `/healthz` readiness and liveness probes, 125m CPU and 512 MiB (hosting's smallest step). Three named build contexts bring in the SDK and the lockfile; BuildKit sends only the files the Dockerfile copies. |
| `deploy/kcl/prod/main.k` | The only env, `prod`, bound `forge.OnHosted` with `forge.HostedSecrets`. The rollout's knobs are its literals: `_sample`, `_repos`, `_github_installation` (the org's App installation id, from which it builds `controlplane:github-app:<id>`). |

**Secrets are references with no values.** Each is a `forge.ManagedSecret` in the hosted store, set
with `reliant forge secret set --env prod <NAME>` at cutover:

| Secret | Set when |
|---|---|
| `RELIANT_ENGINE_KEY` | Before the first deploy (step 4's runtime key). |
| `GITHUB_WEBHOOK_SECRET` | Before the first deploy (step 8's shared secret; choose it then). |
| `RELIANT_WEBHOOK_SECRETS` | After `setup.ts` prints it (step 7). It is `optional`: `setup.ts` needs the deployed server's URL, so the first deploy runs without it, and until it is set `/engine` answers every delivery 503 (Engine retries them). The server never accepts an unverified delivery. |

The connection id (`PR_REVIEW_GITHUB_CONNECTION`, `controlplane:github-app:<id>`) is not a
secret, and no GitHub secret exists at all: the App's key stays in control-plane. It is built in
`prod/main.k` from `_github_installation`. The server refuses to start while it is empty.

**Proven without deploying:**
- `reliant forge env render prod` resolves one hosted object, `pr-review`, with the three
  `managedSecret` references.
- A local `docker buildx build` of the same Dockerfile and build contexts succeeds.
- The image was run locally:
  - without config, it exits naming the missing variables;
  - with config, it answers `/healthz` 200;
  - a signed `pull_request` at 0% sampling is skipped (204), and a bad signature is refused (401);
  - `/engine` with no secret answers 503;
  - SIGTERM shuts it down cleanly.

**Cutover with the app (replaces step 6's "host the caller"):**

```bash
cd sdk/ts/engine/examples/pr-review
# set _github_installation in deploy/kcl/prod/main.k (step 5), commit
reliant forge secret set --env prod RELIANT_ENGINE_KEY       # value on stdin
reliant forge secret set --env prod GITHUB_WEBHOOK_SECRET
reliant forge env deploy prod --yes                         # dark: _sample = "0"
reliant forge obs check prod --wait --json
reliant forge env status prod                               # the URL setup.ts and GitHub point at
```

Then step 7 (`PR_REVIEW_PUBLIC_URL=<that URL>`), `reliant forge secret set --env prod
RELIANT_WEBHOOK_SECRETS`, step 8, and the step 9 ramp, each an edit of `_sample` / `_repos` and a
redeploy. Rollback step 1 (§7) is the same edit back to `_sample = "0"`.

No hosting billing is needed for this deploy. Our org (`55949942-3ee9-4cfc-bb7c-817bdba75186`,
shown as "sean's workspace" in prod) is declared exempt from `hosting` and `observability` charges
in control-plane `internal/plansconfig/grants.prod.yaml` (owner, 2026-10-21).
`planlimits.NewDeclaredHostingAware` admits its hosted deploys under `ExemptHostedPlanLimits` with
no Stripe usage-billing agreement, so `env deploy` does not exit 7. The exemption covers hosting
only. The Engine node charge (step 3) is separate and is not waived (§3, Funding).
