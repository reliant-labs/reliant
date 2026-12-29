// Copyright (c) 2025 Reliant Labs

// Package heavyjob queues the daemon's heavy commands behind the machine's
// heavy slots, so a machine full of agents runs a bounded number of builds,
// test lanes and codegen runs at once instead of all of them.
//
// Why. Every agent on a machine runs its shell commands through one daemon,
// and nothing bounded how many of them were heavy at once: a 32 CPU / 64 GiB
// cloud workspace ran load 100–300 with a dozen agents each running an
// unslotted `go build ./...` or `go test ./...` on every core, and every one of
// those jobs slowed down (reclaim, not CPU, is what past a handful of jobs
// costs). Forge already has the primitive — host-wide heavy slots
// (forge/pkg/hostslot), held by `forge generate`, `forge lint`, `forge machine slot
// run` and the gate's heavy checks — but only forge's own lanes used it.
//
// What. A Gate decides whether a command is heavy (a short, explicit
// list of command patterns, plus whatever the caller declares heavy) and, when
// it is, rewrites the command to run under this binary's slot wrapper
// (RunWrapper): the wrapper takes a slot from the SAME pool forge's lanes use —
// same directory, same capacity, one machine-wide budget — runs the command as
// its child, and holds the slot until the command exits.
//
// Why a wrapper process and not a lock taken in the daemon. A slot is an OS
// file lock owned by whoever holds it. Held by the wrapper, its lifetime is
// exactly the command's: a command adopted into the background, killed by its
// timeout, or orphaned by a daemon restart releases its slot when its process
// group dies, with no bookkeeping in the daemon. The wrapper marks itself a
// subtree holder and passes FORGE_SLOT_HELD to the command, so anything the
// command runs that wants a slot of its own — `forge generate`, `make test`
// under `forge machine slot run` — runs at once instead of queueing behind its own
// parent (which, with every slot held by such parents, would deadlock). Each
// command also appears in `forge machine slot status` under its own pid and command
// line, not as N anonymous holds by the daemon.
//
// Light commands never wait: they are not rewritten at all.
//
// Heavy commands wait in one of two lanes. One FIFO for every heavy command
// made a one-minute `go test -short ./internal/foo/` wait 20–24 minutes behind
// whole-repo lints and gate steps that each hold a slot for most of an hour
// (2026-11-18: agents on a 30-minute pr-fix lease pushed after it expired). So
// a foreground command whose every heavy part is scoped — it names at most
// maxScopedTargets packages, paths or files, none of them the whole module or
// the current directory, which the classifier is not given
// (`go test ./internal/foo/...`, `golangci-lint run ./internal/cli/`,
// `task test:short -- ./internal/x/...`, `forge lint --scope internal/x`,
// `vitest related a.ts`) — runs with FORGE_SLOT_LANE=express, which
// forge/pkg/hostslot reads to give it slots reserved for short work and a
// place ahead of bulk waiters. Everything else is bulk, the default lane
// (lane.go has the rules): any command the classifier does not recognize, any
// command declared heavy, and any command started in the background, however
// narrow — scope does not bound how long it runs (a chain of scoped test runs
// held an express slot for 39 minutes), and nothing is blocked on it. A
// FORGE_SLOT_LANE the command's environment already names, or its own line
// (`FORGE_SLOT_LANE=express go test …`), is kept, whichever lane this would
// have picked; one set for the daemon reaches every command
// that inherits its environment, and then a command's own request for express
// stands only when it is short (HoldLane). A forge without lanes ignores the
// variable, and the command queues as before.
//
// A slot bounds how many heavy commands run, not how wide each one runs, and
// left alone every one assumes the whole machine: a Go build or test run under
// a slot on a 32 CPU machine ran at GOMAXPROCS=31, so `go test ./...` fanned
// out ~31 packages, each compile, link and test binary 16–57 threads — 600+
// threads per heavy job, several thousand for eight of them, against a thread
// limit (RLIMIT_NPROC counts threads) every agent's processes share. So a
// slotted command gets its share of the CPUs, forge's hostslot.DefaultShare
// with every slot held: min(CPUs, max(2, min(3*CPUs/(2*slots),
// GiB/(2.5*slots)))) — 3 on 48 CPUs and 126 GiB / 16 slots, so all slots
// together hold at most 1.5x the machine and 2.5 GiB of memory per CPU of
// share — with CPUs, memory and slots from the pool's own capacity
// (forge/pkg/hostslot: the cgroup quota or affinity, and FORGE_HEAVY_SLOTS or
// the machine default). The full pool's share, not the one for the holders
// busy at the time: the share is also a hard cap that cannot shrink later
// (pinShare says why). The wrapper exports it to the command with forge's
// Slot.CPUEnv, as GOMAXPROCS (when narrower than the machine) and, below
// libuv's default of 4, UV_THREADPOOL_SIZE, each only when the command's
// environment does not set it already: a command that asks for its own
// (`GOMAXPROCS=16 go test ./...`) gets it, and GOFLAGS is never touched — the
// go command's -p defaults to its own GOMAXPROCS, which the share already
// bounds. The knob is the daemon's RELIANT_HEAVY_SHARE (Config.Share, passed
// to the wrapper as --share, which it hands forge as FORGE_HEAVY_SHARE): a
// fixed share for every slotted command, 0 for the derived one. Without it,
// forge's own FORGE_HEAVY_SHARE in the daemon's environment applies (a
// number, or off to export no share and set no cap). The wrapper itself runs on one P — Prepare starts it with
// GOMAXPROCS=1 and hands it the command's own GOMAXPROCS to restore for the
// command — so a command waiting for a slot costs a handful of threads, not
// the 15–19 a waiter at the machine's width holds.
//
// The share is also a hard cap: once it holds a slot, the wrapper starts the
// command in a cgroup of its own making under the daemon's command cgroup,
// with cpu.max set to the share (cpumax_linux.go; internal/proctree enables
// the cpu controller for command cgroups). It never writes the cgroup it runs
// in, and neither the cap nor the share it exports goes above the tightest
// cpu.max it inherited. GOMAXPROCS bounds the Go processes and therefore the
// go command's -p; cpu.max bounds the rest (cgo's cc1 and ld, a command that
// set its own GOMAXPROCS), so past the slots' total the machine queues work
// instead of running it all slower until it times out.
//
// The cap bounds a build; it does not make it yield. While the command runs
// the wrapper also lowers its daemon command cgroup's cpu.weight (to
// DefaultCPUWeight, 25 against every other command's 100), so the agents'
// shells and dev servers beside it win the CPU they contend for, and its
// memory.high (to DefaultMemoryHigh, 1.5x one slot's part of the memory), so
// one build linking a dozen multi-GiB test binaries reclaims and slows
// instead of taking the machine's memory — memory.high, never memory.max:
// nothing is OOM-killed half way through (cgroup_bounds_linux.go). A command
// that hangs at that bound instead of only slowing gets more memory from the
// daemon while the machine has it, and is stopped with an explanation when it
// has not (internal/memstall). The knobs
// are the daemon's RELIANT_HEAVY_CPU_WEIGHT (100 switches the weight off) and
// RELIANT_HEAVY_MEMORY_HIGH (off, or a size), passed to the wrapper in its
// environment.
//
//forge:exclude-contract: one concrete policy over exec.Cmd values (classify, rewrite) plus the slot wrapper this binary runs as; the slots themselves are forge/pkg/hostslot, and there is no second implementation to substitute
package heavyjob

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/hostslot"
)

