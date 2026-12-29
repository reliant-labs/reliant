---
name: ci/slots
description: Host-wide heavy slots — why heavy work (test lanes, builds, codegen, full lints, gate checks) queues on a shared machine, the express lane for commands bounded to minutes (FORGE_SLOT_LANE=express), the CPU share a holder's commands run on (GOMAXPROCS, FORGE_HEAVY_SHARE), `forge slot run` / `forge slot status`, FORGE_HEAVY_SLOTS / FORGE_HEAVY_EXPRESS_SLOTS / FORGE_SLOTS_DIR / FORGE_SLOT_HELD, which forge commands take a slot on their own, and how nesting avoids deadlock. Use when a command prints "waiting for a heavy slot", when sizing a shared machine, or when wrapping your own heavy task.
---

# Host-wide heavy slots

On a shared machine — several agents, worktrees or terminals — the cost of a
heavy job is set by how many others run beside it. Measured on a 16 vCPU /
32 GiB workspace VM: `go build ./...` took 36–50 s beside 0–3 other heavy jobs
and 101–155 s beside 8 or more; a full local gate went from ~40 min to ~2.3 h.
The loss was memory-cgroup reclaim, so past a handful of concurrent heavy jobs
EVERY job slows down. Running them all at once finishes later than queueing
them, so forge queues them.

A **slot** is an exclusive OS file lock on one of N files (`pkg/hostslot`). The
OS drops the lock when the holder exits however it exits, so a crashed or
killed holder never strands a slot and there is nothing to clean up. A waiter
prints one line naming the holders (pid, command, age), repeats it every 30s,
and queues FIFO-ish behind earlier waiters in its lane: a newcomer cannot
overtake a queue.

## Lanes: express for commands bounded to minutes

Holders are unbounded in duration — a whole-repo lint holds a slot for most of
an hour, a gate step for longer — so one FIFO made a one-minute scoped command
wait behind every long job ahead of it (on 2026-11-18, agents waited 20–24 min
for a slot to run a one-minute `go test -short` of one package). So the slots
are shared by two lanes:

| Lane | For | How it waits |
| --- | --- | --- |
| `bulk` (default) | anything heavy, however long: whole-module tests, full lints, gates, codegen | its own FIFO; locks only the first N−R slots; defers to any express waiter |
| `express` | a command under 5 minutes: the tests or lint of NAMED packages (`go test -short ./internal/billing/`, `golangci-lint run ./pkg/x/...`) | its own FIFO, served first; tries the R reserved slots, then any free bulk slot |

R defaults to max(1, N/4): 2 of 8, 1 of 4, none of 1 (then express keeps only
its queue priority). `FORGE_HEAVY_EXPRESS_SLOTS=<r>` overrides it (0 or `off`
reserves none; clamped to N−1 so bulk work always keeps a slot). The lanes
divide N, they do not add to it.

Pick the lane with `FORGE_SLOT_LANE=express` in the command's environment, or
`forge slot run --class heavy --lane express -- <cmd>`. A forge that predates
lanes ignores the variable. Express is a **declaration, not something forge
measures**: nothing stops long work from running express, and it then takes
slots from bulk jobs that queued first. Use it only for commands scoped to
named packages; never for `./...`, `task test`, `task ci` or `forge generate`.
`forge slot status` flags an express holder older than 15 minutes.

Within the express lane, `FORGE_SLOT_ORDER` decides who goes first when a slot
frees: `first`, then `early`, then commands that set none, FIFO within each. It
is for a pipeline that shares the machine with people and agents: its merge gate
`first`, its checks `early`. It stops no running holder, adds no slot, and is
ignored in the bulk lane and by a forge that predates it. A waiter lets a higher
order go first for 5 minutes at most.

## A holder runs on a CPU share, not the whole machine

