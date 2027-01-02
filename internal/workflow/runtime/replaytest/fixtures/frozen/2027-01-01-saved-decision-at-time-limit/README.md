# Frozen: a wait went on as unanswered beside a saved decision (recorded before saved-decision-at-time-limit)

Each history is a run whose wait for a person reached its time limit after the
decision was saved and before its signal came. They were recorded with the
workflow code of `a60e1afed5` (the commit before the change) and a scratch
generator, whose activity answered as the next release's does: with the saved
decision. That is a rollout's mix, an old workflow worker and a new activity
worker.

- `approval_times_out_beside_a_saved_decision.json`: `ApprovalResolve` answers
  "approved". The run goes on as `timeout`, so the `POST` behind the approval is
  never sent.
- `question_times_out_beside_a_saved_answer.json`: `QuestionResolve` answers with
  the choice. The run goes on without feedback and never sends the `POST` either.

After the change a run takes the saved decision, and the step behind it runs.
What keeps these replaying is `savedDecisionChangeID`
(`saved-decision-at-time-limit`, `internal/workflow/runtime/saved_decision.go`),
asked only when the activity answered with one. These histories have no marker,
so they answer `DefaultVersion` and go on as they did. With the gate removed,
`TestReplayFixtures` fails this set.

The machine's name in them was replaced with `fixture`. Retire this set only
together with the gate, once no run that met such a wait before the gate's deploy
can still be open.