// WrapperArg is the first argument that makes this binary run as the slot
// wrapper instead of the reliant CLI: `<self> __heavy-slot [flags] -- argv...`.
// It is a private protocol between a daemon and the binary it runs from, kept
// small and stable because a daemon upgraded in place execs the NEW binary at
// its old path.
const WrapperArg = "__heavy-slot"

// DefaultCommands are the commands that are heavy without being declared so:
// work that saturates several cores and gigabytes of memory for seconds to
// minutes. Each is a word list matched against the start of every simple
// command in a shell line; a word ending in * matches any word with that
// prefix.
//
// Deliberately absent: orchestrators that already take one heavy slot per
// heavy step of their own — `forge ci gate`, control-plane's `task ci` —
// because run inside a slot they can no longer bound their steps (each step's
// slot is granted at once), so wrapping them would run N heavy steps under one
// slot. Also absent: long-lived servers (`npm run dev`, `go run`, `forge env
// up`), which would hold a slot for as long as they run.
var DefaultCommands = []string{
	"go build",
	"go test",
	"go vet",
	"go install",
	"golangci-lint run",
	"vitest",
	"npx vitest",
	"npm test",
	"npm run test*",
	"npm run build*",
	"npm ci",
	"forge generate",
	"forge lint",
	"reliant forge generate",
	"reliant forge lint",
	"make test*",
	"task test*",
	"docker build",
}

