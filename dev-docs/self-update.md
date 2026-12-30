# Self-update: `reliant update`

A `reliant` binary that nothing else owns replaces itself with the newest signed
release of its channel. This is phase E2 of forge's
`docs/proposals/self-upgrade.md`: forge's `pkg/selfupdate` is the mechanism
(stage, verify, swap, confirm, revert), and `internal/cliupdate` points it at
reliant's release channel. The channel is `daemon-channels.json` and the
release's Sigstore signature (`dev-docs/cli-release-artifacts.md`).

## The pieces

| Piece | Where |
| --- | --- |
| Channel, signing contract, `Config`, `Advice` | `internal/cliupdate/cliupdate.go` |
| `reliant update [--check] [--channel latest\|alpha] [--yes] [--json]` | `cmd/reliant/cmd/update.go` |
| Staging, verification, swap, revert | forge `pkg/selfupdate`, `pkg/selfupdate/sigstore` |
| State: staged releases, previous binaries, `state.json`, TUF cache | `~/.reliant/upgrade/` (machine-level, shared by every instance) |

`internal/cliupdate` pins the same signer identity, issuer, predicate type and
asset name as the release doc's "Signing" table.
`TestSigningContractMatchesTheReleaseDoc` holds the two equal, and
`TestVerifiesARealReliantRelease` verifies v1.26.0's real signed `checksums.txt`
against a pinned Sigstore trusted root, so a contract change that would refuse
real releases fails a test. Production fetches the trusted root through TUF.

## Channels

A build follows the channel of its tag: `alpha` for a `-rc`, `-beta` or
`-alpha` tag, `latest` for everything else, including pseudo-versions.
`--channel` overrides it. An `alpha` client takes the newer of `alpha` and
`latest` by `commit_time_unix`. A stable release after an RC train writes only
`latest`, so without this an alpha client would stay on the last RC.

A build with neither a version nor a build number (a plain `go build`) cannot be
ordered against any release. `reliant update` refuses it with `ErrDevBuild`.

## Who may be replaced

`selfupdate.Detect` decides who may replace a binary. Heuristics only refuse;
they never grant.

| Install | How it is recognised | Advice |
| --- | --- | --- |
| Release archive in a writable directory (`~/.local/bin`) | nothing else matched | `reliant update` |
| The desktop app's bundled `reliant-backend`, and the `reliant` symlinks into it (macOS, the .deb's `/usr/bin/reliant`, `~/.local/bin`) | path: `*.app/Contents/`, `resources/server/`, an AppImage mount | update the desktop app |
| The desktop app's *copies* outside the bundle (Windows `%LOCALAPPDATA%\Reliant\bin\reliant.exe`, NSIS `$INSTDIR\cli\reliant.exe`) | a `reliant.exe.managed-by` file naming `reliant-desktop`, written beside the copy by `electron/src/cli-installer.js` and `electron/build/installer.nsh` | update the desktop app |
| The workspace image (`Dockerfile`, `Dockerfile.debug`) | `-X github.com/reliant-labs/forge/pkg/selfupdate.managedBy=reliant-workspace-image` | the platform updates it |
| A Reliant cloud machine | `RELIANT_DAEMON_TYPE=managed` (`isManagedMachine`) | the platform updates it |
| Homebrew, snap, nix, dpkg/rpm/pacman | path, then the package database | the package manager's command |
| A directory this user cannot write (`/usr/local/bin`) | a write probe | `sudo reliant update`, or move it to `~/.local/bin` |

`release.yml`'s `build-backend` binaries are **not** stamped. They are both the
desktop app's `reliant-backend` and the standalone CLI archives, the same bytes,
so a stamp there would stop every CLI archive from updating itself. The path
rules cover them inside the bundle. `TestWorkspaceImageIsStampedAndTheCLIArchivesAreNot`
and `TestDetectRefusesTheDesktopAppsInstalls` hold this. Electron does not set
`FORGE_MANAGED_BY` in the daemon's environment: it would leak into every agent
shell and mark forge and other forge-built binaries as managed.

## `reliant update`

