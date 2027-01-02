# Tasks and goals (the `work` feature)

Status: in progress. Direction agreed with the owner on 2026-12-31. On for every organization
(see "Who can use it"). It replaces our own use of Linear and GitHub issues for planned work.

"Owner" below marks what the owner decided. "Default" marks a choice made here that the owner
has not ruled on. Customers have the feature, so changing one keeps the v1 compatibility rules.

## What people see

Two things are created: **tasks** and **goals**. Everything else is an attribute of one of them.

- **Task**: one result someone can check. Title, description, definition of done, lane,
  priority, tags, assignee, projects, what it waits on, at most one goal, links, comments, and
  who is working on it now.
- **Goal**: an outcome that takes several tasks. Title, definition of done, owner, optional
  date, tags. Goals nest (owner). A goal with a date is what other tools call a milestone; a
  goal is what they call an epic. There are no epic, milestone, sprint, bug or feature types.
- **Lane** (owner: customizable): the task's current phase, a column on the board. It is not a
  sprint. An org renames, adds, removes and reorders its lanes.
- **Tag** (owner): a label on a task or goal. Tags nest (owner): `area/billing`.
- **Links and claims are attributes of a task** (owner), never objects a person manages on
  their own. They have their own tables underneath.
- **Assignee** (owner): a person or an agent. An agent assignee is a workflow.

A chat's plan (`plans`, `tasks`, `add_task`, `list_tasks`) stays what it is: one agent's
private checklist. This feature uses new tables and never reads or writes those.

Names: "task" and "goal" in the product. In code, tables and tools the prefix is `work`,
because `tasks`, `TaskService`, `add_task`, `update_task` and `list_tasks` are taken.

## Lanes and categories

A lane is the org's own; its **category** is a closed set that code and workflows rely on, so
renaming a lane breaks nothing.

| Category | Default lane | Meaning |
|---|---|---|
| `triage` | Triage | proposed, not accepted |
| `ready` | Ready | accepted, can be started |
| `in_progress` | Building | being worked on |
| `review` | Review | waiting for or in review |
| `shipping` | Shipping | merged, not live |
| `done` | Done | live or otherwise complete |
| `dropped` | Dropped | will not be done |

Several lanes may share a category (Design and Building are both `in_progress`). An org always
has at least one lane in `triage`, `ready`, `done` and `dropped`; removing the last one is
refused. Removing a lane that holds tasks needs a lane to move them to, in one transaction.
Lanes are per org, not per project (default). They are seeded on first use.

Moving a lane is never hard-coded to outside events in v1: workflows do it (owner), through
the agent tools.

**Waiting is not a lane.** A task can wait in any lane.

## Waiting

A wait is a row of its own, so a task can wait on several things; it is waiting while any of its
waits is open. Four kinds:

- `task`: another task. It clears itself, in the same transaction, when that task enters a `done`
  or `dropped` lane. Task waits may not make a cycle, and a task cannot be set waiting on one that
  is already done or dropped.
- `person`: a named member, or any member.
- `condition`: written as text.
- `attempts`: a role failed three times in a row (below).

The same thing cannot be waited on twice at once. Clearing a `person` or `attempts` wait is a
person's act; an agent may clear a `task` or `condition` wait. "Answer" comments and clears a wait
in one transaction. A wait that names someone who has since left the org is treated as asking any
member.

## Rules

1. Tasks and goals belong to an org. Every live member reads and writes them, whether or not a
   linked project is shared with them.
2. A link never widens access. A link to a chat, run or project the viewer may not read shows
   only its kind and that it is private: never its title, id-derived URL or status.
3. A task an agent creates starts in the org's first `triage` lane, whatever lane it asked for.
   Only a person, or a trigger's own run that nothing outside it has prompted since launch, moves
   it out. Both halves are read from what was recorded, never from a tool argument or the prompt:
   the run's launch event is a stored trigger's schedule, webhook, integration, run-outcome or
   due-record firing (`work.LaunchMayAccept`), and nothing outside the run has prompted its chat
   since. The launch's own opening message does not count. A message from a person, a machine
   credential or another run (`send_to_run`), a later trigger delivery into the same chat, or an
   answer to one of the run's questions each removes it.