// Config is the heavy-command policy. The zero value is the default policy.
type Config struct {
	// Commands are the heavy-command patterns. Nil is DefaultCommands; an
	// empty, non-nil slice declares nothing heavy by pattern (only commands
	// their caller declares heavy queue).
	Commands []string
	// Env is the environment the slot pool is resolved from — normally the
	// daemon's own, os.Environ(). It decides the slot directory
	// (FORGE_SLOTS_DIR, else the user cache dir) and the capacity
	// (FORGE_HEAVY_SLOTS, else the machine's default, min(CPUs/4, GiB/8));
	// FORGE_HEAVY_SLOTS=off turns the gate off. These are forge's own knobs on
	// purpose: one machine, one budget, shared with forge's lanes.
	Env []string
	// Self is the command that runs the wrapper: this binary followed by
	// WrapperArg. Nil resolves os.Executable(). Tests point it at their own
	// test binary.
	Self []string
	// Share is the CPUs each slotted command runs on (see the package
	// doc); zero derives it, hostslot.DefaultShare, from the pool's
	// capacity.
	Share int
	// CPUWeight is the cpu.weight each slotted command's cgroup is lowered
	// to while it runs (cgroup_bounds_linux.go); zero is DefaultCPUWeight,
	// and 100 (the kernel's default) or more lowers nothing.
	CPUWeight int
	// MemoryHigh is the memory.high, in bytes, each slotted command's cgroup
	// is lowered to while it runs; zero derives it, DefaultMemoryHigh of the
	// pool's capacity, and MemoryHighOff (any negative) bounds nothing.
	MemoryHigh int64
	// Admission, when set, may refuse a heavy command before it starts
	// (internal/diskguard refuses them on a nearly full disk). It is asked
	// whether or not the slots are on.
	Admission Admission
	// BackgroundAdmission, when set, may refuse a heavy command started in
	// the background (internal/procguard refuses them when the machine is
	// near its process limit). Foreground heavy commands are not asked: the
	// agent waits on those, so they cannot pile up the way background ones
	// did on 2026-10-30.
	BackgroundAdmission Admission
}

// Admission decides whether a heavy command may start now.
type Admission interface {
	// HeavyRefusal is why a heavy command may not start now, or "" when it
	// may.
	HeavyRefusal() string
}

// RefusedExitCode is the exit status a refused heavy command reports:
// EX_TEMPFAIL, "try again later" — the command never ran.
const RefusedExitCode = 75

// RefusedError is a heavy command an Admission refused. Its message is what
// the caller tells the agent.
type RefusedError struct {
	Command string
	Reason  string
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("reliant: `%s` was not started. %s", e.Command, e.Reason)
}

// Gate queues heavy commands behind the machine's heavy slots, and asks its
// Admission before any starts. A nil *Gate does neither, so callers outside a
// daemon need no special case.
type Gate struct {
	patterns    []pattern
	admission   Admission
	bgAdmission Admission
	// self is the wrapper command; nil when heavy commands run unqueued
	// (unqueued says why).
	self     []string
	unqueued string
	dir      string
	// slots is the capacity passed to the wrapper when it came from the
	// environment ("" when it is the machine's default, which the wrapper
	// derives identically).
	slots    string
	capacity hostslot.Capacity
	// lane is the machine's slot lane, FORGE_SLOT_LANE in Config.Env ("" when
	// it names none): HoldLane.
	lane string
	// share is Config.Share passed to the wrapper ("" when it derives the
	// share itself).
	share string
	// boundsEnv is Config.CPUWeight and Config.MemoryHigh as the wrapper's
	// environment (nothing for what it derives itself).
	boundsEnv []string
}

