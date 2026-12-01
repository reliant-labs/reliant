# Run event log: one log per run, with a monotonic seq

Reliant Engine slice 0, track 0c ([reliant-engine.md](reliant-engine.md) §3.4,
§11). This is the storage and the internal read that Engine slice 1's
`StreamRunEvents(run_id, after_seq)` and webhooks out will serve. No public RPC
exists yet.

## What it is

`run_event_log` holds one append-only log per **root run** (the workflow
`StartRun` returns, `workflows.parent_id IS NULL`). Every event has a `seq` that
is dense and monotonic per run: 1, 2, 3, ... in commit order. A reader resumes
with `seq > after_seq`, passing the last seq it saw.

The log is a **projection** of what the run already writes to the chat update
ledger (`chat_updates`), not a second source of truth. Every ledger insert goes
through `store.AppendChatUpdate` or `store.SaveMessageAtomic`; both call the
projection (`store.ProjectRunEvent`) right after `ApplyChatUpdateHead`, in the
same transaction. So an event exists exactly when its ledger row does: a
rolled-back write leaves neither.

```
run_event_log          (run_id, seq) PK; chat_id, workflow_id (the writer),
                       event_type (closed set, CHECK), event_version,
                       source_kind 'chat_update', source_id (chat_updates.id),
                       payload jsonb, occurred_at
run_event_log_counters run_id PK; chat_id, last_seq, lifecycle (last run.* event)
```

The internal read is `runlog.Service.Events(ctx, userID, runID, afterSeq,
limit)` (`internal/runlog`): the caller must own the run's chat
(`authz.CanOwnChat`), a missing, child or foreign run is NotFound, and the page
is clamped to 1000.

## Why a materialized projection with its own counter

- **Not `chat_updates.sequence_number`.** It is per chat, not per run: one chat
  hosts several root runs (one per turn) and their children. And the ledger is
  compacted by retention (`CompactChatUpdatesSQL`, `compacted_through_seq`), so
  a replay from it could lose rows a run's reader has not seen.
- **Not `run_events`.** It is the workflow-event trigger outbox: three outcomes
  (finished, failed, blocked), no seq, no node or message events.
- **Not a view over the ledger.** A view cannot give a dense per-run seq that
  stays stable under compaction, and resolving each row's root run at read time
  would walk `workflows.parent_id` per row.

## Why the seq is safe

`projectRunEventSQL` is one statement: resolve the root run, upsert the run's
counter row (`last_seq + 1 ... RETURNING`), insert the log row under that seq.

- The upsert's row lock is held to COMMIT. A second writer of the same run waits
  on it and then reads the committed counter (READ COMMITTED re-evaluates the
  conflicting row), so it takes the next number. Seq order is therefore commit
  order: a reader that has seen seq N can never later find a row below N commit,
  so `seq > after_seq` never skips one.
- A rollback releases the lock with the counter unchanged, so the number is
  taken back and the seqs stay dense (no gaps).
- Lock order: every caller is inside a ledger write that already took the chat's
  `update_stream_counters` row, and a run belongs to one chat. The run counter is
  always taken second and nothing takes it first, so it adds no deadlock cycle.
  (Writers of one run are in fact already serialized by their chat's counter;
  `TestRunEventLog_ConcurrentAppendsAreDenseAndResumable` proves the run counter
  is safe on its own, without it.)

Cost on the write path: a ledger row whose type maps to nothing (messages from a
person, threads, refetches, stream markers, most tool and error rows) costs no
JSON parse and no statement. A mapped row costs one statement.
`SaveMessageAtomic` reads role and workflow from the write itself, with no parse.

## Resolving the run

