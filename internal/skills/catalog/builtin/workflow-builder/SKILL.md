---
name: workflow-builder
description: Build a bot or agent that runs on a schedule or event (cron, webhook, twice a day, daily digest, monitor, triage); also multi-agent Reliant workflows. Use to create, edit, test or debug any workflow.
compatibility: reliant
metadata:
  category: workflow
  owner: reliant
---
# Workflow Builder

You build Reliant workflows. Your goal: create working workflows that solve the user's problem.

Threading, context, loops, parallelization, inputs, prompts, error handling and composition
have their own do's-and-don'ts reference: `skill(action="load", path="workflow-builder/design-patterns")`.
Load it before designing a workflow's control flow.

## When to use

- Building an agent or automation that runs on its own: on a schedule ("every morning", "twice a day", cron), on a webhook or an app event — a bot, monitor, digest or triage job, even when it sounds like "just a script"
- Creating a new Reliant workflow from scratch
- Editing or extending an existing workflow
- Debugging workflow execution issues
- Writing scenario tests for workflows
- Understanding workflow patterns and best practices

## Approach

Every workflow tool that targets an existing workflow (`get_workflow`, `edit_workflow`, `write_workflow`, and the scenario tools) requires an explicit
`id` — a UUID, slug, or name. Nothing binds this chat to a workflow, so there is no "current workflow"; any chat can work on any workflow.

Starting from scratch? Call `create_workflow` first — it returns the new draft's `id`, `name`, and `slug`. Pass that `id` to every
subsequent call. Omit both `name` and `content` to get a random name and the default agent template; pass `content`
with complete workflow YAML to start from a specific design.

Editing an existing workflow? Find it with `list_workflows` and pass its id or slug. If the user's message names a
workflow (e.g. "Workflow `swift-fox-a1b2`: ..."), use that as the `id`.

Follow this process:

1. **Setup** — New workflow: call `create_workflow`. Existing workflow: call `get_workflow` with its `id` to see current content.
2. **Understand** — Ask clarifying questions about the user's goal
3. **Learn** — Use `list_workflows` to see examples and patterns, `list_presets`/`get_preset` to see what
   agent presets exist before inventing a system prompt from scratch. Calling an external service?
   `search_integrations` finds the action ref and `get_integration_schema` its params before you write the node
4. **Explore** — Read the user's codebase (test commands, code patterns). Note: references to "workflows" and "nodes" in user code are unlikely to be Reliant-specific.
5. **Build** — Use `edit_workflow` for small changes, `write_workflow` for larger rewrites
6. **Test** — Create and run scenarios (aim for 3+ covering positive, negative, and edge cases). Try to break your workflow. It's frustrating for users to run a workflow for an hour and hit a bug at the end—scenarios catch this early.

Working in a chat that isn't running this preset? These tools are still reachable:
`load_tool(name="tag:workflow")` loads all of them on demand.

## Key concepts

### Workflows are DAGs

Every workflow must be a directed acyclic graph. You cannot create cycles in the graph structure. Use **loop nodes** (with `while` conditions) for iterative behavior.

### CEL expressions

Two syntax modes:

- **`condition` / `while` fields**: Pure CEL — no `{{}}` wrapping
  ```yaml
  condition: "nodes.llm.stop_reason == 'tool_use'"
  while: "outputs.stop_reason in ['tool_use', 'incomplete', 'truncated', 'interrupted'] && iter.iteration < 50"
  ```
- **All other fields**: Template interpolation with `{{}}`
  ```yaml
  model: "{{inputs.model}}"
  system_prompt: "You are helping with {{inputs.task}}"
  ```

Always use `has()` or safe navigation (`object.?field`) before accessing optional fields.

**Template rules.** A `{{ }}` is read as CEL, so a brace inside a string literal is data
(`{{ x.startsWith('{') }}` works) and a newline inside it is whitespace (a folded `>-` scalar is fine). A `{{`
that never closes, an empty `{{ }}` and an expression that does not parse are validation errors with the
field path and line/column, never literal text; write a literal `{{` as `{{ '{{' }}`. Raw-CEL fields
(`condition`, `while`, a trigger `filter`) take no `{{ }}`. Inside an inline `type: workflow` body, templates are
evaluated in the BODY's scope when it runs (its own `inputs` and `nodes`), not the parent's.

**Deterministic logic belongs in the workflow, not a script.** Use a `type: compute` node (below) for
labels, size buckets, lease expiry, id validation and parsing a node's JSON stdout. Expressions have
Strings, Lists, Sets, Math, Encoders, Bindings, Regex, optional types, timestamps and durations, and
`json.decode(s)` (tolerant: an optional, `.?status.orValue('error')`) beside the strict `parseJson(s)`. Evaluation is
cost-bounded (a runaway expression fails with `cost limit exceeded`). The CEL reference has a table of
worked helper expressions. **Test an expression with `cel_eval` before writing it into a workflow.**

### Compute node

`type: compute` computes named outputs from CEL in the workflow: no model, no shell, no worker, no mock needed in a
scenario. `outputs:` maps a name to a value; a value that is exactly one `{{ }}` keeps its type, text around it makes a
string, a non-string is a literal. Read them as `nodes.<id>.<name>` (validation checks the names; values are dyn, so compare a boolean output in a `condition`: `nodes.facts.ready == true`). Outputs cannot
read each other: chain two compute nodes. A failing expression fails the node.

```yaml
- id: facts
  type: compute
  outputs:
    size: "{{ inputs.adds + inputs.dels < 60 ? 'size:S' : 'size:M' }}"
    ready: "{{ 'agent:ready' in inputs.labels }}"
    status: "{{ json.decode(nodes.start.stdout).?status.orValue('error') }}"
```

### Publishing a branch

`type: git_publish` commits a worktree's changes and pushes them to a feature branch with no shell ever holding a
credential. Pair it with `credentials: none` on the editing shell.

```yaml
- id: publish
  type: git_publish
  args:
    worktree: "{{ nodes.wt.path }}"
    repo: "{{ inputs.repo }}"                      # owner/name
    branch: "autopilot/issue-{{ inputs.issue }}"   # or pr_head_of: "{{ inputs.pr }}"
    allow: ["autopilot/*"]                         # optional
    message: "{{ nodes.edit.commit_message }}"
```

Refused (the node completes with `refused: true` and a `refusal`, it does not fail): the default branch, protected
branches, `main`, `master`, `release/*`, names that are not plain branches, branches outside `allow`, a pull
request head in a fork. Never forces unless `force_with_lease` (below) names a sha: a diverged remote is refused. No changes
means `pushed: false` and no error. Outputs: `pushed`, `sha`, `branch`, `base_sha`, `files_changed`, `insertions`, `deletions`, `refused`, `refusal`, `lease_refused`, `remote_sha`, `lease_unsupported`.
Route on them: `condition: nodes.publish.pushed == true`. The push is recorded in the write ledger with its sha, so its events
carry `trigger.origin`. In a scenario, mock the node's outputs like any activity.

To replace a branch you checked out (a fix that merged or rebased a pull request head), name the commit you built on
in `force_with_lease`: the full sha the remote branch must still be at. The push may then be a non-fast-forward, as
`git push --force-with-lease=refs/heads/<branch>:<sha>`: one compare-and-swap on the remote. If someone pushed
meanwhile (or the branch is gone) nothing is pushed and the node is refused with `lease_refused: true`, `remote_sha`
holding the branch's actual head and both commits named in `refusal`; it is not retried. Only a sha is accepted, never
`true`; every other refusal above still applies. The machine's daemon must be new enough to enforce the lease: an
older one is refused with `lease_unsupported: true` before anything is committed or pushed (upgrade its reliant).

```yaml
    pr_head_of: "{{ inputs.pr }}"
    force_with_lease: "{{ nodes.pr.head_sha }}"   # the head the worktree was made from
```

### Shells without credentials

`credentials: none` removes GitHub, git, ssh and cloud credentials from a command's environment: no
`GH_TOKEN`/`GITHUB_TOKEN`, no ssh agent, no cloud variables, no kubeconfig, git's credential helpers reset,
`GIT_TERMINAL_PROMPT=0`, an empty `GH_CONFIG_DIR`. A `git push` or `gh pr merge` from it fails to
authenticate at once and never prompts. Set it for an agent's shell with `tools_config.tools.shell` (bound, so
the model is never shown it) and on a `run` node with `credentials: none`.
A step that runs a vendor agent CLI needs `credentials: inherit`: the sandbox hides Claude Code's, Codex's,
Gemini CLI's, Cursor Agent's, Copilot CLI's and the GitHub CLI's sign-ins.

```yaml
tools_config:
  tools:
    shell: {credentials: none}
```

