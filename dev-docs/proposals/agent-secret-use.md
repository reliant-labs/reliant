# Proposal: agents run a command with a stored secret they never see

Status: proposal, for the owner's decision. Nothing here is built.
Repos: reliant (agent tool, CLI, daemon, approval card) and control-plane
(listing RPC, value route, grant, audit). forge gains one scope.

## The bug

The owner stored a Cloudflare API token as a hosted Reliant secret and asked an
agent to run `scripts/downloads-cdn.sh`, an existing repo script that reads
`CLOUDFLARE_API_TOKEN` from its environment (`dev-docs/downloads-cdn.md`, owner
runbook step 1). The agent could neither find the secret nor use it. It scraped
Kubernetes and GCP Secret Manager instead, then asked the owner to mint a
second token, which the owner refused.

Both halves are missing today:

1. **Find.** `reliant forge env secret list --env <env>` lists one forge
   environment of one forge project. The control plane's `ListSecrets` has the
   same shape: one `environment_id` per call, read from the OpenBao path
   `tenants/<org-uuid>/<env-uuid>/NAME`
   (control-plane `internal/secretstore/service.go`, `ListSecrets`). Nothing
   answers "which secrets can I use, in which project and environment".
   `DeployService.ListEnvironments` covers only a person's *primary* org
   (`internal/handlers/deploy/helpers.go`, `PrimaryOrgIDForUser`).
2. **Use.** A hosted secret goes only into a credential slot: an
   `http/request@1` header `{{ secrets.NAME }}` or `credential: {secret: NAME}`
   on an integration action, for a workflow on the secret's access list
   (`internal/workflow/validation/secrets.go`, `validateSecrets`;
   `docs/deep-dives/integrations-and-credentials.mdx` §5;
   `docs/deep-dives/security-model.mdx` §7). A `run` step never receives one,
   "because a command can print its own environment". No surface reads a
   value back (`secret_store.proto`: "NO RPC HERE RETURNS A SECRET VALUE"), and
   `forge secret get` refuses by design.

An agent with no legitimate path takes an illegitimate one. The scraping is the
symptom and the missing path is the bug. A design that only says "no" will keep
producing it.

## What we are designing

- **Discovery:** list the secret *names* (never values) a caller may use,
  across all their orgs' forge projects and environments, labelled with names
  rather than UUIDs. A CLI command and an agent tool.
- **Use:** `reliant secret exec --secret CLOUDFLARE_API_TOKEN=<project>/<env>/<NAME> -- <cmd>`.
  The daemon runs it on the run's machine, and the value is in the child's
  environment only.
- **Honest threat model**, alternatives, a recommendation, and open questions.
- **Compatibility:** v1 semver, additive only.

## What exists to build on

| Piece | Where | What it gives us |
|---|---|---|
| One-use resolve ticket | reliant `internal/hosteduse/resolve.go`, `client.go` (`ticketTTL = time.Minute`); control-plane `internal/hostedhttp/resolve.go`, `docs/secret-resolve-wire.md` | A short-lived, one-use authority bound to the run, the node and a digest of the sorted refs. The control plane redeems it through reliant's `/internal/hosted-http/redeem`. |
| Per-read OpenBao role | control-plane `internal/storeaccess/workflow.go` | A read policy for one secret path and a 60 s role, written only after the grant and ticket agree. The API server's own Bao token cannot read a value (`deploy/kcl/lib/openbao_clients.k`). |
| Reference-only audit | control-plane `hosted_http_executions`, `hosted_http_execution_secrets` | Run, node, env, secret, version and outcome; never a value or a ticket. |
| Hash-bound approval card | reliant `internal/llm/tools/activation_tools.go` (`AutomationApprovalTool.PrepareAutomation`), `workflow_secret_approval.go` | A card bound to the exact parameters it showed; execution re-checks the hash. `workflow_secret_approval.go` already shows *which secrets go to which hosts*, and it refuses unattended runs. |
| Human-only decisions | reliant `internal/auth/credential.go` (`RequireApprovalDecider`, `MachineBound`); `dev-docs/human-only-approvals-verification.md` | Every `rlat_` token, daemon credentials included, is refused as an approver. An agent cannot approve its own request. |
| Credential-free child env | reliant `internal/daemonpolicy/env.go` (`ChildEnv`), `credentials.go`; `internal/credsandbox` | `credentials: none` scrubs the environment on every OS. On Linux it also hides credential files in namespaces. |
| Step-up | control-plane `BeginStepUp` / `CompleteStepUp`, `secret_step_ups` | A fresh emailed code opens a 15-minute window per person per protected environment. |
| Grants, not roles | control-plane `internal/orggrants/store.go` ("A PRESET, NOT A LEVEL"); forge `pkg/accesstoken` | Capability grants that can be bound to one environment. Owners and admins hold the admin preset. |

