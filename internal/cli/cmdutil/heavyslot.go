package cmdutil

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/reliant-labs/forge/pkg/hostslot"
)

// ownSlots counts the heavy slots this process currently holds itself
// (HoldHeavySlot took one, not re-entrantly, and has not released it).
var ownSlots atomic.Int32

// inheritedSlots counts the HoldHeavySlot holds that took nothing because
// this process already runs inside a live heavy slot a parent holds (a
// verified FORGE_SLOT_HELD token, or a Subtree holder among its ancestors),
// and have not been released.
var inheritedSlots atomic.Int32

// HoldHeavySlot takes a host-wide heavy slot (pkg/hostslot) for a forge
// command that does heavy work in its own process — `forge generate`,
// `forge lint` — and returns the release. While every slot is held it waits,
// printing who holds them to stderr.
//
// Only a cancelled context fails the command. A slot directory forge cannot
// create or lock is a broken limiter, not a reason to refuse to lint or
// generate: the command warns once and runs unthrottled.
//
// While the slot is held, every process the command starts runs inside it:
// the slot's token (hostslot.EnvHeld) is put into this process's environment,
// so a child exec'd with the inherited environment — buf, and the
// `forge protoc-gen-*` plugins buf runs, or anything built on os.Environ or
// goexec.Env — takes no slot of its own. Without it a child that wants a slot
// (a plugin whose pin hand-off must build forge) waits for the one its parent
// holds while the parent waits for it: on a host with one bulk slot, a
// deadlock (`forge generate` hung for 6h in E2E Scaffold, forge#948).
//
// And while a slot of its own is held, the command runs on the slot's CPU
// share (shareProcess): its own GOMAXPROCS, and its children's, unless
// whoever ran it set GOMAXPROCS.
func HoldHeavySlot(ctx context.Context, stderr io.Writer) (release func(), err error) {
	return HoldHeavySlotInLane(ctx, stderr, "")
}

// HoldHeavySlotInLane is HoldHeavySlot for a command that knows which lane
// its work belongs in (hostslot.LaneExpress for one bounded to minutes). An
// explicit FORGE_SLOT_LANE in the environment still wins: the caller's
// declaration is a default, and the person running the command may know
// better. lane "" is FORGE_SLOT_LANE, else bulk.
func HoldHeavySlotInLane(ctx context.Context, stderr io.Writer, lane string) (release func(), err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(os.Getenv(hostslot.EnvLane)) != "" {
		lane = ""
	}
	s, err := hostslot.Acquire(ctx, hostslot.Heavy, hostslot.Options{Out: stderr, Env: os.Environ(), Lane: lane})
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		fmt.Fprintf(stderr, "⚠️  forge: running without a heavy slot: %v\n", err)
		return func() {}, nil
	}
	own := s.Index() >= 0
	inherited := !own && s.Reentrant() != ""
	unexport, unshare := func() {}, func() {}
	if own {
		ownSlots.Add(1)
		unexport = exportSlotEnv(s.Env())
		unshare = shareProcess(s)
	}
	if inherited {
		inheritedSlots.Add(1)
	}
	var once atomic.Bool
	return func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		if own {
			ownSlots.Add(-1)
		}
		if inherited {
			inheritedSlots.Add(-1)
		}
		unshare()
		unexport()
		_ = s.Release()
	}, nil
}

// procShare is the CPU share this process runs on while it holds heavy
// slots of its own: the first holder's, until the last one releases. Only
// the first holder reads the share (Slot.CPUEnv of the environment as it was
// before any share): a later one would find the GOMAXPROCS the first
// exported, and so nothing to export, so it only counts itself. A hold that
// HoldHeavySlot takes while this process already holds a slot is re-entrant
// (the exported FORGE_SLOT_HELD names that slot), owns no slot and never
// gets here. TestShareProcess_ComposesAcrossHolders and
// TestHoldHeavySlot_ConcurrentAndNested pin both.
var procShare struct {
	sync.Mutex
	holders  int
	unexport func()
	prior    int // the runtime's GOMAXPROCS before the share lowered it; 0 when it did not
}

