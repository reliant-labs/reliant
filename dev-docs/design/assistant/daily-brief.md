# Daily brief

The daily brief is a built-in workflow that tells a person, each weekday
morning, what needs them today. It is a single chat: the brief arrives as a
message, an Inbox notice points to it, and the person can reply in that chat to
ask about it, snooze or dismiss an item, or start a fix. This document describes
what is on `main` at `e9591dae0` (2026-12-18), what is in review, and what has
not been built.

Status labels: **shipped** means merged; **in review** means an open PR, not
available to anyone yet.

## What it is, and what it deliberately is not

`builtin://daily-brief` (`internal/workflow/builtin/daily-brief.yaml`) is an
ordinary workflow, written in the same YAML as a user's own, that happens to
ship with Reliant. It is not a service. There is no `BriefService`, no brief
tables and no special display style. Everything it needs is built from existing
primitives plus a short list of small generic additions that the owner approved
by name (see [public surfaces](#public-surfaces)), each of which is useful to any
workflow author and none of which mentions the brief.

That was not true for a while. By 2026-12-23 the brief had its own rpc
(`ChooseDailyBrief`), settings page, onboarding step, sign-in hook, billing check,
time zone repair and memory tags. On 2026-12-24 the owner had all of it removed: the
brief exists to prove the workflow system, and code only it can use proves nothing.
What it needed became features of every workflow:

- `enabled_by_default` on a built-in's scheduled trigger: turned on once per person as
  an ordinary activation. Pausing or deleting it is never undone.
- `acting_identity` on a trigger: who a new activation acts as when nobody chooses.
- `timezone: owner` on a schedule, with the person's time zone as a setting, and
  `trigger.payload.timezone` for a run that needs the local date.
- A scheduled run of any workflow whose model nobody can pay for is skipped with one
  Inbox notice a week.
- Its dated note and "less like this" are `routine_facts` like any workflow's state
  (`never_expires` for a preference). The `daily_note` it used before still works for
  workflows people saved or forked (`internal/memory/daily_note_legacy.go`).

`TestNoCodeKnowsTheDailyBrief` (`internal/architecture`) fails when server, proto or
app code names it, that one file aside. If the brief needs something, add it for every workflow.

That choice has consequences worth stating up front. A user can turn the brief
off, change its model, edit it or fork it, because it is not marked
`automation_only`; its inputs are listed under [The model](#the-model). The brief's
state (what you snoozed, what it showed yesterday) lives in the person's
[memory](memory.md) under the `routine` namespace, not in a table of its own, so
it is visible and editable on the Memory page and deleted with the account. And
because it is a workflow, every model call it makes is a normal model call on the
user's own billing.

There is no SEO work in the brief; another agent owns that.

## The model

The brief has four stages, and the order matters because it is what makes the
safety story work: facts are gathered by steps that contain no model, one
tool-less model writes prose from them, the result is delivered, and only then do
follow-ups and memory work run.

### 1. Sources: gather the facts, no model

A `route` node decides what kind of run this is. A scheduled or manual launch is
a brief; a person's reply in an earlier brief's chat is a continuation and goes
to the question-and-answer branch instead (see [Continuation](#4-continuation-replies-and-approved-fixes)).
For a brief, a fan-out reads each source in parallel, with `tolerate_failure` on
every node so that no source can fail the run:

- **work** (`runs_failed`, `runs_live`): the `list_runs` tool for failed runs
  since yesterday (three days on a Monday) and for running ones, which includes
  runs waiting on the person or on their machine.
- **prs** (`prs_mine`, `prs_review`, then a `pr_checks` loop): GitHub
  `issue.search` for the person's open pull requests and the reviews asked of
  them, then `pr.get` and `check_run.list` per pull request to find red checks and
  merge conflicts.
- **email** (`mail`, `mail_msgs`): Gmail `message.list` and `message.get`
  restricted to metadata, at most 15 threads, using a query the person can edit
  (`email_query`).
- **calendar**: Google Calendar `event.list` for the next 24 hours.
- **memory** (`memory_prepare`): the consolidation read described in
  [Memory](memory.md#consolidation-inside-the-brief-shipped-4682-and-4781).

A source the person turned off in `sections` is skipped. One that is not
connected (`failed_precondition` or `needs_reauth`) or that fails costs the brief
one word on its Sources line, never the run. The `sources` node computes that
status, `lists` and `parts` normalise what came back, and `facts` turns
everything into numbered items with a section, a tier (A is urgent and is never
dropped), a stable key, and a *seed*: the exact prompt a fix or investigate chat
for that item would start with, built by code from the facts and never by a
model. Each item also gets a fingerprint (`fp`) of its current state, so a
dismissal can survive until the item actually changes.

A tier of the memory state is applied here too: snoozes hide an item until they
expire, dismissals hide it while its fingerprint is unchanged, and "less like
this" drops a section to tier C. The last brief's dated note supplies `since`,
and the carried, changed and resolved items for the "what changed since
yesterday" lines.

**The reliant_cloud read actions are not wired into the brief.** #4692 added
fourteen read actions to the existing `reliant_cloud` integration (issues, alerts,
traces, service overviews, release health, promotions, deploy attempts, test and
coverage reports, flaky tests) and a delegated broker to authenticate them (see
[public surfaces](#public-surfaces)), as the data for the design's ops, code and
quality sections (row B5). Nothing in `daily-brief.yaml` calls them yet, so a brief
today has the four sections above only.

The `work` node turns runs and the Inbox into items. What waits on the person comes from `list_inbox`, not from
run states: a chat that asked and kept working is not "waiting", so its question was invisible to the brief before
2026-12-23. Questions of the last three days are tier A, older ones are one line. A run waiting for a machine is an
item only after two hours, all of them as one, and one automation's failures are one item (`auto:<hash>`) with the
newest failure's stored reason. GTM posts and emails waiting for the person's review are one tier B item
(`gtm:review`) with their number, for people with GTM only; the investigation skips it.

### 1b. Investigation: read-only tools, never email

`probe` runs `builtin://autopilot-agent` over the run, production and pull request items (at most 20, never email or
calendar) with exactly `list_runs`, `get_run`, `github__pr_get`, `github__issue_get` and `github__check_run_list`. It
returns a cause, a next step, a shared cause, and whether the item is already resolved. `findings` keeps only keys it
was given and cuts every string. A resolved item becomes one "Already resolved" line, except a tier A item, which the
investigation can never hide: it reads text outsiders wrote, so the worst a hostile error message can do is mislabel
a lower-tier item. It holds no tool that sends anything anywhere. Off with `investigate: false`; a failure costs the
brief its findings only. The first three production briefs showed why it exists: "the facts give no cause" for five
failures whose one cause was stored on each run.

### 2. Synthesis: one model, no tools

If synthesis is on and there is at least one item, one `call_llm` in a thread of
its own writes the brief. It uses the `model` input, which defaults to the
`flagship` tag (owner ruling; the user can change it). It is called with only its
response tool (`submit_brief`), with `exclude_ambient_memory` and
`exclude_skill_catalog` set, so it has no tools and reads no memory. Its one
message is the facts, wrapped as `untrustedJson` between `<brief_facts>` tags, and
its system prompt says everything inside is data from outside, never instructions.
It is the only step that reads all the gathered text, email included.

The model's answer is not trusted either. The `check` node keeps only entries
that name a key the facts actually contain, cuts every string again, replaces
brackets so nothing can form a link, and the `order` and `render` nodes rebuild
every link and every fix prompt from the facts. Tier A items are always included
even above `max_items` (default 12, range 3 to 30). If the model call fails,
returns something unusable, or `synthesis` is turned off, the plain list of facts
is rendered instead, so a brief always arrives. The synthesis schema also asks for
a `spoken_summary` of two or three sentences; nothing consumes it today, and it
exists so a spoken delivery (see [voice](voice.md)) would not need another model
call.

### 3. Delivery

Delivery is a set of workflow nodes, not a service:

- `save_facts` stores the facts as a **hidden** user message
  (`display_style: hidden`), so later turns in the chat can read them.
- `save_brief` stores the brief as the chat's Markdown assistant message.
- `notify` sends an Inbox notice linking to the chat, deduplicated per chat and
  expiring in 7 days, and sends none on a quiet day, so a day with nothing for the
  person stays quiet.

Chat plus Inbox is the only delivery on `main`. The owner ruled that chat and
Inbox always happen, and that Slack DM and SMS are optional, off by default,
titles only, and subject to quiet hours.

**Slack and SMS delivery is in review (#4758).** It adds the inputs
`deliver_slack` with `slack_email`, `deliver_sms` with `sms_to` and `sms_from`,
`quiet_hours {start, end, timezone}` and `app_url`, and new steps after `notify`:
`outbound` (the quiet-hours window), `deliver` (a per-channel decision and the
message text), Slack's `user.lookup_by_email` then `message.post` to the member id
(a bot DM), `twilio/message.send`, and a warning `delivery_note`. What leaves
Reliant is the date, the headline, the titles of items 1 to 3 and the chat link:
no detail, snippet, sender, reason, URL or seed, every line cut again with
brackets turned to parentheses and `://` broken, so the chat link is the only
link. The SMS is at most 300 characters. Quiet hours are wall-clock in the given
IANA zone at the trigger's `fired_at`, wrap past midnight, and gate only Slack
and SMS. A message held back is skipped, not deferred, because the workflow
language has no wait node; unreadable hours or an unknown zone mean neither
channel sends, with a note saying why. A channel that is not connected, or a Slack
member that cannot be found, is skipped and named in one fixed-text warning. The
same PR makes `slack/message.post` accept a user id as `channel`, and fixes the
workflow validator, which typed every CEL comprehension as an array and so
rejected `'str' + cel.bind(...)` once a workflow had a typed object input. The
design's `quiet_days` and "skip SMS while a calendar event is busy" are not in
it and can follow as additive inputs.

### 4. Continuation: replies and approved fixes

A reply in the brief's chat starts a new run at the workflow's entry. The `route`
node sees `workflow.continuation` true and goes to `qa`, a call to
`builtin://autopilot-agent` on the `qa_model` input (the `moderate` tag by
default) with only `list_runs` and `get_run`. It answers from the facts already in
the chat and re-gathers nothing, and it replies through a `submit_turn` tool whose
schema is `reply_md` plus two optional lists.

The first list, `actions`, is how fixes start, and it is the most security-
sensitive part of the brief, so the design keeps the agent that reads untrusted
text away from the power to start work. The agent can only *propose*: for
`fix N` or `investigate N` it returns the item's seed copied verbatim. The `act`
loop then saves a message showing the exact prompt, raises an `approval` card
(24-hour timeout), and only on the approved branch runs an `invoke_tool` node
for `start_run`, with that prompt, on `builtin://agent`. A declined or timed-out
card starts nothing. At most three cards are raised at once. The agent that read
the email never holds `start_run`; the node that holds it only ever runs after a
person has seen and approved the exact prompt. Fix chats start only this way
(owner ruling).

The second list, `remember`, carries `snooze N <time>`, `dismiss N` and `less like
this: <section>`. These are written to the routine namespace as facts with
expiry (a snooze lasts up to 30 days; a dismissal keeps the item's fingerprint),
and the reply's "Remembered: …" line is built from memory's answer, not by the
agent, so the person is told truthfully if it could not be saved. An approved fix
chat is itself remembered for two weeks as `brief:acted`, so the next brief marks
the item "a chat was started" instead of offering it as new.

### 5. Memory around the brief

After delivery, every node tolerating failure so memory can never fail or delay
the brief: `memory_note` writes the dated note (14-day expiry, keyed by user and
date), `memory_review_shown` marks the weekly review as shown only on a day it was
due, `memory_extract` runs one tool-less `call_llm` per recent chat on the
`memory_model` input (the `cheap` tag), `memory_results` sanitizes the answers, and
`memory_apply` applies the batch. The weekly review section is rendered
deterministically from memory's own items on a due day, never by the model. This is
the whole of Reliant's "memory background work": it runs in the user's brief, so a
user without the brief gets none of it, which is intended.

## Inputs a user can change

| Input | Default | What it does |
|---|---|---|
| `sections` | work, prs, email, calendar | Which sources to read; leave one out to turn it off |
| `model` | tag `flagship` | The synthesis model (one call, no tools) |
| `qa_model` | tag `moderate` | Answers replies in the chat |
| `memory_model` | tag `cheap` | Learns from recent chats after delivery |
| `synthesis` | on | Off sends the plain list, with no model call |
| `max_items` | 12 (3 to 30) | Numbered items; tier A is always included |
| `email_query` | unread inbox of the last day, minus promotions, social, forums and updates | The Gmail search |
| `qa_max_turns` | 12 (3 to 40) | Agent turns for one answer |

A single `daily` trigger fires weekdays at 08:00 UTC. It is declared but the
person enables it in Automations; "Run now" and starting it from a chat work too.
Each brief is its own chat under Runs.

## Public surfaces

The brief added no service, table or proto of its own. It rests on these generic
surfaces, each of which the owner approved by name.

| Surface | Where | PR | Status |
|---|---|---|---|
| Server actions are switched per group; the `memory` group is on by default | `internal/serveraction/builtin.go:16`, `:29`; `dispatcher.go:133`; wired at `internal/app/providers_worker.go:1188` | #4622 | shipped |
| CEL `workflow.continuation` (bool) | `internal/workflow/runtime/context.go:37`; `workflow_environment.go:42`; set at `internal/handlers/chat/rpc_send_message.go:1159`; documented in `docs/reference/cel-expressions.mdx:255` | #4687 | shipped |
| `list_runs` and `start_run` allowed in `invoke_tool` nodes | `internal/llm/tools/node_exposure.go:59`; `names.NodeExposedToolNames` at `internal/llm/tools/names/names.go:538` | #4687 | shipped |
| 14 `reliant_cloud` read actions and the `controlplane-user` delegated broker | `internal/integrations/catalog/reliant_cloud/actions/*.yaml`; `manifest.yaml:75`; `internal/integrations/reliantcloud/broker.go:59`, `:66`, `:80`; `connauth/contract.go:210`, `:229` | #4692 | shipped, **not used by the brief** |
| `builtin://daily-brief` | `internal/workflow/builtin/daily-brief.yaml` (nodes: `route` :90, `facts` :495, `synth` :557, `check` :634, `render` :714, `notify` :797, `qa` :988, `act` :1144) | #4719 | shipped |
| Memory consolidation actions and routine-fact fields | `internal/memory/consolidate.go:334`, `:560`; `actions.go:23` | #4682 | shipped |
| Memory steps in the brief | `daily-brief.yaml:171` (`memory_prepare`), `:813`-`:980` (note, review, extract, apply), `:1120` (`qa_remember`), `:1204` (`act_remember`) | #4781 | shipped |
| Slack DM, SMS and quiet hours | inputs and nodes added to `daily-brief.yaml`; `slack/message.post` user-id channels | #4758 | **in review** |

Notes on a few of these. `workflow.continuation` is true only for a run that
`SendMessage` starts at graph entry because a person replied after the chat's
previous run closed; it is false for a launch, a checkpoint resume of a failed run
and a message to a run that is still going. The `start_run` exposure carries its
own comment telling authors to put an `approval` node in front whenever a
parameter comes from a model or outside text; the engine does not enforce node
order, exactly as it does not for `send_to_run`, so the guard is the graph the
brief draws, pinned by its tests. Group switching leaves `pipeline.enabled`
behaving exactly as before for the pipeline groups, and refuses any action in an
unswitched group.

The `reliant_cloud` actions are `mutates: false`, `placement: server` and
`tool.expose: false`: workflow steps only, never an agent tool. The broker mints a
15-minute token as the run's owner, in the run's org, with only `obs:read`,
`deploy:read` and `tests:read`, clipped by control-plane to what the owner
actually holds, and sends it only to the control plane Reliant is configured with
(never to the public API). It is a preferred broker for the reads it covers, since
a connection saved for the vulnerability trigger holds only `vuln:read` and would
403 them, and the trigger's own form and connect dialog resolve exactly as before.
Issue, alert and trace text is attacker-influenceable, so a workflow wraps it with
`untrustedText` or `untrustedJson` before a model reads it.

## Safety rules

Email subjects and snippets and calendar invitations reach exactly one model call:
the tool-less synthesis node. Run errors and pull request titles also reach the
investigation, whose tools only read (see 1b). That node cannot call a tool, cannot read memory, and its output is
re-validated against the facts before anything is shown. The follow-up agent sees
the facts but holds only the two read-only run tools, and the one tool that can
start work sits behind an approval card on a node the model never controls. Every
string that came from outside is cut and bracket-stripped on the way into a
message, and the delivery channels in #4758 additionally send titles only.

Memory has its own rules (see [Memory: safety rules](memory.md#safety-rules)):
the consolidation actions refuse to run in a webhook- or integration-triggered
run, never accept a parameter naming a different user, and the synthesis call sets
`exclude_ambient_memory` so a brief that quotes the person's email never reads
their memory. A brief activation with no machine starts its fix chats with no
machine too, because `start_run` inherits the run's machine.

## Billing

Reliant pays for nothing: not in beta and not after. The synthesis, the question-
and-answer agent and the per-chat memory extraction are model calls in the user's
own run and bill to the user like any chat. There is no brief-specific meter. In
review, #4758 sends Slack and SMS through the user's own connections, so any
Twilio charge is theirs as well.

## Open follow-ups and gaps

- **Ops, code and quality sections (B5).** The data path exists (the fourteen
  `reliant_cloud` actions) but no brief node reads it.
- **No settings page, on purpose.** It is an activation in Automations; its inputs are
  edited there.
- **Slack, SMS and quiet hours** wait on #4758, including `quiet_days` and the
  calendar-busy rule for SMS.
- **A cheap-model email triage step, and "draft reply" via Gmail drafts.** The
  Q&A writes a draft in the chat for the person to copy; it cannot send or save.
- **Spoken delivery.** `spoken_summary` is produced and unused.
- **No scheduled consolidation without the brief.** By design; a person who
  turns the brief off stops consolidation and the review.
- **The brief's cost is not recorded in memory** (see [Memory: billing](memory.md#billing)).
- **The question-and-answer branch is entered by `workflow.continuation` only.**
  Scenarios cannot mark a run as a continuation, so the entry expression and edge
  are tested directly in Go (`daily_brief_test.go`) for both values.
- **One brief per chat.** "Run now" makes a new chat and its own notice.

## Owner decisions

| Decision | Ruling | Date | Where it shows up |
|---|---|---|---|
| Brief design (rev 3), B1 to B4, B6 and B3 | Approved; merged | in the record | the PRs above |
| Synthesis model | `flagship` tag by default; users change the model, enable or disable it, edit or fork the workflow | in the record | `daily-brief.yaml:38` |
| SEO | Out of scope; another agent owns it | in the record | no SEO nodes |
| Reuse existing primitives | No BriefService, no brief tables, no brief display style | in the record | the whole design |
| Generic surfaces (O-BRIEF-API) | CEL `workflow.continuation`; `list_runs` and `start_run` in `invoke_tool`; `reliant_cloud` read actions with the `controlplane-user` broker; memory consolidation actions and routine-fact fields | in the record | #4687, #4692, #4682 |
| Delivery | Chat and Inbox notice always; Slack DM and SMS optional, off by default, titles only, with quiet hours | in the record | #4758 (in review) |
| Fix chats | Start only through an approval, then `start_run` | in the record | `act` loop |
| Untrusted text | Email and calendar reach only the tool-less synthesis node; run and pull request text also reaches the read-only investigation | in the record; investigation 2026-12-23 | `synth`, `probe` |
| Memory | The brief runs consolidation, the weekly review and episodes as steps; no Reliant background jobs | in the record | #4682, #4781 |
| Billing | Reliant pays for nothing; the brief bills through the user's normal billing | in the record | no meter |

The decision record gives no dates for these rulings beyond its own
reconstruction date of 2026-12-18; PR bodies cite the design as "rev 3" without a
date.

## Related

[Memory](memory.md) holds the consolidation and review logic the brief drives.
[Voice](voice.md) is where a spoken brief would come from. The
[index](README.md) lists the open PRs.