Two pieces of history matter:

- The control-plane design `docs/design/secret-access-lists.md` (revised
  2026-11-01) let `run` steps receive declared secrets as environment
  variables, with raw, base64 and URL masking: "Values now reach Reliant
  workers and the step's machine, the same trade-off as GitHub Actions secrets
  and runners. The owner accepted it, because shell steps need it." Reliant
  shipped the narrower rule on 2026-11-04 (#2037): credential slots only, and
  `run` refused. So "a secret in a child's environment" was accepted once in
  principle, then deliberately not shipped for *unattended* workflow steps.
- `docs/openbao-secret-store.md` (control-plane) reserves a separate `revealer`
  policy for any human-subject read: "Any reveal feature must be a new route
  with a new policy, never a loosening of either." Running a command with a
  secret reveals it to whatever the command does. So exec gets its own route,
  policy, grant and audit kind, and it does not widen the workflow resolver.

## Threat model

The adversary is the agent. Framed honestly, that means a model that is
confused, over-eager (as in the incident above), or steered by a prompt
injection in something it read. The person is trusted, and the machine is the
person's.

**A command that receives a secret can do anything with it.** It can print it
(`env`, `set -x`, `curl -v`), write it to a file the agent later reads, encode
it (`rev`, `xxd`, split across lines), or send it to any host on the network.
This is exactly why `run` steps never get secrets today, and no mechanism below
removes it. Each mechanism does one narrower job:

| Mechanism | What it stops | What it does not stop |
|---|---|---|
| **Per-use human approval** naming the secret, the exact command, the machine and the declared destination | The agent running *any* secret-bearing command the person did not see. It is the only control that addresses intent. | A person approving a command they did not read. A reviewed script that is itself malicious. Files the script sources, or binaries on `PATH`. |
| **Binding the approval to content** (an argv digest, plus the sha256 of a repo-local script and the checkout's commit and dirty state) | The agent editing the script between the card and the run. | Transitive inputs (sourced files, `PATH`, config the script reads). A sub-second TOCTOU window between the digest check and `exec`. |
| **One-use, TTL'd ticket** bound to the approval | Replay, standing authority, a second run from one approval, and a different machine redeeming it. | Anything within the one run. |
| **Output redaction** of the exact value and its encodings | Accidental echo into tool output, chat history and the model provider: `set -x`, verbose HTTP logs, error messages that quote headers. In practice this is the most likely leak. | Deliberate exfiltration: any transform we don't enumerate, a write to a file, a network send. It is a speed bump, not a boundary. |
| **`credentials: none` by default** for the child | The child also holding the person's GitHub, cloud and Reliant credentials. A compromised command can then reach only the one injected secret. | The injected secret itself. |
| **Audit row per use** | Nothing; it is detection. It answers "who used CLOUDFLARE_API_TOKEN, approved by whom, with which command, on which machine". | |
| **Egress allowlist** (Linux, future) | The secret leaving for a host other than the declared one. For a shell command, this is the only *technical* control on destination. | macOS and Windows. DNS or covert channels to an allowed host. |
| **Access list keyed to an agent session** | Nothing useful on its own. A session allowed to run *any* command with a secret holds the secret, because it can run `env`. | Rejected as a standalone control; see the alternatives. |

Two more limits belong in the user docs, stated plainly:

- While the child runs, other processes of the same user on that machine can
  read its `/proc/<pid>/environ` (Linux) or the equivalent. The sandbox gives
  the *child* a fresh `/proc`; it does not hide the child from the host. On a
  shared or cloud machine, the value is as exposed as any other credential the
  user keeps there.
- The value transits the machine. For this path Reliant cannot promise "never
  left the server", as it can for credential slots. The card says so.

**Conclusion of the threat model:** the control is a person approving an exact,
content-bound command. Redaction prevents the common accident, the ticket
prevents standing authority, and the audit gives detection. An unattended run
has no person to approve, so it gets no exec path (see "Unattended runs").

## Alternatives

### A. Typed action per provider (a Cloudflare integration)

A `cloudflare` manifest in `internal/integrations/catalog`, with actions such
as `cache_rules.update`, the credential resolved server-side,
`placement: server` and `mutates: true`. The secret never leaves the worker,
the manifest fixes the destination, and it works unattended under the existing
access lists.

- **Wins** for repeated or unattended automation against an API whose calls
  are known, and whenever the operation fits `http/request@1` with a credential
  slot. That path already exists and should stay the first recommendation.
- **Loses** for this bug. `scripts/downloads-cdn.sh` is 323 lines of plan, diff
  and guarded apply across cache rules, tiered cache, Cache Reserve and
  Logpush. Reimplementing it as actions or a workflow duplicates reviewed logic
  and moves it out of the repo. The catalog is also unbounded: every provider
  CLI (wrangler, terraform, gcloud, stripe, flyctl) and every in-house script
  would need its own entry. Only exec serves the long tail.

### B. Reveal to the person, who runs it themselves

Build the reserved `revealer` path: the console shows the value once, after
step-up, and the owner pastes it (`read -rs`). It is small to build and its
audit story is clean. But the agent still can't do the job, so it doesn't fix
the bug, and the value ends up in a terminal and possibly a clipboard. Worth
building separately for humans; not the answer here.

### C. Worker-side `run` step with exported secrets (the 2026-11-01 design)

A workflow `run` step that declares `secrets:`, is on the access list, and gets
the values exported into its environment. It works unattended. But for a
one-off command in the person's checkout, the agent would have to author and
activate a workflow, and an admin would have to `allow` it. Nobody looks at the
command at run time, so whoever can edit the workflow can change what receives
the secret (the reason `workflow_secret_approval.go` exists). It solves a
different problem, scheduled jobs, and is listed under open questions.

### D. Pass the value through the shell tool's `env` parameter

Rejected. The value would be a tool-call parameter, so it would sit in the
model's context, the chat history and the Temporal history before the command
even ran. `StripCredentials` and `NeutralizeEnv` would also drop it under
`credentials: none`.

### E. Access-list entries keyed to an agent session or command

Widen `secret_access.principal_kind` (today `CHECK (principal_kind IN
('workflow'))`) with `session` or `command` entries that an admin adds.

- A *session*-keyed entry is equivalent to handing the agent the secret for
  that session.
- A *command*-keyed entry (exact argv plus script digest) is sound. But an
  admin must pre-register every command, and a changed script silently
  invalidates it.

It is useful as a *convenience on top of* per-use approval ("approve this exact
command in this chat for one hour"), not as the gate. Deferred to an open
question.

### F. Per-use approved exec (recommended)

Below.

## Recommendation

Build discovery first. It is read-only and low risk, and on its own it turns
the incident into "here is the secret, and here is how to ask to use it". Then
build one approved exec mechanism, reached by an agent tool and by the CLI. It
runs the command on the daemon with the value injected after the environment is
built, masks the output, and audits the use.

### 1. Discovery

**Control plane:** a new RPC, `SecretStoreService.ListUsableSecrets`.

```proto
message ListUsableSecretsRequest {
  optional string org_id = 1;        // default: every org the caller belongs to
  optional string project = 2;       // forge project (forge.yaml name)
  optional string environment = 3;   // env name, "<project>/<env>", or an env id
  bool include_metadata = 4;         // versions and timestamps; one Bao read per name
}
message UsableSecret {
  string org_id = 1;
  string org_name = 2;
  string project = 3;
  string environment = 4;
  string environment_id = 5;
  string environment_kind = 6;
  bool protected = 7;
  string name = 8;
  bool is_set = 9;
  int64 current_version = 10;
  google.protobuf.Timestamp updated_at = 11;
  ExecUse exec = 12;                 // may the caller request exec use?
}
enum ExecUse {
  EXEC_USE_UNSPECIFIED = 0;
  EXEC_USE_ALLOWED = 1;
  EXEC_USE_NEEDS_GRANT = 2;
  EXEC_USE_UNSUPPORTED_KIND = 3;
}
```

- Authorization is today's `ListSecrets` rule, applied per environment: org
  membership for a person, `secret:read` for a token. It iterates **all** the
  caller's memberships, not `PrimaryOrgIDForUser`.
- The messages are value-free by construction. Add each one to the allow-list
  of `TestSecretStoreResponsesCarryNoSecretValueFields`.
- Cost: one Bao `LIST` per environment, with bounded concurrency (8) and a cap
  on environments per call (200, paged). Metadata reads happen only with
  `include_metadata`.
- `exec` tells the agent whether a request can succeed before it asks, so it
  never raises a card that is bound to fail.

**Reliant:**

- CLI: `reliant secret list [--project P] [--env E] [--org O] [--json]`. It
  prints `project/env/NAME`, the form `exec` takes. This is a new top-level
  noun; `reliant forge env secret …` stays as it is.
- Agent tool `list_secrets`: read-only, orchestrator tier, allowed unattended.
  It runs on the worker and calls the control plane as the run owner, the way
  the worker already asks it for the owner's GitHub token. It defaults
  `project` to the forge project named by the checkout's `forge.yaml`, read
  through the daemon.
- The tool description says outright: *values are never returned; to use one,
  call `run_with_secrets`; never look for secret values in Kubernetes, cloud
  secret managers, `.env` files or other machines.*

### 2. Use: `run_with_secrets` (agent) and `reliant secret exec` (CLI)

Reference grammar: `ENV_VAR=<project>/<env>/<NAME>`, or `<project>/<env>/<NAME>`
for `ENV_VAR=NAME`. An environment id may replace `<project>/<env>`, as in
workflow `secrets:` declarations. A name that is ambiguous across orgs fails
with the candidates and asks for `--org`, as `ResolveEnvironment` does today.

**Agent tool:** `run_with_secrets` is a new tool, not a shell parameter, so the
shell tool's contract and its model-facing `env` stay unchanged.

```json
{
  "argv": ["scripts/downloads-cdn.sh", "--apply"],
  "working_dir": "/…/reliant",
  "secrets": {"CLOUDFLARE_API_TOKEN": "reliant/prod/CLOUDFLARE_API_TOKEN"},
  "destinations": ["api.cloudflare.com"],
  "credentials": "none",
  "reason": "Apply the downloads CDN cache rules the owner asked for"
}
```

It takes `argv` only, never a `bash -c` string, and uses the daemon's existing
`Argv` path (`internal/daemon/types.go`: "so a confined caller's command
allowlist can be a real boundary"). A pipeline needs a script.

Flow:

1. **Prepare** (`PrepareAutomation`). Resolve each reference to an environment
   and check its `exec` eligibility as `ListUsableSecrets` reports it. Refuse
   early with one printable line naming the fix (`an org admin can grant
   secret:use on reliant/prod: …`). If `argv[0]` is a file inside the checkout,
   the daemon returns its sha256, the checkout's HEAD, and whether the file
   differs from HEAD (with the diff). In an unattended run, refuse
   (`unattended: run_with_secrets needs a person to approve each use`), as
   `activation_tools.go` does.
2. **Card.** A new approval kind, `secret_use`, with a human-only decider. It
   shows:
   - each secret as `project/env/NAME`, with its version and whether the
     environment is protected;
   - the exact argv, the working directory and the machine name;
   - the script's digest, the HEAD and any uncommitted diff;
   - `credentials: none|inherit`;
   - the agent's declared destinations, labelled *declared, not enforced*;
   - the agent's reason.

   The hash covers all of it. The options are **Run once** and **Deny**. A
   protected environment needs the approver's live step-up window, prompted
   from the card.
3. **Ticket.** On approval the worker writes a one-use ticket to a new table,
   `secret_exec_tickets` (an additive migration). TTL 60 s from approval. It
   is bound to:
   - the approval id, the chat, the thread and the owner (the approver must be
     the chat owner);
   - the daemon id;
   - the argv digest, the script digest and the refs digest;
   - an X25519 public key the daemon generated for this exec (an
     `exec.prepare` round-trip).
4. **Resolve.** A new activity type calls a **new** control-plane route,
   `POST /internal/secrets/resolve-exec`, on the same mutually authenticated
   private hop as `/internal/secrets/resolve`. The control plane:
   - redeems the ticket through a new reliant route,
     `/internal/secret-exec/redeem`, atomically (unredeemed, unexpired,
     approval approved, chat active);
   - checks the approver's **`secret:use`** grant on each environment, and
     step-up for protected ones;
   - reads through a per-read Bao role under a new `secret-exec-*` policy name;
   - returns each value **sealed to the daemon's ephemeral key**.

   The worker, NATS and the gateway carry only ciphertext.
5. **Exec** on the daemon (`internal/toolexec/daemonruntime/cmd_exec.go`).
   `RunCommandRequest` gains a new `SecretEnv` field: the sealed values and
   their env names. The daemon:
   - re-checks the argv and the script digest, then opens the box;
   - builds the environment with `daemonpolicy.ChildEnv` as today, *then*
     appends the secret variables, so `credentials: none` doesn't strip them;
   - runs the child and zeroes its copy on exit.

   The same hook would go into `local.go` and the background manager.
   Alternatively, background mode is refused for this tool in v1. Refusing is
   recommended: a secret-bearing process should not outlive its card.
6. **Mask** on the daemon. The masker wraps the child's stdout and stderr
   before any byte leaves the machine (see Redaction below).
7. **Result** to the agent: the exit code, the masked output, and
   `injected: CLOUDFLARE_API_TOKEN (reliant/prod, v7)`. Never the value, its
   length or its hash.
8. **Audit.**
   - Control plane: a row in a new `secret_exec_uses` table (org, environment,
     secret, version, approver user, reliant approval id, opaque chat id,
     daemon id, argv sha256, script sha256, outcome, times), plus the generic
     `audit_logs` action `secret.exec`.
   - Reliant: the approval record, which holds the card as it was shown.
   - Daemon: the existing `shell-audit.log` line gains `secrets: [NAME]` and
     the exit code.

**CLI:** `reliant secret exec --secret … -- <argv>` sends the same request
through the API. It creates a `secret_use` approval, prints "approve in
Reliant: <link>" and waits. The card appears in the Inbox, and also in the chat
if the CLI runs in an agent's shell.

This is deliberate. The CLI signs in with an `rlat_` token, and every agent
shell on the machine inherits it. A CLI that resolved secrets on its own
authority would bypass the card entirely. With a human-only decider, an agent
can *ask* through the CLI but never approve. The CLI process is the child's
parent; it applies the same masker and redeems the same way the daemon does.
The same path serves other agent harnesses on the machine (Claude Code, Codex).

### 3. Redaction

A streaming masker in a small shared package (`internal/secretmask`), applied
on the daemon (and in the CLI) to the child's stdout and stderr:

- **Forms masked:**
  - the raw value;
  - standard, URL-safe and unpadded base64, at all three byte alignments. A
    value at offset 0, 1 or 2 of a base64 stream encodes differently, so the
    partial characters at each edge are trimmed;
  - lower- and upper-case hex;
  - `url.QueryEscape` and `url.PathEscape`;
  - JSON string escaping, when the value contains characters that need it.
- **Replacement:** `[secret:NAME]`.
- **Streaming:** hold back `maxPatternLen-1` bytes between writes, so a value
  split across chunks is still caught. Flush the held tail on EOF, or after a
  short idle if it cannot be a pattern prefix.
- **Short values:** values shorter than 8 bytes are refused for exec. Masking
  them would shred ordinary output, and not masking them would be a silent
  leak.

Today's only exact-value masker, `secretHeaderCredential.Scrub`
(`internal/workflow/runtime/activities/handlers/step_secrets.go`), matches the
raw value in one buffer only. It should move to the new package, so workflow
responses gain the encodings too.

### 4. Who may use a secret this way

A new scope, `secret:use`, in forge's closed `accesstoken` catalog. It is class
sensitive, can be bound to one environment, is in the admin preset, and is
**not** member-implied. An admin grants it to a member for one environment
through the existing grants UI.

- **Why a grant, not an access-list principal:** exec is a person's use. The
  control plane authorizes people through grants ("grants, not roles"), and an
  environment-bound grant already exists for `secret:write`.
- **Why not reuse `secret:read`:** its contract says "A PERSISTENT
  environment's values are never readable through a token", and it can't be
  bound to an environment.
- **Why not `secret:write`:** whoever may *set* a value need not be whoever may
  *use* it. Conflating them would let every exec user rotate the secret.

The grant is checked on the **approver**, a person, at resolve time. A token
holding `secret:use` can't approve anything (`RequireApprovalDecider`). The
scope exists so the authority can be granted and revoked per person per
environment, not so a token can use it.

### 5. Unattended runs

There is no exec path. An unattended run has no person to read the card, and a
pre-approved command is the session-keyed access list in disguise. Unattended
work keeps the credential slots (`http/request@1`, integration `credential:`),
plus a typed action where one exists. If the owner wants unattended shell use,
that is a separate decision: reviving the 2026-11-01 `run`-step design (open
question 4).

### Argued against

- *"A card is rubber-stamped."* True for some people some of the time. The card
  is designed to be short and specific: one script, its digest and diff, one
  secret. It is still the only control that sees intent. Every other option
  removes either the person (standing access, which is worse) or the
  capability (which is the bug).
- *"Sealing to the daemon is over-engineering; the worker already sees
  values."* The worker sees values for credential slots, but NATS and the
  gateway never have. Sealing costs one round-trip and `x/crypto/nacl/box`,
  and it keeps the claim "Reliant's message path never carries a secret" true.
- *"Typed actions are safer, build those."* They are safer where they apply,
  and we keep recommending them. But they don't reach the long tail, and the
  incident was in the long tail.
- *"This makes exec a reveal."* It does, and the design treats it as one: its
  own route, Bao policy, scope and audit kind, and a person approving each
  use. That is what `openbao-secret-store.md` asks of any reveal.
- *"Per-use approval is tedious (a plan, then an apply, is two cards)."* Yes.
  The convenience tier (open question 2) exists for that, and it should come
  after we see real usage, not before.

## Compatibility (v1, additive only)

- **Protos:** a new RPC `ListUsableSecrets` and its messages in
  `secret_store.proto`, and a new optional `SecretUse` payload on `Approval`
  beside `connection_proposal`. No field changes meaning, so `buf breaking`
  passes.
- **Old clients:** an older web or Electron client renders the card from
  `title` and `body_markdown`, so `body_markdown` must carry every field the
  typed payload does. The decider check is server-side, so old clients can't
  weaken it.
- **Old daemons:** they ignore an unknown `SecretEnv` field and would run the
  command *without* the secret. So the worker refuses to dispatch to a daemon
  that doesn't advertise a `secret_exec` capability, with a one-line "update
  this machine's daemon" error, and the tool isn't offered for such machines.
- **Schema:** new tables only (`secret_exec_tickets` in reliant,
  `secret_exec_uses` in control-plane), each `-- forge:backward-compatible`.
  No change to `secret_access`.
- **Scopes:** `secret:use` is added to forge's closed set and the DB CHECK
  (`forge:closed-set accesstoken.AllScopes`). That is additive, but it needs a
  forge bump in both repos in lockstep.
- **CLI:** `reliant secret list|exec` is a new noun; nothing existing changes.
- **Self-hosted:** there is no control plane and no hosted secrets, so the
  tools aren't offered.

## Delivery plan

1. **Discovery** (independent; ship first): control-plane `ListUsableSecrets`
   with the value-free reflection test, reliant's `list_secrets` tool and
   `reliant secret list`, and the tool description and agent guidance against
   scraping.
2. **Masker package** (independent): `internal/secretmask` with streaming and
   encoding tests, and `secretHeaderCredential.Scrub` moved onto it.
3. **Scope** (forge): `secret:use`, then the lockstep pin bump.
4. **Exec, agent path** (after 2 and 3): the ticket table, `exec.prepare`, the
   card kind, the resolve-exec route, sealed delivery, the daemon hook and the
   audit.
5. **Exec, CLI path** (after 4).
6. **Docs:** a section in `integrations-and-credentials.mdx` and
   `security-model.mdx` that says plainly what this path does *not* protect,
   and a guide that uses `scripts/downloads-cdn.sh`.

Tests worth naming now:

- a forged ticket for another daemon or argv is refused;
- a script edited after approval is refused;
- an unattended run never raises a card;
- `credentials: none` keeps the injected variable and drops the rest;
- the masker catches every listed encoding, at every alignment and across chunk
  boundaries;
- no response message can carry a value;
- an old daemon is refused before any value is read.

## Open questions for the owner

1. **Do you accept exec-with-secret as a reveal at all?** The design treats it
   as one, with a person approving each use. If the answer is no, the fallback
   is typed actions plus a human-only `revealer` (alternatives A and B), and
   the agent's answer to this incident becomes "I can't; here is how you run
   it".
2. **Convenience tier:** after per-use cards ship, may a card offer "allow this
   exact command (argv and script digest) in this chat for one hour"? It would
   be the only standing authority this design ever adds.
3. **Who holds `secret:use` by default:** owners and admins only (proposed), or
   members too for non-protected environments?
4. **Unattended shell use:** revive the 2026-11-01 `run`-step export for
   workflows on an access list, or keep unattended runs to credential slots and
   typed actions (proposed)?
5. **Egress enforcement:** is a Linux-only allowlist of declared destinations
   (a network namespace plus a proxy) worth building in a later phase, knowing
   macOS and Windows would show "declared, not enforced" indefinitely?
6. **Protected environments:** one step-up per 15-minute window (proposed), or
   a fresh code for every use?
7. **Machines:** may the command run on any of the approver's machines,
   including cloud machines other members can reach, or only on machines the
   approver alone uses?
8. **Project naming:** secrets live under *forge* projects, but agents think in
   *Reliant* projects. Is defaulting to the checkout's `forge.yaml` name enough,
   or should a Reliant project record its forge project?
