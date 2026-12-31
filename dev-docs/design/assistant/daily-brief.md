# Daily brief

The daily brief is a built-in workflow that acts as a chief of staff each weekday
morning: the one thing that matters, what it would do about it and the case
against, then what to do first, the biggest risk, decisions, and meetings with
notes ready. It is a single chat: finished documents and then the brief arrive as
messages, an Inbox notice points to it, and the person replies in that chat to ask
about it, change it, snooze or dismiss an item, or start a fix.

The owner rejected the first version because it restated the Inbox. The rule for
every change since is judgement, not volume.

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

The order of the stages is what makes the safety story work:

    gather (no model) -> memory state -> plan (one call, no tools)
      -> closer looks (parallel agents, read-only tools by kind) -> facts
      -> chief (one call, no tools) -> check (no model) -> documents, brief, card, notice
      -> outside delivery (opt-in) -> what the next brief reads -> memory learning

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
  `issue.search` for the person's open pull requests, the reviews asked of
  them, and, once memory has said when the last brief was, what they merged since (seven days on a
  Monday and for the first brief). Then `pr.get` and `check_run.list` per pull request to find red checks and
  merge conflicts.
- **email** (`since_kind`, `since`, `mail`, `mail_msgs`, `from_mail`): Gmail `message.list` and `message.get`
  restricted to metadata, at most 200 threads, using a query the person can edit (`email_query`)
  and the time the last brief stopped. See [Email is read once](#1b-email-is-read-once-and-followed).
- **calendar** (`calendar`, `week`): Google Calendar `event.list` for the next 24
  hours, and for the six days after.
- **cloud** (`cloud_*`, `code`): Reliant Cloud errors, alerts, latency, releases,
  coverage and users, and code facts for the top three errors. `cloud_scope` asks for environments of
  every kind and keeps the ones meant to last, so production on a person's own cluster counts; previews and
  local ones are `excluded`. An alert is dropped only when its environment is on that list, never
  because the environment is unknown. Every open error is read, not only a new one, and one that reaches users
  ranks above one counted in traces.
- **started**: the chats an earlier brief started, read back with `get_run` so this
  one reports what came of them.
- **memory** (`memory_prepare`): the consolidation read described in
  [Memory](memory.md#consolidation-inside-the-brief-shipped-4682-and-4781).

A source the person turned off in `sections` is skipped. One that is not
connected (`failed_precondition` or `needs_reauth`) or that fails is named on the
brief's last line ("Could not read: …", "Not connected: …"), never the end of the run. A
Reliant Cloud source that answers for one environment and not another is `partial`: what it
gave counts, and the line names the environment. The `sources` node computes that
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

The `work` node turns runs and the Inbox into items. What waits on the person comes from `list_inbox`, not from
run states: a chat that asked and kept working is not "waiting", so its question was invisible to the brief before
2026-12-23. Questions of the last three days are tier A, older ones are one line. A run waiting for a machine is an
item only after two hours, all of them as one, and one automation's failures are one item (`auto:<hash>`) with the
newest failure's stored reason. GTM posts and emails waiting for the person's review are one tier B item
(`gtm:review`) with their number, for people with GTM only; the investigation skips it.

### 1b. Email is read once, and followed

The mail starts where the last brief that was written stopped. `memory_note` saves that moment as `brief:mail`,
with the ids it read (at most 55), only when all the mail was read and the brief was written from it. A brief that
failed leaves no mark, so the next one covers its mail too. The window starts an hour before the mark, and the ids drop what
was already read.

| What memory says | The mail read |
|---|---|
| A mark | From the mark, at most seven days back |
| No mark, because this is the first brief, or the last ones were of a version that left none | Seven days, once |
| Memory did not answer, or holds nothing of an earlier brief although one ran | One day (three on a Monday), and the brief says so |

`earlier` finds the brief's own runs for the last row, with `include_archived`: an automation archives a run that
succeeds, so without it a brief that runs every day looks like one that never ran. The same list says which cards are
the brief's own: they are withdrawn, and are not reported as questions that wait.

**Every email is seen, few are opened.** `mail` lists up to 500 messages. `mail_msgs` reads the sender, subject and snippet
of the newest 200 conversations, 25 at a time, one batch after the other. The brief gives the number it left out, and says "more than"
when the list itself was cut. `from_mail` folds repeats: one automated address with one subject, numbers aside, is one
item with a count. What a person wrote is never folded. `mail_lines` gives the plan and the chief the same row for each,
in a block of its own, so no other fact can push an email out.

The plan names at most eight to read in full (`open_email`). `mail_open` opens them one after the other, at most 4,000
characters each. Only the chief reads that text, and it has no tools: no agent that can search the web gets it. One that
does not open is named in the brief. Each step that walks the mail is small, because one expression may do only so much
work; `TestDailyBrief_TheLongestMailListReachesThePlanWhole` runs them at the limits.

`brief:mail-thread` keeps what is worth following: an email with a date, an answer the person owes or a problem that is
open. The chief lists them, `mail_list` accepts only a thread the facts hold, and the date must be a real one. A followed
thread comes back when somebody else wrote, three days and one day before its date, when it is overdue (then
on Mondays), or on the day the chief set to check it. In between it is silent. It ends when the person
answered, dismissed it, or the chief calls it done. It is at most sixteen lines, in two facts of eight.

Errors, users, latency and the calendar are still read by the week on purpose: they are the present
state or a comparison, not news.

### 1c. What could catch the person out

`platforms` lists what the person is using now: GitHub when it is connected, and the registered domain of an address that
sends automated mail. Nothing else of an address, a display name or a subject is used. A domain alone can say
something private (a clinic, a bank), so with `web_heads_up: work`, the default, one counts only when the person's
own pull requests, runs, topics or wishes name it.

`known_platforms` is the exception: a reviewed list of business and developer platforms (app stores, package registries,
clouds, payments, domains, source hosting and the like), each with the domains its email comes from and the product name to
search for. Recent email from one counts by itself, because it shows the person at work there. A company that also writes to
everybody (a phone maker, a shop) counts only when the subject or snippet has the words of its business side. Nothing
about health, law, a person's own money, dating or politics goes in, and an entry never says what to warn about.
`TestDailyBrief_KnownPlatformsAreReviewed` pins the names, so adding one is a visible change.

The plan answers with the number of a platform and one to three of nine fixed topics. `dives` writes the
searches from a table, and the engine refuses any other (`tool_params`). The agent holds `websearch` and nothing else, and
its assignment has the platform and the topics alone. What was searched for is kept 14 days (`brief:searched`).

`ahead` shows a warning only with a way to check it, something to do instead, and a page the tool returned. A platform known
only from mail needs two different sites, because whoever sends the mail can write a page.

The agent may also give what it knows and no page says, with "general knowledge" as the source, for when the search is refused or
finds nothing. The brief marks it "from general knowledge, not checked". It has no link, and an entry with an address, a number, an
amount or a date is dropped, because those are what a model remembers wrongly. It is no evidence: it cannot carry the
headline, the main point, a note or a decision.

### 2. Plan and closer looks

`plan` is one tool-less call on `investigate_model`. It sees every item (tier C too, such as a
count of open pull requests, with the failing checks behind it), what `from_week` counted (merged, released, used), a line for
each new email, the week's meetings, what the brief is following, what the last brief said
and the person's standing instructions, and picks at most `max_deep_dives` questions
(default 3, at most 8). `plan_input.worth` skips it, and everything after it, on a
day with nothing to look at.

A look the plan leaves unused goes to a new failure nobody looks into, or, when nothing is on
fire, to one product question about what the week adds up to, not twice in a row.

`dives` turns the plan into work. The plan only chooses a kind, words and item keys;
the tools come from `agenda.tools`, written in the YAML and limited by `sections`:

| Kind | Tools (all read-only) |
|---|---|
| engineering | `list_runs`, `get_run`, 11 GitHub reads, 3 Sentry reads |
| product | the same, and `read_product_analytics` where the account has it |
| people | Gmail search and read, Calendar list, search and read, Drive search and read, Docs read |
| security | four GitHub reads, Gmail search and read |
| growth | six GTM list tools where the account has them, Apollo people search (free) |
| market | `websearch`, only for the person's own `focus` topics |
| heads_up | `websearch`, only for the searches `dives` wrote |

Each gets `deep_dive_turns` turns (14 by default, 4 to 20), one that searches the web at most 6. After four
turns (two on the web) `check_in_turns` tells the agent once to submit if there is nothing to report, so a look that finds
nothing does not use them all.

**Security** has a slot for what no source gives yet. `security_facts.findings` is empty and `blind` names
what the look cannot see (vulnerability findings in Reliant Cloud, and GitHub's own alerts), which the brief prints. An
action that reads findings fills the first and takes its name out of the second.

`desks` runs them in parallel, each `builtin://autopilot-agent` in a new thread with
no ambient memory. A tool whose service is not connected is withheld by the engine. A
kind with nothing to read cannot be picked. With no plan (it failed, or `synthesis`
is off) one engineering question remains, what the investigation used to do; its rules
on proof of recovery are kept word for word.

**What the agents cannot read.** Reliant Cloud's actions are `expose: false`, Linear
has no tools and Attio's only read is a generic request marked as mutating, so no
agent holds them. Reliant Cloud reaches the agents as facts gathered by nodes.

**The market agent** and the heads-up agent are the ones whose tool sends words out of Reliant: a search
provider sees their queries. The heads-up agent is described [above](#1c-what-could-catch-the-person-out). For the market agent a node writes the assignment from `focus` alone, and
`tool_params` binds `websearch.query` to a `one_of` list of those topics, so the
engine refuses any other query. Nothing the plan wrote reaches it.

**What comes back** is cut, capped and checked inside each iteration (`report`), so
an answer too large to check costs that answer only. A document is at most 10,000
characters, and its title says what the agent concluded, not what it was asked: the
plan's question can assume something that turns out wrong. A link survives only when the assignment's facts held the address, or a
tool of that agent returned it on a service its kind reads (`collect_links` on
`autopilot-agent` lists them). An address in an email is its sender's, so of
what the people agent saw only one Gmail message and one Google Calendar event count, and only when a tool returned that
exact address: never a page filled in to write or add something. A Google Meet link counts only as the
calendar event of that meeting has it, never as an email or a file does. Every other address is broken and no image survives: the
chat loads remote images, so an image address could carry something out. The reads that failed
and did not succeed when made again (`collect_failed_calls`) stay in the facts. The person gets one plain
sentence, the agent's own `missing`, on what the answer may lack; nothing when the agent says that nothing
depended on them, and a fixed sentence when it does not say.

### 2b. The chief: one model, no tools

One `call_llm` on `model` (tag `moderate`) writes the brief in a thread of its own,
with only its response tool, no ambient memory and no skills. It reads the facts, a line for each new email and the
full text of the few the plan picked, the agents' reports, the last brief, what was asked and is being followed, and the standing
instructions, each as `untrustedJson` between tags.

`check` does not trust the answer. The main point, and the headline over it, stay only when the
chief calls it `checked` and cites a source that may lead: a bare count (`open_prs`,
`older_questions`, a release) may not until somebody looked into it. Otherwise the strongest item
leads, and when nothing else was written the plain list goes out. An entry must name a key the facts have. A claim
in the main point, a note or a decision cites sources from `evidence`; one that cites
none that exist is shown as "not verified", and one resting only on an agent's
conclusion as "my reading, not confirmed". A risk needs a source that may lead, or it is
dropped: most days have none. Links and fix prompts are built from the facts; a page that lists many
things (`open_prs`, `older_questions`) is never one, and offered work links the pull requests its
message names or the findings it cites. Tier A items are always included even above `max_items`, with one exception: a
question that only waits in the Inbox may be left there, and is counted in one line.

`used` keeps one question in one place: a question the main point or a decision is about is not listed
again, and an item a claim rests on is not left out. What is left out is named with its state under "Less
urgent, so left out above"; a count, a release nobody could judge and other tier C background is not
mentioned. The titles under "Do these
first" are the chief's own; a source's title stands in only when it gave none, cut at a word.

A question that waits in another chat reaches the chief whole (`list_inbox` gives `text` when its title
is cut; at most 1,500 characters), because its limits and how it wants to be answered are often said last.
A decision's `how` passes the second on, as "How to answer".

### 2c. The card and the work it starts

`card` builds one question card per brief, posted by `ask` (key `brief:<chat id>`, `on_answer: continue`)
after the brief. It holds the decisions that are the brief's own to ask, never one another chat already
asked, and at most three pieces of work. `old_cards` first withdraws a card an earlier brief left
unanswered, so one waits at a time.

The chief proposes work as words and a workflow name. `startable` lists what `list_workflows` returns that
is complete, runnable, has no required input, and is not automation-only, hidden or the brief itself.
Names and descriptions reach the chief as untrusted data, and `check` accepts only an exact listed name,
else `builtin://agent`. Each option's `preview` holds the workflow and the whole message.

Offered work must change something. The chief names what (`changes.kind`: code, config or data, and `changes.thing`) and
the items it is about, and `check` drops an offer without them. Reading is a closer look's work, done before the
brief. A model can still call a reading task "code", so the message a started chat gets also says that a report
alone is not the result.

A reply run reads the card back with `mode: get`. `qa_picked` takes the picked options from the stored
questions by label; `qa_start` starts exactly their workflow and message with `start_run`, under a
`dedupe_key` of the question id and the option. No model and no message is read for this. The click is the
approval, so it must be the owner's (`answered_by_owner`). An answer is acted on once: `qa_card_note`
records it, and without that note an answer older than two days is ignored. Answering stores the answer
before its message starts or wakes a run, so the card is never read too early, and a card that reads as
pending is unanswered whatever a message says: it starts nothing.

The same answer sent twice, or sent again after a failure, does nothing twice. The question service writes
its message once. If a run does read the card again, `start_run` returns the chat its key started first, and
`qa_change` compares with the settings and schedule the activation has now, so what is already so is not
written.

### 2d. Settings by reply

`qa_find` lists the activations of this workflow. With none, or more than one, nothing changes and the
reply says why. `qa_change` keeps only the listed settings within their ranges (`sections`,
`max_deep_dives`, `max_items`, `investigate`, `synthesis`, a model tag) and a schedule of one time on days
of the week, where a new time keeps the days. They are merged over the activation's own params, because
`update_trigger_activation` replaces them. Slack, SMS, `focus` and the time zone cannot be changed by reply.

A typed reply does not say who wrote it. Settings therefore change only where memory was read
(`qa_state.owner_only`): memory refuses a chat anyone but its owner can read. Memory that is off answers in
any chat and proves nothing, so with memory off the reply points to Automations.

If the call fails or returns nothing usable, the plain list goes out with what the
agents found. Nothing reads `spoken_summary` yet; it is for [voice](voice.md).

### 3. Delivery

Delivery is a set of workflow nodes, not a service:

- `save_facts` stores the facts as a **hidden** user message
  (`display_style: hidden`), so later turns in the chat can read them.
- `save_docs` stores each finished document as a message of its own.
- `save_brief` stores the brief, always the last of the messages.
- `notify` sends an Inbox notice linking to the chat, deduplicated per chat and
  expiring in 7 days, and sends none on a quiet day, so a day with nothing for the
  person stays quiet.

The owner ruled that chat and
Inbox always happen, and that Slack DM and SMS are optional, off by default,
titles only, and subject to quiet hours.

**Slack and SMS** use the inputs
`deliver_slack` with `slack_email`, `deliver_sms` with `sms_to` and `sms_from`,
`quiet_hours {start, end, timezone}` and `app_url`, and these steps after `notify`:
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
member that cannot be found, is skipped and named in one fixed-text warning.

### 4. Continuation: replies and approved fixes

A reply in the brief's chat starts a new run at the workflow's entry. The `route`
node sees `workflow.continuation` true and goes to `qa_memory` and `qa_state` (the
standing instructions, and the links a reply may carry), then to `qa`, a call to
`builtin://autopilot-agent` on the `qa_model` input (the `moderate` tag by
default) with only `list_runs` and `get_run`. It answers from the facts already in
the chat and re-gathers nothing, and it replies through a `submit_turn` tool whose
schema is `reply_md`, two optional lists and `adjust`.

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

`adjust.preferences` adds, replaces or forgets a standing instruction ("shorter",
"always prepare my calls"). Each is a never-expiring routine fact tagged `brief:pref`
with an id tag; the newest fact of an id holds, and forgetting writes a newer one
tagged `brief:pref-off`, because no step can retire a fact. At most 30. The reply says
what was saved from memory's answer. **No node can read the person's message, so the
quote the agent must give is required but not compared.** What bounds a wrong one is
that an instruction shapes words only: it reaches the plan, the agents and the chief
as data, never tools, delivery or approvals.

### 5. Memory around the brief

| Tag | Holds | Kept |
|---|---|---|
| `brief:snooze`, `brief:dismiss`, `brief:less`, `brief:acted` | item state | as before |
| `brief:daily` | each item shown, for "still open" and "changed" | 14 days |
| `brief:said` | the headline, main point and notes, so the next brief can correct them | 14 days |
| `brief:asked` | the decisions put to the person | 30 days |
| `brief:thread` | everything it follows, one fact a day with the whole list | 30 days |
| `brief:pref` | standing instructions | until forgotten |
| `brief:mail` | where the mail stopped, with the ids it read | 9 days |
| `brief:mail-thread` | the email it follows, the whole list each day | see [above](#1b-email-is-read-once-and-followed) |
| `brief:searched` | the platforms and topics looked up | 14 days |
| `brief:hint` | that it once said what a connection would add | for good |


After delivery, every node tolerating failure so memory can never fail or delay
the brief: `memory_note` writes the state above in one call, keyed by date, `memory_review_shown` marks the weekly review as shown only on a day it was
due, `memory_extract` runs one tool-less `call_llm` per recent chat on the
`memory_model` input (the `cheap` tag), `memory_results` sanitizes the answers, and
`memory_apply` applies the batch. The weekly review section is rendered
deterministically from memory's own items on a due day, never by the model. This is
the whole of Reliant's "memory background work": it runs in the user's brief, so a
user without the brief gets none of it, which is intended.

## Inputs a user can change

| Input | Default | What it does |
|---|---|---|
| `sections` | work, cloud, prs, email, calendar | Which sources to read; it limits the agents' tools too. `growth` is opt-in |
| `focus` | none | Topics to search the web for, at most 5 |
| `max_deep_dives` | 3 (0 to 8) | The most questions looked into |
| `deep_dive_turns` | 14 (4 to 20) | The most turns for one question |
| `investigate` | on | Off skips the plan and the closer looks |
| `investigate_model` | tag `moderate` | The plan and the closer looks |
| `model` | tag `moderate` | The chief (one call, no tools) |
| `qa_model` | tag `moderate` | Answers replies in the chat |
| `memory_model` | tag `cheap` | Learns from recent chats after delivery |
| `synthesis` | on | Off sends the plain list; with `investigate` on, one agent still looks into what broke |
| `max_items` | 12 (3 to 30) | Numbered items; tier A is always included |
| `email_query` | the inbox, minus promotions and social | The Gmail search, without a time |
| `web_heads_up` | `work` | Which platforms may be looked up: `work`, `any` or `off` |
| `qa_max_turns` | 12 (3 to 40) | Agent turns for one answer |

A single `daily` trigger fires weekdays at 08:00 in the person's time zone, on by
default (`enabled_by_default`); "Run now" and starting it from a chat work too.
Each brief is its own chat under Runs.

## Public surfaces

The brief added no service, table or proto of its own. It rests on these generic
surfaces, each of which the owner approved by name.

| Surface | Where | PR | Status |
|---|---|---|---|
| Server actions are switched per group; the `memory` group is on by default | `internal/serveraction/builtin.go:16`, `:29`; `dispatcher.go:133`; wired at `internal/app/providers_worker.go:1188` | #4622 | shipped |
| CEL `workflow.continuation` (bool) | `internal/workflow/runtime/context.go:37`; `workflow_environment.go:42`; set at `internal/handlers/chat/rpc_send_message.go:1159`; documented in `docs/reference/cel-expressions.mdx:255` | #4687 | shipped |
| `list_runs` and `start_run` allowed in `invoke_tool` nodes | `internal/llm/tools/node_exposure.go:59`; `names.NodeExposedToolNames` at `internal/llm/tools/names/names.go:538` | #4687 | shipped |
| 14 `reliant_cloud` read actions and the `controlplane-user` delegated broker | `internal/integrations/catalog/reliant_cloud/actions/*.yaml`; `manifest.yaml:75`; `internal/integrations/reliantcloud/broker.go:59`, `:66`, `:80`; `connauth/contract.go:210`, `:229` | #4692 | shipped |
| `builtin://daily-brief` | `internal/workflow/builtin/daily-brief.yaml` | #4719 | shipped |
| Memory consolidation actions and routine-fact fields | `internal/memory/consolidate.go:334`, `:560`; `actions.go:23` | #4682 | shipped |
| Memory steps in the brief | `memory_prepare`, `memory_note` to `memory_apply`, `qa_memory`, `qa_remember`, `act_remember` | #4781 | shipped |
| Slack DM, SMS and quiet hours | inputs and nodes added to `daily-brief.yaml`; `slack/message.post` user-id channels | #4758 | shipped |
| `collect_links` on `builtin://autopilot-agent`: the addresses an agent's tools returned | `internal/workflow/builtin/autopilot-agent.yaml` | with this version | additive, off by default |
| `check_in_turns` on `builtin://autopilot-agent`: tells an agent once to stop when it has nothing | the same file | with this version | additive, off by default |
| `include_archived` on `list_runs`: archived runs of a named workflow or automation too, among its 1,000 newest | `internal/llm/tools/list_runs.go` | with this version | additive, off by default |
| `iteration` on a scenario event: which iteration of a loop it answers | `internal/workflow/scenario/types.go` | with this version | additive |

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

An agent that reads outside text never holds a tool that writes, sends, starts a run
or requests an address of its choosing. Each kind's tools are pinned by
`TestDailyBrief_EachDeskHoldsOnlyItsPinnedReadOnlyTools`, and what reaches each by
`TestDailyBrief_EachDeskGetsOnlyItsOwnFacts`: email reaches the people agent and the
two tool-less calls, the security agent gets it too, and nothing private reaches the two agents that search the web. An agent can
mislabel a lower-tier item but never hide a tier A one. The follow-up agent holds only
the two read-only run tools. Work starts from two nodes no model controls: behind the
approval card of `fix N`, or from what the owner picked on the brief's stored card. Every
string that came from outside is cut and bracket-stripped on the way into a
message, and Slack and SMS carry titles only.

Memory has its own rules (see [Memory: safety rules](memory.md#safety-rules)):
the consolidation actions refuse to run in a webhook- or integration-triggered
run, never accept a parameter naming a different user, and the plan, every agent and the chief set
`exclude_ambient_memory` so a brief that quotes the person's email never reads
their memory. A brief activation with no machine starts its fix chats with no
machine too, because `start_run` inherits the run's machine.

## Billing

Reliant pays for nothing: not in beta and not after. Every call is in the user's own
run and bills like any chat; Slack and Twilio charges are on their own connections.

The most model calls one brief can make:

| Step | Default | At most (`max_deep_dives: 8`, `deep_dive_turns: 20`) |
|---|---|---|
| Plan | 1 | 1 |
| Closer looks | 3 agents of at most 14 turns: 42 | 8 of at most 20: 160 |
| Chief | 1 | 1 |
| **Moderate total** | **44** | **162** |
| Memory learning (cheap tag) | up to 40 | up to 40 |

A long agent thread adds a call each time it is compacted, at most one per turn; the
turn limits make that rare. A quiet day makes no plan, agent or chief call. A reply is
at most `qa_max_turns` (12) calls.

## Open follow-ups and gaps

- **Settings by reply need memory on.** A run cannot see who sent the reply that started it.
- **Vulnerability findings.** The security look has a place for them and no action that reads them.
- **Connected services other than GitHub are not platforms.** A node cannot see which connections exist.
- **An email is followed only when the chief lists it.** Its date alone does not do it.
- **A mail read that fails in part every day saves no mark**, so a new user's week would be read again each time.
- **Reliant Cloud, Linear and Attio reads for the agents.** See "What the agents cannot
  read".
- **No settings page, on purpose.** It is an activation in Automations; its inputs are
  edited there.
- **`quiet_days`** and the calendar-busy rule for SMS are not built.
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
| Chief of staff, not a digest | The brief must not restate the Inbox; deep work, few questions, a recommendation with its counter-argument | 2026-12-25 | `plan`, `desks`, `synth` |
| Models | `moderate` tag for the plan, the closer looks and the writing; a person picks `flagship` for either. Replaces `flagship` | 2026-12-30 | `model`, `investigate_model` |
| SEO | Out of scope; another agent owns it | in the record | no SEO nodes |
| Reuse existing primitives | No BriefService, no brief tables, no brief display style | in the record | the whole design |
| Generic surfaces (O-BRIEF-API) | CEL `workflow.continuation`; `list_runs` and `start_run` in `invoke_tool`; `reliant_cloud` read actions with the `controlplane-user` broker; memory consolidation actions and routine-fact fields | in the record | #4687, #4692, #4682 |
| Delivery | Chat and Inbox notice always; Slack DM and SMS optional, off by default, titles only, with quiet hours | in the record | #4758 |
| Fix chats | Start only through an approval, then `start_run` | in the record | `act` loop |
| Untrusted text | Agents that read it only read, with tools named one by one; the chief and the plan have none | 2026-12-25, replacing "email reaches only the synthesis" | `desks`, `plan`, `synth` |
| Memory | The brief runs consolidation, the weekly review and episodes as steps; no Reliant background jobs | in the record | #4682, #4781 |
| Billing | Reliant pays for nothing; the brief bills through the user's normal billing | in the record | no meter |

The decision record gives no dates for these rulings beyond its own
reconstruction date of 2026-12-18; PR bodies cite the design as "rev 3" without a
date.

## Related

[Memory](memory.md) holds the consolidation and review logic the brief drives.
[Voice](voice.md) is where a spoken brief would come from. The
[index](README.md) lists the open PRs.
