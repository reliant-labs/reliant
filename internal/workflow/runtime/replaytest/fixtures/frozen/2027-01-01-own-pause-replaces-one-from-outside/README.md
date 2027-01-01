# Frozen: a run's own pause took the place of one from outside (recorded before outside-pause-stays)

Each history is a run that was paused through `signal.pause` while it was
writing why it pauses itself, recorded on `4f7e633d53` (the commit before the
change) with a scratch generator.

- `self_resume_ends_a_pause.json`: an unattended run whose `POST` (`Action`,
  event 19) fails on spent provider credit. The pause from outside (26) lands
  during the error notice. The run then pauses itself (37), waits its first
  minute (43) and sends the request again (54). Nobody resumed it.
- `capacity_wake_ends_a_pause.json`: the same in an attended run. There the
  capacity wake (`signal.usage_limit.retry`, 43) starts the request again (53).
- `machine_mark_written_over_a_pause.json`: a run that pauses itself because its
  machine can't be reached. The pause from outside (76) lands while the "paused"
  `WorkflowStatus` with `paused_for_machine` (75) is being written. The run
  writes nothing after it, and goes on at the `signal.resume` (87).

After the change the first two stay paused until a resume, and the third writes
"paused" a second time, without the mark. What keeps these replaying is
`outsidePauseStaysChangeID` (`outside-pause-stays`,
`internal/workflow/runtime/pause_coordinator.go`), asked only when a run pauses
itself on top of a pause from outside. These histories have no marker, so they
answer `DefaultVersion` and take the old path. With the gate removed,
`TestReplayFixtures` fails this set with TMPRL1100.

The machine's name in them was replaced with `fixture`. Retire this set only
together with the gate, once no run that met such a pause before the gate's
deploy can still be open.