// New builds a Gate. When heavy commands cannot be queued here — the limit is
// switched off, or this binary cannot be found to run the wrapper — the gate
// still classifies them and asks its Admission, and runs them unqueued (see
// String): a broken limiter must never stop work. The error is only for a
// configuration it cannot read.
func New(cfg Config) (*Gate, error) {
	capy, err := hostslot.CapacityFor(hostslot.Heavy, cfg.Env)
	if err != nil {
		return nil, err
	}
	commands := cfg.Commands
	if commands == nil {
		commands = DefaultCommands
	}
	g := &Gate{
		patterns:    parsePatterns(commands),
		admission:   cfg.Admission,
		bgAdmission: cfg.BackgroundAdmission,
		dir:         hostslot.Options{Env: cfg.Env}.BaseDir(),
		capacity:    capy,
		lane:        namedLane(cfg.Env),
		boundsEnv:   boundsEnv(cfg.CPUWeight, cfg.MemoryHigh),
	}
	if _, ok := lookup(cfg.Env, hostslot.SlotsEnv(hostslot.Heavy)); ok {
		g.slots = strconv.Itoa(capy.Slots)
	}
	if cfg.Share > 0 {
		g.share = strconv.Itoa(cfg.Share)
	}
	switch self := cfg.Self; {
	case capy.Unlimited:
		g.unqueued = fmt.Sprintf("heavy slots are off (%s)", capy.Source)
	case len(self) > 0:
		g.self = self
	default:
		exe, err := os.Executable()
		if err != nil {
			g.unqueued = fmt.Sprintf("own executable for the heavy-slot wrapper not found: %v", err)
		} else {
			g.self = []string{exe, WrapperArg}
		}
	}
	return g, nil
}

// String describes the gate for a startup log line.
func (g *Gate) String() string {
	switch {
	case g == nil:
		return "heavy commands run unqueued"
	case g.self == nil:
		return "heavy commands run unqueued: " + g.unqueued
	}
	return fmt.Sprintf("heavy commands queue for %s (%s)", g.capacity, g.dir)
}

// Job is one command a Gate is asked about.
type Job struct {
	// Command is the shell line; ignored when Argv is set.
	Command string
	// Argv is a command run with no shell.
	Argv []string
	// Declared is the caller saying the command is heavy whatever its
	// words are (a project script that builds everything, say). There is
	// no way to declare a command light: the patterns are the floor.
	Declared bool
	// Background is a command started in the background (run_in_background),
	// which Config.BackgroundAdmission is also asked about and which never
	// takes the express lane.
	Background bool
	// Timeout is how long a foreground command may run (HoldLane).
	Timeout time.Duration
}

// label is what the slot records as this job's command.
func (j Job) label() string {
	if len(j.Argv) > 0 {
		return strings.Join(j.Argv, " ")
	}
	return j.Command
}

// Heavy reports whether job queues for a heavy slot: it is declared heavy, or
// one of its simple commands starts with a pattern's words. A shell line is
// split at unquoted ; & | ( ) ` and newlines, and the words that only say how
// a command runs — VAR=value, env, time, nice, timeout 5m, nohup, command,
// exec, and keywords such as do and then — are skipped first; quotes are
// honoured, so `git commit -m "fix go test"` is not a test run. It recognizes
// the plain ways agents spell a build, not every shell program: a command
// behind `bash -c '…'`, a variable or a script is not seen, which is what
// Job.Declared is for.
func (g *Gate) Heavy(job Job) bool {
	if g == nil {
		return false
	}
	if job.Declared {
		return true
	}
	if len(job.Argv) > 0 {
		return matchWords(g.patterns, job.Argv)
	}
	return classify(g.patterns, job.Command)
}

