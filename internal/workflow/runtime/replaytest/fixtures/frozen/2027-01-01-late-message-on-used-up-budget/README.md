# Frozen: a sub-agent on a used-up budget (recorded before budget-holds-for-restarts)

`late_message_on_used_up_budget.json` is a `builtin://agent` run with
`max_tool_calls: 1`, recorded on `66ff89e64e`. Its sub-agent has one `CallLLM`
more than the same run has after the change.

What keeps this history replaying is `budgetHoldsForRestartsChangeID`
(`internal/workflow/runtime/loop_budget.go`), asked only where it changes what
the run does: this history has no marker there, so it replays as recorded. With the gate removed, `TestReplayFixtures` fails this set with TMPRL1100.

It was recorded with `TestGenerateFixture_LateMessageOnUsedUpBudget` and the
pre-change runtime. The machine's name in it was replaced with `fixture`. Retire
this set only together with the gate, once no run started before the gate's
deploy can still be open.
