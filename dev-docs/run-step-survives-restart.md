# Proposal: a run step's command survives a daemon update

Status: not built, waiting for the owner's decision. Read from code at f6dedef97.

A daemon started with `--auto-update` installs a release by replacing itself in
place (exec, same pid). Background processes already survive that
(`dev-docs/self-update.md`, "Background processes across the exec"). A workflow
`run` step's command does not, so the daemon waits for it, and a machine that
always has a long step running may never install.

## Design

1. On an auto-updating Linux or macOS daemon, a run step's command writes its
   output to files instead of pipes, and the call waits on that process.
   Agents' foreground shell calls keep today's path.
2. The daemon journals, per step: request id, process id, deadline, output
   caps.
3. The new daemon adopts the process under the same request id instead of
   answering "interrupted by a daemon restart", enforces the remaining timeout,
   takes cancels for it, and stores its result. The worker already reattaches
   to a run step by request id.
4. A drain stops counting steps that can be handed over.
5. It is behind its own daemon setting, off by default. Off is today's
   behaviour.

`credentials: none` steps (they end with the daemon, owner decision
2026-11-10), Windows, and any step that cannot be journaled still hold the
update, as today.

## What does not carry over by itself

| Piece | What the code does today |
| --- | --- |
| Heavy-slot wrapper | A separate process that holds the slot's lock itself, so it should carry over. Background commands already run under it. No test covers it across the exec. |
| Command cgroup | Taken back by `proctree.Limiter.Reattach`, so limits and a full kill should still work. The "refused threads" note is lost or can blame the wrong command: its starting count is not journaled. |
| Output | The background path stores lines, drops carriage returns, always ends with a newline, and frees file contents once read. A run step's output is data that workflows parse, so it needs its own byte-exact files. |
| Timeout and cancel | Both live in the old daemon's memory. The new one must rebuild them before it accepts messages. |
| Out-of-memory report | The counter restarts at adoption, so a kill during the swap would not be named. |
| Failed update | forge puts the previous binary back if the new one does not confirm. The command would cross a second restart; not checked. |

## Tests it needs

A daemon that is always busy installs with a step running and the step's real
result is delivered; timeout and cancel after the restart; exit during the
handover; a failed exec leaves the step with the old daemon; output, exit code
and truncation equal to today's; a slot-wrapped step; old server with new
daemon and new server with old daemon.
