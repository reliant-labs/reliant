# Frozen: "Continue" picked from a question that lists it, left out of `selected` (recorded before continue-option-is-selected)

`continue_option_left_out.json` is a `replay-continue-option` run recorded on
`e62137ccd1`. It asks without waiting, with "Continue" among the options, and
reads the answer after its first model call (`mode: get`). "Continue" was
picked, `nodes.read.selected` was empty all the same, and the run took the
branch for that: it ended without a second `CallLLM`.

After the change `selected` is `["Continue"]`, and the same run takes the other
branch and schedules a second `CallLLM`. What keeps this history replaying is
`continueOptionChangeID` (`internal/workflow/runtime/question_async_flow.go`),
asked only for an answer whose `selected` it changes: this history has no marker
there, so the label stays left out. With the gate removed,
`TestReplayFixtures` fails this set with TMPRL1100.

It was recorded with `TestGenerateFixture_ContinueOption`, with one scripted
turn instead of two and the pre-change runtime. The machine's name in it was
replaced with `fixture`. Retire this set only together with the gate, once no
run started before the gate's deploy can still be open.