1. Read the channel (`Check`). `--check` stops here and reports: current,
   newest, whether an update is available, and who owns the install.
2. Refuse an install it does not own, naming the advice above. On Windows
   (where `pkg/selfupdate` cannot swap a running `.exe` yet), refuse with the
   download URL.
3. Ask, unless `--yes` is given. With no terminal and no `--yes`, it refuses.
4. `Prepare`: download the archive, `checksums.txt` and the bundle, verify them,
   check the archive against the *verified* `checksums.txt`, extract it, and
   probe the binary (`reliant version`).
5. `Request` then `ExecPending`: copy the running binary to `previous/`, rename
   the staged one over it, record the swap, and exec the new binary as
   `reliant update --swapped --from <old>`. That hidden run calls
   `selfupdate.Boot` and `Confirm`, then reports. A binary that never confirms
   is put back by the next `Boot`.

A running daemon keeps the old image (the rename leaves its inode alone) until
it restarts. Its next start's `Boot` sees the confirmed swap and does nothing.

## The daemon: `daemon start --auto-update`

Self-run auto-update is opt-in (owner decision D7):
`DaemonConfig.auto_update`, which is `--auto-update`,
`RELIANT_DAEMON_AUTO_UPDATE` or the config file's `auto_update`. A managed
machine never builds an updater: its image is its version.

| Piece | Where |
| --- | --- |
| Boot, the updater, the in-process retry after a failed swap | `cmd/reliant/cmd/daemon_selfupdate.go` |
| `cliupdate.Daemon`: `Stage`, `Apply`, `ExecPending`, `Confirm`, `Disable` | `internal/cliupdate/daemon.go` |
| When to install: staging loop, when to install, drain, states | `internal/toolexec/daemonruntime/upgrade_self.go` |

Every `daemon start` on a person's machine first calls `cliupdate.Boot`, with or
without the flag. After a swap that arms forge's revert watchdog; the daemon
confirms the swap when the gateway accepts it (`recordStream(StreamConnected)`),
within `cliupdate.DefaultConfirmWithin` (5 minutes). That is longer than forge's
60s, because a revert marks the release failed on this machine. A binary that
died twice without confirming is reverted at the next start.

With auto-update on (`cliupdate.Daemon.AutoUpdate`: opted in, self-owned, not
Windows), the runtime:

1. **Stages** at start and every `DefaultStageEvery` (6h): download, verify,
   probe. It reports `STAGED` (`DAEMON_UPGRADE_STATE_STAGED = 6`, additive).
   Nothing newer is not news. A release that does not verify is `FAILED`, and
   the daemon tries again in 30 minutes.
2. **Waits for a quiet moment**: no tool call running, no background process
   running that the exec would stop, and no tool or terminal activity
   (`isActivity`: tool requests, typing in a terminal, `exec.*` and
   `mcp.call_tool` commands, and the end of each of those calls) for 10
   minutes. A start counts as activity. Opening, attaching to and resizing a
   terminal do not (2026-12-24): an open browser tab sends all three by itself
   on every page load, wake and reconnect, and so do xterm's answers to the
   shell's queries, which arrive as input (`daemonactivity.IsTerminalReport`).
   On a shared build box 25 of 26 installs declined for "a terminal was used"
   were such a connect. Background processes survive the exec
   (R5, below), so they do not hold an install back; the ones that cannot
   (`SurvivesSelfUpdate` false: a credentials-none command whose sandbox could
   not be started in the way that crosses) do, and the wait never kills one.
3. **Or installs at once, when everything running can cross** (`ready`,
   **owner decision, 2026-12-24**): every running tool call and background
   process goes on in the new image, and so does every open terminal, or nobody
   typed in one for 10 minutes. There is then nothing to wait for, so a busy machine does not wait
   for a quiet moment. The soak still applies, and so does the wait after a
   declined drain (step 4). It does not do this before the gateway has accepted
   the running daemon: a release that was just swapped in is unproven until
   then. `auto_update_within` 0 asks for quiet moments only, and turns this off
   too.
