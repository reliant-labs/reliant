# Reliant Engine: API and white-label access to Reliant workflows

Status: **approved; slice 0 in implementation.** Written 2026-11-30; owner
decisions completed 2026-12-01.

Owner, 2026-11-30: "allowing whitelabeled/api access to reliant workflows (name
the product reliant engine) is a good idea", then, after reading the decision
list, "ok let's go for it". The recommendation of every decision in
[Owner decisions](#10-owner-decisions) is therefore settled. The parts that were
left open (price points in D9, branding removal in D10, the hostname in D13, and
publishing under D11) were decided on 2026-12-01: "all sounds good for me,
except dns, just reuse the api for now". No Engine decision is open.

Citation convention: a bare path is in this repo (`reliant/`). `control-plane/…`
and `forge/…` are the sibling checkouts. `research/…` at the project root is not
in any repo. A claim from the web carries `[web <date>]`. A claim from training
data only, not checked this session, carries `[prior]`.

## TL;DR

Reliant already runs its own agents on a runtime most agent companies are
building for themselves: durable Temporal runs that resume after failure,
sub-agents, sandboxed machines, credentials the model never sees, approvals,
triggers, a metered LLM gateway, and GenAI tracing. **Reliant Engine sells that
runtime to companies whose product is an agent**, by API, and with a white-label
UI for their end users.

About 60% of the engine is already exposed. `RunService` is a public, headless
run API (`proto/reliant/v1/run.proto:14-32`), and the Go SDK wraps it. Three
missing things stop a company from building on it:

1. **No non-human caller.** Every product scope "acts as a person"
   (`forge/pkg/accesstoken/scope.go:245-249`), and only a signed-in person can
   mint a token (`proto/reliant/v1/token.proto:24-27`). A customer's backend has
   no identity of its own.
2. **No end user.** Reliant knows users and orgs. It has no notion of "the
   customer's customer" for isolation, connections, budgets or attribution
   (`proto/reliant/v1/connection.proto:155-166`;
   `control-plane/internal/db/models.go:696-703`).
3. **No way to deliver a definition without a machine.** Workflows arrive only
   as daemon snapshots of a checkout (#1829 design §2). An API customer has
   neither.

Recommended shape:

- **A new `reliant.engine.v1` API**, Connect plus REST/OpenAPI, served by
  `reliant-api-server`. It is additive over the same internals, as `RunService`
  is over `ChatService` (`run.proto:28-32`). `reliant.v1` does not change.
- **An app principal** (a service account) per customer org.
- **A lightweight end-user principal**, keyed by the customer's own id. It
  carries isolation, OAuth connections, budgets and usage attribution.
- **Definitions published by API**, reusing #1829 stage 3 and run pinning (1c).
  Git comes next.
- **MVP compute:** runs with no machine, and the customer's own daemons
  (outbound-only BYOC). Our cloud machines are available but not yet
  per-end-user.
- **White-label in tiers:** first the API with headless React hooks, then themed
  components, then a hosted portal on the customer's domain.
- **Pricing that keeps Reliant's promises:** no token markup by default. Engine
  charges for orchestration and compute, and gives the customer a per-end-user
  cost export so they can bill their own users. That is the margin-per-customer
  wedge from the unit-economics thesis.

The MVP, a design partner's first integration, is about **6–8 engineer-weeks
(estimate)** of mostly additive work. See [Rollout](#11-rollout).

---

## 1. Target customers and use cases

| Segment | Example | What they embed | What they would otherwise build |
|---|---|---|---|
| **SaaS with an agent feature** | a dev-tools company offering a "fix this issue" coding agent; an observability vendor offering an "investigate this alert" ops agent | runs started from their backend for each of their users, approvals in their UI, results back into their product | Temporal + a sandbox vendor + a tool-auth vendor + LiteLLM + tracing + an approval UI |
| **Agent-first startups** | a company whose product *is* a vertical agent (support, finance ops, recruiting) | the whole runtime, white-labelled, with per-customer budgets and margin | the same stack, plus unit economics they cannot see |
| **Agencies and consultancies** | building agents for many clients | one Engine org, one end user per client, a branded portal per client | a fork of their stack per client |
| **Internal platforms** | a platform team in a large company giving product teams "agents as a service" | workflows published from git, run by internal services, budgets per team, BYOC compute in their VPC | a homegrown platform |

The first design partner should come from segment 1 or 2. Those segments need
the end-user model and the approval path, the two hardest parts. Internal
platforms mainly need BYOC and SSO, which can come later.

### The 3-minute developer experience (target)

Most of this is not built yet. The gap table in §9 says which parts are.

```bash
# 1. Create an app key (console, or CLI as an org admin). Shown once.
reliant engine keys create --name acme-prod      # → rle_sk_live_…

# 2. Publish a workflow definition (the same YAML as .reliant/workflows).
reliant engine workflows publish ./triage.yaml   # → triage@v1
```

```yaml
# triage.yaml: no machine needed; integration and LLM steps only.
name: triage
inputs:
  ticket: {type: string}
entry: [classify]
nodes:
  - id: classify
    type: call_llm
    args: {model: "{{inputs.model}}", system_prompt: "Classify and draft a reply."}
  - id: approve
    type: approval
    args: {title: "Send this reply?", timeout: 24h}
  - id: send
    type: action
    uses: http/request@1          # credential injected server-side, never in context
    with: {url: "https://api.acme.example/tickets/reply", method: POST}
```

```ts
// 3. Start a run for one of YOUR users, from your backend.
import { Engine } from "@reliantlabs/engine";
const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

const run = await engine.runs.start({
  workflow: "triage",                 // newest published version, pinned for the run
  endUser: "cust_8812",               // your id; created on first use
  inputs: { ticket: "Refund for order #4411?" },
  idempotencyKey: "ticket-4411",
});

// 4. Stream events. Resumable from any sequence number.
for await (const ev of engine.runs.events(run.id)) {
  if (ev.type === "approval.requested") {
    // 5. Hand your user an end-user token. Your UI (or <ApprovalCard/>)
    //    decides with it. The app key itself can never approve.
    const t = await engine.endUsers.sessionToken("cust_8812", { scopes: ["approvals:decide"] });
    notifyUser(ev.approval, t);
  }
  if (ev.type === "run.completed") console.log(ev.outcome, ev.outputs);   // 6. Result.
}
```

The same events are also delivered as signed webhooks
(`POST https://acme.example/hooks/reliant`), so a backend does not have to hold
a stream open.

---

## 2. What exists today

The findings are compressed here because every later section depends on them.

### 2.1 Workflow definitions

- A workflow is YAML with `inputs`, `triggers`, `entry`, `nodes` and `edges`
  (e.g. `control-plane/.reliant/workflows/pipeline-health.yaml:41-49`). There are
  17 node kinds (`internal/workflow/model/constants.go:8-24`): `call_llm`,
  `execute_tools`, `approval`, `ask_question`, `workflow` (a sub-workflow),
  `loop`, `router`, `join`, `action` (integration steps), `run` (shell),
  `create_worktree`, `git_publish`, `review`, and others.
- The parser is strict, and unknown keys are parse errors
  (`dev-docs/workflow-admission.md:3-7`). Validation lives in
  `internal/workflow/validation/`.
- I found **no schema-version field** in the YAML. Compatibility rests on
  additive evolution and admission (#1470).
- Integration steps are `type: action, uses: <integration>/<op>@<ver>`, for
  example `github/issue.labels.add@1`
  (`internal/workflow/lint/testdata/action-error-unread/good.yaml:6-12`).
  `http/request@1` may use a platform-held credential (`hosted_use`), which
  cannot be combined with `connection` or `credential`
  (`internal/workflow/validation/action_node.go:34-40`, `validation/secrets.go:151`).
- Built-in workflows are in `internal/workflow/builtin/*.yaml`. The
  workflow-builder skill is at
  `internal/skills/catalog/builtin/workflow-builder/SKILL.md`.
- Presets are on disk in `.reliant/presets`, indexed by the daemon, with a CRUD
  service in `proto/reliant/v1/preset.proto:19-108`.
- **Definitions arrive only as daemon snapshots.** The daemon pushes
  `.reliant/workflows` on connect and on change. The server stores a per-machine
  catalog and unions them, newest push winning
  (`research/2026-10-29-workflow-source-of-truth-design.md` §2, F1–F7).
  Account-level workflows can be saved server-side (`WorkflowService.SaveWorkflow`,
  `proto/reliant/v1/workflow.proto:23-169`), but those are a person's drafts, not
  a published, versioned catalog.

### 2.2 Runs, triggers and run control

- `RunService` (`proto/reliant/v1/run.proto:33-142`) has `StartRun`, which needs
  no message and so supports headless runs (`:34-40`), plus `SignalRun`, `GetRun`,
  `ListRuns`, `LastRunPerWorkflow`, `PauseRun`, `ResumeRun`, `CancelRun` and
  `InterruptRun`. I found no `RetryRun`.
- It is **public in full** (`proto/public-api.txt:29-30`). Pause, Resume and
  Interrupt are marked beta (`:24-26`).
- Approvals (`approval.proto:43-97`), questions (`question.proto:20-44`) and the
  inbox (`inbox.proto:24-116`) are separate services, partly public.
- Streaming is per user, per chat or per org (`streaming.proto:110-138`), and
  is **withheld** from the public API (`public-api.txt`). There is no per-run
  stream: a run is followed through its chat's update feed.
- Execution runs on Temporal as `DynamicWorkflow`
  (`internal/workflow/runtime/workflow.go:974`), registered in
  `internal/workersetup/setup.go:351-487`. Long histories hand off through
  ContinueAsNew (`workflow.go:436-443`).
- A run whose machine goes offline pauses and resumes by itself
  (`runtime/unattended_self_resume_test.go`, `internal/workflow/machinewait`).
  Sub-workflows run inside the parent's Temporal workflow.
- Triggers come in five kinds (`internal/db/core/trigger.go:26-40`): `schedule`,
  `webhook`, `integration`, `workflow_event` and `record_due`.
  `EnableWorkflow` turns on all of a workflow's triggers as one act and is
  "the one way a workflow's triggers start running"
  (`proto/reliant/v1/trigger.proto:135-154`). The activation RPCs may never
  become public (`public-api.txt:19-23`).
- Inbound webhooks are `POST /hooks/{trigger_id}[/{token}]`, authenticated by a
  token, a Bearer header or HMAC. Every failure returns the same 404
  (`internal/integrations/webhook/hooks.go:50-56`). Idempotency is honoured from
  `Idempotency-Key` / `X-Idempotency-Key` / `X-Delivery-Id` (`hooks.go:81`).
- **There are no outbound webhooks.** Outbound calls are steps the author writes.
  Run-event triggers dispatch idempotently through `RunEventDispatchWorkflow`
  (`internal/triggers/workflowevent/relay.go:44`), and outbound delivery could
  reuse that pattern.

### 2.3 Auth and tenancy

- **Orgs.** An org has members with the roles owner, admin or member. A request
  names its org in an `org_id` field, enforced by one interceptor
  (`control-plane/docs/orgs.md:9-13, 60-85`). Roles govern only membership and
  money; everything else needs a grant
  (`control-plane/docs/design/orgs-and-members.md:221-245`).
- **Product rows.** These are keyed by `user_id`, with a nullable `org_id`. The
  `internal/authz` seam fails closed, and binds a machine credential to its one
  org (`internal/authz/authz.go:40-53`).
- **Tokens.** An `rlat_` token is `TOKEN_KIND_API` (`reliant:api`) or
  `TOKEN_KIND_DAEMON` (`daemon:connect`) (`token.proto:20-23`). The narrow
  product scopes are `runs:start|read|control`, `triggers:fire|manage`,
  `inbox:*`, `approvals:decide` and `questions:answer`
  (`forge/pkg/accesstoken/scope.go:240-290`), mapped to procedures in
  `internal/grpc/interceptors/procedure_scopes.go:35`.
  `ExchangeToken` is attenuation only: a token can mint a shorter-lived,
  narrower one, never a broader one (`token.proto:95-114`).
- **Approvals are refused to every access token.** Only a person's browser
  session decides one (owner, 2026-11-19; `procedure_scopes.go:20-33`;
  `sdk/go/README.md:83-91`).
- **No sub-tenant concept exists.** forge Managed Identity provides end-user
  accounts for apps a customer *hosts*, not principals inside Reliant runs
  (`control-plane/docs/design/org-app-move.md:116`).
- **NATS isolates per service, not per tenant.** Daemons never touch NATS
  (`control-plane/docs/nats-auth.md:19-43, 148-156`).
- **Single region:** us-central1 (`control-plane/deploy/kcl/prod/main.k:224, 352-354`).
- **Rate limits are per IP, by plan, in control-plane only**
  (`control-plane/internal/ratelimit/interceptor.go`). There is nothing per org
  or per key on Reliant RPCs.

### 2.4 Credentials the agent never sees

- `ConnectionService` guarantees that "NO RPC RETURNS A SECRET VALUE"
  (`proto/reliant/v1/connection.proto:11-20`). OAuth runs through
  `StartOAuth`/`CompleteOAuth`.
- The owner of a connection is `USER` or `ORG` (`connection.proto:155-166`).
- Secrets are sealed in a vault with one DEK per tenant (user or org) under a
  KEK, and deleting the tenant key crypto-shreds them (`internal/vault/vault.go:2-10`).
- `httpaction.Credential` writes the plaintext only into the outgoing request
  and scrubs it from anything returned or logged
  (`internal/integrations/httpaction/credential.go:15-18`). The credential's
  owner is looked up from the run, never supplied by the model (`:44-53`).
- An integration tool is offered to the model only when the run's owner has a
  usable connection, and exposure fails closed
  (`internal/workflow/runtime/activities/handlers/integration_access.go:19-32`).
- Hosted secrets reach a step through access lists keyed by
  (environment, secret, project, workflow), and never enter Temporal history
  (`internal/workflow/runtime/activities/handlers/step_secrets.go:1-10`;
  `control-plane/docs/hosted-http-use.md:10-33`).

### 2.5 Billing, metering and the LLM gateway

- Public pricing: "Reliant is free. Machines and hosting are separate." The
  promise is "no token markup"
  (`landing-page/src/content/pricing.ts:34-37, 59`, outside this repo).
- The service fee is `serviceFeePercent = 5`, charged on prepaid top-ups only,
  never on machine plans
  (`control-plane/internal/billing/svcbilling/service_fee.go:55-69`). Hosting is
  pay-as-you-go (`control-plane/docs/design/pricing-separation.md:7-31`).
- `Reservation` and `UsageEvent` carry a required `OrgID`, nullable
  `UserID`/`WorkspaceID`/`ChatID`/`ThreadID`, and a free-form `Metadata` string
  (`control-plane/internal/db/models.go:696-763`). **There is no run, step or
  end-user column.**
- Usage is reserved, then settled with an overage charge or refund
  (`control-plane/internal/billing/svcbilling/canonical_metering.go:175-195`).
- LLM billing is passthrough from LiteLLM, which owns the price list and the
  margin config. There is "deliberately NO pricing table" in Go
  (`control-plane/internal/llmproxy/billing.go:950-956`).
- Spend caps apply per member, then per org, before the wallet
  (`control-plane/internal/llmproxy/spend.go:16-30`). There is no other
  dimension.
- The only path that tags spend with `run_id`/`step_id`/`trigger_id` is step
  keys (`control-plane/internal/llmproxy/stepkey.go:150-155`), which are
  **deprecated** (`control-plane/docs/design/llm-step-keys.md:3-7`).
- Usage RPCs group only by day, model, provider, member, account or funding
  (`proto/reliant/v1/usage.proto:65-75`, `org_usage.proto:49-59`).

### 2.6 Compute

- **Cloud machines.** The control-plane workspace operator runs Workspace CRs.
  Each machine is a kata-qemu VM in its owner's namespace
  (`control-plane/internal/operators/workspace/workspace_controller.go:2214-2220`).
  It suspends after 30 idle minutes, and a cold wake takes about 3.5 minutes,
  mostly the autoscaler adding a node (`dev-docs/design/machine-pools.md:327-337, 414-418`).
- **Machine pools** place runs on labelled members, with ephemeral members and a
  per-member run limit (`machine-pools.md:113-118, 202-204, 321`).
- **BYOC already works in effect.** A self-hosted `reliant daemon` dials out to
  the gateway with an `rlat_` `daemon:connect` token
  (`proto/reliant/v1/tools_daemon.proto:13-24`). The gateway treats the daemon as
  untrusted (`internal/servergateway/daemon_connector.go:243`).
- **Runs with no machine are first-class.** `chats.no_machine` is set at launch,
  and the tool menu, execution and router each refuse machine tools
  (`internal/nomachine/nomachine.go:3-14`; `internal/launch/types.go:131-137`).
- **Egress.** Hosted namespaces default-deny egress and then allow DNS and
  80/443 minus a blocklist. A workspace's egress proxy is an env var, not
  containment (`control-plane/docs/design/claimable-egress.md:38-45`).

### 2.7 SDKs, CLI, MCP and observability

- **Go SDK:** `github.com/reliant-labs/reliant/sdk/go`, Apache-2.0, installable
  only as `@main` (`sdk/go/README.md:7-58`; `docs/sdk/go.mdx:15-18`).
- **TS SDK:** `@reliantlabs/sdk` 0.1.0 is **not on npm**
  (`sdk/ts/package.json:2-17`; `docs/sdk/typescript.mdx:12`). It generates a
  different service set from Go, with no `StartRun` but with `StreamingService`
  (`buf.gen.sdk-ts.yaml:18-42`). It has React hooks (`useRun`, `useApprovals`,
  `useChat`, `useInbox`) but no UI components.
- **No Python SDK.** `reliant-forge` is forge's Claude Code plugin name
  (`forge/plugins/reliant-forge/README.md:25`), and forge's planned Python
  package name is "still to be chosen"
  (`forge/docs/proposals/llm-agent-observability.md`, Settled #11). PyPI returned
  404 for `reliant` and `reliant-forge` on 2026-11-30. Whether either name is
  reserved is unverified.
- **CLI:** `reliant workflow run -f` streams NDJSON, plus `follow`, `status`,
  `watch`, `wait-for-gate`, `answer`, `pause`, `resume` and `terminate`
  (`cmd/reliant/cmd/workflow.go:328-518`, `workflow_supervise.go`).
- **API style:** Connect only. There is no REST or OpenAPI in `forge.yaml`,
  though forge offers both as opt-in options.
- **MCP:** `/mcp` exposes only workspace file and shell tools
  (`internal/mcpserver/server.go:19-40`).
  `forge/docs/proposals/mcp-from-rpcs.md` is approved but not built.
- **Observability.** GenAI spans and the per-chat `GetChatTrace` exist
  (`proto/reliant/v1/chat_trace.proto:26-58`), but `GetChatTrace` is withheld.
  Export to a tenant is designed (`dev-docs/design/agent-analytics.md` §6) but
  not built. Scores, evals, prompts as Changes and release gates are designed
  (`forge/docs/proposals/llm-agent-observability.md` §6–§8) but not built.
- **Branding.** The web app picks a brand by hostname, hardcoded
  (`frontends/web/src/lib/shell.ts:3-38`). Embedding is blocked by
  `X-Frame-Options: DENY` (`internal/grpc/server.go:550`). Custom domains serve
  hosted apps and sites, not the Reliant app (`control-plane/docs/custom-domains.md:11-35`).

---

## 3. The API surface

### 3.1 Where Engine lives (decision D1)

| Option | Shape | For | Against |
|---|---|---|---|
| **A. Extend `reliant.v1`** | add `end_user_id` and the like to `RunService` etc.; publish more in `public-api.txt` | least code; one SDK | Reliant's product API and a resale API then share one stability contract and one scope vocabulary. The activation RPCs that "never" go public (`public-api.txt:19-23`) are exactly what Engine needs, which reopens a settled rule. |
| **B. New `reliant.engine.v1` package in `reliant-api-server`** (recommended) | engine-shaped services (`Workflows`, `Runs`, `EndUsers`, `Connections`, `Approvals`, `Webhooks`, `Usage`), each delegating to the internals `RunService` already uses | its own versioning, scopes and allowlist; REST can be switched on for it alone; Reliant's product API is untouched (v1 rule); precedent: `RunService` is "additive… delegates to the implementation ChatService already uses" (`run.proto:28-32`) | two public SDK surfaces; handler code is duplicated thinly |
| **C. A facade in control-plane** | control-plane exposes Engine and proxies to Reliant, as `platform-api` already proxies `reliant.v1.*` | sits beside billing and keys | splits one feature across two repos, adds a hop, and control-plane holds no run state |

**Recommendation: B.** Engine is a product with its own customers, contract and
deprecation clock. It should not inherit the coding product's API decisions,
and it must never be able to break them. The handlers stay thin; the run engine,
vault, triggers and authz are shared.

**Devil's advocate.** "Two APIs over one engine will drift." They will drift
less than one API serving two audiences. The drift that matters, semantics, is
prevented by both delegating to the same `launch`/run internals, which is
already the pattern. Add a test that every `engine.v1` RPC's handler calls the
shared seam.

### 3.2 Protocol: Connect plus REST (decision D5)

Connect alone serves Go and TS through generated clients. Engine's buyers also
include Python, Ruby and `curl` users, and evaluators who expect REST and
OpenAPI. forge already projects both from proto: OpenAPI 3 through `api.openapi`,
and REST through vanguard transcoding (forge skills `api-openapi`, `api-rest`).

**Recommendation:** serve `engine.v1` as Connect, gRPC and REST/JSON
(`/engine/v1/runs`, `/engine/v1/runs/{id}/events`) from one handler set, and
publish the OpenAPI document. REST is a projection, not a second
implementation, so the cost is annotations.

### 3.3 Resources and RPCs (sketch)

| Service | RPCs | Notes |
|---|---|---|
| `WorkflowService` (engine) | `PublishWorkflow`, `ListWorkflows`, `GetWorkflow(version)`, `ValidateWorkflow`, `DeprecateWorkflowVersion`, `SetWorkflowSource(git)` | versions are immutable; see §3.6 |
| `RunService` (engine) | `StartRun`, `GetRun`, `ListRuns(end_user, workflow, status, metadata)`, `CancelRun`, `PauseRun`, `ResumeRun`, `SignalRun`, `RetryRun`, `StreamRunEvents(after_seq)`, `GetRunTrace` | `StartRun` takes `end_user`, `inputs`, `metadata` (customer tags, bounded), `idempotency_key`, `compute`, `budget` |
| `EndUserService` | `UpsertEndUser`, `GetEndUser`, `ListEndUsers`, `DeleteEndUser` (crypto-shreds), `CreateSessionToken` | §4 |
| `ConnectionService` (engine) | `StartOAuth(end_user, integration, redirect_uri)`, `CompleteOAuth`, `CreateApiKeyConnection`, `ListConnections`, `DeleteConnection` | write-only secrets, as today |
| `ApprovalService` / `QuestionService` (engine) | `ListPending(end_user)`, `Decide`, `Answer` | the decider is an end-user session token, never the app key (§4.4) |
| `TriggerService` (engine) | `CreateTrigger` (schedule/webhook/integration), `EnableWorkflow`, `DisableWorkflow`, `FireTrigger` | scoped to the app principal; reuses `EnableWorkflow`'s all-or-nothing semantics |
| `WebhookEndpointService` | `Create`, `List`, `Rotate`, `ListDeliveries`, `Redeliver` | §3.4 |
| `UsageService` (engine) | `GetUsage(group_by: end_user, workflow, run, model, day)`, `ExportUsage` | §6 |

### 3.4 Run events: stream and webhooks out

**One event log per run**, append-only, with a monotonic `seq` per run. Event
types are a closed, versioned set:

- run lifecycle: `run.started`, `run.paused`, `run.resumed`, `run.completed`,
  `run.failed`, `run.canceled`;
- nodes: `node.started`, `node.completed`, `node.failed`;
- people: `approval.requested`, `approval.decided`, `question.asked`,
  `question.answered`;
- content: `message.delta`, `message.completed`, `tool.called` (names and
  argument shapes, never credentials);
- money: `budget.exceeded`.

The log projects what the run already writes to `run_events` and the chat update
ledger (`db/migrations/20261014050404_baseline.up.sql:1048`), so it is not a
second source of truth. Slice 0 built the log (`run_event_log`, appended in the
ledger write's transaction) and its internal read; the design, the mapping and
its gaps are in [run-event-log.md](run-event-log.md).

- **Stream:** `StreamRunEvents(run_id, after_seq)` as a Connect server stream,
  and as SSE on REST. A reconnect resumes from the last `seq`. The SDK's
  `ReconnectingStream` (`sdk/ts/README.md:21-36`) already models this for chats.
- **Webhooks out:** the customer registers endpoints with event filters.
  Delivery follows the Standard Webhooks spec (signed with `webhook-id`,
  `webhook-timestamp` and `webhook-signature`; secrets rotate with an overlap
  window). Delivery is at-least-once, with exponential retry for 3 days, a
  delivery log, and manual redelivery.
- **Delivery engine:** a Temporal workflow per delivery, with a deterministic ID
  `whd-<endpoint>-<run>-<seq>`, the same idempotency pattern as
  `RunEventDispatchWorkflow` (`internal/triggers/workflowevent/relay.go:44`).
  Egress to customer endpoints goes through the same SSRF guard
  `http/request@1` uses.

### 3.5 Idempotency, pagination and errors

- `StartRun`, `FireTrigger`, `PublishWorkflow` and `Decide` accept
  `idempotency_key`, unique per (app, key) for 24h. A replay with the same body
  returns the original result. A different body returns `ALREADY_EXISTS`, with
  the original id. Inbound webhooks already do this (`hooks.go:81`).
- Lists use cursor pagination. Errors cross the boundary through `svcerr`, with
  a stable machine-readable `reason` (as `org_spend_cap_reached` already is,
  `spend.go:16-30`).

### 3.6 How definitions arrive (decision D6)

| Option | For | Against |
|---|---|---|
| **Publish by API/CLI** (#1829 stage 3a) | API-native; needs no git and no machine; versioned with rollback | a second source of truth for customers who also keep YAML in git |
| **From git via the GitHub App** (#1829 stages 1–2) | "changes go live on merge"; reviewed; what internal platforms want | needs GitHub; a bigger build (~2.5 weeks for stages 1–2, #1829 estimate) |
| **Built-in templates** | instant start | not the customer's workflow |

**Recommendation:** publish first, git second, both feeding one server-side,
versioned catalog with **run pinning** (#1829 stage 1c: the run records its
`workflow_source` and resolves children and presets from it). So:

- **Un-defer #1829 stages 1a and 1c.** 1a is the `fs.FS` indexer shared by
  daemon and server. 1c is run pinning. Then build **stage 3a, publish**, as
  Engine's ingestion path. Reliant's own users get publish and pinning too, which
  the external-dx doc already asks for
  (`control-plane/docs/design/external-dx.md` D5).
- A published version is immutable (`triage@v3`), with an optional
  `--promote` label (`triage@prod`). `StartRun(workflow: "triage")` resolves the
  newest promoted version at start and pins it.
- Versions are validated on arrival by the same static gate as automation
  enable (`launch.ResolveValidatedRunWorkflow`, `dev-docs/workflow-admission.md:9-13`).
- **#1470 (worker capability admission) must land before Engine GA.** Once
  tenants publish YAML, an API that accepts a new field the workers cannot
  execute is a customer-visible outage, not an internal annoyance.

### 3.7 SDKs and naming (decision D11)

| Language | Proposed name | Notes |
|---|---|---|
| TypeScript | `@reliantlabs/engine` | scope already used by `@reliantlabs/forge` and `@reliantlabs/forge-web-runtime`. Server client plus `/react` hooks; components in `@reliantlabs/engine-react` (§7) |
| Python | **`reliant-engine`** on PyPI, imported as `reliant_engine` | avoids forge's observability package (its name is undecided; `reliant-forge` is forge's plugin). `reliant` and `reliantlabs` are reserved too, as placeholders |
| Go | `github.com/reliant-labs/reliant/sdk/go/engine` | a subpackage of the existing Apache-2.0 module, so the module path does not churn |

All three are generated from `engine.v1` with hand-written ergonomic wrappers
(streams, webhook signature verification, pagination). They carry a
`Reliant-Client` header, as the TS SDK does.

**Name reservation and publishing (owner, 2026-12-01; D11):**

- **Reserve the names now.** On npm, `@reliantlabs/engine` and
  `@reliantlabs/engine-react`. Both returned 404 on 2026-12-01, and the
  `@reliantlabs` scope's maintainer is seanreliant. On PyPI, `reliant-engine`,
  `reliant` and `reliantlabs`, all three free on 2026-12-01.
- **Publish only after the Engine stack merges and a design partner is
  onboarded**, as `0.x` under the npm `beta` dist-tag.
- **`1.0` follows the design partner's two-week production run** (slice 1's exit
  criteria, §11). From 1.0 the v1 compatibility rules apply: Reliant's semver
  rule, at major 1, additive only.

The SDKs' default base URL is the existing Reliant API origin, with Engine under
`/engine/v1/...` (D13, §10).

### 3.8 MCP

When forge ships `mcp-from-rpcs`, annotate `engine.v1` `RunService` with
`mcp: true` (and `mcp_mutating` on Start and Cancel). Every published workflow
then becomes callable from Claude, Cursor or a customer's own agent, authenticated
as the caller (`forge/docs/proposals/mcp-from-rpcs.md:16-26, 246-268`). The
stateless design sends no server notifications (`:236-240`), so long runs use
start-then-poll. One tool per workflow, generated from its input schema, would
need a dynamic tool table the proposal does not cover. This is not in the MVP.

### 3.9 Versioning

- The API is `engine.v1` under the same rule as Reliant: semver at major 1,
  additive only, deprecate and never remove within v1.
- An `engine-public-api.txt` allowlist, enforced by a test like
  `internal/buildmode/sdk_public_api_test.go`, keeps anything from becoming public
  by accident.
- Workflow YAML evolves additively, admitted by #1470. Runs pin their definition,
  so a new version never changes an in-flight run.

---

## 4. Multi-tenancy for the customer's own users

### 4.1 The app principal (decision D2)

Every product scope today requires an acting user
(`forge/pkg/accesstoken/scope.go:245-249`), and minting needs a person's
session (`token.proto:24-27`).

| Option | Shape | For | Against |
|---|---|---|---|
| **A. Service-account user** (recommended) | a `users` row with `kind = service`, a member of exactly one org, with no login; an org admin creates it and mints keys for it (`rlat_` for now, below) | everything keyed by `user_id` (chats, triggers, connections, authz, spend caps, vault tenants) works unchanged; `RequiresActingUser` is satisfied honestly; the audit says "app acme-prod" | a non-human "user" must be excluded from seat counts, invites, the members UI and "only a person may…" rules, so every human-only check must test `kind` |
| **B. First-class org principal** | a new principal type everywhere | conceptually cleanest | touches every user-keyed authz site (~108–145, `orgs-and-members.md:1198-1210`) and every user-keyed table; months of work and high break risk |
| **C. Use a person's token** (today) | — | works now | runs, billing and connections belong to whoever minted the key; the key dies when they leave the org |

**Recommendation: A.** It is the pattern GitHub Apps and Google service
accounts use, and it lets Engine reuse every user-scoped mechanism.

**Devil's advocate.** "A service user is a hack that will leak into human
paths." The defence is the existing fail-closed seam. `auth.RequireApprovalDecider`
already distinguishes credential kinds, and `OrganizationService` is already
human-only for machines (`control-plane/docs/orgs.md:43-46`). Add
`kind = service` to the same checks, and add a test that every human-only RPC
refuses a service principal.

**Key format (owner decision, 2026-11-30).** A service-account key keeps
forge's single `rlat_` prefix (`forge/pkg/accesstoken/token.go:30-37`): it is
an `rlat_` token whose acting user is the service-account user, and
control-plane's `Introspect` says so in `service_account`. A distinct prefix
(the `rle_sk_` sketched above) is revisited when `reliant.engine.v1` ships;
minting stays behind one control-plane seam, so that is a one-place change.
Reliant refuses a service account every procedure outside one deny-by-default
allowlist (`interceptors.serviceAccountProcedures`: the run, trigger and inbox
RPCs its key scopes reach), so a new RPC is human-only until it is added there.

**The app's project (owner decision, 2026-12-01).** Each service account gets
one hidden "app project" with no repository (`projects.kind = 'engine_app'`),
created on its first Engine `StartRun`, which hosts every run it starts
without naming a project. No person's project list, sidebar or picker shows it
(`store.ListProjects`, `ListSharedProjects`, `ListTaggedProjectCandidates`).
A BYOC run that works in a repository names a project the app may write
(`StartRunRequest.project_id`).

**Writing to GitHub as the org's App (owner decision, 2026-12-15).** A
person's run writes as the org's GitHub App installation only where that
person can push, which control-plane checks with their own GitHub connection.
A service account has no GitHub account, so control-plane gates its
installation-token mint differently (`internal/gitcredential`,
`service_account_mint.go`): the step must name the account's own org's linked,
unsuspended installation; the token carries at most `pull_requests:write`,
`issues:write`, `contents:read` and `metadata:read` (a request for more is
refused, never narrowed); and the repository must be on the account's list,
which an org admin sets with
`ServiceAccountService.SetServiceAccountGitHubRepos` (empty allows none).
Every such mint, granted or refused, is in the org's `activity_events`. Here,
`ghdelegated` maps the three refusals to final preconditions.

### 4.2 The end user (decision D3)

| Option | Shape | For | Against |
|---|---|---|---|
| **A. One Reliant org per end user** | the customer provisions an org per customer and manages them | maximum reuse; org vault tenant, org connections and org caps exist today | orgs are human-centric (invites, owners, billing per org); thousands of orgs per customer needs a parent/child billing hierarchy; heavy to create and list |
| **B. End-user principal under the app's org** (recommended) | `engine_end_users(id, org_id, external_id, display_name, metadata, created_at)`, unique on (org, external_id); a nullable `end_user_id` on chats/runs, connections, triggers and usage | light (created implicitly on first `StartRun`); keyed by the customer's own id; one org bills; per-end-user isolation through the authz seam | new columns, a new vault tenant kind and a new connection owner kind |
| **C. Metadata tags only** | `metadata: {customer: "x"}` on runs | trivial | no isolation and no per-user credentials; attribution only |

**Recommendation: B, with C as well.** `metadata` (bounded key/values) is
useful for the customer's own dimensions, such as plan or feature, but it is
not a security boundary.

The isolation rules for B:

- **App key.** A run started for end user U belongs to the app's service user
  (so existing user-keyed paths hold) and carries `end_user_id = U`. The app key
  sees all of its org's end users. This is the customer's backend, and it is
  trusted.
- **End-user session token** (`rle_eu_…`). It is minted by the app key through
  an attenuating exchange (like `ExchangeToken`, `token.proto:95-114`). It lasts
  at most 1h, carries narrow scopes (`runs:read`, `approvals:decide`,
  `questions:answer`, `connections:manage`), and is bound to one `end_user_id`.
  `authz.Can` gains a rule: an end-user-bound credential reaches only rows whose
  `end_user_id` matches, and otherwise gets NotFound, as today. This is what a
  browser, an embedded component or a mobile app holds. The pattern is the same
  as Stripe ephemeral keys [prior].

  *As built (slice 1).* Owner decision, 2026-11-30: a session token is an
  `rlat_` token too (forge's one prefix), not `rle_eu_`. It is a
  `controlplane.access_tokens` row acting as the app's service account and
  carrying an end-user binding, so `Introspect` reports `service_account` and
  `end_user_id`, and every service-account refusal applies to it.
  `engine_end_users` lives in reliant (beside the chats and runs authz decides
  on); control-plane stores the binding as an opaque id, and reliant checks the
  end user exists in the key's org before asking it to mint
  (`reliant.engine.v1.EngineEndUserService.CreateSessionToken`, app key only).
  The binding reaches `authz` as `WithEndUser` (package doc, END USERS), and
  the API refuses a session token every procedure outside a deny-by-default
  allowlist (`interceptors.endUserProcedures`), which starts empty.
  `connections:manage` joins the session scopes at the forge pin that adds it.
- **Connections.** A new `CONNECTION_OWNER_KIND_END_USER` and a vault tenant
  `TenantEndUser`. A run for U resolves U's connections first, then org
  connections only where the workflow names them explicitly (the existing
  no-fallback rule, `connection.proto:155-166`). `DeleteEndUser` crypto-shreds
  U's DEK (`internal/vault/vault.go:2-10`).
- **Runs on machines.** Workspace namespaces are per *user*
  (`workspace_controller.go:2214`), so every end user of an app would share the
  service user's namespace. Isolation between end users on our machines
  therefore needs a fresh ephemeral machine per run, or one machine per end user,
  never a shared long-lived machine (§5.1).
- **NATS** stays per service. End-user isolation is enforced above it, in the
  API and the worker, as user isolation already is (`nats-auth.md:148-153`).

### 4.3 End-user OAuth connections

The customer's user clicks "Connect GitHub" in the customer's product:

1. The customer's backend calls `StartOAuth(end_user, integration, redirect_uri)`
   and receives an authorize URL.
2. The OAuth app is either Reliant's or the **customer's own client id**, a
   white-label requirement. The consent screen then names the customer, not
   Reliant. The customer's client secret is stored write-only in the org vault
   tenant.
3. The callback lands on Reliant, which completes the flow, seals the token under
   U's tenant and redirects to the customer's `redirect_uri`.

Refresh is the existing singleflighted path
(`internal/connections/tokensource.go:57-65`). This is the slot Composio and
Arcade fill as standalone products [prior]. Engine bundles it with the runtime
that uses it.

### 4.4 Approvals by API (decision D4: this revisits an owner decision)

Owner decision 2026-11-19: only a person's browser session decides an approval,
and every access token is refused (`procedure_scopes.go:20-33`). Engine's whole
human-in-the-loop story needs the customer's end user to approve inside the
customer's product.

| Option | For | Against |
|---|---|---|
| **A. Keep the rule; approvals only in Reliant's UI** | no change | Engine is not white-label; end users would need Reliant accounts |
| **B. End-user session tokens may decide, in Engine only** (recommended) | the token is bound to one end user and minted per session; the decision is audited as "end user U, via app A"; the app key itself can never decide | relaxes a security rule for one surface; the customer could mint tokens for any end user and so approve as anyone |
| **C. The app key decides on the end user's behalf** | simplest | an agent with the app key can approve its own actions, which is the exact failure the 2026-11-19 rule prevents |
| **D. Signed one-time decision links** (email/Slack/SMS) | no token in a browser; works from notifications | phishable; needs a delivery channel |

**Recommendation: B, plus D later. The rule stays unchanged for `reliant.v1`.**

The reasoning: the 2026-11-19 rule exists so that *an automated credential
cannot approve its own run*. In Engine, the end user's session is the analogue
of a person's browser session. The app key remains refused, exactly like an
`rlat_` token. A workflow-level `approval.decider: end_user | org_member` lets
a customer require one of their own staff, who is a Reliant org member deciding
in a browser, for high-risk steps.

The residual risk is a malicious customer minting tokens for an end user. It is
a customer-trust problem, the same as a customer approving in their own
database, and the audit trail records it.

### 4.5 Per-end-user budgets and attribution

- `StartRun.budget` sets a per-run cap in USD and tokens. `EndUser.budget` sets a
  rolling cap (day or month). Both are enforced at the LLM gateway as a third
  level after member and org (`control-plane/internal/llmproxy/spend.go:16-30`),
  returning a typed `end_user_spend_cap_reached`. Compute budgets are enforced at
  admission (no new run) and at the run's next step (pause with
  `budget.exceeded`).
- Attribution: add nullable `run_id`, `end_user_id` and `engine_app_id` to
  `reservations` and `usage_events` (expand only; old code ignores them). The
  gateway stamps them from the run's credential. Today only the deprecated step
  keys do this, inside `Metadata` (`stepkey.go:150-155`), so this replaces that
  path rather than reviving it. See §6 for the cost and charge model.
- **As built (slice 1).** A text LLM call through the gateway writes no
  reservation or usage event: its one per-call record is a
  `wallet_ledger_entries` row (`source_type llm_proxy_usage`,
  `control-plane/internal/db/llm_settlements.go` `ChargeLLMCall`). So the three
  columns are on `wallet_ledger_entries` too, with a partial index on attributed
  rows, and the cost read groups the ledger. The gateway learns the run from a
  short-lived (5 min) HS256 assertion, `X-Reliant-Run-Attribution`, that
  reliant's worker signs with the internal-service secret per call. The gateway
  trusts it only when its `org_id` matches the calling token's org, and ignores
  a forged, expired or mismatched one. The per-user `rlat_` key carries no run.

### 4.6 Data residency (decision D12)

Prod is us-central1 only (`control-plane/deploy/kcl/prod/main.k:224`).

**Recommendation:** launch US-only and say so in the DPA. Design so that region
is a property of the *org*, not of a request, so a later EU cell (its own
Postgres, Temporal namespace and daemon cluster) is a placement decision rather
than a rewrite. BYOC (§5.1) gives a residency answer for compute and file data
before an EU cell exists. Run metadata and LLM traffic still transit the US
control plane, and the docs must say so plainly.

---

## 5. Compute (decision D7)

### 5.1 Three modes, chosen per run (or per workflow)

| Mode | Exists today? | Isolation | For |
|---|---|---|---|
| **No machine** | yes (`internal/nomachine/nomachine.go:3-14`): LLM, `action`/`http/request@1`, approvals, questions; refused for `run`/`create_worktree` | no customer code runs; only the worker's guarded HTTP egress | most SaaS "agent does things in APIs" workflows; cheapest; instant start |
| **Customer's machines (BYOC)** | yes in effect: `reliant daemon` dials out with a `daemon:connect` token (`tools_daemon.proto:13-24`); machine pools place runs (`machine-pools.md:113-118`) | whatever the customer runs it in; the gateway treats the daemon as untrusted (`daemon_connector.go:243`) | regulated or internal platforms; data stays in their VPC; no compute bill from us |
| **Our cloud machines** | yes, per user, as kata VMs, with a ~3.5 min cold wake (`machine-pools.md:414-418`) | kata VM per machine; NetworkPolicy enforced on the prod daemon cluster (`claimable-egress.md:40-41`) | coding agents and anything needing a shell, a repo or a browser |

For Engine, our cloud machines need two changes before they suit embedding:

1. **An ephemeral sandbox per run** (`compute: {mode: sandbox, size: small}`).
   A fresh kata VM per run (or per end user), with its disk wiped at the end.
   Pools already support ephemeral members (`machine-pools.md:321`). Without this,
   end users share a machine (§4.2).
2. **A warm pool.** A 3.5-minute cold start is unusable in an interactive
   product. Embedding needs pre-booted VMs on warm nodes, so start time is
   seconds. Competitors advertise sub-second sandbox starts [prior]. This is a
   cost decision, since warm capacity is paid idle, and it should be priced in
   (§6).

**BYOC levels.** Level 1 is the daemon only: compute in the customer's cloud,
control plane ours. That works today, and is in the MVP. Level 2 is a full
data plane in the customer's cloud: worker, Temporal, Postgres. That is an
enterprise project of months, and not proposed now. Managed runners' node-token
registration (`control-plane/docs/design/managed-runners.md:37-80, 135-163`) is
the model for a BYOC node pool.

**Where a headless run lives (owner decision, 2026-12-01).** A no-machine run
has no checkout, but a chat still needs a project. An app key's run that names
no project runs in the app's hidden app project (§4.1); a published version
that needs no machine (`MachineRequirements` empty) runs with no machine when
`compute` is unset, and `compute.no_machine` is refused (`no_machine`) for one
that does.

### 5.2 Sandbox security and egress

- **Isolation:** kata VMs in prod (`claimable-egress.md:40`). Dev runs without a
  VM runtime (`:47`), so Engine sandboxes must refuse to schedule without kata,
  as claimable already does (`internal/planlimits/claimable.go:27-29`, per
  `claimable-egress.md:47`).
- **Egress:** today a workspace's proxy is only `HTTP(S)_PROXY`, not
  containment (`claimable-egress.md:45`). For Engine sandboxes, recommend
  **default-deny with a per-workflow allowlist** (`egress: [api.github.com,
  "*.acme.example"]`), enforced by NetworkPolicy plus a mandatory egress proxy,
  the design already in `claimable-egress.md:57-94`. Meter egress, and cap it per
  run.
- **Secrets on the machine:** none from the vault. Integration credentials are
  applied server-side (`credential.go:15-18`). A sandbox receives only what the
  workflow explicitly projects. The daemon's own credential is per machine
  (`pat_secret_heal.go:11-21`), and an ephemeral sandbox's should be per lease.
- **Resource caps:** CPU, memory, disk, run duration and process count per
  sandbox, with requests equal to limits as today (`machine-pools.md:24`).

---

## 6. Pricing and metering (decisions D8, D9)

### 6.1 Constraints from current pricing

- "Reliant is free", "no token markup", and "machines and hosting are separate"
  (`landing-page/src/content/pricing.ts:34-37, 59`).
- A 5% fee on prepaid balance (`service_fee.go:69`). Machine plans and hosting
  are priced from one table (`control-plane/internal/plansconfig/pricing.yaml`,
  mirrored by the landing page).
- Engine is a business product, not the free app, so it can carry its own price
  without contradicting "Reliant is free". A token markup *would* contradict the
  published promise, unless Engine is explicitly a separate product with
  separate terms.

### 6.2 What to meter

| Unit | Today | Engine |
|---|---|---|
| LLM tokens | passthrough from LiteLLM (`billing.go:950-956`); BYOK free | BYOK free; gateway at cost (+5% wallet fee); **no markup by default** (D8) |
| Orchestration | not billed | **per node execution** (an `action`, `call_llm`, `approval` or sub-workflow start). Waiting on an approval or timer is free. A monthly included amount on each plan |
| Compute | machine plans; hosting rates per vCPU-h and GiB-h | sandbox seconds at the hosting rates (`landing-page/src/content/pricing.ts` `machinesIntro`); warm-pool reservation as an optional add-on; BYOC free |
| Egress | 12¢/GiB hosting (`pricing-v2-shadow-ledger.md`) | same rate, metered per run |
| Telemetry | forge obs $0.10/GiB after 10 GiB (`llm-agent-observability.md` §14) | same meter for OTLP export and trace retention |
| White-label | — | a plan tier (§7) |

**Per node or per run-minute?** Per-run-time pricing (Claude Managed Agents
charges $0.08 per active session-hour plus tokens [web 2026-11-30, via
third-party pricing guides]) charges for slow LLMs, which the customer cannot
control. Per-node pricing (Inngest and Trigger.dev bill per step or run [prior])
is predictable, maps to Temporal activities we already count, and is free while
waiting. **Recommendation: per node execution**, with sandbox compute metered
separately.

### 6.3 Plan shape and prices (owner, 2026-12-01; D9, D10)

**Prices.** The owner set the starting points on 2026-12-01:

- **The design partner pays no Engine fee.** LLM tokens are billed at cost and
  machines at hosting rates, in exchange for feedback and a case study.
- **The public starting hypothesis is $99/month** for the platform fee,
  including 20,000 node executions, then about **$0.005 per node execution**,
  with **no token markup** (D8).
- **These numbers are a hypothesis, not a price list.** Validate them against
  the design partner's measured cost per node before any public price list. Our
  cost assumption, about $0.001 per node, is unverified.
- **Prices are stored per org** (`org_engine_rates`, control-plane #4412). There
  is no default price: an org without a rate is refused at run admission
  (`RATE_NOT_CONFIGURED`), and the design partner's terms are a rate like any
  other.

**Plan shape:**

- **Developer:** free, including N node executions a month, no-machine and BYOC
  only, Reliant branding, community support.
- **Growth:** the platform fee plus usage. Includes sandboxes, webhooks,
  per-end-user connections and budgets, headless components.
- **Branding removal** is a **self-serve plan tier**, not contract-only (D10). It
  matters once embeddable components ship (W2, slice 3), so it is priced then.
- **Enterprise:** custom domain portal, SSO, audit export, DPA, BYOC level 1
  support, SLA, by contract.

### 6.4 Margin per end customer: the feature, not the fee

The thesis (`thesis-margins.md` §5, §6) finds margin per customer is the missing
piece every vendor sells separately. Engine records cost per `end_user_id`,
`workflow` and `run` natively (§4.5). So:

- `UsageService.GetUsage(group_by: END_USER | WORKFLOW | RUN)` and a daily
  `ExportUsage` (CSV/Parquet, or a Stripe meter push) let the customer bill
  *their* users. If they choose, they apply *their* markup, outside Reliant, so
  "no token markup" stays true of Reliant.
- An optional **revenue import** (customer posts revenue per end user, or links
  Stripe) turns that into **margin per end customer, per workflow and per
  workflow version**. Release gates can then hold a workflow version that raises
  cost per run (`llm-agent-observability.md` §8 `ai_cost`).

### 6.5 Metering mechanics

- control-plane already reserves and settles (`canonical_metering.go:175-195`).
  Add usage kinds `engine_node_execution` and `engine_sandbox_seconds`, and the
  attribution columns from §4.5.
- Reliant does not push usage to control-plane today; the gateway meters LLM
  calls itself. Node executions are counted by the worker. Report them through a
  new internal RPC called from an activity, with idempotency keyed by
  `(run_id, node_id, attempt)` so Temporal retries never double-charge.
- Admission refuses a run when the org's wallet or plan cannot cover the
  reservation, with a typed reason, never a silent queue.
- **As built (slice 1).** `engine_node_execution` is a wallet ledger
  `source_type` (`source_id = run_id:node_id:attempt`, unique per wallet), since
  `usage_events` is LLM-shaped. The rate is a per-org row in
  `org_engine_rates`, set by staff by contract, with no default: an org with no
  rate is refused at admission (`engine_rate_not_configured`), and one whose
  balance is below one node's rate is refused as `engine_wallet_insufficient`.
  Admission is a check, not a hold. A node that already ran is charged up to
  the remaining balance (drain-and-record, as LLM calls are). `attempt` is the
  node's execution ordinal in the run (a loop iteration or re-run), never
  Temporal's activity attempt, so a retried report carries the same key.
  control-plane's `EngineMeteringInternalService` (internal-service identity
  only) takes the reports, admission and the usage read.

---

## 7. White-label (decision D10)

Ordered by what a customer needs first:

| Tier | What | Builds on |
|---|---|---|
| **W0. API only** | the customer builds every pixel | §3 |
| **W1. Headless React hooks** | `useRun`, `useRunEvents`, `useApprovals`, `useQuestions`, `useChat`, `useConnections` against end-user tokens | the existing `sdk/ts/src/react` hooks (`useRun.ts:25`, `useApprovals.ts:103`, `useChat.ts:74`), re-targeted at `engine.v1` |
| **W2. Styled components** `@reliantlabs/engine-react` | `<RunViewer/>` (node timeline, messages, tool calls, child runs), `<ApprovalInbox/>`, `<ApprovalCard/>`, `<Chat/>`, `<ConnectButton/>`; themed by CSS variables (colour, radius, font, density) | extracted from `frontends/web/src/components/runs/`, `inbox/` and `Chat/ApprovalCardView.tsx`; today these live in the app, not a package |
| **W3. Hosted portal** on the customer's domain | `agents.acme.com`: end-user sign-in through the customer (OIDC or a signed JWT handoff), a run list, approvals, connections | control-plane custom domains (`custom-domains.md:11-35`) made able to target the Reliant web app; a config-driven brand replacing hardcoded `shell.ts:3-38`; a per-tenant `frame-ancestors` if iframing is allowed (`X-Frame-Options: DENY` today, `internal/grpc/server.go:550`) |
| **W4. Branding removal** | no "Reliant" in UI, emails, OAuth consent, Slack bot or SMS sender | the customer's own OAuth apps (§4.3), Slack app and email domain (SPF/DKIM) |

**Recommendation for the MVP: W0 and W1.** W2 is the first paid white-label
step. W3 only once a design partner asks for it.

**Branding removal (W4) is a self-serve plan tier, not contract-only (owner,
2026-12-01; D10).** It becomes relevant with the embeddable components (W2,
slice 3): that is the first time Reliant's mark appears inside a customer's
product. A customer turns it on by choosing the plan, with no sales contact.
The parts that need the customer's own OAuth apps, Slack app or email domain
still need them configured; the plan only unlocks them.

**Iframes or components?** Components are recommended. An iframe needs
cross-origin auth, cookie partitioning and `frame-ancestors` per tenant, and it
looks foreign inside the host app. Components run in the customer's origin with
an end-user token.

**Devil's advocate.** "A component library is a second frontend to maintain."
The components *are* the app's components, extracted, so the app consumes the
package too and gains a boundary it lacks today.

The hosted portal also hits a known limit. Hosted HTTP use is single identity
realm, "not a federation API across arbitrary issuers"
(`control-plane/docs/hosted-http-use.md:80-99`). W3 needs an issuer-qualified
end-user identity, which the end-user principal (§4.2) provides: the portal
trusts the customer's signed handoff and maps it to `(org, external_id)`.

---

## 8. Security, abuse and observability

### 8.1 Prompt injection

Engine workflows read untrusted content: end-user input, emails, tickets, web
pages. Assume the model will sometimes follow instructions it should not. The
defences are structural, and mostly exist already:

- **Credentials never enter context** (`credential.go:15-18`). A hijacked model
  can misuse a tool but cannot exfiltrate the token.
- **Tool exposure is least-privilege and fails closed.** A tool is offered only
  when the workflow declares it and the end user has a connection
  (`integration_access.go:19-32`). Engine adds a per-workflow `tools:` allowlist
  for `http/request@1` destinations.
- **Approvals gate side effects.** Org policy can set an approval floor for
  mutating actions (`control-plane/docs/design/org-policies.md:182-416`, design
  status unverified), and a workflow can require `approval` before any `action`
  whose op is not read-only.
- **Egress allowlists** (§5.2) bound where data can go.
- **Budgets** (§4.5) bound runaway loops, beside the existing spawn and egress
  limits (`internal/workflow/builtin/agent_spawn_limits_test.go`;
  `internal/egresslimit/service.go:12-34`).
- **No cross-end-user memory.** Nothing a run of end user A writes, including
  run outputs and any memory feature, is readable by a run of end user B (the
  authz rule in §4.2).

### 8.2 Untrusted workflow definitions

A customer's YAML is untrusted input to our worker.

- **Static gate on publish:** strict parse, validation and admission (§3.6).
- **Engine-mode limits:** maximum nodes, loop iterations, fan-out width,
  sub-workflow depth, run duration and history size (`internal/workflow/history_limit.go`). CEL
  evaluation is already bounded.
- **`run` and `create_worktree` only on a sandbox or BYOC**, never on the
  worker. This is already enforced for no-machine runs (`internal/launch/launcher.go:429-435`).
- **No access to Reliant-internal integrations** such as `hosted_use:
  reliant_approvals` (`internal/workflow/lint/testdata/approval-decider/bad.yaml:5-11`).
  The Engine catalog is an explicit allowlist.

### 8.3 Isolation, rate limits and abuse

- **Rate limits per app key, per org and per end user**, for start rate,
  concurrent runs and API QPS. None exist today. control-plane's per-IP
  interceptor (`control-plane/internal/ratelimit/interceptor.go`) is the place to
  generalise the key. Concurrent-run limits also reuse trigger capacity queueing
  (`internal/triggers/capacity*.go`).
- **Compute abuse** (crypto-mining, spam relays): sandbox caps, egress
  allowlists, a card on file before sandboxes, and the claimable caps as
  precedent (`claimable-runtime-enforcement.md:6-21`).
- **Customer vetting:** an acceptable-use policy that flows down the LLM
  providers' usage policies. A reseller of model access is bound by them. Manual
  approval for the White-label tier.

### 8.4 Audit logs

- Every `engine.v1` mutation declares a forge activity (`(forge.v1.method).activity`,
  as `StartRun` does, `run.proto:42-51`). It lands in `activity_events` with
  actor (app key, end-user token or member), end user, run and workflow version
  (`control-plane/db/migrations/20261021054624_activity_events.up.sql:1-17`).
- An `AuditService.ListEvents` / `ExportEvents` lets customers pull it into
  their SIEM. Approvals record the decider and the credential kind.

### 8.5 Observability for Engine customers

Reuse the LLM-observability work rather than build a parallel one:

| Need | Reuse |
|---|---|
| Per-run trace (LLM calls, tools, cost, latency) | `GetChatTrace` (`chat_trace.proto:26-58`), exposed as `engine.v1` `GetRunTrace`, scoped by end user, redacted per `chat_trace.proto:12-17` |
| Traces in their own tools | agent-analytics §6 phase 3: BYO OTLP endpoint, routed by `org.id`, with the header sealed in the org vault (`dev-docs/design/agent-analytics.md:360-400`); add `engine.end_user.id` and `workflow.version` attributes |
| Their own dashboards with us | §6 phase 2: the org's forge obs tenant, with the AI hub dashboards (`forge/docs/proposals/llm-agent-observability.md:20-42`) |
| Custom per-step signals | `observe:` blocks (`dev-docs/design/workflow-observe.md:18-62`) |
| Quality: scores, online evaluators, datasets | `llm-agent-observability.md` §6, keyed by run and end user |
| Prompt and model changes as experiments | §7 prompts as Changes; a workflow version is a variant |
| Release gates | §8: a workflow version is promoted (`triage@prod`) only when eval, cost and error findings pass |
| Cost and margin per end customer | §6.4 of this doc, plus the thesis's revenue join |

Content capture stays opt-in and per org (`llm-agent-observability.md` §4).
Engine customers handling their users' data need it off by default, with
retention controls.

---

## 9. What exists versus what is missing

| Capability | Exists | Missing for Engine | Size (est.) |
|---|---|---|---|
| Headless run API | `RunService`, public (`run.proto:14-142`; `public-api.txt:29-30`) | `engine.v1` facade, `RetryRun`, idempotency on start | M |
| Per-run event stream | chat update feed; `StreamingService` withheld | `StreamRunEvents(after_seq)` + SSE; event taxonomy | M |
| Webhooks out | none (run-event dispatch pattern exists, `relay.go:44`) | endpoints, signing, retries, delivery log | M |
| Webhooks in | `POST /hooks/{id}` with token/HMAC/idempotency (`hooks.go:50-81`) | engine-scoped trigger creation | S |
| REST / OpenAPI | Connect only; forge supports both opt-in | switch on for `engine.v1` | S |
| Non-human principal | none; product scopes need an acting user (`scope.go:245-249`) | service-account user + its `rlat_` keys (§4.1) | M |
| End-user principal | none | table, `end_user_id` columns, authz rule, session tokens | L |
| End-user OAuth connections | user/org connections, write-only vault (`connection.proto:11-20, 155-166`) | `END_USER` owner kind, vault tenant, customer OAuth client ids | M |
| Approvals by end users | refused to all tokens (owner, 2026-11-19) | D4 decision; end-user-bound decider | S (after D4) |
| Definition publish + versions | daemon snapshots; account drafts | #1829 1a, 1c, 3a | M (~2–2.5 wk, #1829 estimates) |
| Definitions from git | designed (#1829 stages 1–2) | build | M (~2.5 wk) |
| Worker capability admission | static gate only (`workflow-admission.md`) | #1470 | M |
| No-machine runs | yes (`nomachine.go`) | — | — |
| BYOC compute (daemon) | yes (`tools_daemon.proto:13-24`, pools) | app-owned pools; docs | S |
| Ephemeral sandboxes + warm pool | ephemeral pool members; 3.5 min cold wake | per-run sandbox, warm capacity, egress allowlist | L |
| LLM gateway with budgets | member/org caps (`spend.go:16-30`) | end-user and per-run caps; attribution columns | M |
| Usage per end user/run | org/user/chat dims only (`models.go:696-763`) | columns, node-execution usage kind, usage API/export | M |
| Rate limits | per IP by plan (control-plane) | per key/org/end user | M |
| Audit | `activity_events`, `audit_log` | engine actors; export API | S |
| Traces for customers | GenAI spans; `GetChatTrace` withheld | `GetRunTrace`; OTLP export (agent-analytics §6) | M |
| Evals, scores, release gates | designed (forge proposal §6–§8) | build (forge-side), wire workflow versions | L (shared) |
| SDKs | Go (`@main`), TS (unpublished), no Python | engine SDKs in TS, Python, Go; publishing | M |
| White-label UI | hostname brand hardcoded; components in-app; iframe denied | hooks → components package → portal | M → L |
| Custom domains | for hosted apps/sites (`custom-domains.md`) | target the portal | S |
| Data residency | us-central1 only | org-level region; EU cell later | XL (later) |
| MCP exposure | proposal approved, unbuilt | annotate `engine.v1` once forge ships it | S (after forge) |

S ≈ ≤3 days, M ≈ 1–2 weeks, L ≈ 3–5 weeks, XL ≈ a quarter. All are estimates.

---

## 10. Owner decisions

Each lists the options, the trade-off and a recommendation. **The owner
accepted every recommendation on 2026-11-30 ("ok let's go for it").** The parts
left open then were decided on 2026-12-01 ("all sounds good for me, except dns,
just reuse the api for now"): D9's price points, D10's branding-removal tier,
D11's publishing, and D13's hostname, which reuses the existing API rather than
the recommended dedicated hostname. Nothing is open.

1. **D1: Where Engine lives.** (a) Extend `reliant.v1`. (b) A new
   `reliant.engine.v1` in `reliant-api-server`. (c) A control-plane facade.
   *Trade-off:* reuse against an independent contract. **Recommend (b):** its own
   versioning and scopes, with `reliant.v1` untouched (§3.1).
2. **D2: App principal.** (a) A service-account user. (b) A first-class org
   principal. (c) Keep personal tokens. *Trade-off:* reuse of user-keyed paths
   against conceptual purity and months of refactor. **Recommend (a)**, with a
   test that every human-only RPC refuses it (§4.1).
3. **D3: End-user model.** (a) An org per end user. (b) An end-user principal
   under the org. (c) Metadata tags only. *Trade-off:* reuse against weight and
   billing hierarchy. **Recommend (b), with (c) for the customer's own
   dimensions** (§4.2).
4. **D4: Approvals through Engine (revisits the 2026-11-19 decision).** (a) Keep
   them in-app only. (b) End-user-bound session tokens may decide, in Engine
   only. (c) The app key decides. (d) Signed decision links. *Trade-off:*
   white-label HITL against the "no automated self-approval" rule.
   **Recommend (b) now and (d) later. Never (c). `reliant.v1` keeps today's rule**
   (§4.4).
5. **D5: Protocol.** (a) Connect only. (b) Connect plus REST/OpenAPI via forge's
   vanguard and OpenAPI options. **Recommend (b)** (§3.2).
6. **D6: Definition source and un-deferring #1829.** (a) Publish by API first.
   (b) Git first. (c) Both at once. Also: un-defer #1829 stages 1a, 1c and 3a,
   and require #1470 before GA. **Recommend (a), then git, and yes to both
   un-deferrals** (§3.6).
7. **D7: Compute for the MVP.** (a) No-machine plus BYOC daemons. (b) Add our
   machines as they are. (c) Wait for ephemeral sandboxes plus a warm pool.
   **Recommend (a) for the MVP. Ephemeral sandboxes with a warm pool are slice 3,
   and shared long-lived machines are never used for multiple end users** (§5.1).
8. **D8: LLM keys and markup.** (a) BYOK only. (b) BYOK plus the gateway at
   cost. (c) The gateway with a Reliant markup. *Trade-off:* revenue against the
   published "no token markup" promise. **Recommend (b).** The customer's own
   resale markup lives in their billing, fed by the usage export (§6.4).
9. **D9: Engine pricing unit.** (a) Per run. (b) Per node execution. (c) Per
   active run-minute. (d) A platform fee only. **Recommend a platform fee plus
   per-node-execution, with sandbox compute at hosting rates.**
   **Decided 2026-12-01:** the design partner pays no Engine fee (tokens at cost,
   machines at hosting rates, for feedback and a case study). The public
   starting hypothesis is $99/month including 20,000 node executions, then about
   $0.005 per node execution, with no token markup. Validate it against the
   partner's measured cost per node before any public price list; our ~$0.001
   per node assumption is unverified. Prices are stored per org
   (`org_engine_rates`, control-plane #4412), with no default price (§6.3).
10. **D10: White-label scope.** MVP at W0/W1 (API plus headless hooks), W2
    components as the first paid tier, W3 portal and W4 branding removal on demand.
    **Recommend as stated** (§7). **Decided 2026-12-01:** branding removal is a
    self-serve plan tier, not contract-only. It becomes relevant with the
    embeddable components in slice 3 (§6.3, §7).
11. **D11: SDK names.** TS `@reliantlabs/engine` (+ `@reliantlabs/engine-react`),
    Python `reliant-engine` / `reliant_engine`, Go `…/sdk/go/engine`.
    **Recommend these, and reserve the PyPI names `reliant`, `reliant-engine` and
    `reliantlabs` now** (§3.7). **Decided 2026-12-01:** reserve the npm names
    `@reliantlabs/engine` and `@reliantlabs/engine-react` (both 404 on
    2026-12-01; scope maintainer seanreliant) and the three PyPI names (all free
    on 2026-12-01) now. Publish only after the Engine stack merges and a design
    partner is onboarded, as `0.x` under the npm `beta` dist-tag. `1.0` follows
    the two-week partner run; the v1 compatibility rules apply from then.
12. **D12: Data residency at launch.** (a) US only. (b) An EU cell before GA.
    **Recommend (a)**, with region modelled per org and BYOC as the interim
    residency answer (§4.6).
13. **D13: API host and brand surface.** For example
    `api.reliantlabs.io/engine/v1` or a dedicated `engine.reliantlabs.io`, and
    whether Engine appears on the landing page before a design partner is live.
    **Recommend** a dedicated docs and API hostname, and no public page until the
    MVP has a design partner. Deploying the landing page needs owner
    authorization in any case. **Decided 2026-12-01: reuse the existing API
    host.** Engine is served at the existing Reliant API origin under
    `/engine/v1/...`, with no new DNS name and no `engine.` subdomain for now.
    Engine's docs live with the existing docs. A dedicated hostname can be added
    later as an alias that serves the same paths, so no client breaks. No public
    page until the MVP has a design partner, as recommended.
14. **D14: Customer gating.** Self-serve sign-up versus approval for the first
    cohort. **Recommend approval-gated** until rate limits, abuse controls and
    #1470 are in (§8.3).

---

## 11. Rollout

Every slice is additive: new proto package, nullable columns, new tables, and
expand-only migrations marked `-- forge:backward-compatible`. Nothing in
`reliant.v1`, the CLI, workflow YAML or the existing SDK changes meaning. If a
slice ships broken, the fix-forward is to disable Engine for the org (a feature
switch per org) and roll forward. Reliant's own product paths never depend on
Engine code.

### Slice 0: prerequisites (shared with Reliant itself; ~2–3 weeks est.)

Parallel tracks:

- **0a.** #1829 stage 1a (`fs.FS` indexer) and 1c (run pinning).
- **0b.** The service-account principal and its keys (`rlat_`, §4.1; D2), with
  the human-only refusal test.
- **0c.** Idempotency on start, and the run event log projection with `seq`.

### Slice 1: MVP for one design partner (~6–8 engineer-weeks est., including slice 0)

"The smallest thing a design partner could use": a backend starts no-machine or
BYOC runs of a workflow it published, for its own end users, streams events or
receives webhooks, lets end users answer approvals in its own UI, and sees cost
per end user.

- `engine.v1`: `PublishWorkflow`/`ListWorkflows`/`GetWorkflow` (#1829 3a);
  `StartRun`/`GetRun`/`ListRuns`/`CancelRun`/`StreamRunEvents`;
  `ListPending`/`Decide`/`Answer`; `UpsertEndUser`/`CreateSessionToken`;
  `WebhookEndpointService`; `GetUsage(group_by END_USER)`. Connect and REST.
- An end-user principal with `end_user_id` on runs and usage, the authz rule and
  session tokens (D3, D4). **Connections stay org-level**, using org connections
  or hosted secrets with `http/request@1`. Per-end-user OAuth is slice 2.
- Compute: no-machine plus BYOC daemon pools owned by the app's service user.
- Metering: the `run_id`/`end_user_id` columns, gateway stamping, and the
  `engine_node_execution` usage kind. Billing goes through the existing wallet
  with the 5% fee. The design partner pays no Engine fee: its `org_engine_rates`
  rate for node executions is zero, with tokens at cost and machines at hosting
  rates (D9, §6.3).
- The TS SDK (`@reliantlabs/engine`) with webhook verification, plus docs and a
  quickstart that meets the 3-minute target in §1. Served at the existing API
  origin under `/engine/v1/...` (D13). Published as `0.x` under the npm `beta`
  dist-tag once the Engine stack merges and the partner is onboarded; `1.0`
  after the exit criteria below (D11, §3.7).
- **The design partner (owner, 2026-12-01): dogfood first.** Move one real
  internal Reliant automation onto Engine, and use it for the two-week
  production criterion below. Then recruit an external partner: a small
  AI-native SaaS whose product runs agents for its own users, with a TypeScript
  backend, at about 1–10k runs a month. Its measured cost per node validates the
  D9 price hypothesis.
- Per-key rate limits (start rate, concurrency), and the activity audit.
- **Exit criteria:** the partner runs a production workflow for real end users
  for 2 weeks, every run's cost is attributed, no end user can read another's
  run (with a test proving it), and no approval is ever decided by an app key.

### Slice 2: multi-tenant depth (~4–6 weeks est.)

- End-user OAuth connections, with the customer's own OAuth client ids (§4.3).
- Per-end-user and per-run budgets at the gateway (§4.5).
- Python and Go SDKs. Headless React hooks (W1). `GetRunTrace`.
- #1470 worker capability admission, which gates GA.
- Definitions from git (#1829 stages 1b, 2).

### Slice 3: white-label and sandboxes (~6–8 weeks est.)

- `@reliantlabs/engine-react` components (W2), extracted from the app.
- Branding removal as a self-serve plan tier (D10), priced alongside the
  components it applies to (§6.3, §7).
- Ephemeral per-run sandboxes, a warm pool and egress allowlists (§5).
- Notifications through the customer's Slack app and email domain. Signed
  decision links (D4 (d)).
- OTLP export per org (agent-analytics §6 phase 3).

### Slice 4: platform (later; each separately decided)

- Hosted portal on a custom domain (W3), and branding removal (W4) across the
  portal, OAuth consent and notification senders.
- Evals, scores and release gates on workflow versions (forge proposal §6–§8),
  and margin per end customer with a revenue import (§6.4).
- MCP exposure once forge ships `mcp-from-rpcs`.
- EU cell. BYOC level 2 (a full data plane).

**Critical path:** 0a → publish (3a) → `engine.v1` runs, all on top of 0b → the
end-user principal → approvals by end users. Webhooks, metering columns and the
SDK run in parallel with it.

---

## 12. Competitors

Only two claims below were checked this session, and they came from search-result
snippets, not full pages. Everything else is `[prior]` and may be stale. Verify
it before using it externally.

| Product | What it offers an agent company | Pricing shape | End-user auth / white-label |
|---|---|---|---|
| **Anthropic Claude Managed Agents** | Hosted agent harness: sandboxes (files, commands, web, code), state, memory, permissions, scheduled execution [web 2026-11-30, claude.com/platform/claude-managed-agents]. Self-hosted version in private beta since 2026-11-12, with OTel export [web 2026-11-30, platform.claude.com/docs/en/managed-agents/self-hosted] | tokens plus $0.08 per active session-hour [web 2026-11-30, third-party pricing guides] | unknown; presumably Claude-first. **The closest direct competitor.** |
| **Anthropic Claude Agent SDK** | the Claude Code harness as a library; you host it [prior] | tokens | none |
| **OpenAI AgentKit / Agents SDK / Responses API** | Agent Builder (visual workflows), **ChatKit** (an embeddable, customisable chat UI) [web 2026-11-30, developers.openai.com/api/docs/guides/chatkit], Connector Registry, evals; the Responses API has hosted tools [prior] | AgentKit tools are included in API model pricing, plus storage fees [web 2026-11-30, third-party review] | ChatKit is the nearest white-label UI, but OpenAI-model-centric; weak on durable long runs [prior] |
| **Temporal Cloud** | durable execution; the engine Reliant itself runs on [prior] | per action plus storage [prior] | namespaces; nothing above the engine |
| **Inngest (+ AgentKit)** | durable steps, `waitForEvent` (HITL), cron, events; TS multi-agent networks [prior] | per execution or step, plus concurrency tiers [prior] | per-tenant concurrency keys; no UI or tool auth |
| **Trigger.dev** | durable long tasks, waitpoints, realtime hooks; open source [prior] | compute-seconds plus a per-run fee [prior] | realtime hooks for your own UI; no tool auth |
| **LangGraph Platform / LangSmith Deployment** | checkpointed threads, interrupts, cron, assistants, tracing and evals; self-host and BYOC [prior] | seats plus traces plus deployment/node fees [prior] | custom auth hooks; Agent Chat UI (DIY) |
| **Cloudflare Agents** | Durable Objects per agent, Workflows, Sandbox, AI Gateway, MCP hosting with an OAuth library [prior] | usage-based [prior] | strong primitives for one-agent-per-tenant; you assemble it |
| **Vercel** | AI SDK, open-source Workflow SDK ("use workflow") [web 2026-11-30, vercel.com/docs/workflows], Sandbox, AI Gateway [prior] | usage per product [prior] | the most complete toolkit for TS teams; no end-user credential vault or agent UI |
| **E2B / Daytona / Modal** | fast-start sandboxes (Firecracker or containers), SDKs; E2B BYOC [prior] | per second of compute [prior] | compute only |
| **Composio / Arcade** | managed per-end-user OAuth and tool execution where the model never sees tokens; MCP; Composio supports bring-your-own OAuth apps [prior] | per tool call / per user tiers [prior] | own the end-user tool-auth layer; no runtime |

**The gap Engine fills.** No single vendor ships all of these together, model-
neutral and multi-tenant: durable multi-hour runs with sub-agents, sandboxed
machines, an end-user credential vault the model never sees, approvals with a
real UI, per-end-user budgets in the gateway, tracing and evals, and a
white-label UI. Buyers assemble four to six vendors, for example Temporal + E2B
+ Composio + LiteLLM + LangSmith + their own UI [prior].

**The threat.** The model vendors are bundling from the top down. Anthropic's
Managed Agents, especially with self-hosting, narrows the "BYOC" wedge. Engine's
durable differentiators are:

- model neutrality (BYOK across providers, via the gateway);
- end-user tenancy as a first-class concept (connections, budgets, attribution);
- approvals as product, not a primitive;
- margin per end customer.

Verify Managed Agents' multi-model and multi-tenant story before positioning
against it.

---

## Appendix: sources consulted

- Repo research notes behind this doc (the working files of the agent that wrote
  it, not committed): workflows and runs; auth and tenancy; billing; compute;
  SDK, CLI and observability; competitors.
- `research/2026-10-29-workflow-source-of-truth-design.md` (project root; #1829).
- `dev-docs/backlog.md:17-56` (#1829, #1470); `dev-docs/workflow-admission.md`.
- `control-plane/docs/design/external-dx.md` (D5); `control-plane/docs/orgs.md`;
  `control-plane/docs/design/orgs-and-members.md`; `control-plane/docs/hosted-http-use.md`;
  `control-plane/docs/custom-domains.md`; `control-plane/docs/design/claimable-egress.md`.
- `forge/docs/proposals/mcp-from-rpcs.md`; `forge/docs/proposals/llm-agent-observability.md`.
- `dev-docs/design/agent-analytics.md`; `dev-docs/design/workflow-observe.md`;
  `dev-docs/design/machine-pools.md`.
- The unit-economics thesis `thesis-margins.md` (2026-11-27, a working note of
  this chat, not committed).