4. A goal's parent, and a tag's parent, may not make a cycle; both nest at most 5 deep.
   Filtering by a tag or a goal includes its descendants. A goal's progress is done tasks over all
   tasks but dropped ones, descendants included. A goal never closes itself; a person closes it.
5. Task numbers count up per org and are never reused. Shown as `T-123`.
6. Every change writes a `work_events` row in the same transaction: the task's history, and
   later the source of `task.*` triggers.
7. Text written by people or agents is untrusted when a workflow or a model reads it.
8. Updates are compare-and-set on `version`; a stale one is refused, never merged silently. A
   move advances the version too.
9. `source` says where a task lives: `reliant` now, `github` or `linear` later. The columns
   exist from the first migration. A task from outside keeps its title, description, priority
   and status there; claims, runs and links are always ours.
10. Order is priority, then position, then number, in lane lists and in "claim next" alike.
    Position only orders tasks of equal priority within a lane.
11. A lane change is a person's act, as is every other change to the board itself.

## Limits

What an organization may hold (`internal/work/contract.go`). A create past one is refused with
ResourceExhausted, reason `work_limit`, and a message that says what is full and what makes room.

| | Agents stop at | People stop at |
|---|---|---|
| Lanes of the board | (only people change lanes) | 50 |
| Tags | 500 | 1,000 |
| Open goals | 1,000 | 2,000 |
| Links on a task or goal | 200 | 400 |
| Open waits on a task | 50 | 100 |
| Comments by agents on a task or goal | 500 | (a person's are not limited) |
| Tasks agents created that are in triage | 500 | (filing is not limited) |
| Tasks in all, by number, for agents to create more | 100,000 | (not limited) |

The wait that repeated failures add is not counted. A person is never held up by what agents added. Room is made by accepting or dropping a proposal,
closing a goal, removing a tag or link, or clearing a wait. The limit is checked in the creating
transaction, under the board lock or the task's or goal's row, so creates that race admit only what
fits.

## Claims

A claim says which run is working on a task now. The assignee is who is accountable. They are
different fields, and one never sets the other.

- Held by a **run**. The run id comes from the execution context, never from a tool argument. It
  is the chat's **root** run id, never the thread a tool runs in: a `thread: new` node, a loop
  iteration and a sub-agent have threads of their own. So every step and sub-agent of a run is one
  holder. A person can claim too; that claim has no expiry.
- A chat reuses its root run id for later turns. A run ends when its turn completes, so the sweep
  releases its claims then, and the agent claims again in the next turn. That is intended: nothing
  stays claimed by a chat whose turn is over and is waiting for its next message.
- One active claim per (task, role). Roles are free slugs; `build`, `review`, `fix` and `ship`
  are the ones we use.
- Each claim takes the task's next `fence` number. A run whose claim lapsed or was replaced
  cannot move the task or finish the claim: it gets a refusal naming the current holder.
- A waiting task cannot be newly claimed, by id or by "claim next". A claim that already exists
  carries on.
- A run cannot claim `build`, `fix` or `ship` on a task in a `triage` lane: that would be doing a
  proposal nobody accepted. This holds for a trigger's run that may accept, too: it moves the task
  out first, so acceptance is always a recorded move. Other roles (a triage workflow's own, and
  `review`) can be claimed there, a person can claim anything, and a claim held before a task went
  back to triage carries on.
- Lease: 45 minutes by default, kept by the claim sweep (below).
- Closing: `done`, `failed` (short reason) or `released` (gave it back, no fault).
- Three `failed` or lapsed claims in a row for one (task, role) add an `attempts` wait. It asks
  the task's assignee if a person, else the goal's owner, else the creator if a person, else any
  member, skipping anyone no longer a member. While it is open the task is waiting, so no role of
  it can be newly claimed; clearing it starts the role's count again. "Take it myself" clears it,
  assigns the task to the person and claims the role for them, in one transaction.
- `review` is refused to a run that held `build` or `fix` on the same task. The root run id is
  reused, so this covers the whole chat, earlier turns included. It keeps a run from reviewing its
  own work; it does not stop a builder from starting a separate run to do the review. Who may
  start the reviewer is up to the workflows.
- "Claim next": give a role and a filter, get the highest-priority claimable task. Claimable:
  category `ready` (or the one asked for), not waiting, no active claim for the role, and for a
  run claiming `build`, `fix` or `ship` never `triage`. Uses
  `FOR UPDATE SKIP LOCKED`, so two workers never get the same task.

### What a claim's run is doing

An active run claim is read with its run's state, so that a task whose run waits on a person or was
stopped does not read as being worked on. It is read from the run's root row and from
`pending_input_gates`, never stored, in one query a page:

| `run_state` | When |
|---|---|
| working | the root row is pending or active |
| chat waiting for input | the same, and some thread of the chat has a live blocking question or approval |
| stopped | paused, or ended and the claim not yet released |
| unspecified | unknown, a person's claim, an ended claim, or a viewer who cannot read the run's chat |

The wait is per chat: the thread that waits need not be the one on the task. An async question, a
connection or secret card and a capability grant block nothing and do not count. It does not add
to "waiting on you", which the Inbox already lists.

### The claim sweep

One worker at a time, once a minute, reads each run claim's root workflow row and acts on it
(`internal/worksweep`):

| The run's row | The claim |
|---|---|
| pending or active | renewed for 45 minutes |
| stopped: paused | released, with the reason "the run was paused", once 5 minutes of its lease remain |
| stopped: completed or cancelled | released |
| stopped: failed | closed as failed |
| gone (deleted with its chat) | released |
| cannot be read, or says neither | left to its lease: that is not "ended" |

A minute is far inside the lease, so a slow pass, a deploy or a lost lock holder does not lapse a
live run's claim: it would take some forty passes in a row. A finished run's claim is freed within
a minute, unless the chat's next turn has begun by then: it is the same run, so the claim carries
into it. With no run claims, a pass is one indexed query. A claim renewed since the pass listed it
is left alone, so a state read before that next turn's claim does not end it.

**A pause is not a failed attempt.** A person stops a run, or an agent does, or the run pauses
itself because a step ran out of retries or its machine stayed offline. Nothing has failed to be
done yet, so the sweep releases the claim, which does not count, and does so while 5 minutes of
the lease remain: the next claim or move in the org lapses an expired one without knowing what its
run is doing, and a lapse counts. A release neither counts toward the three in a row nor starts the
count again. So a stopped run's claim is held for up to about 40 minutes unless someone releases
it.

**Why 45 minutes.** An unattended run that pauses itself retries after 1, 2, 5, 10 and 15 minutes,
and ends failed if none of them gets through. Its row is active only while a retried step runs,
which can be too short for a pass to see, so the claim has to outlast the whole ladder, not one
rung: otherwise it would be released as paused before the run failed, and the failure would not
count. A test in `internal/workflow/runtime` fails if the ladder outgrows the lease. The cost of a
long lease is small, because a finished or failed run's claim is ended within a minute whatever
its lease says.

**Waiting for an answer keeps the claim.** A run blocked on a question or an approval is still
active in its row, and is renewed like a working one. Asking is not failing: letting the claim lapse
would count against the task, let a second run start the same work while the first still holds it
open, and refuse the first run's next write. The wait is bounded by its own timeout (by default 24
hours for a question and one hour for an approval; a workflow's node may set another), after which
the run carries on and the claim follows what it does. A run waiting for a provider's usage limit to
reset is active too and keeps its claim. Any person can release a claim at any time;
the sweep never revives one, and the run is then refused as stale.

A claim does not stop a stale `git push`: publishing uses `force_with_lease` for that.

After a review asks for changes, a fresh run claims `fix` by default. The original author goes
first only if it opted in and is still live. That policy lives in workflows, not here.

## History

Every change writes one `work_events` row: `type`, who did it (kind, user id, agent's
workflow), when, and `data`. `task.*` triggers will expose `data`, so a key keeps its meaning
once shipped: add keys, never rename or reuse one. `data` never names a chat or a run, never
copies a description or a comment, and keeps a link's `ref` only for `pull_request` and `url`.

| Type | `data` keys |
|---|---|
| `task.created` | `via_chat`, `lane_id`, `lane_name`, `category` |
| `task.updated` | `fields` (of `title`, `description`, `done_when`, `priority`, `goal_id`, `tag_ids`, `project_ids`), `priority` when it changed |
| `task.lane_changed` | `from_lane_id`, `from_lane_name`, `from_category`, `to_lane_id`, `to_lane_name`, `to_category` |
| `task.assigned` | `assignee_kind`, `assignee_id` (both empty when unassigned) |
| `task.waiting_changed` | `change` (`added`, `cleared`, `answered`, `taken_over`), `kind`, and where they apply `on_task_number`, `on_user_id`, `role` |
| `task.commented`, `goal.commented` | `comment_id` |
| `task.linked`, `task.unlinked`, `goal.linked`, `goal.unlinked` | `kind`, `ref` |
| `task.claimed` | `role`, `holder_kind` |
| `task.claim_finished`, `task.claim_released`, `task.claim_failed` | `role`, `holder_kind`, `outcome`, `reason` when there is one |
| `goal.created` | `parent_goal_id` when it has one |
| `goal.updated` | `fields` (of `title`, `description`, `done_when`, `owner_user_id`, `due_on`, `parent_goal_id`, `closed`, `tag_ids`), `closed` when it was closed or reopened |
| `lane.created`, `lane.updated`, `lane.deleted` | `lane_id`, `name`, `category`, `moved_to_lane_id` when a deleted lane's tasks moved |
| `lane.reordered` | `lane_ids` |
| `tag.created`, `tag.updated`, `tag.deleted` | `tag_id`, `name`, `parent_tag_id` |

A wait that a move clears on another task writes `task.waiting_changed` on that task, by the
system.

## Who can use it

Every organization, for its live members (owner: on for everyone). `featuregate.Work` (key
`work`) is a `featuregate.Public` feature: no staff grant, no opt-in, no plan. One gate
(`workGate`, `internal/app/providers_work.go`) answers nav, every rpc and every tool, and fails
closed. It is not Changes, which decides what a page shows and has no authority over data.

- A deployment with no organizations (no control plane) has no Tasks.
- `RELIANT_WORK_ALL_ORGS=false` (`WorkConfig.all_orgs`, default true; read by the API server
  and the worker, at start) is the off switch: only the orgs holding control-plane's `work` org
  entitlement keep Tasks (`featuregate.NewEntitled`, as `featuregate.Engine` works). Nothing is
  deleted; an org that loses Tasks gets its rows back when it is turned on again.
- A surface that knows no caller (the tool reference, workflow validation) names the work
  tools, because the feature is Public. Who may run them is still asked per caller.

### Post-release verification and rollback

After the production release, the release operator must complete this checklist and record
its results against the release. Local tests are not evidence of live enablement.

1. Verify that all live API and worker replicas run the intended release, have
   `RELIANT_WORK_ALL_ORGS` unset (default true) or true, and have completed their rollout.
   Check deployment readiness, restarts, API errors and worker failures against the
   pre-release baseline; a partial rollout or a new sustained error increase fails the check.
2. Sign in as an ordinary live member of an organization that previously had no `work`
   entitlement (no staff grant or new entitlement). Reload the web app, select that org,
   and verify Tasks appears and its board loads. Confirm `WorkService.GetWorkAccess`
   reports `enabled=true` and `WorkService.ListWorkLanes` succeeds for the same org.
3. In that org, run `list_work` through an agent on the deployed worker. It must succeed
   (an empty result is valid), not merely appear in the tool reference. Compare its org
   context with the browser and RPC checks; missing tools, access denials, execution errors
   or disagreement between API and worker fail verification.
4. With a separate authenticated user who is not a member of that org, attempt the same
   org's `WorkService.ListWorkLanes` and `list_work` operation using that user's own
   credentials. Both must refuse access and return no org data. Tasks must not become
   accessible through a direct page URL either. `GetWorkAccess`, if queried, must not
   report enabled for this non-member. Any cross-org disclosure fails verification.

If any check fails, stop the rollout and redeploy with `RELIANT_WORK_ALL_ORGS=false`
for **both API and worker**; this is read at process start, so updating configuration alone
is not rollback. Verify all replicas have rolled over and are healthy, then repeat the
browser, RPC and worker-tool checks: the previously unentitled org must lose Tasks access,
an already entitled org must retain it, and the non-member must still be refused. This
restores entitlement-only access without deleting Tasks data. Record the failure and
rollback results before attempting enablement again.

## Storage

All tables carry `org_id` and use same-org composite foreign keys, as `gtm_*` does. The one
exception is `work_task_projects.project_id`, which references `projects (id)` alone because a
project can move to another org; the service checks the org on write and on read.

- `work_lanes` (name, category, position)
- `work_goals` (title, description, done_when, owner_user_id, due_on, parent_goal_id, closed_at, version)
- `work_tags` (name, parent_tag_id, color), `work_task_tags`, `work_goal_tags`
- `work_tasks` (number, title, description, done_when, lane_id, position, priority, goal_id,
  assignee_kind, assignee_id, source, source_ref, source_url, created_by_*, next_fence, version)
- `work_task_projects` (task_id, project_id)
- `work_waits` (task_id, kind, on_task_id, on_user_id, role, note, created_by_*, created_at,
  cleared_at, cleared_by_*)
- `work_links` (task_id or goal_id; kind; ref; url; title). Kinds: `chat`, `run`,
  `pull_request`, `release`, `error_issue`, `github_issue`, `linear_issue`, `task`, `url`
- `work_claims` (task_id, role, holder_kind, run_id, chat_id, workflow_name, user_id, fence,
  lease_until, state, reason)
- `work_comments` (task_id or goal_id, exactly one; author; body)
- `work_events` (task_id or goal_id, neither for a lane or tag; type, actor, data, occurred_at)
- `work_org_counters` (next task number)

A link stores no status. A `pull_request` link's state is read from `pr_records` when the link is
read, only where the viewer may read that record by its existing rule; otherwise it is unknown.
Release status is not resolved yet.

What a person wrote is the org's and stays under their id when their account is deleted, as with
`gtm_*`. Their active claims, and their runs', are released in the same transaction as the purge
(`internal/accountpurge`): a person's claim has no lease to run out.

Priority: `urgent`, `high`, `medium`, `low`, `none`.

## Surfaces

- `reliant.v1.WorkService`, domain in `internal/work`, handlers in `internal/handlers/work`.
  Task lists filter by lane, category, goal and tag (with descendants), assignee, projects
  (naming any of them; all must be readable), waiting, waiting on a given user (waits that ask any member included), claimed, creator kind and
  title.
- Agent tools (ten, tag `work`, feature-gated): `list_work`, `get_work_task`,
  `save_work_task`, `move_work_task`, `comment_work_task`, `link_work_task`,
  `list_work_goals`, `save_work_goal`, `claim_work_task`, `finish_work_claim`.
  The claim tools and the three reads are also usable as `invoke_tool` workflow nodes.
  Not given to agents: lane and tag settings; answering or taking over a wait (a person's);
  task history (`ListWorkEvents`); a list of members, so an agent asks a person with a wait on
  `me` or on any member and names who in the note.
- How an agent finds them. They are deferred (ten schemas on every turn would cost more than
  the one `load_tool` call): every built-in preset and workflow that declares
  `loadable_tools: ["*"]` can load `tag:work`, and plan mode the three reads. A general chat
  and an app's end user cannot. `load_tool` search also finds them by "task", "board",
  "backlog", "goal", "ticket" and "issue". A run that can load them is sent one row of the
  routing guide and the built-in `tasks` skill. The server adds that skill itself
  (`tools.WithServerSkills`), not the machine's synced catalog, so it follows the gate and
  needs no newer daemon.
- Outside MCP clients (Claude, ChatGPT, Cursor connected to Reliant): none yet.
- Product docs: `docs/features/tasks.mdx`.
- Web: Tasks in the nav, a board by lane, a list, a task page, a goals page, lane and tag
  settings. The owner picks from rendered mockups before any of it is built.
- Triggers: built-in integration `reliant`, events `task.created`, `task.lane_changed`,
  `task.assigned`, `task.waiting_changed`, `task.commented`, `task.claim_failed`. Match on
  `lane`, `category`, `project`, `assignee`, `tag`; CEL `filter` as for every other trigger.

## Order

1. Foundation: migration, domain, `WorkService`, gate.
2. Agent tools; web; import of our open Linear and GitHub work.
3. Triggers, the claim sweep, and one real build, review, fix, ship loop on our own tasks.
4. Tasks that live in GitHub, then Linear.
5. Roadmap view.

## Not doing

Sprints, estimates, custom fields, task types, nested tasks, per-project lanes, time tracking,
and pipeline noise (red mains and flakes stay in alerts and tests).