A slot bounds how many heavy jobs run, not how wide each one runs. Without a
bound, a holder's `go test ./...` ran with GOMAXPROCS = every CPU, and
`go test`/`go build`'s `-p` (how many compiles, links and test binaries run at
once) defaults to GOMAXPROCS: on a 48-CPU host sixteen holders each asked for
48, and the host ran at load 147–164. So every holder's commands run on a
**share**: forge exports `GOMAXPROCS=<share>` (and, when the share is under
libuv's default of 4, `UV_THREADPOOL_SIZE`) to them.

    share = min(CPUs, max(2, min(3·CPUs / (2·busy), memory GiB / (2.5·busy))))

`busy` is the holders running when the slot is taken, this one included, so a
holder alone on the machine keeps all of it and one among fifteen others gets
its part. The CPU term lets every busy holder together ask for at most 1.5x
the machine. The memory term budgets 2.5 GiB per unit of share, because a test
lane links up to GOMAXPROCS test binaries at once. Measured over 24 test
packages of a large module: a link peaks at 3.9 GiB, and a lane at `-p 2/4/8`
peaked at 7.8/14.1/22.3 GiB (3.5/5.9/10.7 GiB on average). CPU and memory come
from the cgroup limit when there is one, as the slot count does.
`forge slot status` prints the share a holder starting now would get, and the
share each one gets when every slot is held.

- A command that sets its own `GOMAXPROCS` keeps it, and so does a nested
  holder, which inherits its parent's: `GOMAXPROCS=16 task test` runs 16 wide.
- `forge generate` and `forge lint` run on the share themselves (their own
  GOMAXPROCS, and their children's) while they hold a slot.
- `FORGE_HEAVY_SHARE=<n>` gives every holder n CPUs; `FORGE_HEAVY_SHARE=off`
  exports nothing (holders run as wide as the machine). `FORGE_HEAVY_SLOTS=off`
  exports nothing either.
- It is GOMAXPROCS, not a hard cap: what does not read it (cc1 under cgo, node)
  is not bound. A cgroup `cpu.max` would bind those too, but cgroup v2 lets a
  process cap a child cgroup only after every process has left the cgroup they
  share, and a slot holder shares its cgroup with whatever started it (task, a
  shell, a CI runner). A supervisor that owns a cgroup per command (the
  Reliant daemon) caps it there, and forge then keeps the GOMAXPROCS it set.

## Who takes a slot

| Holder | Why |
| --- | --- |
| `task test`, `task test:integration` (the `SLOT` prefix in Taskfile.yml) | whole-module test lanes |
| `forge generate` (not `--plan`; `--watch` only for its first run) | buf, the schema projection's postgres, a validating compile of every package |
| `forge lint` | golangci-lint plus every frontend's eslint and tsc. A run narrowed to named paths (`--scope`, or `forge lint ./internal/x/...`) waits in the express lane on its own; a whole-project run in bulk. `FORGE_SLOT_LANE` overrides either |
| `forge ci gate`'s `unit-tests`, `integration-tests` and `verify-generated` | through the rows above: they run `task test`, `task test:integration` and `forge generate` |

`task test:short` takes none: the scoped inner loop is not heavy and must not
queue. `forge env up` and `forge build` take none either: a dev loop must not
wait behind someone's gate.

## Commands and knobs

| | |
| --- | --- |
| `forge slot run --class heavy -- <cmd>` | run `<cmd>` holding a slot, exit with its status. Ctrl-C while waiting gives up (130). `--lane express` for a command bounded to minutes |
| `forge slot status [--json]` | the count, where it came from, how many are reserved for express, each holder's and waiter's lane, the queue (express first) |
| `FORGE_SLOT_LANE=express` | wait in the express lane (any other value, or none, is bulk) |
| `FORGE_SLOT_ORDER=first` / `early` | go ahead of other express waiters (any other value, or none, goes last) |
| `FORGE_HEAVY_EXPRESS_SLOTS=<r>` | slots reserved for express. Default max(1, N/4), none when N is 1; at most N−1 |
| `FORGE_HEAVY_SLOTS=<n>` | override the count. Default min(CPUs / 2, memory GiB / 8), read from the cgroup v2 limit when there is one (inside a VM sandbox or container that is the truth, not nproc / MemTotal), at least 1 |
| `FORGE_HEAVY_SLOTS=off` | switch the limit off: nothing waits (a CI runner that runs one job per machine may) |
| `forge machine slot count <n> [--bulk <m>]` / `off` | set the count for the whole machine, with at most m slots for bulk. Written to the class's `slot-count` file, which every waiter reads on each attempt: no restart. `FORGE_HEAVY_SLOTS` wins over it; a lower count lets running holders finish; `off`, or a file that does not parse, is the default count |
| `FORGE_HEAVY_SHARE=<n>` / `off` | fix every holder's CPU share at n, or export none. Default: the formula above, for the holders busy when the slot is taken |
| `forge machine slot pressure <percent>` / `off` | hold this machine's **bulk** waiters while its CPU pressure (Linux PSI, `/proc/pressure/cpu` some avg10) is above percent, `--max-wait` (default 5m) at most, released one at a time while busy. Written to the class's `cpu-pressure` file, which every waiter reads at once. Express waiters, and a waiter whose cgroup, or an ancestor up to the daemon's delegated root, has a `cpu.weight` above 100 (work a daemon declared priority, such as a CI pipeline's), never wait on it. Off by default |
| `FORGE_HEAVY_CPU_PRESSURE=<percent>[,<max wait>]` / `off` | the same for one process, over the machine's file |
| `forge machine slot pressure --load <factor>` / `--load off` | also hold bulk waiters while the 1-minute load average (`/proc/loadavg`) is above factor × the host's online CPUs, with the same exemptions and bound. Written to the class's own `load-ceiling` file. Off by default |
| `FORGE_HEAVY_LOAD_CEILING=<factor>` / `off` | the same for one process, over the machine's file |
| `FORGE_SLOTS_DIR` | relocate the slot files (default: the user cache dir, so one user's processes share them; point every user of a multi-user host at one mode-1777 directory to share across users) |

Spell `--class heavy` in scripts and Taskfiles: a forge that predates the verb
rejects the flag, where a bare `forge slot run -- <cmd>` could be read as a
request for help and exit 0 without running `<cmd>`.

## CPU pressure: slots count jobs, not CPU

A slot bounds how many heavy jobs run, not how much CPU the machine has left. On a
box that work outside the slots already saturates (a CI pipeline's checks, say),
every slot can be free and a new bulk job only adds to the contention. With
`forge machine slot pressure 40`, a bulk waiter waits before queueing while the
machine's CPU pressure is above 40%, at most `--max-wait`, and the waiters are
released one per 30s while the machine stays busy, so four codegen runs started
together start staggered. It never touches the express lane (scope the command
to the packages you changed and it does not wait), and never a waiter whose
cgroup (or an ancestor of it) the machine's daemon weighted above the default 100: weight the work that
must not wait, and the same weight makes the kernel favor it once it runs.
On a many-CPU host CPU pressure discriminates badly (some avg10 read 43% at a
load average of 760 on 48 CPUs), and stalls on IO and memory count in the load
average but not in CPU pressure: `--load 1.5` adds a load ceiling of 1.5 × the
online CPUs to the same admission. Either configured turns it on, and a waiter
is held while either is over its limit.
`forge machine slot status` shows the settings, the pressure and load now and who they hold.

## Nesting never deadlocks

A process already inside a slot never waits for another of the class. A gate
check holding a slot that runs `forge generate` would otherwise deadlock as
soon as every slot is held by parents waiting on their children. Two signals
mark a process as inside a slot:

- `FORGE_SLOT_HELD` in its environment — the holder passes it to its children.
  It names the slot and a nonce; a token whose slot was since released or
  reassigned is ignored, so a copied or stale value grants nothing.
  `forge generate` and `forge lint` put it in their own environment while they
  hold a slot, so everything they start — buf, the forge plugins buf runs, a
  forge build the pin hand-off needs — runs inside that slot.
- an ANCESTOR holding a slot as a wrapper (`forge slot run`, the gate), read
  from the kernel's parent links — this covers a child whose environment was
  scrubbed on the way down.

So never wrap `forge ci gate` (or `task ci`) in `forge slot run`: every check
inside it would count as inside that one slot and skip the queue.

## Using it from Go

```go
slot, err := hostslot.Acquire(ctx, hostslot.Heavy, hostslot.Options{Out: os.Stderr})
if err != nil {
	return err // only ctx ending, or a slot directory that cannot be created
}
defer slot.Release()
cmd.Env = append(os.Environ(), slot.Env()...) // children run inside this slot
cmd.Env = append(cmd.Env, slot.CPUEnv(cmd.Env)...) // ... on its CPU share
```

`slot.Share()` is the share itself, for a scheduler that sizes its own
workers; `hostslot.DefaultShare(machine, busy)` is the formula.

Set `Options.Subtree` when the work runs in child processes (a wrapper or a
scheduler), so descendants count as inside the slot even if their environment
loses `FORGE_SLOT_HELD`. Leave it unset for a process that does the work
itself — a long-lived host must not exempt every unrelated child it spawns.
