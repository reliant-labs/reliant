# Frozen: a pause that started a router's sub-workflow or a parallel loop over (recorded before resume-router-and-parallel-in-place)

Each history is a run that was paused through `signal.pause` with one activity
out, then resumed, recorded on `dd6424aa76` (the commit before the change) by
the tests in `internal/workflow/runtime/activities/resume_in_place_test.go`.

- `router_in_sub_workflow_pause.json`: a sub-workflow makes a `POST` (`Action`,
  event 19), then its router asks the model (`CallLLM`, 28) and is paused (29).
  The router returned the cancellation, which ended the sub-workflow. The resume
  (39) ran it from its first step: the same `POST` again (43), then the model
  call (50).
- `parallel_fail_fast_pause.json`: a parallel loop with `on_failure: fail_fast`
  has one iteration done (`Action`, 31) and one with its request out (25) when it
  is paused (37). The cancelled iteration ended the loop, and the resume (44) ran
  both again (55, 61), the finished `POST` too.
- `parallel_continue_pause.json`: the same loop with `on_failure: continue`. The
  cancelled iteration counted as failed, so the resume (44) went on without it:
  there is no third `Action`, and the run reports one failed.

After the change each of them goes on with the step that was cut off and runs
nothing else again. What keeps these replaying is `resumeInPlaceChangeID`
(`resume-router-and-parallel-in-place`,
`internal/workflow/runtime/resume_in_place.go`), asked only once a pause cut
something off there: these histories have no marker, so they answer
`DefaultVersion` and take the old path. With the gate removed,
`TestReplayFixtures` fails this set with TMPRL1100.

The machine's name in them was replaced with `fixture`. Retire this set only
together with the gate, once no run paused there before the gate's deploy can
still be open.