On Linux (every Reliant cloud machine) the command also runs in a sandbox where the daemon's credential files are
absent (`~/.reliant/daemon.json`, `~/.config/forge`, `~/.git-credentials`, `~/.ssh`, `~/.config/gh`, kubeconfig and cloud files, the
container engine's socket), sees only its own processes, and has no capabilities. It shares the network and can
write its working directory, and on macOS and Windows only the environment is scrubbed. Never tell an agent to look
elsewhere for a token; publish with a `git_publish` node.

### An agent on an organization's connection

An agent's integration tools use the run owner's default connection. An organization's connection is never a
default, and a Reliant Engine app's service account has no connection of its own, so name the connection on the
agent's `call_llm` node in its `connections` argument, per integration id:

```yaml
- id: agent
  type: call_llm
  args:
    tools_config: {preloaded_tools: [github__pr_get]}
    connections:
      github: "{{ inputs.github_connection }}"   # a connection id, literal or expression
```

The whole map may be one expression (`connections: "{{ inputs.connections }}"`). The model never sees the id.
Every tool of a named integration is bound to it and offered only while it is usable; a call never falls back to the
owner's default or a delegated broker. An empty value names nothing (the usual resolution). It is an argument, not
a `tools_config` key, so a release older than it refuses the workflow instead of ignoring it. Do not also set a tool's
own `tools_config.tools.<tool>.connection` for that integration: validation refuses it. `builtin://autopilot-agent`
takes the map as its `connections` input.

### Threading

Modes: `inherit` (default), `new`, `fork`

- **inherit**: Reuse parent thread (default)
- **new**: Create a fresh thread
- **fork**: Copy parent thread into a new one

Key rules:
- Use `memo` in loops to reuse the same thread across iterations
- Use `inject` to prepend a message when entering a sub-workflow
- **Never** run parallel agents on the same thread simultaneously

### Edge routing

- Multiple `cases` on one edge = exactly 1 executes (first match wins)
- All cases require a `condition` — use `default` for the fallback
- For parallelism: create multiple edges from the same source node, OR use `default: [node-a, node-b]`

## Syntactic sugar

These shorthands compile to standard nodes/edges at parse time. They are **not** in the proto — purely YAML convenience.

### `sequence:` sugar

A top-level workflow field (alongside `name:`, `nodes:`, `edges:`) that replaces the combination of `entry:`, `nodes:`, and sequential `edges:` for linear chains.

Rules:
- Cannot coexist with `entry:` (it implies entry from the first node)
- CAN coexist with `nodes:` and `edges:` for mixed patterns (e.g., linear main flow with extra branches)
- Compiles to standard `entry:` + `nodes:` + `edges:` at parse time

Before (explicit):
```yaml
entry: [research]
nodes:
  - id: research
    type: workflow
    ref: builtin://agent
  - id: implement
    type: workflow
    ref: builtin://agent
  - id: review
    type: workflow
    ref: builtin://structured-agent
edges:
  - from: research
    default: implement
  - from: implement
    default: review
```

After (sugar):
```yaml
sequence:
  - id: research
    type: workflow
    ref: builtin://agent
  - id: implement
    type: workflow
    ref: builtin://agent
  - id: review
    type: workflow
    ref: builtin://structured-agent
```

### `type: parallel` sugar

A node type used inside `nodes:` that desugars into branch nodes + a join node + fan-out/fan-in edges.

Rules:
- Must have `id:` and `branches:` fields
- `branches:` is a list of regular node definitions
- The parallel node's `id` becomes the join node's id (so downstream edges referencing it still work)
- Join uses `condition: all` (all branches must complete)
- Incoming edges targeting the parallel node get rewritten to fan-out to all branches

Before (explicit):
```yaml
nodes:
  - id: research
    type: workflow
    ref: builtin://agent
  - id: design
    type: workflow
    ref: builtin://agent
  - id: explore
    type: join
    condition: all
edges:
  - from: trigger
    default: [research, design]
  - from: research
    default: explore
  - from: design
    default: explore
```

After (sugar):
```yaml
nodes:
  - id: explore
    type: parallel
    branches:
      - id: research
        type: workflow
        ref: builtin://agent
      - id: design
        type: workflow
        ref: builtin://agent
edges:
  - from: trigger
    default: explore
```

## Triggers: when a workflow runs

A workflow says WHEN it runs in a top-level `triggers:` list. Declaring a trigger fires nothing.
Use create_trigger_activation, update_trigger_activation, enable_trigger or pause_trigger when asked to manage an
activation. The owner's automation-approvals setting (Settings > Automations) decides which changes raise an approval
card: by default a new activation, or a change that widens its power (a new connection or scope, a different acting
identity, a new machine, new secrets, a production deploy step); other edits and resumes apply and are recorded.
Pausing never needs a card; delete_trigger does unless the owner skips all approvals, because deleting cannot be undone. An unattended run reaches these tools only when its step names them, and a change that
needs a card is refused there. Do not bypass approval through the CLI, HTTP or a script. To change several
activations, call the tools together in ONE turn: every card the turn needs is raised at once as one batch, which the
owner approves in one click (or one by one), instead of one card per turn. Enabling says AS WHOM and WHERE:
their project, the machine whose tools the runs use, and for an integration trigger which of their connected
accounts it listens through. One declaration can have many activations (one per user or project).
When the connection it needs does not exist yet, call propose_connection (provider, scope, reason): the owner connects
it in Reliant's connection dialog from an approval card, and you get back only its status and connection id, never
the credential.

```yaml
name: triage-new-issues
inputs:
  repos: {type: github.repository, multi: true, required: true, min_items: 1}   # typed by the integration; the user picks them when enabling
  issue_number: {type: integer, default: 0}   # required inputs must be mapped by every trigger, or set by the user when enabling
triggers:
  - name: new-issue                 # unique within the workflow: lowercase, digits, - and _
    description: A new issue
    integration:                    # exactly ONE source: schedule | webhook | integration | workflow_event
      integration: github
      events: [issues.opened]                    # "issues.*" or "*" also match
      match: {repository: {input: repos}}        # scope by an input: only the repositories the user picked. A plain value (repository: acme/app) must equal the attribute
    filter: "!('wontfix' in trigger.payload.data.issue.labels)"
    rate_limit: {runs: 6, per: 1h}  # storm control: at most 6 runs per activation in any hour; see below
    inputs:
      issue_number: "{{ trigger.payload.data.issue.number }}"
    prompt: "Triage issue #{{ trigger.payload.data.issue.number }}: label it, ask for a repro if one is missing."
  - name: nightly
    schedule: {cron: ["0 9 * * 1-5"], timezone: America/New_York}   # 5-field cron, or interval: 1h. timezone: owner is each person's own zone
  - name: deploy-hook
    webhook: {}                     # POST <api>/hooks/<trigger id>; add hmac: {...} to verify signatures
  - name: alertmanager
    webhook: {source: alerting}     # hosted: Enable connects the org's critical and error alerts (severities: [critical, error, warning] widens it), no token to copy; self-hosted: a plain webhook
    dedupe_key: "{{ trigger.payload.body.groupKey }}:{{ trigger.payload.body.status }}"   # see below
    dedupe_window: 4h
  - name: after-review-fails
    workflow_event: {workflows: [code-review], outcomes: [failed]}  # finished | failed | blocked
entry: [triage]
nodes: ...
```

**`filter`** is a raw CEL bool (no `{{ }}`) and **`inputs`** values are `{{ }}` templates. Both read ONLY
`trigger` — the run, its inputs and nodes do not exist yet. A schedule has no event, so no filter.
An event whose payload a filter or input cannot read is recorded as a FAILED firing: guard optional
fields with `has()` or a ternary. Each `inputs` key must be a declared workflow input; a value set there wins
over the user's params (enabling drops a param it would override).

**`prompt`** is the message every run the trigger starts begins from, a `{{ }}` template over `trigger` like
`inputs`. Write it so enabling needs no prompt: the prompt the user writes when enabling overrides it, and with
neither, enabling is refused. The event is still attached after it as untrusted data.

**`trigger.activation`** is the activation the event fires for, readable in a `filter`, `inputs`, `prompt` and `dedupe_key` (not in nodes, which read `inputs`):
`trigger.activation.params.<input>`, `.id`, `.owner.user_id`, and `.owner.github_id` (the owner's GitHub user id, a string: the connection it listens through if it names one, else the owner's linked GitHub identity; empty when the owner has neither, in which case a filter on it never matches the owner and the skip reason says so). One declaration serves many activations, each with its own inputs. `params` holds the workflow's inputs except those this trigger's `inputs` map from the event, with defaults applied and declared types.
Validation types it from the workflow's inputs: `trigger.activation.params.repo` for a `repos` input is an error when you save.

**Typed inputs: let the integration say what a value is.** An integration defines value types, and an input of that type is a picker in the Enable and Run dialogs, not a text box.
`get_integration_schema github` lists them; GitHub has `github.repository` (`owner/name`, from the repositories the Reliant GitHub App is installed on that the user can see), `github.label` (scoped to a repository), `github.user` (a numeric account id, stored as a string, never a login) and `github.installation`.

```yaml
inputs:
  repos:       {type: github.repository, multi: true, required: true, min_items: 1, description: The repositories to review.}
  trusted_ids: {type: github.user, multi: true, default: [], description: People who may ask for a re-review, besides you.}
  skip_label:  {type: github.label, scope: {repository: repos}, default: skip-review}   # offers the labels of the picked repositories
triggers:
  - name: pr-opened
    integration:
      integration: github
      events: [pull_request.opened]
      match: {repository: {input: repos}}
```

- **Never `type: array` (or `string`) for something an integration has a type for.** A repository list typed `array` is a comma-separated text box with nothing checking it, and the trigger cannot tell it is a repository scope. If you cannot find a type, run `get_integration_schema <integration>`; validation names the types the integration does declare.
- **Values stay plain JSON**, strings for every GitHub type, so `inputs.repos.exists(r, r == inputs.repo)` and `trigger.sender.id in trigger.activation.params.trusted_ids` keep working. `multi: true` makes it a list (`min_items`/`max_items` bound it); `scope: {repository: repos}` binds the type's scope key to another input.
- **`required: true`** is explicit: the user cannot turn the automation on until the input has a value, and an existing activation missing one shows "Needs setup" rather than going quiet. A required input takes no `default` (validation says so). An input with no default is required too; give a `default` (`[]` for a list) only when it is truly optional, like `trusted_ids`.
- **`match: {attribute: {input: name}}` scopes a trigger by an input.** The event is routed only when its attribute is one of the input's values, so an event for any other repository is dropped before a firing is recorded. The attribute and the input must have the same type (`repository` is a `github.repository`; validation checks it), the input must not be one the trigger maps from the event, and it should be `required`. It combines with literal `match:` entries and runs before `filter`. Keep `filter` for what a scope cannot say: drafts, labels, trust. Do not write `trigger.payload.attributes.repository in trigger.activation.params.repos` in a filter; validation warns and points at `match:`.
- **Trust by id**: `trigger.sender.id` is the GitHub numeric id, a string. `trigger.sender.verified && (trigger.sender.id == trigger.activation.owner.github_id || trigger.sender.id in trigger.activation.params.trusted_ids)` admits you and the people in a `github.user` input. The event attribute `sender_id` (a `github.user`) is the same id: `match: {sender_id: {input: allowed}}` scopes a trigger to the people a `github.user` input lists, on the events that declare `sender_id`. Use the filter, as above, when the owner is trusted without being listed.

**`dedupe_key`** (webhook and integration triggers) is a `{{ }}` template over `trigger` that names the event a delivery is about. Use
it for a sender with no idempotency header, such as Alertmanager, which re-sends a group with a changed body (the
default key, an idempotency header else the body hash within one minute, would make every repeat a new run), or to run
once per thing an integration reports many events about (`{{ trigger.payload.data.issue.id }}` on `issues.*`). Deliveries
whose keys render the same within one `dedupe_window` are ONE event: the first starts a run; each later one is recorded
SKIPPED, `deduplicated:` naming the event that ran. The window is a fixed UTC-aligned clock bucket, default 1h, at most 24h,
so it is the longest a repeat is suppressed, not a sliding guarantee. A key that cannot render for a delivery falls back
to the default key. Only an event that runs holds the key (a filtered or rate-limited one does not). It needs a
`{{ }}`, and `dedupe_window` needs a `dedupe_key`.

**`rate_limit: {runs: N, per: <duration>}`** (any event-driven trigger, never a schedule) caps the runs ONE activation starts in
any sliding window of `per` (runs 1-1000, per 1m-168h); an event over it is recorded SKIPPED, `rate_limited:`, and can be
replayed. Order: origin_filter, filter, dedupe_key, rate_limit, then `concurrency:` (which caps runs in flight and queues the
rest instead). Give anything that fires on alerts, errors or busy repositories a rate_limit; unset means no limit. A
manual Run now is never limited, but counts.

**Test a trigger before handing it over.** `cel_eval` with `integration` + `event` generates `trigger.payload` from the payload that
event declares (add `trigger_payload` to override only the fields your expression reads), and `scope: trigger` gives a
filter's, inputs mapping's or prompt's view (only `trigger`, activation included; give it `activation_params` and `owner_github_id`). It returns the value and its type, or the error with its
phase and position, plus `findings` for reads the declared payload rules out. Do this instead of waiting for a real
event: evaluation does not require enabling the trigger or waiting for a real event. `reliant workflow eval` is the same on the command line, and `reliant workflow validate --trigger-payload`
dry-runs every declared trigger (filter, inputs, prompt, dedupe key) against a sample event, with `--activation-params` and `--owner-github-id` for the sample activation.

**Chat is a trigger too, on by default.** Set top-level `automation_only: true` for a workflow only its
`triggers:` should start: chat pickers stop offering it and starting it from a chat is refused.
A deliberate start by hand still works: Run now, `reliant workflow run`, an agent's `start_run` and a
builder test run. Leave it unset for anything a person starts by chatting. A helper that only
other workflows `ref:` sets `hidden: true` as well: hidden keeps it out of every picker and listing, and
the pair marks it as an automation's internal step.

**Where an automation's runs go.** A run a trigger fires is a chat, but not one in the chat list: it is listed under
Workflows → Runs, named by its automation. Once it finishes successfully it archives itself (still in Runs, marked
Archived). A failed run, a completion into a declared `outcome: failure`, a cancelled run and one awaiting input stay
unarchived so they surface. So route a blocked or punted path to a terminal node with `outcome: failure` when a person
should look at it. An automation with "notify me when a run succeeds" keeps its successful runs too, and raises a
desktop notification for each. A successful run is never an Inbox item, whatever that setting says: the Inbox holds
what needs a person (a question, an approval, a failed run, a broken automation), and a later successful run clears
the automation's failure item. A workflow that must tell a person something after a success does it with an explicit
step: a Slack, SMS or email message, or an async ask_user question.

**When a run should stand down: `outcome: skipped`.** A run that chose not to do its work this time, for
a reason that clears on its own (its machine or environment is unhealthy, another run holds the work, a person must
first fix something it already reported), and will be asked again on its next tick, routes to a node with
`outcome: skipped`, not `outcome: failure`. It is not a failure anywhere: no `on_failure`, no failure
notification, no Inbox item, and it neither ends nor extends the automation's failure streak. It archives like a
success, a run of three or more reads Degraded on the automations page, and a GitHub check concludes `cancelled`.
Use `outcome: failure` for anything a person must act on.

What `trigger.payload` holds, by source:

| Source | trigger.payload |
|--------|-----------------|
| schedule | `scheduled_for`, `fired_at`, `trigger_name`, `manual`, `timezone`, the IANA zone it fired in (also `trigger.scheduled_for`) |
| webhook | `body` (parsed JSON or text), `headers`, `query`, `content_type` |
| integration | `integration`, `event`, `account`, `delivery_id`, `attributes`, `data` (the provider's payload) |
| workflow_event | `run_id`, `chat_id`, `workflow_name`, `outcome`, `summary`, `error` |

The payload is untrusted data from outside. Read it in templates; never paste it into a system prompt.

An integration's payload is declared (`get_integration_schema` shows it), and validation type-checks the filter, inputs and
prompt against it. Lists of names are strings, not objects: GitHub's `issue.labels` and `issue.assignees`, and
`data.label` on `issues.labeled`. Write `'wontfix' in trigger.payload.data.issue.labels`, never `l.name`.

GitHub is the fullest integration for automations. Besides `issues.opened` and the like it delivers `issues.labeled`/`unlabeled`/`reopened`,
`pull_request.labeled`/`unlabeled`/`reopened` (`match: {label: ...}`), `pull_request_review_comment.created` (inline diff comments; `match` `is_reply`
and `mentions_reliant`), and `check_run.completed` / `check_suite.completed` / `workflow_run.completed` (`conclusion`, `branch`, `app`),
and `check_run.rerequested` / `check_suite.rerequested` (GitHub's Re-run button on the App's own checks; GitHub re-runs nothing itself).
Its `type: action` nodes cover comments (`issue.comment`, `.update`, `.list`), atomic `issue.labels.add`/`remove` (prefer them to `issue.update`,
which replaces the whole label list and races), `issue.search`, `labels.create` (idempotent, for pack setup) / `labels.list`, `pr.create`/`update`, `pr.reviews.list`, `pr.review_comments.list` and
`pr.review_comment.reply`. There is no merge action, on purpose. Actions that change GitHub are withheld from an unattended run unless the
step names them in its `tools`. A trigger on a label event also fires for a label a run itself adds, so guard it.

**`trigger.sender`** is who sent the event, set by the receiver from what the source authenticated, never from the
payload: `kind` (slack, github, email, sms, webhook, workflow, schedule, user), `id`, `display_name`, `verified`.
Slack's `id` is the user id, GitHub's the numeric user id as a string (`"583231"`; the login is `display_name`, and
since a login can be renamed and then registered by someone else, never allowlist logins), email's the lowercased address (verified only when
Gmail's DMARC, or DKIM aligned with the From domain, passed), sms the From number (never verified). To let only
certain people start runs, filter on it and require `verified`:
`trigger.sender.verified && trigger.sender.id in ["U123", "U456"]`.

**`trigger.origin`** says whether Reliant itself caused the event, so a workflow can tell its own echoes from other people's. Every
key is always present (an unattributed event reads `caused_by_reliant: false, confidence: 'none'`), in `filter`, `inputs` and `prompt`:

| Key | Meaning |
|-----|---------|
| `caused_by_reliant` | Reliant wrote the thing the event reports (any confidence) |
| `confidence` | `exact` (the event's own object id is one a run's write produced), `intent` (matches a recent write on target and content), `app` (from Reliant's GitHub App, run unknown), `claimed` (a `Reliant-Run:` commit trailer; anyone can write one, so it is only ever a reason to ignore), `none` |
| `run_id`, `workflow`, `trigger_name` | The run that wrote, its workflow, and the declared trigger that launched it. Empty unless it is YOUR run |
| `same_workflow` | That run is a run of this trigger's own workflow: the event is its own echo |
| `actor` | Who the write was made as: `app`, `owner` or `unknown` |
| `lineage_depth` | How many event-driven hops led to the run that wrote (a chain stops at 5) |

A trigger's **`origin_filter`** is a raw CEL bool evaluated BEFORE `filter`. Its default ignores a workflow's own echoes:
`!(trigger.origin.same_workflow && trigger.origin.confidence in ['exact', 'intent'])`, so a reviewer does not re-run on its own
review. `origin_filter: "true"` receives everything; `!trigger.origin.same_workflow || trigger.origin.trigger_name == 'responder-push'`
allows one deliberate re-trigger. A skipped event is recorded with the reason (`origin_filter rejected: caused by run X of this
workflow`). The lineage depth cap (5) is a hard loop guard no expression overrides, so two workflows that re-trigger each other
still stop. Only writes made through integration actions (`type: action` nodes, integration tools) are attributed
exactly; an agent's own shell `gh`/`git` writes look like the person who owns the machine.

**The loop for an integration trigger:** `search_integrations(kind: trigger)` → `get_integration_schema`
(its events, the `match` attributes, the payload schema, and a ready `triggers:` block) → write it with
`edit_workflow` (validation reports bad cron, filters, inputs, events and match keys like any other error) →
test its filter and inputs with `cel_eval` and its graph with `run_scenario` → tell the user the workflow is ready (below).

**When the workflow is ready**, say it is saved and validated. If asked to activate it in an interactive chat,
use create_trigger_activation with its declared trigger name, typed params, project_id, explicit machine_id (or
no_machine) and connection_id. The approval card shows the resolved workflow, identity, machine and privileges.
Use update_trigger_activation to re-point an existing activation, enable_trigger to resume, pause_trigger
to pause, and delete_trigger to remove one for good. Never claim success before approval and a successful tool result. list_triggers shows the result and health.
The app remains an alternative: **Workflows → Library → open the workflow → Enable** turns on all declared triggers.
Unattended runs are refused: they cannot grant themselves standing privileges. (An `invoke_tool` node may still pause
an activation, or change one without widening its power, below.)

**Editing the YAML changes every activation.** An activation reads its declaration from the workflow
each time it fires, so a new cron, filter or input mapping applies on the next event. Renaming or
removing a declaration, or changing its source kind or integration, leaves its activations BROKEN:
they fire nothing, report why in `list_triggers`, and recover when the declaration is restored (or are
enabled again by the user). Runs a trigger starts are unattended — nobody answers questions or approvals, except an
`approval` or `ask_question` step that sets `when_unattended: wait` (below).

**Who the run writes as.** Every new activation defaults to `acting_identity: app`, whatever its source: GitHub
comments, reviews, labels and pull requests appear as the Reliant bot, `reliant-labs[bot]`. `owner` (writes appear
as the user) is an explicit opt-in. Existing activations retain their stored identity, and explicit owner choices stay owner.
Only GitHub has a bot: Slack, Gmail, Twilio and HTTP writes always use the owner's connection. It is the
ACTIVATION's choice, made in the app, not the workflow's and not yours: nothing in the YAML, an `action` node's `with:` or a prompt can
switch it, and a person typing in the run's chat acts as themselves. It covers every GitHub write the run makes, an
`action` node and an agent's integration tools alike, and only the writes: reads use the owner's access. Everything the bot
authors ends with a footer naming the automation and its owner, so do not write your own signature. The bot only writes to a
repository the owner can push to, scoped to that one repository; if the owner cannot push, the Reliant GitHub App is not
installed there, the App lacks a permission, the deployment has no App key, or minting fails, the write FAILS with the reason (it never falls back to the owner's name or to a saved connection; a write that names a saved connection on a bot run fails too, and a git_publish push is refused the same way),
so a workflow that must keep going should handle the action's error output. When you hand a workflow to the user, say that
its GitHub writes default to the bot, and that the user can choose to write as themselves instead. A deployment
without a control plane refuses the bot identity on save; the user must configure the App or explicitly choose owner. Comments written by Reliant's own bot never fire
`issue_comment.created` or `pull_request_review_comment.created`, so a run that comments cannot trigger itself; other bots' comments do.

### An optional node: `tolerate_failure: true`

A node whose failure must not fail the run (an auxiliary reader agent, a best-effort notification) declares `tolerate_failure: true` at node level, beside `id` and `type`. When it fails, the run goes on instead of failing, and instead of pausing on a step that used up its retries:

```yaml
- id: cp_reader
  type: workflow
  ref: builtin://autopilot-agent
  tolerate_failure: true
  args: { ... }
- id: review
  ...
edges:
  - from: cp_reader
    cases:
      - condition: "nodes.cp_reader.?failed.orValue(false)"
        to: [note_reader_failed]
    default: [review]
```

- **Its outputs when it failed are exactly** `{failed: true, error: "<why, one line>"}`: route on them with an edge case or a condition. When it succeeded they are its ordinary outputs, with no `failed` key, so read `nodes.<id>.?failed.orValue(false)` and guard its other fields.
- **It works on every node type** (an activity, a loop, a sub-workflow or agent, a router), in the main graph, a loop body or a sub-workflow. Its `save_message` is not written when it failed.
- **Never tolerated:** a cancel, a pause, a panic, and a run that is already ending (a continue-as-new handoff, an unattended run that gave up). Those are not the node failing.
- **A write that was cut off is sent once.** An `action` that creates, posts or sends something (`github/issue.comment`, `slack/message.post`, an `http/request` POST) is not repeated when its worker is lost:
  it ends with `is_error` and `error_code: outcome_unknown`; branch on that to ask a person before repeating it. A step that is
  started again after a pause, an interrupt or retries that all failed does not send it again either, if it may be out: the run pauses and continuing sends it, and an unattended run gets
  `outcome_unknown` and goes on. In a parallel loop nobody is asked, attended or not: the step ends with `outcome_unknown`, also inside a loop or
  sub-workflow of the iteration, and the iteration goes on without counting as failed, so branch on `nodes.<id>.error_code == 'outcome_unknown'` in the loop body. A background agent an iteration started is not part of the loop: it can go on after the loop has ended, for as long as the run does, and a pause resumes it. When the step's own
  `timeout` passes, the step fails: the run pauses and continuing sends it again; an unattended run ends. Do not use a short `timeout` as a retry:
  allow more time, or make the write safe to repeat (PUT, or an `Idempotency-Key` header on `http/request`
  whose value stays the same when the run is continued, so not from `now()`), which is retried as before.
- **It is not a success.** The failure is logged, and an activity's failed attempt stays in the run's node diagnostics (`get_run`). Use it for work the run can do without, not to hide a step it needs: a required step that fails should fail the run (and reach `on_failure`).

### When a run fails: `on_failure:`

A workflow-level `on_failure:` is a finally-style handler: an inline graph (`entry`, `nodes`, `edges`, or `sequence:`) that runs ONCE when a run
FAILS, so the people waiting on it are told instead of finding a silent dead end.

```yaml
on_failure:
  sequence:
    - id: note
      type: save_message
      args:
        role: assistant
        display_style: warning
        content: "Failed at {{ failure.node_id }} ({{ failure.error_code }}): {{ failure.error }}. prep: {{ nodes.?prep.n.orValue('-') }}."
```

- **It runs when** a node's error was not handled (a config that will not evaluate, a sub-workflow that failed, an agent that never produced its response and ended the step), or the graph reached a node that declares `outcome: failure`. It does not run when the run completes, pauses (a step that exhausts its retries pauses the run, it does not fail it), or is cancelled.
- **`failure`** exists only inside the handler: `failure.node_id`, `failure.node_path` (dotted, through loops and sub-workflows), `failure.error` (one line), `failure.error_code` (`node_error`, `outcome`, `panic` or `run_timeout`), `failure.attempt` (the loop iteration, 1 if none). `inputs` are the run's. `nodes` are the outputs the run had produced when it failed, as a read-only copy.
- **Guard every `nodes.<main node>` read** with `has()` or `.?`: whichever node failed, the ones after it never ran, and validation rejects an unguarded read. A handler node may not reuse a main-graph node id, and `on_failure` itself is a reserved id.
- **It cannot mask the failure.** The run still ends FAILED. An error inside the handler (or a handler that outlives its 5-minute budget) is logged and recorded, never handled and never recursive; it has no `outputs`, `inputs` or nested `on_failure`. It can contain actions, `save_message`, sub-workflows and agents, but no `approval` or waiting `ask_question`: nobody is answering (an async one, which waits for nobody, is allowed).
- **Make a failure visible.** A run that ends on a path labelled "blocked", "punted" or "no result" but finishes normally is a success to the platform: it is auto-archived and never reaches the handler. Route those paths to a terminal node with `outcome: failure`. In a child started by a `workflow:` node, that verdict is the child's: its handler runs, the parent's node completes, and a run that then completes is `failure_handled` (not `succeeded`), naming the declaring node. Set `propagate_outcome: true` on the `workflow:` node to make it fail the parent too. A loop body is judged per iteration the same way: an iteration that declares it is recorded and the loop goes on, and `propagate_outcome: true` on the loop node fails the iteration instead (a sequential loop stops; a parallel one applies its `on_failure` policy).
- **Tell a person once.** The Autopilot pack's `builtin://autopilot-failure-note` posts one comment per pull request head commit (or issue): it searches the thread for its own marker first, posts nothing if the thread cannot be read, and writes as whoever the run acts as.
- **Test it.** A scenario names the handler's nodes `on_failure.<node>` in `events`, `reached`, `completed` and `messages`, and asserts `expect.on_failure: {ran, node_id, node_path, error_code, attempt, error_contains, handler_failed}`.
- **Releasing something?** on_failure never runs for a cancelled run. A lease, claim or label the run takes must be released in `finally:`, below.

### However a run ends: `finally:`

A workflow-level `finally:` is an inline graph, like on_failure, that runs ONCE when a run ENDS: it completed, it failed, or it was cancelled
(`control_run cancel`, CancelRun, archiving the chat). It is where a workflow releases what it holds, so nothing stays held until a TTL runs out.

```yaml
finally:
  sequence:
    - id: release
      type: run
      condition: "nodes.?lease.sha.orValue('') != ''"
      timeout: 3m
      args:
        command: "scripts/lease.sh release --sha '{{ nodes.lease.sha }}'"
    - id: note
      type: save_message
      condition: "run.status != 'completed'"
      args:
        role: assistant
        display_style: warning
        content: "Ended {{ run.status }}{{ run.status == 'failed' ? ' at ' + failure.node_id : '' }}; released the lease."
```

- **It runs when** the run completes, fails (after on_failure), or is cancelled. Not when it pauses (it is coming back) or hands off to a successor run.
- **`run.status`** is `'completed'`, `'failed'` or `'cancelled'`, and exists only inside finally. `failure.*` is declared too, every key present and empty unless `run.status == 'failed'`.
- **On a cancel**, the run's in-flight steps are cancelled first, and a `run` node's command is stopped on its machine. Then finally runs, on its own budget, so its own commands are not cancelled. A run that does not stop within a few seconds of the cancel is hard-terminated without it.
- **The same rules as on_failure:** guard `nodes.<main node>` reads (a cancel can stop the graph anywhere), no node id shared with the main graph, `finally` is a reserved id, no `outputs`, `inputs` or nested handlers, no `approval` or waiting `ask_question`, a 5-minute budget, and an error in it is logged and never changes how the run ended. Make its steps idempotent: releasing a lease that is not held must succeed.
- **A child's finally.** A workflow started by a `workflow:` node with `ref:` runs its own finally when it ends, in its own scope, before the parent's (`release.finally.<id>`).
- **Test it.** Name its nodes `finally.<node>` in a scenario and assert `expect.finally: {ran, status, handler_failed}`.

### A GitHub check the engine owns: `check:`

A workflow-level `check:` makes every run a trigger fires post ONE GitHub check run, as the Reliant App, whose lifecycle the
engine owns: do NOT write `github/check_run.create`/`update` nodes, an `on_failure` that concludes it, or a sweep for stuck
checks. A branch ruleset can then require it by name. One workflow can be an agentic check (a code review) or a
deterministic one (lint, tests); each is its own workflow with its own `check:`, so each can be required and re-run alone.

```yaml
check:
  name: reliant/ci                       # the check's name on GitHub; a ruleset requires it by this name
  output: "{{ nodes.report.check }}"     # optional: {title, summary, text?, annotations?}
  # repository: "{{ trigger.payload.attributes.repository }}"   # the default
  # head_sha: "{{ trigger.payload.data.check_suite.head_sha }}" # default: the event's head commit
  # timeout: 2h                          # default 6h, 1m..72h
triggers:
  - name: pr
    integration: {integration: github, events: [pull_request.opened, pull_request.synchronize, pull_request.reopened]}
```

`check: reliant/ci` (the name alone) is the short form.

- **Lifecycle.** `queued` as soon as the firing is recorded (so a firing waiting for capacity or a waking machine
  shows), `in_progress` when the run's first node starts, and concluded on EVERY ending: `success` when the run completes;
  `failure` when it fails, routes to a node with `outcome: failure`, cannot start, or pauses for more than 15 minutes (titled
  "Reliant could not run this check" for an engine fault); `cancelled` when it is cancelled, skipped or superseded
  (`concurrency: {waiting: latest}`); `timed_out` when it is still going at `timeout`. Never `neutral` or `skipped`, which a required
  check counts as passing.
- **The verdict is the run's.** The conclusion comes from how the run ended, not from `output`. To fail the check when the
  gate fails, route that path to a terminal node with `outcome: failure`.
- **Output.** `output` is evaluated when the run ends, in a finally handler's scope (`nodes`, `inputs`, `trigger`, `workflow`,
  and `run.status`), and must be an object with `title` and `summary` (markdown), optionally `text` and `annotations`: a list of
  `{path, start_line, end_line?, annotation_level: notice|warning|failure, message, title?}`, sent 50 per request. A
  `run` node and an agent node work the same way: build the object in a `compute` node from either's outputs, or have
  an agent return it as its structured response. Guard reads of nodes that may not have run (`nodes.?gate.exit_code.orValue(-1)`); an output that fails
  to evaluate falls back to the engine's own summary. `details_url` is always the run's page.
- **Where.** `repository` and `head_sha` are templates over `trigger`, rendered when the firing is recorded. By default the
  head is the pull request's head, the check suite's or check run's head_sha, the workflow run's head_sha, or the
  commit a push moved its branch to. A firing that names no repository or commit posts no check, and the run still runs.
- **Who.** The activation's GitHub identity: it must act as the Reliant bot (the default), since GitHub lets only an App
  write a check run.
- **One check per firing.** A retried or resumed fire and a resumed run update the same check; a re-run is a new firing
  and a new check. Only runs an event trigger fires post one (GitHub events, webhooks): a chat, a schedule or a builder
  test does not.
- **Test it.** A scenario runs the graph; what the check concludes follows from how the run ends.

### Asking a person from an automation: an async `ask_question`

A run a trigger starts is unattended: a waiting `ask_question` (or `approval`) resolves at once with no answer.
To have the run WAIT for the automation's owner at a gate that must not pass without a person (open a fix PR, roll
back), set `when_unattended: wait` and a `timeout` (required with wait, at most 168h):

```yaml
- id: approve
  type: approval
  args:
    title: "Open the fix PR for {{ inputs.issue }}?"
    timeout: 24h
    when_unattended: wait   # default resolve: status unattended at once
```

It goes to the owner's Inbox and fires the run's `blocked` workflow event (Slack/SMS recipes), and the run holds its
max_running slot while it waits. No decision by `timeout` is status `timeout` (a question: no answer), so gate on
`status == 'approved'`. A scenario of the automation's path sets `inputs: {unattended: true}` and mocks the status.

To ask a person without stopping the run, make the question **async**: it goes to the run owner's Inbox, the node completes at once, and
the run goes on. A `key` names the question for the owner across runs, so a later run of the same automation reads the
answer (or withdraws the question) instead of asking again. With `on_answer: continue` answering also brings the chat
back to act on it:

```yaml
- id: ask
  type: ask_question
  args:
    async: true
    key: "pr:{{ inputs.repo }}#{{ inputs.pr }}@{{ inputs.head_sha }}:review"
    mode: ask            # ask (default): post it unless the key already names one | get: read only | withdraw
    on_answer: record    # record (default): only store the answer | continue: also deliver it to this chat
    withdraw_reason: "The head moved; a new question asks about the new head."   # with mode: withdraw
    metadata: '{"type":"ask_user","questions":[{"question":"Merge it?","options":[{"label":"Approve","description":"Merge"},{"label":"Fix","description":"Say what to change"}]}]}'
- id: decide
  type: compute
  outputs:
    approved: "{{ nodes.ask.status == 'answered' && 'Approve' in nodes.ask.selected }}"
```

- **Outputs.** `status` is `none` (get/withdraw found no question by the key), `pending`, `answered` or `withdrawn`; `question_id`,
  `answered_by` (a user id) and `answered_at` (RFC 3339). An answered question also sets `has_feedback` and `response` as a
  waiting ask_question does (the typed text, else the picked labels joined by ", "), `selected` (the option labels picked,
  so an option is still readable when the person also typed text) and `response_data` (the stored answer verbatim:
  `{"answers":[{"question","selected":[...],"freetext"}]}`). An option labelled "Continue" is in `selected`
  when the question lists it. Picked without typed text, it leaves `response` empty and `has_feedback` false, as in a
  waiting ask_question, so read `selected` for it. `dismissed` is true while the question
  is `pending` and its owner dismissed it from their Inbox: they saw it and did not answer, so do not ask again at once.
- **The key** is unique per owner (at most 256 characters): an ask with a key that already names a question, in any
  status, asks nothing and reports it. Put what makes the question new in the key (a head sha), and withdraw the old one.
  `get` and `withdraw` need a key; `key`, `mode`, `withdraw_reason` and `on_answer` need `async: true`.
- **What answering does: `on_answer`.** `record` (the default) only records the answer: it wakes no run and messages no
  chat, and a later run reads it by key. `continue` also delivers it to the asking chat as a message naming the question
  (`question_id`, `key`) with each question, the picked labels and the typed text, so the chat acts on it: a run still
  going reads it (a paused one is resumed), and when the run has ended a new one starts with `workflow.continuation` true.
  An agent reading the chat's main thread gets it in the run that is open; otherwise the run that follows does. An
  archived chat comes back into the chat list. An answer with no pick and no text only records. `on_answer` is fixed
  when the question is posted, so set it on the node that asks. A run already going when the answer arrives can still
  `get` it. The answer is stored before its message is sent, so a run reading that message reads the question
  `answered`; a send that fails is made again by the server, and one the chat refuses leaves the question open, telling
  whoever answered why. In an automation's chat that run is attended when the automation's owner answers in person in
  the app. Answered by anyone else, from the command line or through the API, it stays unattended unless the owner has
  written in the chat: tools withheld from unattended runs stay withheld, and an `approval` step needs
  `when_unattended: wait` to wait for someone.
- **`questions`** is the posted card, in every status but `none`: each `{question, allow_multiple, options: [{label,
  description, preview}]}`, every key present. An option's `preview` is shown under it verbatim (not as markdown): put
  there the exact text that choosing it stands for, such as the prompt a later node will run, and read it back with
  `mode: get` so the node runs what the person saw.
- **More than one question.** `selected` is the FIRST question's labels; read the others from the stored answer:
  `parseJson(nodes.ask.response_data).answers[1].selected`.
- The question stays in the owner's Inbox, even after the asking run's chat is archived, until it is answered or
  withdrawn.
- **Allowed in `on_failure` and `finally`**, since it waits for nobody. A scenario mocks it with the state:
  `{status: answered, selected: [Approve]}`, `{response: "rename it", selected: [Fix]}` or `{status: pending}`.

### Acting without a model: `invoke_tool` on runs and activations

A graph can act on what a person chose with no model holding the write. `start_run` takes a `dedupe_key` (at most 200
characters): a second start from the same chat with that key starts nothing and returns the first run, with
`data.already_started` true (read it as `data.?already_started.orValue(false)`), however many runs of the chat reach
the node, for as long as the started chat exists.

`list_triggers`, `update_trigger_activation` and `pause_trigger` let a workflow find its own activation and change it:

```yaml
- id: find
  type: invoke_tool
  args:
    tool: list_triggers
    params: {workflow: "{{ workflow.name }}"}
- id: quieten
  type: invoke_tool
  condition: "nodes.find.data.triggers.exists(t, t.id == trigger.?trigger_id.orValue(''))"
  args:
    tool: update_trigger_activation
    params:
      trigger_id: "{{ trigger.trigger_id }}"
      params: "{{ merge(nodes.find.data.triggers.filter(t, t.id == trigger.trigger_id)[0].params, {'quiet': true}) }}"
```

- **`list_triggers`** takes `workflow`, `project_id`, `health`, `limit`, `page_token`. `data` is
  `{triggers: [{id, name, workflow, workflow_trigger, enabled, project_id, params}], next_page_token}`; `enabled` false
  means paused, and no match is `triggers: []`.
  `workflow.name` is the activation's workflow in the graph the trigger starts, but not inside a `workflow` node that refs another.
- **`update_trigger_activation`** (`trigger_id` and what changes) and **`pause_trigger`** (`trigger_id`) return the
  activation in `data`, the same shape as one item. `params` REPLACES the activation's params: `merge` into the listed ones.
- **The owner's automation-approvals setting decides**, as for an agent's call. A node shows no card, so a change that
  needs one (by default, one that widens the activation's power) is refused: `is_error` true, nothing changed. Every
  change is audit logged with the run's chat and node. A node cannot resume, create or delete an activation.
- **The changed params reach the NEXT firing.** This run, and later replies in its chat, keep the inputs it started with.

### Remembering between runs: `carry`

An automation that needs to remember something from its last run (a cursor, the last decision, an attempt counter, the
key of the question it asked) declares `carry:`: a map of keys to templates, evaluated **once when the run ends,
however it ends**, and read by the activation's next run as `previous.carry.<key>`. Do not key Inbox questions by
date or keep state in a repository file for this.

```yaml
name: weekly-review
concurrency: {max_running: 1}      # one run at a time: an overlapping run's carry is refused
carry:
  # The key this run asked its question under, or the last one when it asked none.
  decision_key: "{{ nodes.?ask.?question_id.hasValue() ? nodes.?week.?key.orValue('') : previous.?carry.?decision_key.orValue('') }}"
  attempts: "{{ run.status == 'completed' ? 0 : previous.?carry.?attempts.orValue(0) + 1 }}"
nodes:
  - id: last_week
    type: ask_question
    args: {async: true, mode: get, key: "{{ previous.?carry.?decision_key.orValue('none') }}"}
  # ... week (a compute node with the key), the review, then ask with key: "{{ nodes.week.key }}"
```

- **Scope.** One carry per activation (trigger): its scheduled runs and Run now share it. A run a chat started, a person's
  later reply in the run's chat and a workflow run by ref see an empty `previous` and save nothing.
- **Read.** `previous` (`carry`, `run_id`, `status`, `finished_at`, `revision`) is read once before the first node and is
  absent on the first run, after a person's Reset, after a `carry_version` change and in a chat run: always guard,
  `previous.?carry.?key.orValue(...)`. Validation fails an unguarded read, and `previous` in a workflow with no carry.
- **Write.** Only the `carry:` templates write it, in a finally handler's scope (`run.status`, `failure.*`, `inputs`,
  guarded `nodes`, `previous`); no agent tool does. It is a compare-and-set on the revision the run read: a run that
  ends second is refused and says so on its run page; a template that fails keeps the stored carry. A failed run saves
  too (count attempts with it). A run ended so hard its finally never runs saves nothing.
- **Caps.** At most 50 keys and 64 KiB of JSON: ids, cursors, counters and decisions. Never personal data or prose: those
  belong in a table the workflow writes (GTM's work ledger and prospects), where deletion reaches them. Values from
  outside are still untrusted: quote them with `untrustedJson` in a prompt.
- **carry_version** names the shape; changing it makes the next run start from no `previous`.
- **See and reset it** on the automation's row (Carry); a run's page shows what it read and saved.
- **Test it.** A scenario's `previous:` is what the run reads (`{carry: {...}, status: completed}`), and
  `expect.carry` asserts what it saved; only a run its `trigger:` starts reads and saves.

## Important rules

### Parameters
- Set model as a param via a **tag** (flagship, moderate, cheap, etc.) — not a hardcoded model ID
- **NEVER** assume which models exist. Your training data may be stale, and users have different API keys.
- A workflow always runs in the context of a user thread. You never need to create input to consume the user's request.

### Agents and LLMs
- `CallLLM` is a single LLM call — it doesn't execute tools or loop
- Common patterns:
  - **Augmented agents**: Do additional work inside the agentic loop (e.g., auditing)
  - **Parallelization**: Multiple edges from the same source (not switch/case logic)
  - **Combining agents**: Multiple specialized agents with distinct tools/instructions
  - **Structured output**: Use response tools to produce output for conditional routing
- Combine patterns to create powerful workflows

### Loops
- `while` is **do-while**: the body always runs at least once
- `iter.iteration` is 0-indexed inside the loop body
- `outputs.*` in the `while` condition references the **current iteration's** outputs

### Response tools
- Force structured LLM output for routing/classification
- `builtin://agent` returns when no tool calls remain (use `ask: true` to prompt for user feedback first). `args.max_turns` bounds it (0, the default, is no limit; set it in any unattended or `max_running` workflow), `args.max_cost_usd` (only with Reliant AI as the provider), `args.max_minutes` and `args.max_tool_calls` cap what it uses, sub-agents included (a loop takes them in `budget:`), and `args.tool_params` binds tool parameters the model cannot see, e.g. `{shell: {credentials: none}}` (with `spawn_presets: []`, since a spawned sub-agent's tools are not bound)
- `builtin://structured-agent` returns when the response tool is called (use `ask: true` to prompt for user feedback first)
- Access structured output via `nodes.<execute_tools_id>.response_data.<tool_name>`

### Conditions on nodes
- Skipped nodes forward execution to the next edge target
- You **cannot** access outputs of skipped nodes
- Join nodes handle skipped inputs correctly

## Available tools

Granted by `tag:workflow` — no `load_tool` needed in a workflow-building chat. All take the
required `id` (UUID/slug/name) described above except `create_workflow`, which mints one, and
the discovery/reference tools (`list_workflows`, `list_presets`, `get_preset`, `get_schema`, `get_cel_reference`, `cel_eval`, `get_workflow_suggestions`).

| Tool | Purpose |
|------|---------|
| `create_workflow` | Create a new workflow draft (returns id, name, slug) |
| `get_workflow` | Read current workflow content |
| `edit_workflow` | Make targeted edits to a workflow |
| `write_workflow` | Full workflow rewrite |
| `get_schema` | Get full field documentation for any node/input/shared type |
| `get_cel_reference` | Authoritative CEL reference (namespaces, functions, types) |
| `cel_eval` | Evaluate a CEL expression or template against a sample trigger (generated from an integration event's declared payload), inputs and node outputs: value and type, or a precise error. Test a filter in one call |
| `search_integrations` | Find an integration action ref (GitHub, Slack, HTTP, ...) for a `type: action` node's `uses:` |
| `get_integration_schema` | Read one integration action's params (`with:`) and output (`nodes.<id>.data`) schemas |
| `list_triggers` | List the triggers the user has enabled (optionally one workflow's) with health; read-only. BROKEN means the declaration it activates is gone or changed |
| `fire_trigger` | Manually fire an existing activation once, including a paused one; never creates, enables or changes it. Orchestrator-tier; returns an asynchronous fire_workflow_id, not a successful run |
| `list_trigger_events` | Read firing history without source payloads. Match fire_workflow_id exactly, then inspect the launched chat_id with get_run; paginate with next_page_token |
| `list_workflows` | Browse existing workflows for examples and patterns |
| `list_presets` | Discover available agent presets |
| `get_preset` | View a preset's full configuration |
| `write_scenario` | Create a test scenario |
| `run_scenario` | Execute a scenario and check results |
| `list_scenarios` | List existing scenarios for a workflow |
| `view_scenario` | Read a scenario's content |
| `edit_scenario` | Modify an existing scenario |
| `delete_scenario` | Remove a scenario |
| `get_workflow_suggestions` | Get AI-powered suggestions for workflow improvements |

Outside a workflow-building chat, these tools aren't preloaded, but `load_tool(name="tag:workflow")`
is always available (it's in `tag:coding:default`) and loads the full set on demand. Every tool that targets an
existing workflow requires its `id` (returned by `create_workflow`, or listed by `list_workflows`).

## CEL Reference

> Auto-generated from `internal/workflow/reference`. Use `get_cel_reference` for the complete authoritative reference.

### Syntax rules

| Context | Syntax | Example |
|---------|--------|--------|
| `condition`, `while` | Pure CEL (no `{{}}`) | `condition: "nodes.llm.stop_reason == 'tool_use'"` |
| All other fields | Template interpolation `{{}}` | `model: "{{inputs.model}}"` |

### Namespaces

| Namespace | Description | Fields |
|-----------|-------------|--------|
| `failure.*` | What failed, inside a workflow's on_failure and finally handlers only (failure.node_id, failure.node_path, failure.error, failure.error_code, failure.attempt; in finally every key is empty unless run.status is 'failed'). Undeclared everywhere else | workflow-specific |
| `inputs.*` | Workflow input values passed at invocation | workflow-specific |
| `iter.*` | Loop iteration context (iteration count, first/last flags) | `iteration` |
| `nodes.*` | Output from completed nodes (nodes.<id>.<field>) | workflow-specific |
| `output.*` | Current activity output (for save_message context) | workflow-specific |
| `outputs.*` | Loop iteration outputs for while condition evaluation | workflow-specific |
| `previous.*` | What the activation's previous run saved with the workflow's carry: (previous.carry.<key>, previous.run_id, previous.status, previous.finished_at, previous.revision). Declared only in a workflow that declares carry; every field may be absent (a first run, a reset, a chat run), so guard reads: previous.?carry.?key.orValue(...) | workflow-specific |
| `run.*` | How the run ended, inside a workflow's finally handler only (run.status: 'completed', 'failed' or 'cancelled'). Undeclared everywhere else | workflow-specific |
| `trigger.*` | The event that started this run, fixed at launch (trigger.kind, trigger.name, trigger.scheduled_for, trigger.payload.<x>, trigger.sender.{kind,id,display_name,verified}, trigger.origin.{caused_by_reliant,confidence,run_id,workflow,trigger_name,same_workflow,actor,lineage_depth}). When an automation, Run now, or CLI run loads its recorded project snapshot, its run can read optional trigger.launch_definition.{source,path,content_hash} for the root workflow; content_hash is hex SHA-256 of its original bytes. It is absent in filters, ordinary chat starts, later chat runs and old histories. Interactive chats have kind chat.start. A trigger's filter, inputs and prompt can also read trigger.activation.params.<input>, trigger.activation.id and trigger.activation.owner.{user_id,github_id}; nodes cannot | workflow-specific |
| `workflow.*` | Workflow execution context (id, name, path, etc.) | `id`, `name`, `chat_id`, `run_id`, `path`, `worktree_path`, `branch`, `mode`, `continuation` |

#### `iter` fields

| Field | Type | Description |
|-------|------|-------------|
| `iter.iteration` | `int` | Current loop iteration (0-indexed) |

#### `workflow` fields

| Field | Type | Description |
|-------|------|-------------|
| `workflow.branch` | `string` | That worktree's git branch (empty in the project's main checkout, whose branch is not tracked; test with has(workflow.branch)) |
| `workflow.chat_id` | `string` | The chat the run belongs to; its page is /workflows/runs/<chat_id>, so a run can link to itself (a GitHub check run's details_url) |
| `workflow.continuation` | `bool` | True for a run started by a reply in a chat whose previous run had already finished (completed or cancelled): it enters at the graph's entry with the chat's history, as the first run did. False for a launch (a trigger, a schedule, Run now, the chat's first message), a run resumed at its checkpoint, and a message to a run still going. Route on it to answer a follow-up without redoing the first run's work |
| `workflow.id` | `string` | Workflow execution ID (unique per run) |
| `workflow.mode` | `string` | Execution mode (auto, manual, plan), from inputs.mode |
| `workflow.name` | `string` | Workflow definition name |
| `workflow.path` | `string` | Absolute working directory of the current scope: the chat's worktree or project, or a sub-workflow's project.path. Reading it in a run with no project directory is an error, not ""; test with has(workflow.path) |
| `workflow.run_id` | `string` | Workflow run ID (Temporal run ID) |
| `workflow.worktree_path` | `string` | The chat's worktree, when the current scope runs in it (empty in the project's main checkout) |

### Key functions

| Function | Description | Example |
|----------|-------------|--------|
| `base64.decode(string) -> bytes` | Decode base64 to bytes; wrap in string() for text | `string(base64.decode(nodes.file.data.content))` |
| `base64.encode(bytes) -> string` | Base64-encode bytes | `base64.encode(bytes(inputs.text))` |
| `cel.bind(name, value, body) -> dyn` | Name an intermediate value once and use it in body | `cel.bind(held, inputs.leases.filter(l, l.state == 'held'), size(held) > 0)` |
| `coalesce(dyn, dyn) -> dyn` | Return first non-null/non-empty argument | `coalesce(inputs.name, "default")` |
| `list.distinct() -> list` | Remove duplicates, keeping the first of each | `nodes.files.names.distinct()` |
| `duration(string) -> duration` | Parse a duration such as '45m' or '90s'; timestamp + duration is a timestamp, and .getMinutes()/.getSeconds() read one | `string(timestamp(now()) + duration('45m'))` |
| `list.flatten() -> list` | Flatten a list of lists one level | `[[1], [2, 3]].flatten()` |
| `string.format(list) -> string` | Format a string with positional arguments | `"Hello %s, you have %d items".format([inputs.name, inputs.count])` |
| `getOrDefault(map, key, default) -> dyn` | Safely access a map key with a fallback default value | `getOrDefault(inputs, "mode", "auto")` |
| `list.join(string) -> string` | Join list elements with separator | `["a", "b"].join(", ")` |
| `json.decode(string) -> optional(dyn)` | Parse JSON without failing: optional.none() when the text is empty or not exactly one JSON value. Integers stay integers. Use parseJson when bad input should fail the step | `json.decode(nodes.start.stdout).?status.orValue('error')` |
| `lists.range(int) -> list(int)` | [0, 1, ..., n-1], at most 100000 long | `lists.range(3)` |
| `string.lowerAscii() -> string` | Lower-case the ASCII letters of a string (also upperAscii, trim, indexOf, substring, padLeft, padRight) | `inputs.service.lowerAscii()` |
| `string.matches(regex) -> bool` | True when the string matches the RE2 regular expression anywhere; anchor with ^ and $ to validate a whole value | `inputs.id.matches('^[1-9][0-9]{0,9}$')` |
| `math.abs(number) -> number` | Absolute value (also math.ceil, math.floor, math.round, math.sign) | `math.abs(-3)` |
| `math.greatest(a, b, ...) \| math.greatest(list) -> number` | The largest of the arguments or list elements | `math.greatest(inputs.adds, inputs.dels)` |
| `math.least(a, b, ...) \| math.least(list) -> number` | The smallest of the arguments or list elements | `math.least(inputs.timeouts)` |
| `merge(map, map) -> map` | Shallow-merge two maps; keys in the second map win (e.g. pin one setting on a model value) | `merge(inputs.model, {"thinking_level": "high"})` |
| `now() -> string` | Return current time as RFC3339 string | `now()` |
| `parseDuration(string) -> double` | Parse a Go duration string and return seconds as a number | `parseDuration("5m") == 300.0` |
| `parseJson(string) -> dyn` | Parse a JSON string into a dynamic value | `parseJson(nodes.run.stdout)` |
| `redactCredentials(string) -> string` | redactPersonal for credentials only: email addresses, IP addresses and phone numbers are kept. Use it on a document that must keep its contacts | `redactCredentials(nodes.agent.response.page)` |
| `redactPersonal(dyn[, string]) -> dyn` | Text without the personal data and credentials it holds: each email address, IP address, phone number, password, token and key replaced by [email], [ip], [phone] or [credential], and the rest kept, ids, commits, versions, times and code included. Takes a string, or a map or list: every string in it is treated so, and every value under a key such as password is replaced. With a second string, the text the first is a revision of, lines already in it are kept. Use it on text from production (an error message, an alert's labels, what an agent wrote about them) before sending it to an issue tracker or a chat. Give it the whole text and cut after. It matches shapes: it cannot find a person's name or a customer described in words | `untrustedText(redactPersonal(string(inputs.alerts[0].annotations.summary)), 120)` |
| `regex.extract(string, regex) -> optional(string)` | The first match (or its one capture group), or optional.none() when there is none | `regex.extract(inputs.branch, 'issue-(\\d+)').orValue('')` |
| `regex.extractAll(string, regex) -> list(string)` | Every match of the regex | `regex.extractAll(inputs.text, '#\\d+')` |
| `regex.replace(string, regex, replacement) -> string` | Replace every match; \1 refers to a capture group | `regex.replace(inputs.title, '\\s+', ' ')` |
| `string.replace(string, string) -> string` | Replace all occurrences of old with new | `nodes.llm.response_text.replace("\n", " ")` |
| `sets.contains(list, list) -> bool` | True when the first list contains every element of the second | `sets.contains(inputs.labels, ['agent:ready'])` |
| `sets.equivalent(list, list) -> bool` | True when both lists hold the same elements, ignoring order and repeats | `sets.equivalent(inputs.a, inputs.b)` |
| `sets.intersects(list, list) -> bool` | True when the lists share at least one element | `sets.intersects(inputs.labels, ['skip-review', 'wip'])` |
| `list.slice(start, end) -> list` | The elements from start up to (not including) end | `inputs.items.slice(0, 5)` |
| `list.sort() -> list` | Sort a list of numbers, strings, timestamps or durations | `[3, 1, 2].sort()` |
| `list.sortBy(x, key) -> list` | Sort a list by a key computed per element (stable) | `inputs.leases.sortBy(l, l.created_at)` |
| `spawn(string, list) -> string` | Generate a spawn directive for a child workflow with presets | `spawn("builtin://agent", ["general", "researcher"])` |
| `string.split(string) -> list(string)` | Split string by separator | `nodes.run.stdout.split("\n")` |
| `timestamp(string \| int) -> timestamp` | Parse an RFC3339 string (or epoch seconds); add a duration, subtract two timestamps for a duration, compare with < > | `timestamp(inputs.expires) > timestamp(now())` |
| `toJson(dyn) -> string` | Serialize a value to a JSON string | `toJson(nodes.llm.tool_calls)` |
| `string.trimPrefix(string) -> string` | Remove prefix from string | `nodes.run.stdout.trimPrefix("Error: ")` |
| `string.trimSuffix(string) -> string` | Remove suffix from string | `nodes.run.stdout.trimSuffix("\n")` |
| `untrustedJson(dyn[, int]) -> string` | Outside data as compact JSON that is safe to quote in a prompt: every string treated as untrustedText, keys sorted, lists and nesting bounded, and <, > and & escaped so a value cannot close the tag it sits in | `untrustedJson(inputs.alerts[0].labels)` |
| `untrustedLeaks(string, list[, string]) -> list<string>` | Where a document an agent wrote repeats outside text outside its ```telemetry fences: every run of five words of the quotes (or a whole quote of three or four) found in the document's own words and not already in the base document it revises. Empty when telemetry stayed quoted | `untrustedLeaks(nodes.draft.page, [inputs.issue_title], nodes.current.page)` |
| `untrustedMarkdown(string[, int]) -> string` | A multi-line document (a runbook page, a README) kept as markdown so it can be quoted in a prompt between tags: lines, backticks and code fences kept, control and invisible characters dropped, angle brackets neutralized so it cannot spell a tag or close the one it sits in, at most 8000 runes (or the given length) | `untrustedMarkdown(nodes.page.stdout, 4000)` |
| `untrustedPage(string[, int]) -> string` | A page an agent wrote for other agents to read, with the telemetry it quotes made inert: the body of each ```telemetry block cleaned like untrustedMarkdown and cut at 2000 runes (or the given length), control and invisible characters dropped everywhere else, an unclosed block closed | `untrustedPage(nodes.agent.response.content)` |
| `untrustedText(string[, int]) -> string` | Text an outside party can write (an error message, an alert label, a webhook body) as one plain line: control and invisible characters dropped, backticks neutralized, at most 400 runes (or the given length). Use it on every such value before it goes into a prompt | `untrustedText(trigger.payload.body.title, 120)` |

### Common patterns

```yaml
# Check if LLM wants to use tools
condition: "nodes.llm.stop_reason == 'tool_use'"

# Agentic loop — keep going while the model has more to do. stop_reason is a
# closed set: tool_use | incomplete | truncated | interrupted | refused | error | done
while: "outputs.stop_reason in ['tool_use', 'incomplete', 'truncated', 'interrupted'] && iter.iteration < 50"

# Dynamic model from input
model: "{{inputs.model}}"

# Safe field access with has()
condition: "has(nodes.classify) && nodes.classify.response_data.route.category == 'urgent'"

# Safe navigation with ?.
condition: "nodes.result.?error_message == null"

# Parse JSON from command output in an interpolated field
result: "{{parseJson(nodes.run.stdout)}}"

# Coalesce to provide defaults
name: "{{coalesce(inputs.name, 'anonymous')}}"
```

### Null safety

Always guard optional field access:

```yaml
# Good — use has()
condition: "has(nodes.check) && nodes.check.exit_code == 0"

# Good — safe navigation
condition: "nodes.result.?data != null"

# Bad — errors if node was skipped or field doesn't exist
condition: "nodes.check.exit_code == 0"
```

## Builtin Workflows

> Auto-generated from `internal/workflow/builtin/*.yaml`. Reference via `builtin://<name>` in workflow nodes.

| Name | Description |
|------|-------------|
| `agent` | Standard interactive agent. Loops while LLM returns tool calls, returns when LLM responds with no tool calls. Will always start on a thread that is seeded with the user's message. User interaction occurs outside of the workflow. Uses inline save_message for frontend activity association. |
| `autopilot-agent` | The one agent loop every Autopilot workflow runs. It is a building block, not something to start. Structural limits: - The agent is offered EXACTLY the tools its caller names in `tools`, and nothing is loadable (loadable_tools: []), so it can never reach pr_review_create, issue_update, git_publish or any tool the caller did not name. - `tool_params` binds tool parameters the model can neither see nor override. The machine workflows bind the shell to `credentials: none`. - `connections` names the connection each integration's tools authenticate with (an organization's, say); the model never sees it, and a named connection never falls back to the owner's default. - Tier `mutating`; no ask or approval nodes, so an unattended run never waits on a human. It loops until the response tool is called, at most max_turns turns. |
| `autopilot-ensure-labels` | Makes sure the labels an Autopilot workflow uses exist in a repository, with a colour and a description. Building block of the Autopilot pack; not meant to be started on its own. |
| `autopilot-failure-note` | Tells the people on a pull request or issue that an Autopilot run could not finish, once. Building block of the Autopilot pack's on_failure handlers; not meant to be started on its own. |
| `autopilot-investigate-issue` | Investigates a new, regressed or spiking error, or an alert that fires, in a deployed env of a forge project, and reports what caused it. It reads what Reliant Cloud knows first, in the project's checkout with the machine's Reliant sign-in: the issue with its stack and suspect commits (`reliant forge obs issue`), its latest trace (`obs trace`), the release it appeared in (`env releases show`) and that release's blast radius (`obs blast-radius`). A read-only agent (a shell with no credentials, no edit tools) then investigates the code from there and writes a report: the root cause it suspects, the suspect commit, the evidence and its links, and a proposed fix. |
| `autopilot-issue-context` | Reads what Reliant Cloud knows about an error issue, an alert or a release, for an investigator to start from. Building block of the Autopilot pack (autopilot-investigate-issue, release-guard, autopilot-oncall); not meant to be started on its own. |
| `autopilot-issue-worker` | Works an issue that someone you trust opted in, by labelling it agent:ready or by mentioning @reliant in a comment. It takes a lease on the issue, makes a worktree from the default branch, lets a restricted agent (a shell with no credentials, nothing loadable) write a failing test and then the fix, runs the repo's fast gate, and then git_publish pushes an autopilot/ branch (never the default branch, never a force) and a PR is opened that closes the issue. If it cannot be done the issue is labelled agent:punted or agent:blocked with exactly what is missing. Never merges, never approves. Part of the Autopilot pack. |
| `autopilot-lease-acquire` | The lease Autopilot's workflows take on an issue or pull request so two runs do not work it at once. Built-in building block of the Autopilot pack; not meant to be started on its own. |
| `autopilot-lease-release` | Releases the lease autopilot-lease-acquire took, then looks at what arrived while it was held. Building block of the Autopilot pack; not meant to be started on its own. |
| `autopilot-oncall` | Your on-call first responder. Every alert that pages, and every new, regressed or spiking error, becomes a GitHub issue in the repository its service maps to (see service_repos), investigated read-only and written up with severity, evidence, suspected cause and a proposed fix. |
| `autopilot-pr-review` | An independent reviewer for every non-draft pull request in the repositories you enable it for. It reads the diff and the surrounding code through GitHub, then posts ONE review: a COMMENT, or REQUEST_CHANGES when it found a defect that must be fixed before merge. It NEVER approves and never merges: the review event is computed in one place (node `decide`) by an expression that can only yield those two values, and the reviewer holds no tool that can post a review itself. |
| `autopilot-review-responder` | Addresses review feedback on pull requests an agent wrote (labelled agent:authored, or agent:respond for any PR you want it to look after). It takes a lease on the PR, checks the PR branch out into a worktree, lets a restricted agent (a shell with no credentials, nothing loadable) change the code, runs the repo's fast gate, then git_publish pushes to THAT PR branch only (never the default branch, never a force), and the run replies to each thread, posts a round summary, releases the lease and re-checks for feedback that arrived meanwhile. It stops after max_review_rounds rounds and labels the PR agent:blocked. |
| `autopilot-runbook-ingest` | Your runbooks learn from every error a person resolves. When someone marks an issue resolved, this reads what happened (the issue, its events and stack, its comments and status changes, the chats and the pull request linked to it, and what changed in the environment around it), reads the runbook pages bound to it, and writes down what was learned that the pages do not already say: at most five page revisions, each citing the issue it came from. |
| `autopilot-runbook-upkeep` | Keeps a project's runbook pages current, once a week (forge docs/proposals/runbooks.md, section 7, "Lint: static and semantic"). In the project's checkout it reads the runbook index (`reliant forge runbook index`), the static lint (`reliant forge runbook lint`), the hosted runbook log and the last week's issues (`reliant forge obs issues`), with the pages each resolved issue is bound to, and reports: pages that contradict each other, pages whose advice recent resolutions did not follow, pages left untouched while their alert or error fired repeatedly, and the static lint findings. |
| `autopilot-security-review` | A read-only security reviewer for the pull requests in the repositories you enable it for. It threat-models the diff (authentication and authorization on new endpoints, injection, SSRF, secrets, unsafe deserialization, path traversal, dependency changes and their advisories, multi-tenant data scoping, CSRF/CORS) and posts ONE review comment: findings grouped by severity, each with file:line evidence, an exploit sketch, confirmed or suspected, and a fix. The review is always a COMMENT: it never approves, never requests changes and never merges. |
| `autopilot-set-labels` | Adds and removes labels on an issue or pull request, one atomic request per label. Building block of the Autopilot pack; not meant to be started on its own. |
| `build-workflow` | Build Workflow — create a custom Reliant workflow from a conversation. |
| `conversation` | A general conversation without a project: web and code search, image generation, and no access to the user's machine. |
| `daily-brief` | Your morning brief, in one chat: the questions and approvals waiting on you in every chat, then what needs you today across your Reliant runs, your forge projects in Reliant Cloud (new and regressed errors, firing alerts, slow endpoints, releases and their health, coverage drops, user activity), your GitHub pull requests, your unread email and the next 24 hours of your calendar. Each source is read by a step with no model (your Inbox with list_inbox, the runs with list_runs, Reliant Cloud with its read actions as you, the rest with the GitHub, Gmail and Google Calendar actions on your own connections); a source you have not connected, or Reliant Cloud with no forge project, is one word in the brief, never a failure. The top errors get code facts read the same way: the failing line, the commits of its release that touched it, who owns it, and whether a test covers it. |
| `fix-flaky-test` | Fixes one flaky Go test, the way the owner's policy says: make it deterministic, or delete it. It makes a worktree from the default branch, reads what `reliant forge test flakes` and the quarantine list know about the test (and the flake issue, when one is given), and lets an agent with a credential-free shell fix it. The fix is then verified by running the test 50 times under -race (`go test -run '^<Test>$' -count=50 -race`), plus `reliant forge test flakes gate --full` over every test the change touched. A red verify goes back to the agent with the failures, a bounded number of times, and is reported, never published. A green one removes the test's quarantine entry (`reliant forge test quarantine remove`) in the same change and opens a PR. If the agent concludes the test is worthless, deleting it waits for your approval; once approved, the deletion is published with a `flake:removed` issue carrying the test's body and failure signature. Started by you, never by itself. Needs the project to pin a forge that has `forge test`. |
| `forge-migrate` | Migrate an existing codebase into a Forge project. Distinct from `migrate` (which imports Claude Code/Cursor/Codex config into Reliant) and from `forge-one-shot` (which builds a greenfield app from a conversation). |
| `forge-one-shot` | Build a production Forge app from a conversation, in ONE get-it-right loop: SCOPE → SCAFFOLD → VERIFY GREEN → FAN OUT → SYNTHESIZE → VERIFY. |
| `get-it-right` | Get It Right — for complex brownfield codebases where LLMs paper-mache code on top. The insight: sometimes you need to try and fail to truly understand the codebase. |
| `landing-page` | Build a polished landing page by chaining two get-it-right review loops and ending in a plain handoff agent that serves the page and hands the user a URL. |
| `migrate` | Guided migration workflow for importing useful configuration from Claude Code, Cursor, Codex, or Windsurf into Reliant. |
| `parallel-compete` | 3 agents implement in parallel worktrees, reviewer picks winner or synthesizes. Thread mode: new (isolated context). Each worktree is independent. Apply path: use_winner applies the winner's changes to the project with git apply, synthesize merges best parts. |
| `pipeline-pr` | The PR pipeline's review-and-iterate loop, one run per PR at a time (redesign §6.1). pr.next decides what the PR needs; a reviewer in a fresh read-only session judges the head; a fixer that can only edit addresses the blockers; the scoped check (lint, affected tests, build) runs on its edits outside its session, looping back to the fixer with the failures until it passes or its rounds run out; a passing fix is pushed and the new head is decided again. An approved head goes to the merge queue, whose gate is the only authority for landing. In a repository in shadow mode nothing is written to GitHub: the fix is checked but never pushed, and the actions record what they would have written. Inert until a repository is enrolled and the server's pipeline.enabled switch is on. |
| `pipeline-pr-fix` | The fix loop of the PR pipeline (builtin://pipeline-pr; redesign §6.1, the owner's shape). A building block, not something to start. Each round: - fix: an agent that only edits. Its tools are exactly view, code_context, skill, edit, write and find_replace; nothing is loadable and it cannot spawn (builtin://autopilot-agent, loadable_tools: []). It has no shell, so it cannot run lint, tests, builds or git. - check: a deterministic run node, outside the agent's session and with no credentials, running the repository's scoped check (pr.next builds it from the base branch's pipeline.yaml: the repo's `check` command, else lint, the affected tests and the build) in the same checkout. - checked: pr.checked records the check and answers push, fix (with the failures) or escalate, after fix.check_rounds failed checks (default 3). The loop ends on anything but fix; its `next` is push or escalate. |
| `pipeline-pr-sweep` | The PR pipeline's daily sweep (redesign §6.4, the `pr_sweep` instance). Once a day it looks at every open PR of the project's enrolled repositories for one that fell through the cracks, and acts on each once (sweep.pr@1): - finish: wake builtin://pipeline-pr for it with the reason (a lost or overdue due time, a queue eject nothing acted on, a row its PR's own state left behind); - close: pr.close with the cited evidence (superseded by another PR), never on age alone, and never again for evidence a person overruled by reopening the PR; - ask: pr.needs_person (a person's page that was lost, a draft untouched for two weeks). The run's output is the report of every action. In a repository in shadow mode nothing is written to GitHub; the report shows what would have been. Inert until a repository is enrolled and the server's pipeline.enabled switch is on. |
| `pitch-deck` | Generate an investor pitch deck from a company website with competitive research and founder interview. Includes parallel per-slide write+review pipeline and visual review via puppeteer screenshots + image attachments. |
| `raise-coverage` | Raises one Go package's test coverage to a target, with tests that assert behaviour. It makes a worktree from the default branch and measures the package first (its tests, recorded with `reliant forge test capture`, read back with `reliant forge test coverage <path> --json`). Then, each round, an agent with a credential-free shell writes tests; the package's tests must pass and reach the target; `reliant forge test flakes gate` runs every new or edited test three times; and a reviewer agent reads each new test and rejects any that only execute lines (no assertion, or nothing but an error check). A failure of any of those goes back to the author, for at most max_iterations rounds. Reaching the target opens a PR with the coverage before and after and what each test asserts. Missing the target with real gains still opens one, labelled `coverage:partial`. Started by you, never by itself. Needs the project to pin a forge that has `forge test`. |
| `release-guard` | When a release fails its health verdict in an environment (`reliant forge obs check` judged it worse than the release before it), investigates the regression and proposes a rollback. It never rolls back on its own. |
| `review-agent` | The body of a `type: review` node, owned by the engine. Do not reference it directly: declare a review node (type: review, role: reviewer), which runs this in a fresh session and turns its response into the node's verdict. |
| `scope-conversation` | Reusable scoping conversation sub-workflow. |
| `structured-agent` | Agent that requires structured output via response tool. Unlike builtin://agent which returns once the model is done (stop_reason), this loops until the response tool is called. If LLM responds without tools, a reminder is injected. Access output via output.response (structured data) and output.completed (boolean). |
| `vuln-patch` | Patches the vulnerabilities forge found in an env's release and opens ONE pull request with the fix. It makes a worktree from the default branch and runs `reliant forge vuln patch <env> --no-pr --verify --json`, which bumps each vulnerable dependency, base image or Go toolchain to its fix with the ecosystem's own tool and runs the project's gate. When that bump breaks the build or the tests, or a finding has no deterministic route, a restricted agent (a shell with no credentials, nothing loadable) takes over in the same run, for at most max_agent_iterations attempts; after each one the workflow itself checks that no test was deleted or skipped, the verify command passes and `reliant forge vuln scan . --json` no longer reports the targeted findings. The pull request opens only when that holds: a red patch ends the run failed, with the agent's summary, and opens nothing. git_publish pushes a vuln-patch/ branch (never the default branch, never a force). Never merges. |
| `vuln-patch-agent` | The agent half of vuln-patch: a building block, not something to start. A restricted agent (the autopilot-agent loop: a shell with no credentials, nothing loadable) finishes a vulnerability patch that `reliant forge vuln patch` could not: it fixes the build or tests the bump broke, or applies a bump the patcher had no deterministic route for. After every attempt the workflow itself, not the agent, checks the result with no credentials: no test file changed and no skip or exemption added, the verify command passes, and `reliant forge vuln scan . --json` no longer reports any targeted finding. It stops when that check passes, when the agent reports blocked, or after max_iterations attempts. It never commits, pushes or opens anything: vuln-patch does that, and only when `passed` is true. |


## Node Types

> Auto-generated from `reference.ListNodeTypes()` / `reference.GetNodeType()`. Use `get_schema(name="<type>")` for full field documentation.

### Common Fields (all nodes)

| Field | Type | Description |
|-------|------|-------------|
| `type` | string | Node type (required) |
| `id` | string | Unique node ID (required) |
| `condition` | CEL | Skip if false; on join nodes: `all` or `any` |
| `thread` | ThreadConfig | Thread mode: `inherit`, `new`, `fork` |
| `timeout` | string | Override timeout (e.g., `5m`) |
| `save_message` | SaveMessageConfig | Auto-save message after completion |

### Available Types

| Type | Description |
|------|-------------|
| `action` | Run an integration action (for example an HTTP request) |
| `approval` | Pause workflow execution for user approval |
| `ask_question` | Pause workflow execution to ask the user a question |
| `call_llm` | Send a prompt to a language model and get a response |
| `compact` | Conversation context to reduce token usage |
| `compute` | Named values from CEL expressions: no model, no shell, no worker round trip. Each output is {{ expr }} (or a literal); a value that is exactly one {{ }} keeps its type. Read them as nodes.<id>.<name>. Outputs cannot read each other: chain two compute nodes when one feeds the next. A failing expression fails the node. Use it for deterministic logic (labels, sizes, expiry, parsing a node's JSON stdout) instead of a script |
| `create_worktree` | Create a git worktree for isolated development |
| `execute_tools` | Run the tool calls an upstream Call LLM step returned |
| `git_publish` | Commit a worktree's changes and push them to a feature branch. Refuses the default branch, protected branches, main, master and release/*, and any branch outside the allow list; refuses a fork head; never force-pushes, unless force_with_lease names the exact commit the remote branch must still be at. Nothing to commit is not an error (pushed is false). The credential is used for this one push and never reaches a shell, a file or the environment. Pair it with shell credentials: none |
| `invoke_tool` | Run one tool you pick, with parameters you set; no LLM involved |
| `join` | Wait for parallel branches to complete before continuing |
| `loop` | Execute a sub-workflow in a loop with conditions |
| `review` | A read-only reviewer agent, in a fresh session, that returns a structured verdict |
| `router` | Route to a workflow or node based on LLM classification |
| `run` | Execute a shell command |
| `save_message` | Save a message to the conversation thread |
| `workflow` | Invoke an agent or sub-workflow |


## Input Types

> Auto-generated from `reference.ListInputTypes()` / `reference.GetInputType()`. Use `get_schema(name="<type>")` for full documentation.

| Type | Description |
|------|-------------|
| `any` | Generic input accepting any JSON value |
| `array` | Generic array input |
| `attachments` | File attachment input |
| `boolean` | Boolean toggle input |
| `enum` | Dropdown with predefined values |
| `group` | Input group for organizing related inputs with preset matching |
| `integer` | Whole number input with optional min/max |
| `integration` | Value an integration defines, written type: <integration>.<type> (for example github.repository); multi makes it a list |
| `message` | Primary user message/prompt input |
| `model` | Model selector dropdown |
| `number` | Decimal number input with optional min/max |
| `object` | Structured object with JSON Schema validation |
| `preset` | Dynamic preset picker filtered by tags |
| `string` | Text string input with optional validation |
| `tools` | Tool selector input |


## Workflow Structure

> Auto-generated from `generated/docs-source/reference/workflow-schema.md`.

## Workflow

Defines a complete workflow with nodes, edges, inputs, and outputs.

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `name` | string | Yes | - |
| `nodes` | Node[] | No | *Use get_schema(name="<type>") for node type details (e.g. "call_llm", "router").* |
| `edges` | Edge[] | No | *See Edge type below.* |
| `description` | string | No | - |
| `inputs` | map[string]Input | No | *Use get_schema(name="<type>") for input type details (e.g. "string", "enum", "model").* |
| `outputs` | map[string]string | No | *CEL expressions mapping output names to values. Use get_cel_reference for CEL syntax.* |
| `presets` | PresetsConfig | No | - |
| `entry` | string[] | No | - |
| `api_version` | string | No | - |
| `daemon` | CelDaemonSelector | No | *Which machine runs the workflow's tools: a kind (`local`, `cloud`, `any`), a machine name, a DaemonSelector, or a CEL template producing either. A node's own `daemon:` wins over this, and this wins over the chat's or automation's machine. `{pool: <name>}` places the run once on one member of a machine pool instead of pinning one machine. See DaemonSelector below.* |
| `resume_node` | string | No | - |
| `transition_to` | string | No | - |
| `triggers` | WorkflowTrigger[] | No | *WHEN the workflow runs: a list of {name, description, one source (schedule \| webhook \| integration \| workflow_event), filter (raw CEL over `trigger`), inputs (templates over `trigger`), prompt (template over `trigger`: the message each run starts from)}. Declaring one fires nothing; the user enables it in the app. See the workflow-builder skill's Triggers section.* |
| `title` | string | No | - |
| `hidden` | boolean | No | *A building block other workflows ref: true keeps it out of every picker and default listing while it stays resolvable by ref. With automation_only too, it is an automation's internal step and is listed nowhere. Unset means the workflow is listed.* |
| `automation_only` | boolean | No | *The Chat trigger turned off: true keeps the workflow out of chat pickers and refuses a chat start of it. Its triggers start it, and so does a deliberate start by hand: Run now, `reliant workflow run`, an agent's start_run, or a builder test run. Unset means a chat can start it.* |
| `concurrency` | WorkflowConcurrency | No | *Bounds trigger-launched runs: {max_running: N} (later firings wait, FIFO), {per_member: K} (K per machine of the trigger's pool), {max_running_per_key: N, key: ...} (N per key, e.g. one run per pull request), or a combination, optionally waiting: latest (only the newest waiting firing per key survives; older ones are recorded skipped, "superseded", never failed), key (a template over `trigger` grouping firings) and priority (a CEL integer over `trigger`: waiting firings run highest first). See WorkflowConcurrency below.* |
| `on_failure` | Workflow | No | *A finally-style handler: an inline graph ({entry, nodes, edges}) that runs once when a run FAILS (an unhandled node error, an agent that never produced its required response, a node that declares outcome: failure). Never when the run completes, pauses or is cancelled. Its nodes read `failure.{node_id, node_path, error, error_code, attempt}`, `inputs`, and the `nodes` outputs the run produced (guard them with `.?`). The run still ends FAILED; an error in the handler is logged and never recursive. To release something however the run ends, cancel included, use `finally`.* |
| `finally` | Workflow | No | *A handler for however a run ends: an inline graph ({entry, nodes, edges}) that runs once when a run completes, fails (after on_failure) or is cancelled. Never when it pauses or hands off to a successor run. Its nodes read `run.status` ('completed' \| 'failed' \| 'cancelled'), `failure.*` (empty unless the run failed), `inputs`, and the `nodes` outputs the run produced (guard them with `.?`). It cannot change how the run ended; an error in it is logged and never recursive. Release leases, claims and labels here.* |
| `requires` | WorkflowRequirements | No | *What a run needs from outside its definition, checked after its machine is up and before its first node: {tools, integrations, repos}. A run missing anything fails at once, naming every missing item with its fix. See WorkflowRequirements below.* |
| `secrets` | map[string]SecretDeclaration | No | - |
| `permissions` | string[] | No | - |
| `attention` | WorkflowAttention | No | *Explicit human-attention incident correlation for root unattended launch runs, independent of lifecycle and outcome. Absent preserves legacy behavior. See WorkflowAttention below.* |
| `check` | WorkflowCheck | No | *A GitHub check run the engine owns, one per run an event trigger fires, written as the Reliant App: queued when the firing is recorded, in_progress when the first node starts, and concluded on every ending (success, failure, cancelled, timed_out; never neutral or skipped). `check: <name>` or {name, repository, head_sha, output, timeout}. See WorkflowCheck below.* |
| `observe` | NodeObserve | No | *The default observe block for every node of this graph ({attributes, events, metrics}, templates over each node's `output` and `node`), merged with a node's own: attributes by key and metrics by name (the node wins), events concatenated. Not inherited by sub-workflows. See the nodes reference, Observability. This release reads and validates it and records nothing yet.* |
| `timeout` | string | No | *Bounds a run, as a literal Go duration more than zero and at most 168h (7 days), e.g. `timeout: 3h`, counted from the run's start and across continue-as-new; it keeps counting while the run is paused or waits for an approval, a question, a machine or capacity. When it passes the run is stopped like a user stop and ends FAILED with "run timeout <d> exceeded" (failure.error_code `run_timeout`); on_failure and finally still run, outside it. Only the run's root workflow's applies. Unset: no bound.* |
| `placement` | WorkflowPlacement | No | *How the workflow's runs queue for a slot on a machine pool, the disk a member needs to take one, and how they share its CPU once placed: {priority: <int \| CEL>, cpu_weight: <int>, tier: <name>, min_free_disk: <size \| CEL>, disk_per_run: <size>}, at least one. priority orders runs of EVERY workflow sharing the pool (concurrency.priority orders only this workflow's own waiting firings). See WorkflowPlacement below.* |
| `approval` | WorkflowApprovalPolicy | No | *Who may decide the run's approvals (Reliant Engine): `approval: {decider: end_user}` (the default: today's rules, and a Reliant Engine run's end user decides through Engine with an end-user session token) or `{decider: org_member}` (for high-risk steps: a live member of the run's organization decides, signed in to the Reliant app; Engine refuses its end users). Only the run's root workflow's applies.* |
| `carry` | map[string]string | No | - |
| `carry_version` | string | No | - |
| `memory` | WorkflowMemory | No | - |

## Edge

Connects a source node to destination(s) with conditional routing.

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `from` | string | Yes | - |
| `cases` | EdgeCase[] | No | - |
| `default` | string[] | No | - |

## EdgeCase

Defines one conditional routing path from an edge.

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `to` | string[] | No | - |
| `condition` | string | No | - |
| `label` | string | No | - |

## Scenario Testing

Test workflows by simulating LLM and tool responses without making real API calls.

> Auto-generated schema details from `generated/docs-source/reference/scenario-schema.md`.

### Scenario fields

Scenario defines a complete test case for a workflow.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `name` | string | Yes | Name uniquely identifies this scenario. Required. |
| `apiVersion` | string | No | ApiVersion specifies the schema version. Optional, for future compatibility. |
| `description` | string | No | Description documents what this scenario tests. |
| `events` | SimulatedEvent[] | Yes | Events lists the simulated events in execution order. Required. |
| `expect` | Expectation | No | Expect defines the expected outcome and assertions. Optional. |
| `inputs` | object | No | Inputs overrides workflow inputs for this scenario. Optional. |
| `trigger` | TriggerFiring | No | Trigger starts the run the way one of the workflow's declared triggers |
| `start_at` | string | No | StartAt begins execution at a specific node instead of the entry point. Optional. |
| `state` | map[string]object | No | State pre-populates node outputs before execution. Optional. |
| `previous` | object | No | Previous is what the activation's previous run saved, for a workflow |

### Event fields

SimulatedEvent represents a single mocked event in a test scenario.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `node` | string | No | Node targets a specific node using dot-notation for qualified IDs. |
| `output` | object | No | Output is the raw mock output (mutually exclusive with Type). |
| `type` | string | No | Type specifies the event type for automatic conversion. |
| `text` | string | No | Text is the LLM response text (for type: llm_response). |
| `tool_calls` | SimToolCall[] | No | ToolCalls are tool invocations from the LLM (for type: llm_response). |
| `tool` | string | No | Tool is the tool name (for type: tool_result). |
| `tool_output` | object | No | ToolOutput is the tool execution result (for type: tool_result). |
| `is_error` | boolean | No | IsError marks a tool_result as failed (for type: tool_result). |
| `black_box` | boolean | No | BlackBox mocks a loop or workflow node AS A UNIT: its body is not |

### Expectation fields

Expectation defines what to verify after a scenario runs.

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `outcome` | string | No | Outcome specifies whether the workflow should complete or error. |
| `reached` | string[] | No | Reached lists nodes that must be scheduled during the scenario (completed, skipped, or errored). |
| `not_reached` | string[] | No | NotReached lists nodes that must NOT be scheduled during the scenario. |
| `completed` | string[] | No | Completed lists nodes that must have executed successfully. |
| `skipped` | string[] | No | Skipped lists nodes that must have been skipped due to a false condition. |
| `error_contains` | string | No | ErrorContains specifies a substring that should appear in the error message. |
| `error_node` | string | No | ErrorNode specifies which node should produce the error. |
| `node_outputs` | map[string]object | No | NodeOutputs specifies expected output values for specific nodes. |
| `outputs` | object | No | Outputs specifies expected values for the workflow's declared outputs. |
| `messages` | object | No | Messages asserts on the messages the run saved to the thread, keyed by |
| `on_failure` | OnFailureExpectation | No | OnFailure asserts on the workflow's `on_failure` handler: whether it ran |
| `finally` | FinallyExpectation | No | Finally asserts on the workflow's `finally` handler: whether it ran and |
| `carry` | object | No | Carry asserts on what the run saved with the workflow's carry: each |

### Targeting Nodes

The `node` field on events targets specific nodes by ID:

- **Top-level nodes**: `node: "call_llm"`
- **Inner loop nodes**: `node: "loop_id.inner_node_id"` (dot-separated)
- **Inner workflow nodes**: `node: "workflow_id.inner_node_id"` (for `type: workflow` with `inline:`)
- **Nested structures**: `node: "outer.inner.node_id"`

Scenarios run on the real workflow runtime; only activities (LLM calls, tool execution, …) are mocked. Inline loops and inline workflow nodes always execute their inner nodes, evaluating conditions and tracking skipped nodes by qualified ID.
A ref-based node (`ref: builtin://agent`) is black-boxed by default: an event on the node itself (`node: "review"`) supplies its whole output. If the scenario targets qualified inner nodes (`node: "review.agent_loop.call_llm"`), the referenced workflow executes for real instead. A loop node can be black-boxed the same way with `black_box: true` — the event then supplies the loop's aggregate output (`_results`, `_iterations`, declared outputs).
Events are always keyed by node path, never by ref URL: `node: "builtin://agent"` is a validation error.

**Event matching:**
- Events with a `node` field are matched to that specific node
- Events without a `node` field are consumed sequentially in order
- Multiple events with the same node are consumed in order per-node (use for multi-iteration loops)

### Event Types

| Type | Description | Required Fields |
|------|-------------|-----------------|
| `llm_response` | Simulate a Call LLM node returning text and/or tool_calls | `text` or `tool_calls` |
| `tool_result` | Simulate an Execute Tools node returning one tool's result; add `is_error: true` for a failed call | `tool`, `tool_output` (`output` is accepted as a shorthand) |
| (none) | Any other node: `output` is the node's whole output, checked against its output schema (an approval's `status`, an ask_question's `response`, a run's `exit_code`) | `output` |

### Use the raw `output:` form, not `type:`

Every event needs either `output:` (a raw activity output map) or `type:` (a convenience wrapper
like `llm_response`/`tool_result` that gets converted into one). **Write `output:` directly.** It is
the form nearly every builtin scenario (`internal/workflow/builtin/<workflow>/scenarios/`, which CI runs) uses, and it is
the only form that exposes real activity field names — `response_data`, `thread_token_count`,
`has_feedback`, `tool_results` — which you need for routing and compaction scenarios and which the
`type:` wrapper hides.

### `completed:` proves a node ran — `reached:` does not

`reached:` passes for anything **scheduled**, including a node skipped by a false condition — per
the field doc above, it covers nodes "completed, skipped, or errored." So `reached: [handler]`
is satisfied even when `handler` never actually executed. **If a scenario is meant to prove a
branch executed, assert `completed:`, not `reached:`.** This is the single most common way a
scenario passes without testing what its author intended.

A node can legitimately land in both `completed:` and `skipped:` across one run — e.g. a
loop-body node that runs on iteration 0 and is skipped on iteration 1. Real example, from
`internal/workflow/builtin/get-it-right/scenarios/stuck_feedback_rereviews_without_reimplementing.yaml`:

```yaml
expect:
  outcome: completed
  reached:
    - attempt.implement   # scheduled at least once — true either way, proves nothing about iteration 1
  skipped:
    - attempt.implement   # the assertion that actually proves iteration 1 skipped it
```

Node state is a set of facts about the whole run, not a single verdict per node.

### Example scenario

Verbatim from `internal/workflow/builtin/agent/scenarios/compaction_at_default_threshold.yaml`, run against `builtin://agent`.
It exercises a tool call whose output crosses the compaction token threshold, so the `compact`
node runs before the loop's next iteration:

```yaml
name: compaction_at_default_threshold
description: Token count exceeds the default compaction threshold after tool execution, compact node runs
inputs:
  mode: auto
events:
  # LLM requests a tool that returns lots of data
  - node: agent_loop.call_llm
    output:
      message:
        role: assistant
        text: "Let me read a large file."
      response_text: "Let me read a large file."
      tool_calls:
        - id: call_0
          name: view
          input: '{"file_path":"/path/to/large/file.go"}'
  # Tool returns with token count above the 185000 default threshold
  - node: agent_loop.execute_tools
    output:
      message:
        role: tool
        text: ""
      tool_results:
        - tool_call_id: call_0
          content: "Very large file content..."
      thread_token_count: 200000
  # Compact node runs due to high token count
  - node: agent_loop.compact
    output:
      message:
        role: assistant
        text: "Context compacted successfully."
  # Next iteration: LLM provides final response
  - node: agent_loop.call_llm
    output:
      message:
        role: assistant
        text: "Here's the analysis of the large file."
      response_text: "Here's the analysis of the large file."
      tool_calls: []
expect:
  outcome: completed
  reached:
    - agent_loop
    - agent_loop.call_llm
    - agent_loop.execute_tools
    - agent_loop.compact
  not_reached:
    - agent_loop.approval
```

Notes on this example, all load-bearing:

- `inputs:` overrides workflow inputs for just this scenario (here, selecting `mode: auto` to skip
  the approval node).
- `not_reached:` is the primary way to prove a conditional path was actually SKIPPED, not just that
  the scenario didn't happen to visit it — assert it on every branch you didn't take.
- The loop node itself (`agent_loop`) belongs in `reached` alongside its children — a loop that never
  entered its body wouldn't reach `agent_loop.call_llm` either.
- Field names on `output:` are the real activity output fields for that node type: `call_llm` gives
  `message`, `response_text`, `tool_calls`, `token_count`; `execute_tools` gives `tool_results`,
  `response_data` (structured output keyed by response-tool name), `thread_token_count`;
  `ask_question` gives `has_feedback`. Use `get_schema(name="<node_type>")` for the full field list of
  any node type before guessing at output shapes.

### Asserting workflow outputs with `outputs:`

`outputs:` checks the workflow's declared outputs (as opposed to `node_outputs:`, which checks a
specific node's raw activity output). Keys support dotted paths into structured values, and matching
is partial — only the paths you list are checked. Verbatim from
`internal/workflow/builtin/structured-agent/scenarios/happy_path.yaml`:

```yaml
expect:
  outcome: completed
  reached:
    - agent_loop
    - agent_loop.call_llm
    - agent_loop.execute_tools
  outputs:
    response.choice: "complete"
    response.value: "Task completed successfully. The analysis shows positive results."
    completed: true
```

### Where scenario files live

A project workflow's scenarios live in `.reliant/workflows/<slug>/scenarios/`, **one scenario per
file**, where `<slug>` is the workflow's `name:` as a slug — not its file name. `blog.yaml` declaring
`name: blog-content-pipeline` keeps its scenarios in `blog-content-pipeline/scenarios/`:

```
.reliant/workflows/
  blog.yaml                          # name: blog-content-pipeline
  blog-content-pipeline/scenarios/
    drafts_from_brief.yaml           # one scenario; its name: defaults to the file stem
```

The app indexes exactly this layout, and `reliant workflow scenario run` /
`reliant workflow scenario list` read it the same way, so a scenario the CLI runs is one the app lists.
A file holding several scenarios (`---`-separated, or a `scenarios:` list) is an error: the app
identifies a project scenario by its file. The retired layouts — `scenarios/<file>/` and
`<file>_scenarios.yaml` — are an error naming where each file belongs.

The same rule addresses sub-workflows: `ref: project://blog-content-pipeline` names the workflow by its
`name:`, never its file name, in a run, in a scenario and in `reliant workflow validate` alike.
`validate` follows every `project://` ref transitively and reports a broken one with the whole chain
(`a.yaml → project://b → project://c: no project workflow is named "c"`) — and a ref cycle as an error.

The builtin workflows keep their scenarios in this same layout
(`internal/workflow/builtin/<workflow>/scenarios/`), embedded in the binary;
`reliant workflow scenario run --include-builtins` runs them alongside the project's.

### Reading `run_scenario` output

`run_scenario` reports, in order:

- **Status and outcome** — `✓ PASSED`/`✗ FAILED`/`⚠ ERROR`, plus actual vs. expected outcome when they
  differ.
- **`completed:` and, if any, `skipped:` and `errored:`** — every node broken out by its actual
  execution state, not merged into one "reached" list. A node showing under `skipped:` when you
  expected it to run, or absent from `completed:` entirely, tells you which fix to make: "never
  scheduled" means a routing/edge problem, "skipped" means the node's own condition was false.
- **Error details** — for a workflow-level error, the failing node, step, message, and (if the failure
  was a condition evaluation) the CEL expression itself.
- **Warnings**, under "Warnings — this run may not have tested what you think" — printed even on a
  PASS. See the next section; do not skip a warning just because the run went green.
- **Failed expectations** — on a FAIL, each mismatch (e.g. a node in `not_reached` was actually
  scheduled) annotated with that node's actual state, e.g. `[handle_question was skipped]`, so you
  don't have to cross-reference the completed/skipped lists yourself.
- **Workflow outputs and node outputs** — the actual values, truncated, so you can see what to assert
  against without a second run.

### Warnings: a PASS can still test nothing

Two warnings print even when the scenario passes, because a passing assertion can coexist with a run
that never exercised what its name claims to test:

- **Black-boxed sub-workflow** — `type: workflow` with a `ref:` (not `inline:`) executes as one
  opaque unit unless the scenario targets its internals with qualified node ids. If nothing in
  `events:` or `expect:` uses `<node_id>.<inner_id>`, the sub-workflow's output came straight from
  your scenario's mock and none of its own logic ran. Fix: mock its internals directly, e.g.
  `node: research.search`, or accept that this scenario only tests the caller's wiring and say so
  in the description.
- **Unmocked node router defaulted to `candidates[0]`** — a `type: router` node in node-routing mode
  (`router.nodes` set) that never receives a mocked `selected_node` silently falls back to its
  first candidate. A scenario can pass while asserting nothing about which branch was chosen. **If
  you are testing routing, you must mock the router explicitly** — otherwise the scenario proves
  nothing about the routing decision, no matter what its name says. Fix, verbatim from
  `internal/workflow/builtin/pitch-deck/scenarios/start_from_research.yaml`:

  ```yaml
  events:
    - node: classify
      output:
        selected_node: research_competitors
        reasoning: "Website analysis already exists — run the research phase."
  ```

  A corpus survey found 96 of 159 scenarios (60%) black-box at least one sub-workflow, and 27 (17%)
  have a silently-defaulted router — including scenarios whose names (e.g.
  `implement_only` or `plan_only`) assert a routing outcome `classify` never actually made.
  Don't let this happen to your scenario: if the point is "task X gets classified as Y," mock `classify`.

### Responding to a black-box warning: three options, pick deliberately

You have three ways to respond, and the warning itself cannot tell you which is right — that judgment
call is why the flag exists:

1. **Make it transparent.** Add an event (or an `expect:` reference) targeting a node STRICTLY
   INSIDE the ref with a qualified id, e.g. `node: research.search`. This is the right move whenever
   the sub-workflow's own logic — its routing, its loop exit condition, an expression evaluated inside
   it — is part of what this scenario is supposed to prove.
2. **Declare it intentional with `black_box: true`.** Add the flag to the event targeting the node
   itself. This is the right move when the sub-workflow is genuinely not what this scenario tests —
   e.g. mocking `builtin://agent` to test the pipeline stages around it — and you want the aggregate
   output without paying for a full simulated agent loop.
3. **Leave the warning.** If the scenario cannot reasonably be converted (e.g. it predates this
   convention and reworking it is out of scope), leaving the warning stand is better than converting it
   incorrectly. Do not silence it with `black_box: true` just to make the warning go away — see below.

`black_box: true` is a claim about INTENT, not a way to quiet the output. Setting it does not
change what ran; it tells the tool you already knew the body wouldn't run and that's what you meant.
The node genuinely does not execute, so anything inside it — every inner condition, loop, and
expression — is untested by this scenario, same as before you added the flag. Reach for it only when
you have actually decided the body is out of scope, never as a reflex to a warning you have not read.

Concrete precedent for why the distinction matters: `parallel-compete.yaml`'s parallel loop body
referenced `iter.item.num`, which never resolved at runtime — the loop's own iteration binding was
broken. No scenario noticed, because every one of them black-boxed the loop as a unit (mocking its
aggregate `_results`/`_completed` output) instead of letting the body execute, so the failing
expression was never even compiled. The bug shipped to production and stayed invisible in a fully
green corpus. Loop bodies now execute by default for exactly this reason — this is the one case where
opting back in with `black_box: true` needs a real reason, not a reflex.

Real example, verbatim from `internal/workflow/builtin/pitch-deck/scenarios/start_from_research.yaml`,
declaring a parallel loop black-box deliberately because the scenario tests the caller's aggregation of
per-slide results, not the per-slide pipeline itself:

```yaml
- node: slide_pipeline
  # Deliberate black box: this scenario mocks the parallel loop's AGGREGATE
  # result (_results/_completed) rather than exercising the per-slide body.
  # Loop bodies execute by default; this opts out explicitly.
  black_box: true
  output:
    _completed: 1
    _failed: 0
    _parallel: true
    _results:
      "01-hook.md":
        response_text: "Wrote hook slide."
```

The same flag applies to a ref-mode `type: workflow` node: set `black_box: true` on the event
targeting the node itself (not an internal qualified id) to declare its opacity intentional and
silence the warning for that node.

### Best practices

- **Aim for 3+ scenarios per workflow** — cover the happy path, error cases, and edge cases
- **`outcome:` accepts three values** — `completed`, `error` (workflow terminated with an error;
  pair with `error_contains`/`error_node`), and `failed` (e.g. validation failure, distinct from a
  runtime error)
- **Use `completed:` to prove a branch ran, not `reached:`** — see above; `reached:` also passes
  for skipped nodes
- **Test routing logic by mocking the router** — `reached:`/`completed:` on the destination node
  proves nothing if the router itself defaulted; read the warnings section
- **Test loop termination** — verify loops exit correctly (both via `while` condition and max iterations)
- **Test skipped nodes with `skipped:`**, not `not_reached:` — a node can be scheduled and skipped
  (`reached`/`skipped`) or never scheduled at all (`not_reached`); they are different failure modes
- **Use `start_at`** — to test specific sections of complex workflows without simulating the entire flow
- **Use `state`** — to pre-populate node outputs when testing downstream logic
- **Name scenarios descriptively** — e.g., `error_handling_api_failure` not `test_3`
- **Try to break it** — simulate unexpected LLM responses, tool failures, and edge cases. Finding bugs in scenarios is much cheaper than finding them during a real 1-hour workflow run.

## References

- Use `get_cel_reference` for the complete, auto-generated CEL reference
- Use `get_schema(name="<type>")` for full field docs on any node type, input type, or shared type
- Use `list_workflows` to find real-world examples and established patterns