4. **Or drains while busy, once overdue.** Work that cannot cross would
   otherwise hold a machine that is never quiet (a shared build box running
   dozens of agents and pipeline commands) back for good. So when neither
   moment came within
   `DaemonConfig.auto_update_within` (`RELIANT_DAEMON_AUTO_UPDATE_WITHIN`,
   default 30 minutes) of the release becoming installable (first staged in
   this run, or its soak's end if later), the daemon installs without the
   idle time and with tool calls running. It still needs no background
   process running that the exec would stop, and, while a terminal is open
   that the exec would end (any on macOS), 10 minutes without typing in one.
   Its drain
   lasts up to `selfOverdueDrain` (10 minutes, the managed drain's cap D5)
   and ends as soon as nothing is left that has to finish here
   (`blockingWork`). Since 2026-12-24 a running shell command or `shell_wait`
   is not such work, whatever its length: it crosses the exec (below). What is
   left is every other tool call and daemon commands, and a credentials-none
   command whose sandbox could not be started in the way that crosses. If one
   of those is still running then, the install is
   declined like any other and the daemon serves `selfOverdueRetry` (5
   minutes) before it drains again, doubling with each further decline up to
   `selfOverdueRetryMax` (30 minutes), so a machine whose commands outlast the
   drain is not refusing new work most of the time. The backoff does not get
   such a machine updated: while a longer command is running at every
   attempt, every attempt is declined, and fewer attempts find a gap later. 0 turns the bound off: the daemon
   waits for a quiet moment however long that takes. Typing in a terminal while
   it drains declines the install at once if one is open that the exec would
   end, just as running work left at the drain's end does. This departs from the design's D6 ("user-owned machines are never
   blocked", forge `docs/proposals/self-upgrade.md`) for daemons whose owner
   opted into auto-update (D7): **owner decision, 2026-12-09** (re-confirmed
   2026-12-15), the 30-minute
   default applies to every daemon started with `--auto-update`, so a busy
   one refuses new work for at most 10 minutes per attempt while running
   commands finish, then installs if they did.
5. A **RestartRequested** only makes it sooner: at security or emergency
   urgency, once its deadline has passed, the daemon installs without the idle
   time and despite those background processes. Any other urgency changes
   nothing.
6. **Stages again just before it drains**, so it installs the channel's
   newest release, not one it staged hours ago: a newer one is staged in
   its place and waited for as the old one was (a newer release does not
   restart the soak this run already planned, or a channel that ships faster
   than the soak window would hold the machine back for good). A release the
   channel no longer offers is not installed. A channel it cannot reach
   keeps the staged release, which is already verified.
7. **Drains** (`UPDATING`, refusing new tool requests with the undelivered
   class, so their senders send them again after the restart) for at most a
   minute, or `selfOverdueDrain` when overdue. Work
   still running then declines the install unless it was forced. Nothing is
   swapped, nothing is stopped, and the daemon goes back to `STAGED`.
   As its last step the drain makes the files the handoff will need, two for
   each running command's output, one for each background process's and one for
   the handoff itself (`hotswap.ReserveStashes`). When it cannot, usually
   because the daemon has no descriptor left, it declines the install too, also
   at a quiet moment, and drains again after `selfOverdueRetry`, doubling as
   above. The log names the reason. So a daemon that never gets the files stays
   on its version; nothing is cut off for it, however overdue. A forced install
   goes on with what it got and makes the rest at the handoff, and a revert,
   which has no drain, makes all its files there. Making one there can fail, and so can writing into
   any of them (no memory left; on macOS, a full disk). Then an update is not
   made, forced or not (step 8).
8. **`DRAINED`**, and the new binary is put in place **while the daemon stays
   connected** (2026-12-24): forge copies and hashes both binaries, which takes
   seconds, and all that time the daemon answers what a drain admits. If it
   fails (a full disk), nothing was stopped and the daemon goes on serving.
   Only then, from inside forge's exec hook (`cliupdate.Daemon.exec`), does an
   upgrade exit stop the runtime (`exitForSwap`, which first lets the short
   commands still running end). `daemon start` (`runSelfUpdating`) then calls
   `ExecPending`, and the exec happens with the same argv, environment and pid,
   handing the running tool calls, background processes and terminals over
   (`hotswap.SwapExec`). If the exec fails, forge puts the old binary back, the
   handoff is undone and the runtime starts again on it with auto-update off
   for that process (`Disable`). An unsupervised daemon is never left down.
   When the output a command has printed, or the handoff itself, cannot be
   written down for the next image, there is no exec (`hotswap.ErrNotHandedOver`):
   that image would have to end the command. The old one goes on with every command, its output, its time
   limit and its cancel. The runtime starts again with auto-update off, but the
   new binary stays in place, as after a stop, and the next start runs it. Forge
   would otherwise take it for a failed release and never offer it again. The
   daemon reports it (`FAILED`, with the version and that it waits for a restart),
   to the gateway and in `reliant daemon status`. A
   revert is made all the same, and costs that command: the image it leaves does
   not reach the gateway.

**A stop wins over an install** (2026-12-24). A daemon told to stop while the
binary is being copied waits for that to end (`Settle`). One told to stop after
it, up to the exec itself, does not exec (`hotswap.ErrStopping`) and stops as it
always does. Either way the next start runs the new version. The signal used to
be lost with the old image, and the new one served on. The new image listens
from the start of `main` (`hotswap.Receive`). In the tenth of a second between
the exec and that, a signal kills it, which leaves what a crash leaves
(`TestAStopDuringAnInstallIsKept`).

Copying the binary cannot be interrupted, so on a slow disk such a stop can take
longer than the ten seconds a daemon gives itself (`daemonShutdownGrace`). After
six it ends its background commands beside the shutdown, but not while a swap
has them (`hotswap.AwaitNoSwap`). After ten it exits with code 0, as at any stop
somebody asked for: systemd with `Restart=on-failure` and the desktop app start
a daemon that exits with another code again. The log line says how many commands
were not ended in time, and the daemon's runtime record is removed.

**What a swap costs**: the old stream's end to the new image's registration.
`e2e/selfupdate` logs it as `gap:`. A tool call that arrives from the drain on
is refused unrun, sent again by its worker, and runs once
(`TestABusyDaemonUpdatesWithoutWaiting`).

### Background processes across the exec (R5)

Forge `docs/proposals/self-upgrade.md` §5. The exec keeps the pid, so the
commands the daemon started are still its children. Go opens every descriptor
close-on-exec, so what would kill them is their output pipes closing. The
daemon hands those pipes to the next image inside the exec itself.

| Piece | Where |
| --- | --- |
| The handoff: format, descriptors, exec, restore | `internal/hotswap/hotswap.go` |
| `Child`: a command whose output and exit status can move to the next image | `internal/hotswap/child.go` |
| Who hands over what, at an update and at a revert | `internal/hotswap/owners.go`, `inherited.go` |
| Credential sandboxes across the exec: the start thread, the liveness pipe | `internal/hotswap/inits.go` |
| Background processes: hand off, take over | `internal/llm/tools/shell/background_survive.go` |
| Processes an older release started (file-backed) | `internal/llm/tools/shell/background_legacy.go` |
| Journal: pid, start time, pgid, cgroup | `internal/llm/tools/shell/background_journal.go` |

- **Pipes, not files** (2026-12-24). Until then an auto-updating daemon gave a
  process files for its output. A command that opens its own output by name
  (`echo x > /dev/stdout`, `tee /dev/stderr`) truncates such a file, and what
  it had written before was lost, on every such command, update or not
  (`TestOutputReopenedByNameKeepsWhatCameBefore`). On a pipe that open is a
  second writer.
- **Only an auto-updating daemon** starts processes this way
  (`installBackgroundJournal`'s `restartsInPlace`), on Linux and macOS. Every
  other daemon is unchanged.
- **Start gate**: the handoff first closes the manager's start gate. A start is
  then refused with `ErrRestartingForUpdate`, and closing waits for every start
  already admitted, so the handoff misses none. It waits 30 seconds at most:
  a start stuck in the kernel must not hold an update for good. A command that
  runs by then and is still not registered is stopped, since after the exec
  nobody would know of it, and its start fails with `ErrStoppedForUpdate`. A
  failed exec reopens the gate.
- **Freeze** (`Child.Freeze`, inside the exec): this image stops reading and
  waiting. What it read is in the handoff, with unterminated lines; the rest
  stays in the pipe. A command that fills its pipe meanwhile blocks until the
  next image reads. An exit is seen without reaping (`WaitExited`), and the
  command is reaped only once its output has drained, so one that exits during
  the handoff is still a zombie with its exit status for the next image.
- **No leak**: close-on-exec comes off exactly the handed-over descriptors,
  while this process cannot fork (`syscall.ForkLock`), and `main` puts it back
  before anything can start a process. The handoff travels in a memfd, or on
  macOS a 0600 file unlinked before it is written, named by an environment
  variable `main` removes.
- **Take over** (`BackgroundJournal.Install`): the pid must be alive (a zombie
  counts), this process's child, and have the start time handed over. It keeps
  its id, whole output and sequence numbers. It comes from the handoff alone: a
  journal that lost its record, or cannot be used at all, loses no command. One
  that cannot be taken over is stopped, and its record says so.
- **Failed exec**: the owners take everything back (`Child.Thaw`).
- **What a swap still stops**: credentials-none commands when the next image
  cannot keep their sandbox (below). A foreground command moved to the
  background crosses like any other background process (2026-12-24).
  Terminals: see "Terminals across the exec".
- **Normal stop and crash are unchanged**: `KillAllRunning` runs on every other
  exit, and after a crash the pipes break under what was left.

### Credentials-none commands across the exec

**Owner decision, 2026-12-24**: a `credentials: none` command survives the
swap, still sandboxed and still without credentials. The rule of 2026-11-10,
that such a command dies with the daemon, now holds for a stop and a crash
only: the swap is the same process going on.

The command runs under an init (`internal/credsandbox`) that ends itself, and
everything in its sandbox, in two independent ways. Both took the exec for the
daemon's death; both now cross it and still work in every image:

- **The parent-death signal** is sent by the kernel when the *thread* that
  forked the init ends, and execve ends every thread but the one calling it,
  which becomes the main thread. So inits are forked, and the exec is made, on
  the process's main thread. `main` keeps that thread for this and runs the
  program on other ones (`hotswap.Main`). Another fixed thread would work for
  one exec only: at the next one, or a revert, the inits' parent is the main
  thread.
- **The liveness pipe** hangs up when the process holding its write end is gone.
  Both ends cross in the handoff, so the inits of every image watch one pipe.
  An init used to look at it only while starting; it now watches it for as long
  as its command runs, so the pipe alone is enough too.

What follows:

- **Starting one**: every command that `credsandbox.Wrap`, `WrapSecret`,
  `WrapSecretOutsideDaemon` or `WrapTerminal` may have rewritten is started with `credsandbox.Start(cmd)`, or
  `proctree`'s `Tree.Start`, which calls it. The main thread is held only for
  the fork and exec.
- **Handing one over**: an owner asks `hotswap.CanHandOver(pid)` in its
  `HandOff`, and stops the command when the answer is no. An init nobody hands
  over is ended by the next image (`hotswap.Receive`): neither mechanism fired,
  so it would otherwise run on.
- **A stuck start** (a program on a file system that hangs) does not hold the
  swap back: after 10 seconds the exec is made without the main thread and
  without the pipe, and the credentials-none commands are stopped, as they all
  were before. A start that finds the main thread busy that long runs on
  another one, and its command does not cross.
- **No leak**: a command inherits neither end. An init inherits the read end
  only, and its command nothing above stderr.
- macOS and Windows have no such sandbox. A credentials-none command there is
  an ordinary child with a reduced environment, and crosses as one on macOS.

| From | To | A credentials-none command or terminal |
| --- | --- | --- |
| a release without this | any | is stopped by the old release, as before |
| one with it | an update | crosses |
| an update | a revert to one with it | crosses back |
| an update | a revert to one without it | is stopped |
| any | an exec that fails | goes on |

### Tool calls across the exec

**2026-12-24.** Until then an update waited for every running tool call, so one
long command per 10 minutes kept a busy machine outdated.

A tool call is a goroutine, and none survives the exec. What does is the
command it runs, and the worker's patience: it waits for a daemon that dropped
its stream, asks what became of each request (`tool.status`) and goes on
waiting while the answer is "running". So the next image runs the same request
again, under the same request id, and takes the running command over where the
first run started it.

| Piece | Where |
| --- | --- |
| Which calls cross, the handoff, going on with them | `internal/toolexec/daemonruntime/carried_calls.go` |
| One call's part (`Carry`): who answers it, its command | `internal/daemon/carry.go` |

- **What crosses**: a foreground `shell` command (an agent's, or a workflow's
  `run` step) and a `shell_wait`. The command keeps its pid, output, exit code,
  cgroup and heavy slot, and the rest of its timeout; a wait keeps the rest of
  its time. Cancel and "move to background" reach it in the new image.
- **One answer**: `Carry`'s lock decides which image answers. A call that is
  just ending is answered by the old one, which writes its result to the outbox
  before the exec (`callEndWait`).
- **"Running" from the first moment**: the new image registers the calls before
  it loads the outbox, whose leftover markers otherwise read "interrupted by a
  restart", and before it dials the gateway.
- **Not started twice**: a request that arrives again under the same id is
  recognised as running. A command that could not be taken over, or whose output
  so far could not be stored, is stopped and answered as interrupted, outcome
  unknown, never run again and never with a gap in its output.
- **What the drain still waits for** (`blockingWork`): every other tool call,
  and daemon commands, `exec.run` among them. An
  `exec.run` is not a tool call: its caller waits on one gateway connection, so
  after a reconnect its answer has nowhere to go. Agents' `shell` calls do not
  use it; `run_with_secrets` and the MCP connector's `run_command` do.
- **Moved to the background while the journal hangs**: the command is registered
  under `Carry`'s lock and journaled after it, so the drain still ends at its
  deadline: an overdue update gives up, and new calls are taken again. A forced
  one gets as far as the `exec`. Linux ends every other thread first and waits
  for one stuck in the disk, so the daemon serves again only once the disk
  answers. That holds for any thread stuck so, at any update.
- **No lock during disk work**: a lock that the drain or the handoff needs
  (`Carry`'s, the outbox's, the upgrade's) is never held while a file is read
  or written. A status waits for its record on disk for `upgradeRecordWait`.
- **Revert**: the calls go back the same way. A previous binary that takes no
  calls answers them as interrupted, and their commands are stopped. One that
  comes while the new image starts misses none: taking the calls and becoming
  their owner is one step for it (`hotswap.TakeAs`). For background processes
  that step includes reading their journal, so a revert waits for the disk
  there, and for nothing else. It has put the old binary back in place by then.

### Revert

The watchdog's exec (forge `BootOptions.Exec`) is `hotswap.RevertExec`, so a
revert hands the commands back too. The handoff is versioned: a revert writes
the version the previous binary wrote, and offers only the kinds it said it
takes. Whether it keeps credential sandboxes alive is one more entry of that
list (`sandbox-init`), so a binary that does not is handed none. A previous
binary that wrote no handoff reads none: it gets back the
file-backed processes it started itself, through the journal, and commands the
updated binary started are stopped.

Taking back a release that self-updating machines already run is in
control-plane's `docs/runbook.md`, "Taking a daemon change back".

An updated binary whose start returns an error reverts at once
(`swappedDaemon.revertOn`) instead of exiting and leaving the machine without a
daemon. One that crashes outright cannot: the commands end with it, and
forge's boot-loop guard reverts at a later start.

**The first update from a release without this handoff** goes the old way: its
file-backed processes are adopted, and everything after that uses pipes.

### Terminals across the exec

**2026-12-24**: an open terminal goes on across a self-update on Linux: the
same shell under the same session id, with its environment, directory and
running program, and no output lost. The browser shows it as paused for the
moment the daemon is away, then goes on in it.

| Piece | Where |
| --- | --- |
| A session's one reader; output that waits for a subscriber | `internal/terminal/output.go` |
| Handing sessions over, taking them over or back | `internal/terminal/handoff.go` (`hotswap.KindTerminal`) |
| Which exits keep the sessions; closing the ones nobody comes back to | `internal/toolexec/daemonruntime/terminal_survive.go` |
| The api-server subscribes the terminal again, once per new stream, with the same session id | `internal/toolexec/terminal_resubscribe.go` |
| The gateway forwards a session once per stream, however often it is asked | `internal/toolexec/nats_bridge.go` (`terminalForwarders`) |
| `resumable`, `paused`, `resumed` and `session_gone` on the websocket, and the window size sent again | `internal/handlers/terminal/terminal_ws.go`, `terminal_ws_resume.go` |
| The paused card; no input is sent while paused; a new shell after 90s | `frontends/web/src/components/Terminal/Terminal.tsx` |

- **Output waits for a subscriber.** A pump belongs to the gateway stream its
  subscribe came in on and stops with it, swap or not. What a program prints
  meanwhile stays in the PTY; one that fills it blocks, as behind any slow
  reader. A chunk (at most 4 KB) whose send failed is kept, crosses the exec
  too, and comes first after the next subscribe.
- **The PTY's master** is non-blocking, so a read can be stopped without losing
  a byte. It crosses the exec as the background processes' pipes do. The
  daemon holds no slave.
- **The runtime that stops for a self-update leaves its sessions running.**
  Every other exit ends them. After a failed exec the next runtime of the same
  process has them again. The new image takes them over before it registers
  with the gateway.
- **The shell is reaped last**, once its output has been read, so one that
  exits during the exec still ends with its output and exit code.
- **A session nobody comes back to** is closed 3 minutes after the new stream
  registered (`terminalClaimWait`): the browser's `terminal.close` finds no
  daemon while it is away. Only sessions that crossed a swap, or a failed one,
  and have had no subscriber since. An ordinary reconnect closes nothing.
- **A subscribe to a session the daemon does not have** is answered with
  `session not found`, and the browser opens a new shell. So it is for a
  session the new image could not take over, whose shell is ended.
- **A revert** gives the sessions back to a previous binary that takes them.
  One from before 2026-12-24 is not offered them, and they end.

**What still ends or is lost:**

- On macOS every terminal ends, as before, and typing in one holds an install
  back: the PTY library reads a master
  blocking there on purpose (golang/go#22099, creack/pty#52), and a
  non-blocking one is untested. Windows has no exec in place.
- Output that the stream had taken and the gateway had not passed on when the
  connection broke. The daemon has no acknowledgement for terminal output.
- Typing while the daemon is away. The web client sends none while paused.
- A new binary that crashes outright takes the terminals with it.

Every self-update wait reads `upgradeDrain.now`, so the tests
(`upgrade_self_test.go`) drive the idle time and deadlines on a fake clock.

`e2e/selfupdate` runs the whole path with real binaries: a daemon against a
stub gateway swaps to a second build that works, hangs, crashes or cannot be
exec'd (`go test ./e2e/selfupdate/ -v`; `SELFUPDATE_E2E_ALL=1` also runs the
scenarios the daemon does not pass yet). Its daemon is built with the
`selfupdate_e2e` tag, the only build whose channel, verifier and waits can be
changed (`selfupdate_e2e.go` in `internal/cliupdate`, `daemonruntime` and
`hotswap`). The last one can also make a build take over no running tool calls,
as the releases before #5119: building a real one took over four minutes. The
first one can revert an unconfirmed build when the test asks, not when the
watchdog's time is over.

Without auto-update, a person's daemon behaves as it did before: on a
RestartRequested it reports `AWAITING_OWNER` and keeps serving. When its
install is self-owned, its log and console notice add "run `reliant update`, or
start the daemon with --auto-update".