The update names the workflow that wrote it (`data.workflow_id`; the
`<workflow>:<node>` entity of a node event; the message's `WorkflowID`). The
statement walks `workflows.parent_id` from it to the root (only within the chat,
at most 64 deep). A root run's own status is filed under itself without a walk.
An update that names no workflow (a tool call) is filed under the chat's current
run (`chats.workflow_id`). If nothing resolves (no workflow row yet, a workflow
of another chat), the event is skipped: the ledger write never fails for its
projection's sake.

## Event types and the mapping (v1)

The set is closed and versioned: `core.RunLogEventTypes`, the table's CHECK
(pinned to each other by `TestRunLogEventTypesMatchTheCheck`) and
`event_version` (1). Adding a type is a migration plus a Go constant; changing a
payload shape bumps the version.

| Event | Ledger source | Payload |
|---|---|---|
| `run.started` | WORKFLOW_STATUS of the root (`parent_workflow_id` empty), `started` | workflow_name, status |
| `run.resumed` | root `started` with `resumed: true` (now written by WorkflowStatus), or a `started` after `run.paused` | as above |
| `run.paused` | root `paused` | as above |
| `run.completed` | root `completed`, outcome not `failure` | + outcome |
| `run.failed` | root `failed`, or `completed` with outcome `failure` | + outcome |
| `run.canceled` | root `cancelled` | as above |
| `node.started` | NODE_EXECUTION status RUNNING | node_id, node_type, status, parent_node_id, iteration |
| `node.completed` | NODE_EXECUTION COMPLETED, or SKIPPED (`skipped: true`) | + duration_ms |
| `node.failed` | NODE_EXECUTION FAILED; CANCELLED as status `cancelled` | + error_message |
| `approval.requested` | APPROVAL `pending` | approval_id, approval_type, title, status, thread_id |
| `approval.decided` | APPROVAL `approved`, `denied`, `expired`, `cancelled` | as above |
| `question.asked` | QUESTION `pending` | question_id, status, thread_id, node_id, tool_call_id, async |
| `question.answered` | QUESTION `resolved` (answered, closed, or withdrawn: `withdrawn_reason`) | as above |
| `message.completed` | MESSAGE written by `SaveMessageAtomic`, role ASSISTANT, with a workflow | message_id, thread, role, node_id |
| `tool.called` | TOOL_CALL status `executing` | tool_call_id, tool_name, node_id |
| `budget.exceeded` | ERROR whose message carries the `RELIANT_ORG_POLICY_REFUSED` marker with `member_spend_cap_reached` or `org_spend_cap_reached` | reason, error_id, thread |
| `message.delta` | none (gap) | |

The run lifecycle is kept on the counter row (`lifecycle`): a run.* event equal
to the current one (a retried activity repeating `started`, `paused` or a
terminal) is dropped without consuming a seq, and `started` while already
started or resumed is dropped too. A child workflow's status is no run.* event:
its spawning node's node.* events cover it.

Payloads carry ids and statuses, never message content, tool arguments or
credentials. Slice 1 enriches by id (a message's content, an answer) at read
time.

## Gaps (what v1 does not project, and why)

| Gap | Why | Slice 1 option |
|---|---|---|
| `message.delta` | Streaming deltas are live-only on NATS (`internal/streaming/nats.go`) and never persisted. The durable log cannot hold them. | Interleave the live NATS deltas into the stream after `after_seq` catches up; they are not resumable. |
| `tool.called` argument shapes | `ToolCallUpdate` carries no arguments; they live in the assistant message's tool_use block. | Read the block by tool_call_id at read time, with the credential redaction the transcript already applies. |
| Spawn tool calls | The spawn path emits `backgrounded` and terminal statuses through `EmitToolCallStatus`, never `executing`, so a spawn is no `tool.called`; the child's node events and its spawning node cover it. | Map the spawn's first status if a consumer needs it. |
| Node cancelled | No writer emits NODE_EXECUTION CANCELLED today; mapped to `node.failed` with status `cancelled` should one appear. | A `node.canceled` type (a migration and a version bump) if needed. |
| `message.completed` repeats | A message re-saved through `SaveMessageAtomic` (a retried activity) projects again under a new seq. Readers dedupe on `message_id`. | Dedupe in the projection on (run, message_id) if it matters. |
| Messages not via `SaveMessageAtomic` | Messages a person sends, and the few written by `messagewrite`/approval denial, are not assistant output; they are not projected. | |
| Events before the workflow row | A child's node event that lands before its `workflows` row exists cannot resolve its root and is skipped. The WorkflowStatus activity writes the row before its own status update, so this is rare. | |
| Rows written before this release | No backfill: a run that started before the migration has a log from the first event after it. | A one-off backfill from the ledger if wanted. |

## Retention and purges

The account purge (`internal/accountpurge`) and the project delete
(`store.DeleteUserProject`, including a thinning slice) delete both tables by
chat_id beside `chat_updates`. Ledger compaction does not touch the run log (it
is the point of having one).

Run retention (`internal/db/run_retention.go`, the worker's hourly
`run_retention` loop) deletes a run's log once the run **finished** more than
`run_event_log_retention` ago (worker config, default `2160h`, 90 days, the
pinned catalog's `store.CatalogSnapshotRetention`; `0` turns it off).
"Finished" is judged on two signals, both required:

- the root run's `workflows` row, the run's record: STOPPED with reason
  completed, failed or cancelled (never paused, running or pending), and
  `completed_at` before the cutoff;
- the log's own newest event is older than the cutoff too, so an event
  projected after the run stopped holds the log as long.

The log's lifecycle (`run_event_log_counters.lifecycle`) is not used: runs that
started before the log existed have none. Each pass reads the counters a page at
a time, deletes a due run's rows in batches up to the seq it judged (an event
appended meanwhile is kept), lowest first, and records nothing: a run whose log
is gone is no longer due, and a part-pruned one still is.

**The counter row is kept.** A chat's root run id is reused: a follow-up message
reactivates the same root workflow (`WorkflowStatusActivity`), whose events land
in the same log. With the counter deleted, the next event would take seq 1 again
and a reader resuming from an old seq would silently skip events. Kept, seq
carries on at `last_seq + 1`; a reader of a pruned run sees its events start
above 1. A counter row is a few dozen bytes per root run and leaves with its chat
in the purges.
