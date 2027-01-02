# Replay-compatibility history fixtures

These JSON files are **real Temporal event histories** of `DynamicWorkflow`
runs, captured from an ephemeral Temporal dev server driving the production
worker registration path (`workersetup.NewWorker`) with a scripted LLM.

They are a contract: **the current workflow code must stay replay-compatible
with these histories.** `TestReplayFixtures` (in the parent package, plain
`go test`, no external dependencies) replays every fixture through the current
`DynamicWorkflow` registration on every test run.

## Why

Temporal re-executes ("replays") a workflow's recorded history through the
current code whenever a worker picks up an in-flight run — on deploy, worker
restart, or sticky-cache eviction. If the code now issues a different sequence
of workflow commands (activities, timers, side effects, signal handling,
`workflow.Go` coroutines, child workflows) than what the history recorded, the
run fails its workflow task with
`WORKFLOW_TASK_FAILED_CAUSE_NON_DETERMINISTIC_ERROR` (TMPRL1100) and retries
that failure **forever** — the run is wedged and makes no progress.

This happened in production: a multi-day run wedged after worker rebuilds
changed workflow code mid-run, and nothing caught it before deploy. These
fixtures make that class of change fail at **test time** instead.

## Fixture inventory

| Fixture | Workflow | Shape it pins |
|---|---|---|
| `agent_tool_loop.json` | `builtin://agent` | Plain agent loop: load → preflight/status bookkeeping → CallLLM → ExecuteTools (real bash) → CallLLM → end turn → completion. |
| `structured_agent_loop.json` | `builtin://structured-agent` | Inline loop node + inline agent pipeline (call_llm/execute_tools edges), a regular-tool iteration, then a response-tool iteration that exits the loop. |
| `router_dispatch.json` | `replay-router` (user-draft workflow, node-router → `builtin://agent` sub-workflow node) | Pitch-deck-like router dispatch: routing CallLLM with `node_routing_decision` response tool, dynamic dispatch, inline sub-workflow execution with `thread.mode: new` + inject, `save_message`. |
| `pause_resume.json` | `builtin://agent` (`ask: true`) | Signal machinery: `signal.question.*` blocking, `signal.pause` delivered while blocked, question resolution with feedback, park on the epoch-broadcast pause `Await`, `signal.resume`, second turn, second question, completion. |
| `compaction.json` | `builtin://agent` (tiny `compaction_threshold`) | Compaction edge: token count exceeds threshold after execute_tools → compact node (summary LLM request, new context window) → post-compaction turn → completion. |
| `greenfield_probe.json` | `builtin://agent` | A chat's first turn: the start event carries `GreenfieldProbe: true`, and the run schedules the `GreenfieldProbe` activity after preflight/status bookkeeping and before its first CallLLM. Fixtures recorded before that field existed (every other one, until regenerated) decode it as false and schedule no probe — which is why the probe needs no version gate. |
| `spawn.json` | `builtin://agent` | Spawn: a spawn tool call dispatches the child agent detached (`dispatchSpawnBackground`), settling immediately with a handle; the parent's loop blocks without spinning (`InlineLoopExecutor.awaitLiveDetachedSpawns`) until the detached child's completion lands in its mailbox, then reacts to it on its next turn. |
| `spawn_failure.json` | `builtin://agent` | Sub-agent failure isolation: the spawned agent's `CallLLM` fails (the scripted driver fails that agent's requests only — `ScriptedLLM.FailWhen`), its exhausted step ends THAT agent (`subagent-exhaustion-fails-agent` marker, a thread-scoped `WorkflowError`, the failed report into the parent's mailbox, the spawn's terminal "failed"), and the parent — never paused — takes one more turn and completes. |
| `spawn_failure_resumed_by_message.json` | `builtin://agent` | A stopped sub-agent resumed by a message (prod, workflow 9fbaace8): the spawned agent's first `CallLLM` is rejected by its provider and fails at once (non-retryable), the agent stops and reports to its parent, the user messages it through the production `SendAgentMessage` handler, and its `thread_wake` doorbell relaunches it (`message-resumes-stopped-subagent` marker, the agent's row back to "started") so its next `CallLLM` reads the message; its completion reaches the parent under a fresh report slot, and the parent finishes. Replayed under the run's own workflow id (`loadFixtureHistory`): the doorbell names the agent's thread, which is derived from that id. |
| `late_user_message.json` | `builtin://agent` | Late wake: a `thread_wake` signal lands while the run's only (tool-less) turn is in flight, with nothing queued for its `pending_inbox` probe and nothing live. The loop-exit gate re-enters for it (`late-user-wake-gets-a-turn` version marker, a second `CallLLM`) instead of completing. A history recorded before that change — one `CallLLM`, then completion, with the signal unanswered — must keep replaying that way; that is what the version marker is for. |
| `question_answer_continues_run.json` | `replay-answer-graph` (user draft: one top-level `call_llm`, no agent loop) | A run ending with a question's answer no turn read: `SendMessage` delivers it (under `threadwake.WithRunContinuation`) while the run's model call is in flight, and after completion the run records `question-answer-continues-run`, drains its root thread's mailbox (`DrainAgentMessages`) and continues as new. The history kept is that first execution's: a drain that succeeds schedules nothing beyond these commands. |
| `continue_option.json` | `replay-continue-option` (user draft: an async `ask_question`, a `call_llm`, then `mode: get`) | A run that reads "Continue" as the answer to a question that lists it as an option: `continue-option-is-selected` is recorded after the second `QuestionAsync`, `selected` holds the label, and the run takes that branch and calls the model again. A run whose answer the gate does not change records no marker. |
| `late_message_at_run_end.json` | `replay-late-message` (user draft: `builtin://agent`, then a `finally` step that asks the model once more) | A message no person sent (another run's or agent's: a `thread_wake` with `keeps_run_identity`) lands while the `finally` step's model call is in flight, after the agent's last turn. The run continues as new for it instead of completing. The history kept is that first execution's. |
| `late_message_on_used_up_budget.json` | `builtin://agent` (`max_tool_calls: 1`) | One of the run's own agents writes to a sub-agent during its last turn, on a budget its parent used up by starting it. `budget-holds-for-restarts` is recorded and the sub-agent completes without a second `CallLLM`. A run on which no budget is used up records no marker. |
| `late_message_for_stopped_agent.json` | `replay-late-message` | The same window, with the message for a sub-agent that stopped on an error: the run continues as one that resumes the agent (`WorkflowInput.Resume`). Replay compares a continue-as-new by its command only, so what the successor's input carries is pinned by the e2e tests in the parent package, not here. |
| `stopped_agent_own_budget.json` | `replay-late-message` | The run such a one continues as, where the agent's preset sets a budget (`max_tool_calls: 2`) and one call of it is left. `stopped-agent-keeps-own-budget` is recorded where the run takes the budget over; the agent makes that call, ends at its budget and reports to its parent. A run whose input holds no such budget records no marker. |
| `agent_started_again.json` | `builtin://agent` | An agent whose preset sets a budget stops on an error while a sub-agent it started is running, and its parent starts it again with another preset (`max_tool_calls: 2`). `sub-agents-follow-agent-budget` is recorded where the sub-agent first runs under another budget than the one it was started under. Its one call counts there, so the agent ends after one call of its own. A run in which no agent is started again records no marker. |
| `resume_by_run_at_run_end.json` | `replay-late-message` | The same window, with a resume another run asked for (`signal.usage_limit.retry` with `all_stopped` and `keeps_run_identity`) instead of a message: the chat-wide lookup finds the stopped agent while the run is ending, and the run continues as one that resumes it. Recorded by the code from before the mark, which this pins as adding no command. |
| `machine_wait.json` | `builtin://agent` (a `RemoteExecutor` over a router whose machine attaches 65s after the first check; text-only) | A run held for a machine that is still starting: the first `PreflightDaemonCheck` polls a whole 60s slice and reports `waiting`, the run sleeps on its 30s recheck timer, and the next check finds the machine up before the first `CallLLM`. |
| `machine_wait_signaled.json` | same | The same wait woken by its machine: the `machine_wait` signal (sent by the api-server when one of the user's machines connects) lands while the run sleeps on the recheck timer, the timer is cancelled, and the check runs at once. |
| `workflow_panic.json` | `replay-panic` (user draft: one top-level `call_llm`) | A panic in workflow code: `workflowPanicInjector` (`panic_injector_test.go`) panics on the run's root coroutine where it schedules `CallLLM`. The run recovers it, records the `workflow-panic-fails-run` marker, runs `Cleanup`, shows the panic (`WorkflowError`), records itself failed (`WorkflowStatus`) and fails. Every replayer runs the injector too — it touches no other workflow — so the history replays the panic it was recorded with. |
| `usage_limit_wait.json` | `builtin://agent` | A run held for a provider usage limit: the spawned agent's first `CallLLM` is refused with a window resetting seconds from now, the agent writes its wait marker (`UsageLimitWait`), parks on a durable timer (reset plus margin), clears the marker (`UsageLimitWait`), retries the same step (`usage-limit-wait` and, now, `usage-limit-failover` version markers) and completes; the parent never sees a failure, hears the completion and finishes. |
| `ask_user_yields_to_message.json` | `builtin://agent` (`tools: [ask_user]`) | An `ask_user` wait ended by a message instead of an answer: the agent asks with `blocking: true` (`ask-user-async/<tool call>` version marker, `QuestionCreate`, 24h timer), the user messages the asking thread through the production `SendAgentMessage` handler, its `thread_wake` doorbell ends the wait (`ask-user-yields-to-thread-input/<question>/1` version marker, timer cancelled), the question is resolved unanswered (`QuestionResolve`), and the next `CallLLM` drains the mailbox, reads the message and completes. |
| `ask_user_async_by_default.json` | `builtin://agent` (`tools: [ask_user]`) | ask_user's default: a call with no flag records `ask-user-async/<tool call>` at `askUserAsyncByDefault`, posts an async question (`QuestionCreate`) and returns with no timer or signal wait; the next `CallLLM` carries on and the run completes with the question still pending. |
| `capacity_wake_resumes_stopped_agent.json` | `builtin://agent` | A chat-wide capacity wake (`capacity-wake-resumes-chat` marker at run start): the spawned agent's first `CallLLM` is refused for spent credit and fails at once, the agent stops and reports to its parent, and while the parent reads the failure "Retry now" goes through the production `RetryUsageLimitWait` handler. The wake (`signal.usage_limit.retry`) resumes the stopped agent (its row back to "started") with no message to it; its next `CallLLM` is served, it reports a completion under a fresh slot, and the parent finishes. |
| `capacity_wake_resumes_spent_reliant_credit.json` | `builtin://agent` | The wake after a top-up: the root's `CallLLM` is refused for spent Reliant credit, fails at once (`ProviderCreditExhaustion`) and self-pauses the run. The user's chats are woken (`WakeUserChats`, as `SyncReliantProvider` does), the run releases that pause (`capacity-wake-resumes-spent-reliant-credit` marker) and the retried `CallLLM` completes it, with no message and no resume. |
| `interrupt_during_tool_batch.json` | `builtin://agent` (`tools: [fetch, manage_machine]`) | "Interrupt & send now" during a tool batch: `AutomationApprovalPreview` for the activation call, `ExecuteTools` held running, a queued message (`thread_wake`) and the production `threads.InterruptThread` (`interrupt_thread`) cancel it; the `interrupt-settles-tool-step` marker and one `ExecuteTools` that runs nothing (`InterruptedTurn`) settle the batch, and the next `CallLLM` delivers the message and completes. |

| `collaborator_message.json` | `builtin://agent` (a project in an org, chat collaboration on) | A chat member's message (chat-collaboration §12): the owner starts the chat, a member granted reply sends through the production `SendMessage` handler while the first turn is in flight, the message is queued with its author and drained as theirs, and the next `CallLLM` reads it tagged `<message from="Dana" earlier_turns_from=…>`. Authorship lives in Postgres and the activities, never in a workflow input: the command sequence is a single-person chat's, and this pins that it stays so. |

| `provider_switch_waiting_spawn.json` | `builtin://agent` | A root model picker update while a general spawn waits on a usage limit. `chat-provider-switch-preserve-tags/update/<n>` binds descendant routing to the chosen provider without creating the old concrete-root-model fallback lease. Durable stopped-descendant lookup and the wait retry are versioned. |

## Frozen sets

`frozen/<set>/*.json` are histories that runs ALREADY IN FLIGHT were recorded
with. `TestReplayFixtures` replays them exactly like the current set, but
nothing ever regenerates them, and `TestFrozenFixturesAreUnchanged` pins their
bytes (each set's `SHA256SUMS`). Each set has a README naming the shape it
pins and the `workflow.GetVersion` gate that keeps it replaying.

They exist because the current set cannot catch a break on its own: it is
rewritten by `task replay-fixtures`, so it only proves the code replays
histories the same code just recorded. #641 reordered the run's startup
(preflight after "started"), regenerated every fixture, passed this suite, and
on the 2026-10-09 deploy wedged every run in flight with the old order —
chats 97654413 and 3f03dc31 retried their workflow task with TMPRL1100 for
hours while showing as active. `frozen/2026-10-08-preflight-before-started` is
that shape.

| Set | Pins | Kept replaying by |
|---|---|---|
| `2026-10-08-preflight-before-started` | Every fixture at `fbca55fe^`: `PreflightDaemonCheck` scheduled before the "started" `WorkflowStatus` | `preflightAfterStartedChangeID` (`runtime/workflow.go`) |
| `2026-10-10-machine-wait-ten-minute-budget` | `machine_wait.json` at `43c3e8fc`: the old 10-minute wait, 60s slices with a 2s timer between them | No gate: the durable wait issues the same commands (a timer is matched by id, not duration; an activity by type, not input) — this set is the proof |
| `2026-10-10-subagent-exhaustion-pauses-run` | `spawn_failure.json` recorded at `78bfc941`: a sub-agent's exhausted step self-pauses the whole run; a resume re-dispatches it | `subAgentFailsAloneChangeID` (`runtime/subagent_failure.go`) |
| `2026-10-10-panic-wedges-workflow-task` | `workflow_panic_healed.json`: a run whose panic wedged its workflow task on `60d63966` (two failed attempts, `yield during panic unwinding`), then picked up and failed cleanly by the fixed worker | `panicFailsRunChangeID` (`runtime/workflow_panic.go`) |
| `2026-10-18-usage-limit-pauses-run` | Every fixture at the commit before usage-limit waiting: a provider usage limit stops the sub-agent (or pauses the root) with no wait marker or timer | `usageLimitWaitChangeID` (`runtime/usage_limit_wait.go`) |
| `2026-10-19-usage-limit-no-failover` | `usage_limit_wait.json` at the commit before account failover: a usage limit waits for its own reset whatever the activity reports about the provider's other accounts | `usageLimitFailoverChangeID` (`runtime/usage_limit_wait.go`) |
| `2026-10-19-usage-limit-no-stay` | `usage_limit_wait.json` at the commit before the stay refinements: a probe bench is read as a reset, and a fallback stay lapses at its first end | `usageLimitStayChangeID` (`runtime/usage_limit_wait.go`) |
| `2026-10-21-ask-user-ignores-thread-input` | An `ask_user` wait recorded before it yielded: a `thread_wake` and an `interrupt_thread` for the asking thread land inside the wait and are ignored; the answer ends it | `askUserYieldChangeID` (`runtime/ask_user_yield.go`), asked per observation |
| `2026-10-22-ask-user-blocks-by-default` | `ask_user_yields_to_message.json` at `cbc5221a`: an ask_user call with no flag, recorded when that meant blocking — no `ask-user-async` marker, `QuestionCreate` then the 24h timer | `askUserIsAsync` (`runtime/ask_user_async.go`): `ask-user-async/<tool call>` answers `DefaultVersion`, which blocks |
| `2026-10-23-capacity-wake-ignored` | Every fixture at `a84e40ac`, plus `capacity_wake_ignored_while_paused.json` and `capacity_wake_ignored.json`: a capacity wake (`signal.usage_limit.retry`) that lands while the root is self-paused on spent credit, or with a sub-agent stopped on it, is never read — no usage-limit wait started the listener — and only `signal.resume` (or nothing) moves the run | `capacityWakeChangeID` (`runtime/capacity_wake.go`), asked at run start |
| `2026-10-30-bookkeeping-regular-activities` | Every fixture at the commit before local bookkeeping: `ActivityLoadWorkflow`, `LoadPresetParams` and `WorkflowCheckpoint` scheduled as regular activities | `bookkeepingLocalGate` (`runtime/bookkeeping_local.go`), asked at the run's first definition load |
| `2026-11-20-interrupt-redispatches-tool-step` | `interrupt_redispatches_tool_step.json` at `81983b55`: an interrupt that cancels a tool batch re-dispatches the same step — its activation preview runs again before the second `ExecuteTools` | `interruptSettlesToolStepChangeID` (`runtime/interrupt_settle.go`) |
| `2026-11-25-requires-cli-login-llm-gateway` | `requires_cli_login.json` and `run_llm_gateway.json` at `0d3f7684e`, the last commit with `requires.cli_login` and a run node's `llm_gateway` (shipped in v1.29.0, then removed): a cli_login-only run schedules `PreflightRequirements`, and a recorded definition carrying either key re-parses on replay | `cliLoginRemovedChangeID` and `dropRemovedDefinitionKeys` (`runtime/removed_definition_keys.go`) |
| `2026-12-25-reliant-credit-pause-ignores-wake` | A turn refused for spent Reliant credit and recorded before a capacity wake retried it: the root self-paused after five attempts, and a sub-agent stopped, each ignoring the wake | `reliantCreditWakeChangeID` (`runtime/capacity_wake.go`), asked at the failure |
| `2026-12-30-continue-option-left-out` | `continue_option_left_out.json`: "Continue" picked from a question that lists it, left out of `selected`, and the run branched on that | `continueOptionChangeID` (`runtime/question_async_flow.go`), asked only for an answer it changes |
| `2027-01-01-late-message-on-used-up-budget` | `late_message_on_used_up_budget.json`: a sub-agent on a used-up budget, with one `CallLLM` more than it has now | `budgetHoldsForRestartsChangeID` (`runtime/loop_budget.go`), asked only where it changes what the run does |
| `2027-01-01-pause-restarts-router-and-parallel` | Three runs paused with an activity out: a router inside a sub-workflow (the resume ran the sub-workflow from its first step), and a parallel loop with `fail_fast` (ran every iteration again) and with `continue` (counted the cut-off iteration as failed) | `resumeInPlaceChangeID` (`runtime/resume_in_place.go`), asked only once a pause cut something off there |

Retire a set only together with its gate, once no run older than the gate's
deploy can still be open.

Two gates are pinned outside these sets. One is `lowerContinueAsNewChangeID`
(`runtime/continue_as_new.go`, the 40k → 10k soft continue-as-new threshold).
Its old shape only differs past 10,000 events, too large to check in, so
`TestLoweredCANThreshold_VersionGate` and
`TestLoweredCANThreshold_InFlightRunRollsOverOnDeploy`
(`runtime/continue_as_new_version_test.go`) record it on a dev server in the
test, replay it through the current code, and fail when the gate is removed.

The other is `stoppedAgentKeepsBudgetChangeID` (`runtime/loop_budget.go`). Its
old shape is a worker that predates `SpawnHandoff.OwnBudgets` given an input that
holds it. `TestStoppedAgentKeepsBudgetReplay` (`runtime/loop_budget_test.go`)
records it on a dev server in the test, and fails when the gate is removed.

## When `TestReplayFixtures` fails

Your change made `DynamicWorkflow` (or code it calls **inside the workflow
sandbox** — executors, routers, CEL/template evaluation that gates commands)
emit a different command sequence for at least one recorded history. If it
deploys, every in-flight run recorded with that shape fails its next workflow
task with TMPRL1100 and retries it forever.

Things that break replay: adding/removing/reordering `workflow.ExecuteActivity`
calls, changing an activity's registered name, adding/removing timers
(`workflow.Sleep`, `workflow.NewTimer`), changing `workflow.Go` coroutine
structure, changing side effects, or changing any branch condition that gates
the above. Things that do NOT break replay: activity *implementation* changes,
changes to values that don't alter the command sequence (activity inputs and
options included, and a timer's duration — a replayed timer is matched by its
id), logging. If you rely on that to skip a gate, prove it the way
`frozen/2026-10-10-machine-wait-ten-minute-budget` does: record the old shape
with the old code, freeze it, and replay it against the new.

**Make the change replay-compatible, then freeze the old shape:**

1. Gate the change with `workflow.GetVersion(ctx, "<change-id>",
   workflow.DefaultVersion, 1)`: a history without your marker keeps the order
   it was recorded in; a new run records the marker and takes the new path.
   Call it at the point where the two paths first differ, and only on the
   path that differs (the preflight gate is only consulted when the run needs
   a daemon). The runtime already carries a dozen of these; follow them.
2. Freeze the current fixtures BEFORE regenerating — they are the shape the
   in-flight runs have:

   ```
   task replay-fixtures:freeze NAME=<yyyy-mm-dd>-<what-changed>
   ```

   and add a README to the new set (shape, gate, incident if any).
3. Regenerate the current set: `task replay-fixtures`. The new fixtures carry
   your marker; the frozen set still replays without it.

### Marker-less histories of two different shapes

A gate only distinguishes "recorded before the gate" from "recorded with it".
If a break has ALREADY shipped ungated — as #641 did — there are two
marker-less shapes in flight, the one before the break and the one the break
recorded, and no `GetVersion` call can tell them apart. Nothing a workflow can
read deterministically before the divergence (start time, inputs, build id)
reliably separates them either: #641's own fixtures were recorded before prod
chats that still ran the old code. Pick the population to keep (for #641: the
older one — every long-lived parked chat), freeze it, and rely on recovery for
the other: the reconciler terminates a run whose latest workflow task failed
TMPRL1100, and the resume path refuses to reset-and-replay such a history
(`ErrReplayDiverged`) and starts a fresh execution at the checkpoint instead.
That recovery loses the old run's in-memory node outputs and costs a visible
interruption, which is why the gate comes first.

## Regenerating

`task replay-fixtures` — runs the build-tagged generator
(`go test -tags replayfixtures ./internal/workflow/runtime/replaytest/`, which
boots an ephemeral Temporal dev server per run and drives every scenario with
the scripted LLM — no model is ever called), rewrites every `fixtures/*.json`,
then runs the untagged replay test to verify the new fixtures replay cleanly
against the current code.

### Which Postgres it uses

The generator's database is internal/db's test database (`db.SetupTestDB`):
a fresh copy of the migrated schema on forge pgtest's server, an embedded
Postgres of the major `forge.yaml` declares, booted on demand and shared by
every test process on the machine. Nothing needs starting, and nothing shared
is written to. Set `FORGE_TEST_POSTGRES_URL` (a maintenance DSN, database
`postgres`) to use a server of your own instead; it must run the declared
major. `DATABASE_URL` is never read.

The two steps are also fine to run by hand, which is all the task does:

```
go test -tags replayfixtures -count=1 -timeout=10m -v ./internal/workflow/runtime/replaytest/
go test -count=1 -timeout=5m -v -run TestReplayFixtures ./internal/workflow/runtime/replaytest/
```

Add `-run TestGenerateFixture_PauseResume` (for example) to the first to
regenerate a single fixture.

Add a new fixture by adding a `TestGenerateFixture_*` scenario in
`generate_gen_test.go` — prefer shapes that mirror an e2e story
(`e2e/stories/`) so the pinned history corresponds to a flow that is verified
end-to-end.

### The scripted LLM is shared — auxiliary requests must not consume turns

A scenario's `Turn`s are for the AGENT LOOP. Other production code paths share
the same injected driver and are not part of that sequence: the compaction
summary, and **chat title generation**, which `StartChat` dispatches as its
own workflow that races the agent loop. `ScriptedLLM.StreamResponse` recognizes
each and answers it with a canned reply instead of advancing the script.

This is the sharp edge, and it has drawn blood once. Titling used to call
`SendMessages`, so it stayed off the scripted path by construction; #229
switched it to `accumulator.StreamAndAccumulate` (the Codex backend requires
`stream: true`) and it silently began consuming turn 1 of every scenario. Each
fixture then recorded a shape one turn short — `agent_tool_loop` lost its
`ExecuteTools` entirely — and those truncated histories still replayed **green**,
so the suite looked healthy while pinning the wrong contract.

Two guards in `ExportHistory` now make that loud instead of silent: a scenario
that runs past the end of its script, or that consumes fewer turns than it
scripted, **refuses to export** rather than overwriting a good fixture with a
degenerate one. If you add a consumer that calls the LLM outside the agent
loop, teach `StreamResponse` to recognize it — identify it by something
structural (the tool the request is pinned to), not by prompt wording, which
drifts.

Sanity-check a regenerated fixture by its activity mix, where a truncated shape
is obvious at a glance:

```
jq -r '.events[] | select(.eventType=="EVENT_TYPE_ACTIVITY_TASK_SCHEDULED")
       | .activityTaskScheduledEventAttributes.activityType.name' \
  fixtures/agent_tool_loop.json | sort | uniq -c
```

### The generator needs a synced config snapshot

`newHarness` writes a `project_configs` row under a non-seed daemon id, standing
in for the daemon's config push. Without it `Config.SnapshotSynced` stays false,
and a node that preloads skills (the spawn scenario's `general` child requests
`general-agent`) treats the empty catalog as *not yet known* and therefore
RETRYABLE — so `CallLLM` retries to its limit and the workflow fails. The
generator has no daemon, so an empty snapshot from a real-looking daemon is the
truthful answer: a daemon has reported, and this project genuinely has no skills.

## Determinism of regeneration

Two generation runs do **not** produce byte-identical files: histories embed
server-assigned timestamps, run IDs, task-queue suffixes, and DB-generated
IDs inside activity payloads. That is expected and harmless — replay
compatibility is about the **command sequence**, not payload bytes. The
ordered event-type sequence is stable across runs for these scripted
scenarios (verified by generating twice and diffing), with one known benign
exception: in `router_dispatch.json` a fire-and-forget `SaveMessage`
activity's STARTED/COMPLETED events race workflow completion, so they may or
may not appear at the tail of the history. The workflow's command sequence is
identical either way and both variants replay cleanly. `spawn.json` is the
other exception, and there the command order itself varies: the parent's
exit-candidate turn races the child's only turn (see
`TestGenerateFixture_Spawn`), so the two threads' activities interleave
differently from one generation to the next. Every interleaving replays
cleanly against the same code — 24 independent generations were replayed to
check — so a reordered `spawn.json` diff is not a change by itself; compare its
activity mix instead. Whitespace/key-order
of the JSON is normalized at export. Review regeneration diffs by event-type
sequence, e.g.:

