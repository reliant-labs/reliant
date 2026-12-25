# Frozen: spent Reliant credit that no capacity wake retried (recorded before capacity-wake-resumes-spent-reliant-credit)

Two `builtin://agent` histories recorded on `c582d2419c`, whose `CallLLM` is
refused for spent Reliant credit (`RELIANT_MANAGED_QUOTA_EXHAUSTED`):

- `reliant_credit_pause_ignores_wake.json`: the root's call is retried down its
  whole ladder (attempt 5) and the run self-pauses. A capacity wake
  (`signal.usage_limit.retry`, event 59) lands while it is paused and releases
  nothing; `signal.resume` (event 63) does, and the run completes.
- `reliant_credit_stopped_agent_ignores_wake.json`: a sub-agent stops on the same
  refusal and reports to its parent. The wake that follows leaves it stopped.

After the change such a failure is one a capacity wake retries
(`internal/workflow/runtime/capacity_wake.go`). When the paused history replays
unversioned, the wake at event 59 releases the pause and schedules the
"started" `WorkflowStatus` before the history's `signal.resume`, which is
TMPRL1100. This was verified by removing the gate.

What keeps them replaying is `reliantCreditWakeChangeID`, asked at the failure:
these histories have no marker there, so they take the old path. The sub-agent
history also replays without the gate, because resuming its agent is behind
`message-resumes-stopped-subagent`, which it never recorded.

Both were recorded with scratch generators (the pre-change runtime, the shared
replay harness). Retire this set only together with the gate, once no run started
before the gate's deploy can still be open.