// shareProcess runs this process on s's CPU share (hostslot.Slot.CPUEnv)
// until the returned func is called: GOMAXPROCS lowered in the runtime, for
// the heavy work the command does in its own process, and exported to its
// environment, for every child it starts with it — go, buf, golangci-lint.
// Nothing changes when there is no share to export, and in particular when
// whoever ran forge set GOMAXPROCS: their choice stands.
func shareProcess(s *hostslot.Slot) (restore func()) {
	procShare.Lock()
	defer procShare.Unlock()
	if procShare.holders == 0 {
		cpu := s.CPUEnv(os.Environ())
		if len(cpu) == 0 {
			return func() {}
		}
		procShare.unexport = exportSlotEnv(cpu)
		procShare.prior = 0
		for _, kv := range cpu {
			if v, ok := strings.CutPrefix(kv, "GOMAXPROCS="); ok {
				if n, err := strconv.Atoi(v); err == nil && n > 0 {
					procShare.prior = runtime.GOMAXPROCS(n)
				}
			}
		}
	}
	procShare.holders++
	var once atomic.Bool
	return func() {
		if !once.CompareAndSwap(false, true) {
			return
		}
		procShare.Lock()
		defer procShare.Unlock()
		if procShare.holders--; procShare.holders > 0 {
			return
		}
		procShare.unexport()
		if procShare.prior > 0 {
			restoreGOMAXPROCS(procShare.prior)
			procShare.prior = 0
		}
	}
}

// restoreGOMAXPROCS puts the runtime's GOMAXPROCS back to prior. Lowering it
// with runtime.GOMAXPROCS also turned off the runtime's own tracking of the
// CPU limit (since Go 1.25 the default follows a container's quota as it
// changes), and setting prior back would leave that off. So the default is
// restored first, tracking included, and prior is pinned again only when it
// was not the default: a value somebody had set (a test's -cpu) stays set.
func restoreGOMAXPROCS(prior int) {
	runtime.SetDefaultGOMAXPROCS()
	if runtime.GOMAXPROCS(0) != prior {
		runtime.GOMAXPROCS(prior)
	}
}

// exportSlotEnv sets the KEY=VALUE entries of a slot's Env in this process's
// environment, and returns what puts the previous values back. An entry some
// later holder has since replaced is left alone: it is that holder's to undo.
func exportSlotEnv(env []string) (restore func()) {
	type prior struct {
		key, val, was string
		had           bool
	}
	var set []prior
	for _, kv := range env {
		key, val, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		was, had := os.LookupEnv(key)
		if os.Setenv(key, val) != nil {
			continue
		}
		set = append(set, prior{key: key, val: val, was: was, had: had})
	}
	return func() {
		for _, p := range set {
			if os.Getenv(p.key) != p.val {
				continue
			}
			if p.had {
				_ = os.Setenv(p.key, p.was)
			} else {
				_ = os.Unsetenv(p.key)
			}
		}
	}
}

// HoldsOwnHeavySlot reports whether this process holds a heavy slot of its
// own right now: the host-wide limiter, not the tool, is what bounds how many
// heavy jobs run beside this one. False when the limit is off, when the slot
// was inherited from a parent (the parent's slot may be shared by several
// children), and when acquisition failed and the command runs unthrottled.
//
// Whether a tool may drop its own machine-global mutex is
// RunsInsideHeavySlot's question, not this one's.
func HoldsOwnHeavySlot() bool { return ownSlots.Load() > 0 }

// RunsInsideHeavySlot reports whether the host-wide heavy-slot limiter bounds
// this process right now: it holds a slot of its own (HoldsOwnHeavySlot), or
// HoldHeavySlot found it already running inside a live slot a parent holds —
// the Reliant shell tool, `forge ci gate` or a wrapper that took one slot for
// the command that started this process. False when the limit is off and when
// acquisition failed.
//
// This, not HoldsOwnHeavySlot, is what decides whether a tool may drop its own
// machine-global mutex (golangci-lint's lock). Under Reliant every heavy shell
// command runs inside a slot the daemon took for it, so `forge lint` always
// inherited its slot, never owned one; keying the choice to an own slot kept
// golangci-lint's lock on for every agent's lint, and on a loaded 48-CPU host
// a scoped lint sat at 0.3% CPU for 49 of its 53 minutes queued behind other
// agents' golangci-lint runs, each of which held a slot of its own already
// bounding the memory the lock protects. A parent may run more than one child
// in its slot, but that is a constant factor the slot's sizing already
// absorbs; one machine-wide queue is not.
func RunsInsideHeavySlot() bool { return ownSlots.Load() > 0 || inheritedSlots.Load() > 0 }