```
jq -r '.events[].eventType' fixtures/agent_tool_loop.json
```

## Caveats

- The replay test only covers the shapes captured here. A non-deterministic
  change on a path no fixture exercises (e.g. parallel loops, multiple
  concurrent spawns, daemon-offline breaker) will not be caught — add a
  fixture when you add or materially change such a path.
- Fixtures pin the workflow-side contract of activity *interfaces* recorded in
  history (names, payload decoding), not activity implementations.
- The replayer runs only a history's COMPLETED workflow tasks: one that ends on
  a task in flight (a wedged run, retrying a failed task) replays through its
  last completed task and never runs the live one. So a history exported while
  a run is wedged pins nothing about how the wedge ends. To pin a change that
  heals a wedge, record the run across the change — wedge it on the old build,
  let the new build pick up the retry — as
  `frozen/2026-10-10-panic-wedges-workflow-task` was.

## Replaying a deployed environment's live runs

The fixtures pin shapes recorded in a harness. They cannot tell you whether the
runs that actually exist in an environment will replay on a build. That is the
question for every release, and the first one in every wedge investigation.
`TestReplayRecordedHistory` (`prod_history_replay_test.go`, build tag
`prodreplay`) answers it from histories downloaded out of that environment's
Temporal:

```
temporal workflow show --workflow-id <id> --output json > /tmp/h/<id>.json
REPLAY_HISTORY=/tmp/h \
REPLAY_PAYLOAD_DSN='postgres://…/reliant?sslmode=disable&options=-c%20default_transaction_read_only%3Don' \
  go test -tags prodreplay -run TestReplayRecordedHistory -v -count=1 \
  ./internal/workflow/runtime/replaytest/
```

`REPLAY_PAYLOAD_DSN` points at the environment's reliant database, which holds
the claim-checked payloads. The harness only reads it. Replay re-encodes
re-issued activity inputs, and those writes are discarded on purpose. A
read-only connection that is not wrapped this way panics inside
`ExecuteActivity`, with "yield during panic unwinding", and that looks exactly
like a replay break.

Histories and payloads are user data, so they are never committed. A shape
worth keeping goes in as a frozen fixture recorded by the generator.

Measured on 2026-10-10 against prod's two live runs, 97654413 (11,319 events)
and 098c210d: both fail with TMPRL1100 at ActivityId 11 on `cc4ef48d` (the
build before #672), and both pass on `d3b903f1`. Prod was then running
`4c6f6d3e`, which differs from `d3b903f1` only in `internal/db`.
