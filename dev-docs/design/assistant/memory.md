# Memory

Reliant remembers what its agents learn about a person, their projects and their
org, and gives that back to later chats. This document describes the memory
store as it exists on `main` at `e9591dae0` (2026-12-18), the surfaces that
reach it, the rules that keep one person's facts from reaching another, and the
work that is still open.

Status labels used below: **shipped** means merged to `main`; **in review**
means an open PR; nothing here is a prototype. Owner rulings are quoted from the
[decision record](README.md#where-the-decisions-came-from) and dated where a
source gives a date.

## What it is

Memory is a Postgres-backed store of short, typed facts ("this person prefers
table-driven tests", "the integration tests need `DATABASE_URL` unset"), each
with provenance and optional citations. It lives in Reliant's own database, in
the cloud, and never on a user's machine. It sits beside the human-written rule
files (`reliant.md`, global and repo memory), which `call_llm` keeps injecting
exactly as before; memory never edits or replaces them
(`internal/memory/service.go:1`).

Memory is on for everyone. There is no beta gate and no feature flag: the
worker injects the core block whenever it has a memory service, and the memory
server actions are switched on by default (`internal/serveraction/builtin.go:29`).
A person's own memory has three modes, `on`, `off` and `no_learn` (read-only), which the
service honours everywhere; the settings page and rpcs that change them are in review
(#4770), so today everyone is on.

It is not a background system. Reliant runs no jobs for it. The only learning
step runs inside a user's own [daily brief](daily-brief.md), on that user's
billing, and a user who never enables the brief gets read-time expiry and
nothing else.

## The model

A fact is described by two independent dimensions, and keeping them apart is the
central design idea. **Scope** decides who may see a fact, and is a security
property. **Namespace** decides which kind of work a fact is for, and is only a
relevance property.

### Scope

Four scopes, narrowest first (`internal/memory/types.go:22`):

- **user** is about one person. It is the only scope that can hold something
  private, and the rules in [Safety](#safety-rules) exist mainly to keep it
  private.
- **project** belongs to a project. Its org is the project's *current* org, so
  moving a project takes its memory along, and merging two projects merges their
  memory too (a live duplicate on the source is superseded by the target's copy).
- **repo** belongs to one repository (`projects.remote_key` form) inside a
  project, and is also reachable through the same repository in another project
  the reader can access.
- **org** is team knowledge for a whole org. Software can only *propose* an org
  fact; a person makes it active (see [approvals](#approvals-and-trust)).

Agent-learned project and repo facts are shared with a project's teammates by
default. An org setting, "Share learned project facts with the team", defaults
to on, and is checked when facts are read rather than when they are written
(owner decision O3, 2026-12-16). Turning it off hides other people's unpromoted
agent facts immediately, in both directions, with nothing to backfill. Each
process caches the answer for 60 seconds (`ShareSettingCacheTTL`,
`internal/memory/scope.go:24`), and changing it in the process that serves the
change drops that process's cache entry at once.

### Namespaces

A namespace says which workflow's memory a fact belongs to. The built-ins are
`general` (the default), `routine` (the daily brief), `pr-review`, `gtm` and
`seo`; any other lowercase name matching `^[a-z][a-z0-9-]{0,31}$` is a custom
namespace that exists as soon as a fact is filed in it
(`internal/memory/mempolicy/mempolicy.go:26`).

A workflow or preset declares its namespace with a `memory:` block, stored as
`Workflow.memory = 33` (`proto/reliant/v1/workflow_v2.proto:2784`):

```yaml
memory:
  namespace: routine          # write routine; read [routine, general]
# or, explicitly
memory:
  read: [gtm]                 # strict isolation: gtm only, no general
  write: gtm
```

`namespace: X` alone means write `X` and read `[X, general]`; an explicit `read`
list must contain `write` (`ResolvePolicy`, `mempolicy.go:112`). The parser is
`internal/workflow/yaml/memory.go:17`, the preset form is
`internal/preset/memory.go:28`, and validation, including the rule that an
inline sub-workflow body may not declare its own `memory:`, is
`internal/workflow/validation/memory_policy.go:13`. A run resolves its policy by
precedence: the preset it was started with, then the workflow's own declaration,
then the run it was spawned from, then `general`. `call_llm` records a thread's
first policy in `memory_thread_policies`, once, so switching preset mid-chat
keeps the thread's original namespaces.

Namespaces are advisory for reading and strict for writing. A caller may name
any namespace to recall from, and scope still decides what is visible; but an
agent writes only into namespaces its run reads (owner question O4). Rank also
weighs namespaces: the first namespace in the read set counts fully, each later
one is discounted by 0.15 down to a floor of 0.25 (`rank.go:23`).

Built-in declarations: `daily-brief` is `routine`; the PR-review family
(`autopilot-pr-review`, `autopilot-review-responder`, `review-agent`,
`pipeline-pr`, `pipeline-pr-fix`) is `pr-review`; every GTM template that runs a
model is `gtm`. The rest stay on `general` because a namespace of their own
would hold nothing: `pipeline-pr-sweep` and the model-free GTM templates
(ads results, blog publisher, CRM sync, event calendar, follow-up sender, reply
watcher, signal watch) run no model and keep no memory, and the rest of the
Autopilot pack (on-call, runbook ingest and upkeep, security review, issue
worker) learns into runbook pages and GitHub, never into memory, and its agents
hold no memory tool. `TestBuiltinMemoryNamespaces` and
`TestDefaultWorkflowTemplatesMemoryNamespace` pin the list.

### Workflow state

A workflow's deterministic steps (action nodes) keep the run's own state with
two server actions in the `memory` group, on by default like consolidation's:

- `reliant/memory.recall@1` finds facts by `query`, `kinds`, `tags`, or the one
  fact kept under a `key`, in the run's read set (`namespaces` may narrow it,
  never widen it). It answers `facts` (best first) and `fact` (the first).
- `reliant/memory.remember@1` keeps one fact (`subject`, `body`, `kind`
  default `note`, `scope`, `tags`, `expires_at`, `idempotency_key`) in the
  run's write namespace. With a `key` it is keyed state: the one live fact the
  owner keeps under that key in that namespace. A new value supersedes the old
  one (history is kept); the same value only renews its expiry.

Both act as the run's owner through `ScopeFor`, in the run's chat, exactly like
the agent tools: no personal fact is read into, or written from, a chat someone
else can see, and a key whose fact the chat may not read refuses the write
rather than replacing it unseen. The namespaces are the run's resolved policy
(preset, the workflow's `memory:`, the parent run, else `general`), passed to
the action by the runtime; no param names an actor, a chat or a namespace
outside the read set. Like consolidation, both refuse a run whose root trigger
is not a person or a schedule (a webhook, an integration event; `trustedRun`).
What a run no person is behind keeps (a schedule, any automation) is an
unconfirmed, untrusted candidate with a 30-day default expiry, as the
`remember` tool's is; it is still the run's to recall. A step can mark a fact
untrusted itself (`untrusted: true`). Writes are idempotent per node execution,
or across runs on `idempotency_key`.

Keyed state needs no new table: the key is stored in `memory_items.legacy_ref`
as `state:<namespace>:<key>`, whose partial unique index already allows one live
fact per owner and ref, and the key is folded into the fact's content hash so it
never dedupes into another fact (`PutKeyedMemoryItem`,
`internal/store/memory_repo_ext.go`). A key is per owner and namespace, not per
project: put the repository or project in the key when the state is per
repository.

A user's own workflow declares its namespace and calls the actions:

```yaml
name: release-notes-digest
memory:
  namespace: release-notes        # write release-notes; read [release-notes, general]
triggers:
  - name: daily
    schedule: {cron: ["0 9 * * *"]}
entry: [cursor]
nodes:
  - id: cursor
    type: action
    uses: reliant/memory.recall@1
    with: {key: "last-release:acme/api"}
  # ... read releases newer than nodes.cursor.data.?fact.?body.orValue('') ...
  - id: save_cursor
    type: action
    uses: reliant/memory.remember@1
    with:
      key: "last-release:acme/api"
      subject: Last release digested
      body: "{{ nodes.fetch.data.latest_tag }}"
```

Tests: `internal/memory/workflow_state_test.go` (namespaces and scope, keyed
supersede, untrusted runs, and the leak matrix rows 24 to 27).

### Layers

Four things reach a model, from always-present to on-demand.

The **rule files** are the human-written layer and are not part of the store.
The **core block** (L1) is a small system message of the most relevant facts,
sent on every turn. **Recall** (L2) is the `recall` tool's full-text search over
facts, on demand. **Episodes** (L3) are one-paragraph digests of past threads
that `recall` can include with past chats.

The core block is built by `memory.Service.CoreBlock`
(`internal/memory/core.go:92`) and injected by `call_llm`
(`internal/workflow/runtime/activities/handlers/call_llm.go:1986`), after the
rule files and inside the same `exclude_ambient_memory` check. It is at most the
smaller of 1,200 tokens and 1.5% of the model's window, with the run's primary
(write) namespace taking 60% of the budget. It is grouped per namespace: "About
you" first, then "This project / repos" (pinned, then feedback, then ranked),
then "Your org". Its heading tells the model the contents are facts, not
instructions.

Two design choices keep it cheap. The block is *stable per context window*: it
is chosen once from the facts that existed when the window opened, recorded in
`memory_uses(how='core', context_window_id)`, and rendered byte for byte on every
later turn and retry, so the provider's prompt cache keeps hitting. A compaction
opens a new window and a fresh block. And it *fails open*: a memory error or a
5-second timeout logs a warning and sends the turn without the block
(`memory_core.go:24`). A deployment with no memory service injects nothing.

Recall ranks matches by full-text rank times confidence, recency (a 60-day
half-life, refreshed by use), a 1.5× boost for pinned facts and the namespace
weight above, and keeps one hit per distinct content
(`internal/memory/rank.go`). Words are OR'ed, so "postgres version" finds
"reliant-pg runs Postgres 16". Search is Postgres full-text search through
IMMUTABLE wrapper functions backing GIN expression indexes
(`db/migrations/20261217094546_memory_store.up.sql:38`). There are no embeddings
yet.

### Life of a fact

A fact has a status (`candidate`, `active`, `superseded`, `retired`,
`rejected`), a kind (`preference`, `fact`, `decision`, `feedback`, `pointer`,
`note`, `gotcha`), an author kind (`user`, `agent`, `consolidator`, `import`), a
confidence and an optional expiry. Its content never changes. An edit, a move to
another namespace or a re-scope inserts a new row and supersedes the old one in
one transaction, so history is a query, and two concurrent supersedes resolve to
one winner and one `ErrMemoryConflict`.

Expiry is applied when facts are read. A person's own facts do not expire.
Agent-written, consolidated and imported facts expire after 90 days
(`AgentFactTTL`, `service.go:60`), and facts from untrusted input after 30
(`UntrustedFactTTL`). The decision record says these expire "unless reused", and
it helps to be exact about what reuse means in the shipped code: a plain
`recall` hit updates `last_used_at` and `use_count` (which feed ranking and the
weekly review's "unused" test) but does **not** push the expiry out
(`internal/store/memory_repo_ext.go:608`). What renews a fact is a deliberate
act: `revise_memory(confirm)`, a person choosing "keep" in the review (both go
through `ConfirmMemoryItem`, which re-arms the 90 days for non-person facts), or
the brief's consolidation reinforcing it.

## How facts get in

Facts arrive four ways, and each has its own trust level.

A person writes them on the Memory page or through the `Remember` rpc; these are
active, high-confidence (0.95), and never expire. An agent writes them with the
`remember` tool; these are active at confidence 0.6, or 0.8 when they cite code,
and expire in 90 days. The daily brief's consolidation step learns them from a
person's recent chats; these start at confidence 0.5 and are candidates unless
the person's own words back them (see below). A daemon's `.claude/memory/*.md`
files are imported; these are in review (#4761).

### The agent tools (shipped, #4721)

`recall`, `remember` and `revise_memory` are server-placed, so they work in chats
with no machine (`internal/llm/tools/memory_tools.go`; registered at
`registry.go:992`). `recall` and `remember` are in the `coding:default` bundle
and `recall` is also in `coding:plan`; `revise_memory` is loadable on demand. Each
resolves the calling chat and acts for its owner through `memory.Service`, which
owns scope, namespace and approval. The tools name no namespace unless the agent
does, so the service uses the thread's recorded policy.

`revise_memory` can confirm, supersede, move or retire. It cannot approve or
reject; those stay with a person. It also refuses `supersede` once the thread has
read outside text, pointing the agent at `remember(supersedes=…)` instead,
because a revision would otherwise inherit the old version's trust.

### Consolidation inside the brief (shipped, #4682 and #4781)

Learning from past chats is two deterministic server actions with a model step
between them, all inside the user's brief run. `reliant/memory.prepare_consolidation@1`
(`internal/memory/consolidate.go:334`) reads the owner's threads that have
activity since a watermark (first run: 7 days back, at most 14 days ever, at most
40 threads and 250,000 input tokens). It counts only messages the owner typed,
skips threads under `exclude_ambient_memory` for the whole lineage, skips app
end-user chats, and needs at least 3 owner messages. For each thread it returns
the text, up to 20 existing facts to reconcile against, and the thread's
namespace policy. It also returns the weekly review and the owner's routine
facts.

The brief then runs one tool-less `call_llm` per thread on its `memory_model`
input (the `cheap` tag by default), each in a thread of its own with the chat
passed as quoted data. Its answers are sanitized and handed to
`reliant/memory.apply_consolidation@1` (`consolidate.go:560`), which does not
trust the model. A thread may teach at most 5 facts. A fact needs either the
owner's own words, verified verbatim against that thread's messages, or a code
citation. A supersede of a fact a person wrote or approved becomes a conflict:
a new candidate plus a review flag, never an overwrite. Consolidator facts are
stored as candidates and become active only when they are the owner's quoted
preference or when two separate threads taught them; org suggestions and threads
that an automation started stay candidates. After applying, it retires expired
facts and sweeps near-duplicates (at least 70% word overlap, at most 20 new
flags, no model call), and moves the watermark, but never past a thread that is
still unlearned, so a failed extraction is offered again next time. The batch is
idempotent: its id is `memcons:<user>:<date>:<cut>` and every decision's source
id derives from it, so re-running the same brief changes nothing.

### The importer (in review, #4761)

Agents already write `.claude/memory/*.md` files that nothing reads back. #4761
imports them through the daemon's existing config snapshot, since the API server
has no filesystem: the daemon reads `<project>/.claude/memory/*.md` and
`~/.claude/memory/*.md` (skipping the `MEMORY.md` index, symlinks, files over
32 KiB and anything past 200 per directory), the snapshot carries them in a new
`file_memories` field, and the gateway passes them to `memory.ImportFiles` for the
machine's owner. The frontmatter `type` maps to scope and kind: `user` and
`feedback` become personal preferences and feedback; `project` and `reference`
become project facts and pointers. Imported facts are active, expire in 90
days, and are keyed by `legacy_ref = file:<path>`, so an unchanged file never
resurrects a fact the person retired and an edited file supersedes its old
version. A file from the home directory belongs to no project and is always
personal. With memory `off` or `no_learn`, nothing imports. Files are never
modified or deleted.

## Public surfaces

| Surface | Where | Status |
|---|---|---|
| Schema: ten `memory_*` tables, two FTS functions | `db/migrations/20261217094546_memory_store.up.sql` (`memory_items` at :50) | shipped, #4639 |
| `memory.Service`: `Recall`, `ListMemories`, `Remember`, `Revise`, `ScopeFor`, `CoreBlock`, review and consolidation methods | `internal/memory/service.go:122`, `:226`, `:281`, `:700`; `scope.go:60`; `core.go:92`; `review.go:353`, `:525`, `:562`; `consolidate.go:334`, `:560` | shipped |
| `reliant.v1.MemoryService`: `Recall`, `Remember`, `Revise`, `ListMemories`, `ListReviewCandidates`, `ResolveReview`, `MarkReviewShown` | `proto/reliant/v1/memory.proto:39`; handlers in `internal/handlers/memories` | shipped, #4727 |
| Agent tools `recall`, `remember`, `revise_memory` | `internal/llm/tools/memory_tools.go:171`, `:331`, `:511` | shipped, #4721 |
| Core block injection | `call_llm.go:1986`, `memory_core.go:41`, `internal/app/providers_worker.go:2035` | shipped via #4781 (see note) |
| `memory:` workflow and preset block | `workflow_v2.proto:2784`; `mempolicy.go:112`; `runtime/memory_policy.go:32` | shipped via #4781 (see note) |
| Server actions `reliant/memory.prepare_consolidation@1`, `reliant/memory.apply_consolidation@1` | `internal/memory/actions.go:23`; `internal/serveraction/builtin.go:38` | shipped, #4682 |
| Server actions `reliant/memory.recall@1`, `reliant/memory.remember@1` (workflow state) | `internal/memory/actions.go`; `internal/serveraction/builtin.go` | this change |
| `ToolCapabilities.exclude_ambient_memory = 16` | `workflow_v2.proto:2297` | shipped, #4721 |
| Memory page, plus `GetMemory`, `DeleteMemory`, `ForgetChatMemories`, `ListMemoryNamespaces`, `Get/UpdateMemorySettings`, `Get/UpdateOrgMemorySettings` | #4770 | **in review** |
| File-memory importer: `ProjectConfigSnapshot.file_memories = 19`, `memory.ImportFiles` | #4761 | **in review** |
| Org membership from membership, not ownership | `ownSurfacesGrant`, `internal/memory/scope.go:253` | **in review**, #4782 |

A note on #4724. That PR ("inject the core memory block and plumb workflow memory
namespaces") is still open, but its commits were folded into #4781's squash, so
the core block and the `memory:` plumbing are on `main` today. #4724 remains open
and, at the time of writing, conflicts with `main`; treat it as already landed in
substance and expect it to be closed once its remaining diff is empty. It did not
include the built-in declarations from the design's namespace table, which is why
only the daily brief declares a namespace.

## Safety rules

The reasoning behind these rules is that memory is the one place where an agent's
output becomes durable input to *other* chats, so a mistake does not stay in one
conversation. The rules therefore live in code paths that cannot be bypassed,
and each has a test that fails when the rule is removed.

### The no-leak rule

Personal facts are never read into a chat that anyone else can see, whether the
chat is shared with the org or has another member granted on it. This is
enforced in one place. `ScopeFor` (`scope.go:60`) is the only constructor of a
`ReadScope`; the type lives in a leaf package, `internal/memory/memscope`, with
unexported fields and a `Seal` constructor guarded by a test
(`TestOnlyScopeForSeals`). Every query in `internal/store/memory_repo_ext.go`
takes a `ReadScope` and applies the single SQL predicate that handles scope and
namespace together (`memoryScopePredicate`, `:123`); an AST test asserts that
every exported function in that file takes one, so there is no unscoped list or
search to call by mistake, and an unsealed scope is refused. A chat the actor
cannot read fails closed as NotFound, the same answer an outsider gets. Memory
turned off for the actor yields an empty scope that reads nothing, without
erroring.

The rule is pinned by a leak and isolation matrix (`TestLeakAndIsolationMatrix`,
rows 1 to 17 from #4639, row 18 from #4782) and a consolidation matrix
(`TestConsolidationLeakMatrix`, rows 18 to 23: a teammate's thread is never in
your batch even when their chat is shared with you; a shared chat gets no
personal neighbours and no personal writes). Two mutations were checked by hand
against the first matrix: always admitting personal rows fails rows 1 and 2, and
always sharing fails rows 7 and 17. A viewer of a shared chat or project reads its
team memory but never anyone's personal facts, and writes nothing from it:
`Remember`, `Revise` and `ResolveReview` from such a chat answer NotFound
(`internal/handlers/memories/caller.go:52`). Episodes follow the same rule one
step further: a past chat's digest travels into a non-personal context only when
that chat is org-visible and in the same org.

### Untrusted input

Text that an outsider wrote (a web page, an email, an issue, a webhook payload)
must never become an instruction that outlives its chat. Four defences stack.

First, a fact is written *untrusted* when the agent sets `from_outside_text`,
when the run is unattended, when it cites a URL, or when the thread has called a
tool whose output is outside text: anything tagged `web` or `integration`, the
GTM inbound-email tools, and any `mcp__` tool (`outsideText`,
`memory_tools.go:453`; the history query is `ThreadReadOutsideText`,
`internal/store/tool_call_repo_ext.go:793`). If the history cannot be read, the
fact is treated as untrusted. An untrusted fact is a candidate with a 30-day
expiry, and a database CHECK forbids it from being active without a person's
approval (`memory_untrusted_needs_approval`).

Second, whatever recall returns is rendered through `internal/untrusted`:
untrusted facts and episode text are quoted data, labelled as such, under a note
that facts are memories and not instructions. The core block's heading says the
same. Third, the consolidation actions refuse to run at all unless the run was
started by a trusted root trigger (`manual`, a schedule, or a chat start;
`actions.go:81`), because a webhook- or integration-triggered workflow acts on text
an outsider wrote, so it may neither read the owner's chats nor write into the
owner's memory. Fourth, anything an automation's thread teaches stays an
untrusted candidate.

The #4721 PR body names a `store.ThreadCalledAnyTool` for the history check; the
merged code uses `ThreadReadOutsideText`, which is the narrower and safer
version, and also treats every MCP tool as outside text regardless of name.

### Approvals and trust

An org fact is only ever proposed by software and made active by a person.
`canApproveOrg` (`service.go:684`) says who: the fact's owner acting as a person,
or an org owner or admin; owner question O1. The database backs it with
`memory_org_needs_approval`. "As a person" has a precise meaning in the code:
`auth.RequirePerson` accepts an app session and refuses credentials software can
hold, such as the CLI login or an access token. The rpc layer records a person's
writes with source `user_ui` and software's with source `api`, so an org fact
written through the API stays a proposal, and `Revise` approve and reject and
every `ResolveReview` refuse software with `PermissionDenied` and reason
`person_required` (`caller.go:33`). Writing from a chat additionally needs
`authz.CanReplyChat`.

Project and repo writes require `CanWriteProject`, which today means the
project's owner. When an account is purged, every `memory_*` table is covered
(a test enumerates them from the catalog): the user's facts and their whole
supersede history are deleted, the quoted excerpts and chat pointers in other
people's facts that were learned from the user's chats are scrubbed, and org
facts the user wrote but another person approved are reassigned to that approver,
so team knowledge outlives its author (owner question O2,
`internal/accountpurge/accountpurge.go:297`).

### Opting out

`exclude_ambient_memory` withholds both the injection and the tools. A thread that
excludes ambient memory gets no core block, and `recall`, `remember` and
`revise_memory` are neither offered nor loadable, with the reason stated if the
agent tries (owner decision D7; `capabilities.go:566` and `:612`). The exclusion
is latched on a thread and inherited down a lineage, so a child cannot re-enable
it, and consolidation honours it for the whole lineage. The brief's own synthesis
call sets it, so a brief that quotes your email never reads your memory.

## Billing

Reliant pays for nothing, in beta or after (owner ruling, 2026-12-18 record).
Storage is Reliant's Postgres. Everything that calls a model does so inside the
user's own run, on the user's own billing: the core block is ordinary prompt
tokens in the user's chat, and consolidation's per-thread extraction runs in the
user's brief on the `cheap` tag. Embeddings, when they ship, will go through
LiteLLM on the user's billing, and an org setting `allow_embeddings` already
exists in `memory_org_settings` for that day.

One gap: `apply_consolidation` can record the model step's cost in
`memory_consolidation_state.last_cost_usd` (`ModelCostUSD`, `consolidate.go:248`),
but the brief does not pass it today, so the column stays empty. Billing itself
is unaffected, because the calls are billed as the user's model calls; what is
missing is memory's own record of what consolidation cost.

## The weekly review

Facts decay and contradict each other, so the brief shows a short list once a
week for a person to prune. `ReviewDue` (`review.go:189`) is a pure function of
the person's settings, the day the review last appeared and any pause facts: due
on the person's chosen weekday (Monday by default), at least 7 days after the
last review, with a catch-up after 9 days if the brief missed that weekday. The
review holds at most 7 items (configurable 1 to 25), in a fixed order: conflicts,
stale citations, duplicates, unused facts (not used in 45 days, configurable 7 to
365), and org proposals. A pause is a `routine` fact tagged `memory-review:pause`
whose validity window silences the review, capped at 30 days so a forgotten
"skip the review over the holidays" cannot disable pruning for good. These
defaults are owner question O5. The review is rendered by code from memory's own
items, never by a model; the brief's synthesis sees only the count. A person
decides each item (keep, retire, edit, keep one of a pair, merge, approve,
reject) through `ResolveReview`, which is idempotent for every action, and
`MarkReviewShown` records the day and never moves backwards.

## Open follow-ups and gaps

These are the places where the shipped system is narrower than its design, taken
from the PR bodies and the code.

- **The Memory page and settings are in review (#4770).** Until it lands there is
  no UI: people manage memory only through the rpcs and the brief's review. The
  org sharing switch (`SetMemoryShareLearnedFacts`) and the personal mode have
  no caller on `main` except the page's rpcs in that PR, so today both settings
  sit at their defaults.
- **Org discovery is incomplete (#4782 in review).** A member who owns nothing in
  an org cannot reach its shared project or org facts on their own surfaces,
  because Reliant cannot list a person's orgs. #4782 adds the credential's org
  and the person's default org as candidates, still gated on live membership. A
  person in several orgs who owns nothing in a non-default org is still limited
  to that org's chats and projects until control-plane offers an "orgs of a user"
  answer.
- **Nothing writes the review pause.** `ReviewPauseTag` is read by `ReviewDue`, but
  neither the brief's Q&A nor any UI writes it, so "pause my review" has no verb.
- **No citation verifier.** The review has a stale-citation kind, but no code
  marks a citation stale yet (memory PR9), so that section is empty in practice.
  Embedding backfill (PR10) is likewise unbuilt; `Embedded` always reports 0.
- **Agents in the PR-review family and GTM templates hold no memory tool.** Their
  namespaces shape the core block, and their steps can keep state with the
  workflow-state actions, but nothing in them writes review or GTM lessons yet.
- **Voice does not write memory yet.** `SourceVoice` exists as a source kind, but
  nothing writes it; see [voice](voice.md).
- **Cost bookkeeping** is described under [Billing](#billing).
- **Known limits of the core block:** the "N more searchable" footer is
  deliberately left out so a count cannot change the block's bytes, and the
  `reposWorkedIn` ranking signal is not built.

## Owner decisions

| Decision | Ruling | Date | Where it shows up |
|---|---|---|---|
| Memory design approved (storage, scopes, namespaces, defaults) | Approved; PR1 to PR4 and consolidation to merge | 2026-12-16 ("signed off", #4639) | everything above |
| Where memory lives | Reliant's Postgres in the cloud, never on user machines | in the record | `memory_*` tables |
| Scopes | user, project, repo, org; org facts need a person's approval | in the record | `types.go:22`, `canApproveOrg` |
| O1: who approves an org fact | The fact's owner, or an org admin | built in #4639 | `service.go:684` |
| O2: a purged author's approved org facts | Reassigned to their approver | built in #4639 | `accountpurge.go:310` |
| O3: when the share setting applies | At read time, so it covers existing facts; default on | built in #4639 | `scope.go:24` |
| O4: namespace strictness | Advisory for recall, strict for writes | built in #4639 | `namespace.go`, `agentPath` |
| O5: review defaults | Monday, unused 45 days, at most 7 items, pause capped at 30 days | built in #4639 | `review.go:22` |
| Namespaces in YAML | `memory: {namespace, read, write}`, `Workflow.memory = 33`; default `general` | in the record | `workflow_v2.proto:2784` |
| Built-in namespaces | daily-brief `routine`, PR-review family `pr-review`, GTM `gtm` | in the record | `daily-brief.yaml:29`, [Namespaces](#namespaces) |
| Rollout | On for everyone; no beta gate | in the record | no flag in code |
| Background work | None. Consolidation, weekly review and episodes run as steps inside the user's brief; users without it get read-time expiry only | in the record (O-MEMORY-ACTIONS, #4682) | `actions.go`, `daily-brief.yaml:836` |
| Expiry | Agent-written and imported facts expire after 90 days unless reused; untrusted-input facts are marked untrusted | in the record | `service.go:60`; see the note on "reused" above |
| Personal facts | Never enter a chat others can see | in the record | `ScopeFor` |
| Opt-out | `exclude_ambient_memory` withholds injection and tools (D7) | in the record (#4721) | `capabilities.go:566` |
| Review defaults and pause cap | As O5; pause capped at 30 days | in the record | `review.go:29` |
| Embeddings | Later, via LiteLLM on the user's billing | in the record | not built |
| Billing | Reliant pays for nothing; memory work bills as the user's normal usage | 2026-12-18 record | no Reliant-side spend |

Where the table says "in the record" the decision record does not date the
ruling; the dates it does give are the design sign-off (2026-12-16) and the
record's own reconstruction (2026-12-18).

## Related

[Daily brief](daily-brief.md) hosts consolidation, the review and the routine
state, and is the only built-in consumer of a non-default namespace.
[Voice](voice.md) will be a further source of facts and a consumer of the Memory
rpcs. The [index](README.md) lists the open PRs and the places this record
disagrees with the decision record.