// Express reports whether job, a heavy one, waits in the slots' express lane:
// every heavy command in it is scoped (lane.go), it runs in the foreground,
// and the caller did not declare it heavy — a declared command is one whose
// words the gate cannot see into, so it is bulk. A lane the command's
// environment names overrides this (Prepare).
func (g *Gate) Express(job Job) bool {
	if g == nil || job.Declared || job.Background {
		return false
	}
	if len(job.Argv) > 0 {
		return matchWords(g.patterns, job.Argv) && scopedCommand(job.Argv)
	}
	return express(g.patterns, job.Command)
}

// Prepare readies cmd, which must not have been started, for job. A light
// job is left alone: (false, nil). A heavy one is first put to the Admission
// — a refusal is (true, *RefusedError), and cmd must not be started — and
// then rewritten to run under the slot wrapper. cmd keeps its directory,
// environment, I/O and process attributes; only what it execs changes, so
// callers set those up exactly as for a light command.
func (g *Gate) Prepare(cmd *exec.Cmd, job Job) (heavy bool, err error) {
	if !g.Heavy(job) {
		return false, nil
	}
	if g.admission != nil {
		if why := g.admission.HeavyRefusal(); why != "" {
			return true, &RefusedError{Command: job.label(), Reason: why}
		}
	}
	if job.Background && g.bgAdmission != nil {
		if why := g.bgAdmission.HeavyRefusal(); why != "" {
			return true, &RefusedError{Command: job.label(), Reason: why}
		}
	}
	if g.self == nil || cmd == nil || cmd.Process != nil || cmd.Err != nil || len(cmd.Args) == 0 {
		return true, nil
	}
	// A daemon whose binary was removed under it (an upgrade in progress)
	// runs the command unqueued rather than failing it.
	if _, err := os.Stat(g.self[0]); err != nil {
		return true, nil
	}
	args := append([]string{}, g.self[1:]...)
	args = append(args, "--dir", g.dir, "--label", job.label())
	if g.slots != "" {
		args = append(args, "--slots", g.slots)
	}
	if g.share != "" {
		args = append(args, "--share", g.share)
	}
	// The wrapper starts on one P: set after it starts, a binary this size
	// has already grown its threads in package init. The command's own
	// GOMAXPROCS ("" for none) goes to the wrapper, which restores it.
	env := cmd.Env
	if env == nil {
		env = os.Environ() //nolint:forbidigo // the environment the command would inherit, passed on to it; not configuration
	}
	own, _ := lookup(env, gomaxprocsVar)
	args = append(args, "--child-gomaxprocs", own)
	args = append(args, "--", cmd.Path)
	args = append(args, cmd.Args[1:]...)
	cmd.Path = g.self[0]
	cmd.Args = append([]string{g.self[0]}, args...)
	cmd.Env = append(env[:len(env):len(env)], gomaxprocsVar+"=1")
	// The lane rides in the wrapper's environment, not a flag: hostslot reads
	// it from there, the command inherits it, and a wrapper binary that
	// predates lanes (a daemon downgraded in place) neither rejects it nor
	// needs to know it. A lane the command's environment already names is
	// kept.
	if _, set := lookup(env, laneEnv); !set && g.Express(job) {
		cmd.Env = append(cmd.Env, laneEnv+"="+laneExpress)
	}
	// The weight and memory bound ride in it too, for the same reason; the
	// wrapper does not pass them on to the command.
	cmd.Env = append(cmd.Env, g.boundsEnv...)
	return true, nil
}

// TimeoutNote is appended to a heavy command's output when its timeout fired
// after it had waited for a slot: the timeout counted the wait, which is not
// obvious from a command that "only" needed a minute.
const TimeoutNote = "This heavy command waited for a machine-wide heavy slot before it ran, and its timeout counted the wait (see the ⏳ lines). Run long builds and test suites with run_in_background, or with a longer timeout. A command that needs under 5 minutes can start with FORGE_SLOT_LANE=express, with a timeout of at most 5 minutes, to wait in the faster express lane."

// WaitedFor reports whether output shows the wrapper waited for a slot.
func WaitedFor(output string) bool {
	return strings.Contains(output, waitingMarker)
}

func lookup(env []string, key string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val, found = v, true // the last assignment wins, as it does for exec
		}
	}
	return val, found
}
