package types

// KeepAliveActivitySummary is the Temporal summary of the activity a node
// marked stall_watchdog: ignore dispatches, and how the reconciler's stall
// watchdog, which sees activities and not nodes, knows one: it reads the
// summary back from the activity's scheduled event. Replay does not compare a
// summary, so a run in flight across a deploy replays unchanged; its
// activities scheduled before carry none and count as work. Stored in run
// histories: never change the value.
const KeepAliveActivitySummary = "reliant:keep-alive"
