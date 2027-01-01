// Package hostslot is a host-wide counting semaphore for heavy work: at most
// N heavy jobs — builds, test lanes, codegen, linters — run at once on one
// machine, however many agents, worktrees and terminals start them.
//
// Why it exists. On a shared machine the cost of a heavy job is set by how
// many others run beside it. Measured on a 16 vCPU / 32 GiB workspace VM:
// `go build ./...` took 36–50 s beside 0–3 other heavy jobs and 101–155 s
// beside 8 or more, and a local CI gate went from ~40 min to ~2.3 h. The loss
// was memory-cgroup reclaim, not CPU, so past a handful of concurrent heavy
// jobs EVERY job slows down: running them all at once finishes later than
// queueing them.
//
// Mechanism. A class ("heavy") has N slot files in one directory. Holding a
// slot is holding an exclusive OS file lock (flock(2); LockFileEx on Windows)
// on one of them, for as long as the holder runs. The OS drops the lock when
// the holder exits however it exits, so a crashed or killed holder never
// strands a slot: there is no staleness window, no pid probe and nothing for
// anyone to delete. After acquiring, a holder writes its pid and command into
// the slot file; that record exists only so a waiter can say whom it waits
// for. N comes from the machine (DefaultSlots) unless FORGE_<CLASS>_SLOTS
// overrides it (SlotsEnv).
//
// Waiting is FIFO-ish across processes. A waiter that finds the queue
// non-empty or every slot taken files a ticket — itself a locked file, so a
// waiter that dies leaves no live ticket — and only the N oldest live tickets
// compete for a slot that frees, so a newcomer never overtakes a queue. A
// waiter prints one line naming the holders (pid, command, age) and repeats it
// periodically, and gives up when its context is cancelled.
//
// Lanes. Holders are unbounded in duration — a whole-repo lint holds a slot
// for most of an hour — so a single FIFO made a one-minute scoped command
// wait behind every hour-long job ahead of it. So each class has two lanes
// (see LaneBulk, LaneExpress): bulk, the default, and express, for commands
// bounded to minutes. Each lane has its own ticket queue, FIFO within the
// lane. The top R slot indices are reserved for express (ExpressSlotsEnv,
// default DefaultExpressSlots): bulk holders lock only [0, N-R). An express
// holder may lock any index, reserved ones first, and a bulk waiter defers
// to any live express ticket. N is unchanged: the lanes divide the budget.
// Options.Lane, else FORGE_SLOT_LANE (EnvLane) in Options.Env, picks the
// lane. FORGE_SLOT_ORDER (EnvOrder) puts an express waiter ahead of the other
// express waiters (order.go).
//
// CPU share. A slot bounds how many heavy jobs run, not how wide each runs,
// so a holder also runs its children on a share of the machine: Slot.CPUEnv
// exports GOMAXPROCS (DefaultShare for the holders running when the slot was
// taken; ShareEnv, FORGE_<CLASS>_SHARE, fixes it or switches it off) to
// every child whose environment does not set its own.
//
// CPU pressure. A slot counts jobs, not CPU, so a class can also hold bulk
// waiters back while the machine's CPUs are saturated (Linux PSI): off unless
// CPUPressureEnv or the class's PressureFile configures it, never for express
// or priority (cgroup cpu.weight above 100) waiters, and bounded. See
// pressure.go.
//
// Re-entrancy. A process that already runs inside a slot must not take
// another: a gate step holding a slot that runs `forge generate`, which wants
// a slot of its own, would otherwise deadlock as soon as every slot is held by
// parents waiting on children. Two signals mark a process as inside a slot,
// and either makes Acquire return at once without taking one:
//
//   - FORGE_SLOT_HELD in its environment (Slot.Env passes it to children),
//     naming a slot whose record still carries the same nonce and which is
//     still locked — a stale or copied token is ignored, not trusted;
//   - an ANCESTOR process holding a slot of the class with Options.Subtree
//     set (a wrapper like `forge slot run`, or a scheduler), read from the
//     kernel's parent links. This covers a child whose environment was
//     scrubbed between the holder and it. A PID names a process only inside
//     one PID namespace, and sandboxes and containers can share a slot
//     directory, so a holder recorded in another namespace is never taken
//     for an ancestor, whatever its PID.
package hostslot

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/internal/procguard"
)

// Heavy is the class for jobs that saturate several cores and gigabytes of
// memory: a whole-module build or test run, codegen, a full lint.
const Heavy = "heavy"

// EnvHeld carries the slots a process runs inside to its children, as
// comma-separated "<class>:<slot index>:<nonce>" entries. Set it by appending
// Slot.Env() to a child's environment; never by hand.
const EnvHeld = "FORGE_SLOT_HELD"

// EnvDir relocates the slot directory. The default is the user cache dir, so
// every process of one user on a host shares it. Point every user of a
// multi-user host at one directory (mode 1777) to share slots across users.
const EnvDir = "FORGE_SLOTS_DIR"

// Options configure Acquire and Status. The zero value is the production
// behavior.
type Options struct {
	// Dir is the slot directory; empty is $FORGE_SLOTS_DIR, else
	// <user cache dir>/forge/slots. Each class gets a subdirectory.
	Dir string
	// Slots overrides the capacity (a --slots flag). Zero resolves it with
	// CapacityFor: FORGE_<CLASS>_SLOTS, else the machine default.
	Slots int
	// Out receives the waiting lines. Nil waits silently.
	Out io.Writer
	// Label is the command recorded for this holder, shown to waiters. Empty
	// is this process's own command line.
	Label string
	// Subtree marks the holder as running the slot's work in child
	// processes, so every descendant counts as inside the slot even when its
	// environment lost FORGE_SLOT_HELD. Set it for wrappers and schedulers
	// that exec the work; leave it unset for a process that does the work
	// itself, so an unrelated child of a long-lived host is not exempted.
	Subtree bool
	// NoticeEvery is how often the waiting line repeats. Zero is 30s.
	NoticeEvery time.Duration
	// Poll is the mean interval between attempts while waiting, jittered
	// ±50%. Zero is 500ms.
	Poll time.Duration
	// Lane is the lane to wait in: LaneBulk or LaneExpress. Empty is
	// FORGE_SLOT_LANE from Env, else bulk. A value naming no lane is an
	// error; an unknown FORGE_SLOT_LANE is bulk.
	Lane string
	// Env is the environment read for FORGE_SLOT_HELD, FORGE_SLOTS_DIR,
	// FORGE_SLOT_LANE, FORGE_SLOT_ORDER, FORGE_<CLASS>_SLOTS and
	// FORGE_<CLASS>_EXPRESS_SLOTS —
	// normally os.Environ(). The package reads no
	// ambient variable itself, so a nil Env means none is set; in
	// particular, a caller that leaves it nil cannot see the slot its parent
	// passed it and will queue for one of its own.
	Env []string
}

// Slot is one acquisition. Release it when the work is done; a process that
// exits releases it regardless.
type Slot struct {
	class     string
	capacity  Capacity
	lane      string
	index     int
	file      *os.File
	nonce     string
	reentrant string // why Acquire took nothing, when it took nothing
	parent    string // the FORGE_SLOT_HELD this process inherited
	waited    time.Duration
	// share is the CPUs this holder's children run on, and shareSource
	// why (share.go).
	share       int
	shareSource string

	mu       sync.Mutex
	released bool
}

var classRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func validClass(class string) error {
	if !classRE.MatchString(class) {
		return fmt.Errorf("slot class %q: want lowercase letters, digits and dashes", class)
	}
	return nil
}

// Acquire takes a slot of class, waiting while every slot is held. It returns
// at once, taking nothing, when the limit is off or this process already runs
// inside a slot of the class (see the package doc). It returns ctx's error if
// ctx ends first.
func Acquire(ctx context.Context, class string, opt Options) (*Slot, error) {
	capy, err := opt.capacity(class)
	if err != nil {
		return nil, err
	}
	lane, err := opt.lane()
	if err != nil {
		return nil, err
	}
	s := &Slot{class: class, capacity: capy, lane: lane, index: -1, parent: lookupEnv(opt.Env, EnvHeld), shareSource: capy.ShareSource}
	if capy.Unlimited {
		return s, nil
	}
	dir, err := opt.classDir(class)
	if err != nil {
		return nil, err
	}
	if why, ok := reentrant(dir, class, s.parent); ok {
		s.reentrant = why
		s.setShare(dir)
		return s, nil
	}

	start := time.Now()
	// CPU pressure admission (pressure.go): a bulk waiter on a saturated
	// machine waits here, before it files a slot ticket, bounded.
	pressureWait, err := waitForPressure(ctx, dir, class, opt, lane)
	if err != nil {
		return nil, err
	}
	bulkQ, expressQ := queue{dir: filepath.Join(dir, "queue")}, queue{dir: filepath.Join(dir, expressQueueDir)}
	own := bulkQ
	ord := orderNone
	if lane == LaneExpress {
		own, ord = expressQ, opt.order()
	}
	// recount reads the machine's slot count again (count.go): it may have
	// changed since the last attempt. reach is how many slots this lane may use.
	reach := 0
	recount := func() error {
		c, err := s.capacity.recount(dir, opt.Env)
		if err != nil {
			return err
		}
		s.capacity, reach = c, c.bulkSlots()
		if lane == LaneExpress {
			reach = c.Slots
		}
		return nil
	}
	if err := recount(); err != nil {
		return nil, err
	}
	// goFirst is how many waiters this one defers to; it tries for a slot
	// only while there is none. A bulk waiter defers to every live express
	// ticket, an express waiter to those of a higher order, for orderMaxWait
	// at most (order.go).
	goFirst := func() int {
		switch {
		case lane != LaneExpress:
			return expressQ.ahead("")
		case time.Since(start) >= orderMaxWait:
			return 0
		}
		return expressQ.above(ord)
	}
	// admit takes a slot for this lane. The goFirst check before it is not
	// enough alone: an express waiter can file its ticket after that check
	// and before the lock, and a bulk waiter that then took the freed slot
	// would overtake it. So a waiter checks again once it holds the lock,
	// and gives the slot back if a ticket it defers to is live. An express
	// waiter files its ticket before it waits for a slot, so either the
	// re-check sees that ticket, or this lock came first and the slot was
	// never free for it.
	admit := func() (bool, []Holder, error) {
		if lane != LaneExpress && bulkAdmitting != nil {
			bulkAdmitting()
		}
		ok, h, err := s.tryAny(dir, opt)
		if err != nil || !ok {
			return ok, h, err
		}
		if goFirst() > 0 {
			s.giveBack()
			if deferredToExpress != nil {
				deferredToExpress()
			}
			return false, nil, nil
		}
		return true, nil, nil
	}
	var holders []Holder
	if own.peers("", ord) == 0 && goFirst() == 0 {
		ok, h, err := admit()
		if err != nil {
			return nil, err
		}
		if ok {
			s.waited = pressureWait
			s.setShare(dir)
			return s, nil
		}
		holders = h
	}

	t, err := own.enqueue(opt.record("", lane), ord)
	if err != nil {
		return nil, err
	}
	defer t.remove()

	every := opt.NoticeEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	var lastNotice time.Time
	for {
		if err := recount(); err != nil {
			return nil, err
		}
		ahead := own.peers(t.name, ord)
		first := 0
		if ahead < reach {
			if first = goFirst(); first > 0 && deferredToExpress != nil {
				deferredToExpress()
			}
		}
		if ahead < reach && first == 0 {
			ok, h, err := admit()
			if err != nil {
				return nil, err
			}
			if ok {
				s.waited = time.Since(start)
				s.setShare(dir)
				return s, nil
			}
			holders = h
		}
		if opt.Out != nil && time.Since(lastNotice) >= every {
			fmt.Fprintln(opt.Out, waitingLine(s.capacity, lane, holders, ahead, first, time.Since(start)))
			lastNotice = time.Now()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(opt.jitteredPoll()):
		}
	}
}

// deferredToExpress, when set (tests only), runs each time a waiter that
// could try for a slot defers to a live express ticket instead.
var deferredToExpress func()

// bulkAdmitting, when set (tests only), runs each time a bulk waiter has
// found no express ticket live and is about to lock a slot.
var bulkAdmitting func()

// giveBack unlocks a slot tryAny just took, leaving s able to try again.
func (s *Slot) giveBack() {
	_ = s.file.Truncate(0)
	_ = unlock(s.file)
	_ = s.file.Close()
	s.file, s.index, s.nonce = nil, -1, ""
}

// tryAny tries once every slot this slot's lane may lock (Capacity.laneOrder:
// each range from a random start, so concurrent waiters do not all contend on
// slot 0). On failure it returns the holders it saw.
func (s *Slot) tryAny(dir string, opt Options) (bool, []Holder, error) {
	var holders []Holder
	for _, i := range s.capacity.laneOrder(s.lane) {
		path := slotPath(dir, i)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
		if err != nil {
			return false, nil, fmt.Errorf("open slot %s: %w", path, err)
		}
		ok, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return false, nil, fmt.Errorf("lock slot %s: %w", path, err)
		}
		if !ok {
			_ = f.Close()
			if rec, ok := readRecord(path); ok {
				holders = append(holders, rec.holder(i))
			}
			continue
		}
		nonce, err := newNonce()
		if err != nil {
			_ = unlock(f)
			_ = f.Close()
			return false, nil, err
		}
		rec := opt.record(nonce, s.lane)
		if err := f.Truncate(0); err == nil {
			_, _ = f.WriteAt(rec.encode(), 0)
		}
		s.file, s.index, s.nonce = f, i, nonce
		return true, nil, nil
	}
	sort.Slice(holders, func(a, b int) bool { return holders[a].Slot < holders[b].Slot })
	return false, holders, nil
}

// Release gives the slot back. Safe to call more than once, and on a slot
// that took nothing.
func (s *Slot) Release() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.released || s.file == nil {
		s.released = true
		return nil
	}
	s.released = true
	// Clear the record first: a waiter reading it after the unlock must not
	// name a holder that has gone.
	_ = s.file.Truncate(0)
	err := unlock(s.file)
	if cerr := s.file.Close(); err == nil {
		err = cerr
	}
	return err
}

// Env returns what to append to a child's environment so the child — and
// everything it runs — knows it is inside this slot and takes no other of
// the class. Nil when there is nothing to pass.
func (s *Slot) Env() []string {
	if s == nil || s.file == nil {
		return nil
	}
	own := fmt.Sprintf("%s:%d:%s", s.class, s.index, s.nonce)
	entries := []string{own}
	for _, e := range strings.Split(s.parent, ",") {
		e = strings.TrimSpace(e)
		if e == "" || strings.HasPrefix(e, s.class+":") {
			continue
		}
		entries = append(entries, e)
	}
	return []string{EnvHeld + "=" + strings.Join(entries, ",")}
}

// SetLabel replaces the command recorded for this holder, which waiters and
// `forge slot status` show. A scheduler that takes a slot and only then
// decides which job gets it names the job here.
func (s *Slot) SetLabel(label string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.file == nil || s.released {
		return
	}
	rec, ok := readRecord(s.file.Name())
	if !ok {
		return
	}
	rec.cmd = oneLine(label)
	if err := s.file.Truncate(0); err == nil {
		_, _ = s.file.WriteAt(rec.encode(), 0)
	}
}

// Inside reports whether this process already runs inside a slot of class
// (see the package doc), and why. Acquire would return at once, taking
// nothing; a scheduler that means to bound its own jobs by slots learns
// here that it cannot.
func Inside(class string, opt Options) (string, bool) {
	if err := validClass(class); err != nil {
		return "", false
	}
	dir := filepath.Join(opt.BaseDir(), class)
	if _, err := os.Stat(dir); err != nil {
		return "", false
	}
	return reentrant(dir, class, lookupEnv(opt.Env, EnvHeld))
}

// Class is the slot's class.
func (s *Slot) Class() string { return s.class }

// Index is the slot taken, or -1 when Acquire took nothing.
func (s *Slot) Index() int { return s.index }

// Capacity is the class's capacity as Acquire resolved it.
func (s *Slot) Capacity() Capacity { return s.capacity }

// Lane is the lane Acquire waited in: LaneBulk or LaneExpress.
func (s *Slot) Lane() string { return s.lane }

// Reentrant reports why Acquire took nothing because this process already
// runs inside a slot of the class ("" when it did take one, or the limit is
// off).
func (s *Slot) Reentrant() string { return s.reentrant }

// Unlimited reports that the class's limit is off, so nothing was taken.
func (s *Slot) Unlimited() bool { return s.capacity.Unlimited }

// Waited is how long Acquire waited for the slot.
func (s *Slot) Waited() time.Duration { return s.waited }

// String describes the acquisition in a few words, for a status line.
func (s *Slot) String() string {
	switch {
	case s.capacity.Unlimited:
		return s.class + " slots off (" + s.capacity.Source + ")"
	case s.reentrant != "":
		return s.class + " slot inherited (" + s.reentrant + ")"
	}
	if s.lane == LaneExpress {
		return fmt.Sprintf("%s slot %d/%d (express)", s.class, s.index+1, s.capacity.Slots)
	}
	return fmt.Sprintf("%s slot %d/%d", s.class, s.index+1, s.capacity.Slots)
}

// reentrant decides whether this process already runs inside a slot of
// class: a valid FORGE_SLOT_HELD token, or a Subtree holder among its
// ancestors.
func reentrant(dir, class, held string) (string, bool) {
	for _, e := range strings.Split(held, ",") {
		parts := strings.SplitN(strings.TrimSpace(e), ":", 3)
		if len(parts) != 3 || parts[0] != class {
			continue
		}
		i, err := strconv.Atoi(parts[1])
		if err != nil || i < 0 {
			continue
		}
		path := slotPath(dir, i)
		if rec, ok := readRecord(path); ok && rec.nonce == parts[2] && locked(path) {
			return fmt.Sprintf("%s from pid %d", EnvHeld, rec.pid), true
		}
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "slot-*.lock"))
	if len(paths) == 0 {
		return "", false
	}
	self, ns := os.Getpid(), pidNamespace()
	var lineage *procguard.Lineage
	for _, path := range paths {
		rec, ok := readRecord(path)
		if !ok || !rec.subtree || rec.pid == self || rec.pid <= 0 || otherPIDNamespace(rec.pidns, ns) {
			continue
		}
		if lineage == nil {
			l := procguard.Self()
			lineage = &l
		}
		if lineage.Contains(rec.pid) && locked(path) {
			return fmt.Sprintf("ancestor pid %d holds it", rec.pid), true
		}
	}
	return "", false
}

// pidNamespace names the PID namespace this process runs in, such as
// "pid:[4026531836]". It is "" where there are none (only Linux has them) or
// /proc cannot say.
func pidNamespace() string {
	ns, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return ""
	}
	return ns
}

// otherPIDNamespace reports that a record's PID was read in a PID namespace
// other than own, so it says nothing about this process's ancestors. An
// unknown namespace on either side is not another one: a forge that predates
// the field records none, and refusing its PID would leave a command it runs
// with a scrubbed environment waiting on its own parent for ever.
func otherPIDNamespace(recorded, own string) bool {
	return recorded != "" && own != "" && recorded != own
}

// locked reports whether another holder has path locked. The probe takes the
// lock for an instant when it is free; a concurrent acquirer that collides
// with it just tries the next slot.
func locked(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	ok, err := tryLock(f)
	if err != nil {
		return false
	}
	if ok {
		_ = unlock(f)
		return false
	}
	return true
}

func slotPath(dir string, i int) string {
	return filepath.Join(dir, fmt.Sprintf("slot-%d.lock", i))
}

func (o Options) capacity(class string) (Capacity, error) {
	c, err := CapacityFor(class, o.Env)
	if err != nil {
		return Capacity{}, err
	}
	if o.Slots > 0 {
		c.Slots, c.Unlimited, c.Source, c.fileCounts = o.Slots, false, fmt.Sprintf("requested %d", o.Slots), false
		if err := c.resolveExpress(o.Env); err != nil {
			return Capacity{}, err
		}
		if err := c.resolveShare(o.Env); err != nil {
			return Capacity{}, err
		}
	}
	return c.recount(filepath.Join(o.BaseDir(), class), o.Env)
}

// BaseDir is the directory holding every class's slots for these options.
func (o Options) BaseDir() string {
	if o.Dir != "" {
		return o.Dir
	}
	if d := lookupEnv(o.Env, EnvDir); d != "" {
		return d
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "forge", "slots")
	}
	return filepath.Join(os.TempDir(), "forge-slots")
}

func (o Options) classDir(class string) (string, error) {
	dir := filepath.Join(o.BaseDir(), class)
	for _, q := range []string{"queue", expressQueueDir} {
		if err := os.MkdirAll(filepath.Join(dir, q), 0o755); err != nil {
			return "", fmt.Errorf("create slot directory: %w", err)
		}
	}
	return dir, nil
}

func (o Options) jitteredPoll() time.Duration {
	p := o.Poll
	if p <= 0 {
		p = 500 * time.Millisecond
	}
	return time.Duration(float64(p) * (0.5 + mrand.Float64()))
}

func (o Options) record(nonce, lane string) record {
	label := o.Label
	if label == "" {
		label = commandLine(os.Args)
	}
	return record{pid: os.Getpid(), pidns: pidNamespace(), cmd: oneLine(label), since: time.Now(), nonce: nonce, subtree: o.Subtree, lane: lane}
}

func newNonce() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("slot nonce: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func lookupEnv(env []string, key string) string {
	val := ""
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val = v // the last assignment wins, as it does for exec
		}
	}
	return val
}

// commandLine renders argv as one short line ("forge generate").
func commandLine(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	parts := append([]string{filepath.Base(argv[0])}, argv[1:]...)
	return strings.Join(parts, " ")
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	const maxLen = 120
	if len(s) > maxLen {
		s = s[:maxLen] + "…"
	}
	return s
}

// Holder is one live slot holder or waiter, as its record describes it.
type Holder struct {
	// Slot is the slot index; -1 for a waiter.
	Slot    int
	PID     int
	Command string
	Since   time.Time
	// Subtree is set when the holder's descendants count as inside its slot.
	Subtree bool
	// Lane is LaneBulk or LaneExpress. A record written by a forge that
	// predates lanes reads as bulk.
	Lane string
	// Order is an express waiter's FORGE_SLOT_ORDER: OrderFirst, OrderEarly
	// or "" (order.go). Always "" for a slot's holder.
	Order string
}

func (h Holder) String() string {
	age := time.Since(h.Since).Round(time.Second)
	if h.Since.IsZero() {
		age = 0
	}
	cmd := h.Command
	if cmd == "" {
		cmd = "?"
	}
	if h.Lane == LaneExpress {
		return fmt.Sprintf("pid %d (%s) %s express", h.PID, cmd, age)
	}
	return fmt.Sprintf("pid %d (%s) %s", h.PID, cmd, age)
}

// Overdue reports an express holder older than ExpressOverdue: the lane is
// meant for commands bounded to minutes, so one this old was misdeclared.
func (h Holder) Overdue() bool {
	return h.Lane == LaneExpress && h.Slot >= 0 && !h.Since.IsZero() && time.Since(h.Since) > ExpressOverdue
}

func waitingLine(c Capacity, lane string, holders []Holder, ahead, goFirst int, waited time.Duration) string {
	var b strings.Builder
	fmt.Fprintf(&b, "⏳ forge: waiting for a %s slot (%s lane, %s)", c.Class, lane, waited.Round(time.Second))
	reach, what := c.Slots, ""
	if lane != LaneExpress && c.Express > 0 {
		reach, what = c.bulkSlots(), " bulk"
	}
	if len(holders) > 0 {
		parts := make([]string, len(holders))
		for i, h := range holders {
			parts[i] = h.String()
		}
		fmt.Fprintf(&b, " — %d of %d%s slots held: %s", len(holders), reach, what, strings.Join(parts, ", "))
	} else {
		fmt.Fprintf(&b, " — all %d%s slots held", reach, what)
	}
	if ahead > 0 {
		fmt.Fprintf(&b, "; %d queued ahead in the %s lane", ahead, lane)
	}
	if goFirst > 0 {
		fmt.Fprintf(&b, "; %d express waiter(s) go first", goFirst)
	}
	fmt.Fprintf(&b, ". %d slots = %s, %d reserved for express; set %s to change, `forge slot status` to list.",
		c.Slots, c.Source, c.Express, SlotsEnv(c.Class))
	if lane != LaneExpress {
		b.WriteString(" " + expressRule)
	}
	return b.String()
}

// record is what a holder or waiter writes into its file, one "key=value" per
// line. Every forge sharing the directory reads it, older and newer ones, so a
// reader ignores the keys it does not know and allows for any it expects to be
// missing.
type record struct {
	pid int
	// pidns is the PID namespace pid was read in (pidNamespace).
	pidns   string
	cmd     string
	since   time.Time
	nonce   string
	subtree bool
	lane    string
}

func (r record) encode() []byte {
	sub := "0"
	if r.subtree {
		sub = "1"
	}
	lane := r.lane
	if lane == "" {
		lane = LaneBulk
	}
	return []byte(fmt.Sprintf("pid=%d\ncmd=%s\nsince=%s\nnonce=%s\nsubtree=%s\nlane=%s\npidns=%s\n",
		r.pid, r.cmd, r.since.UTC().Format(time.RFC3339Nano), r.nonce, sub, lane, r.pidns))
}

func (r record) holder(slot int) Holder {
	lane := r.lane
	if lane != LaneExpress {
		lane = LaneBulk
	}
	return Holder{Slot: slot, PID: r.pid, Command: r.cmd, Since: r.since, Subtree: r.subtree, Lane: lane}
}

func readRecord(path string) (record, bool) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return record{}, false
	}
	var r record
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "pid":
			r.pid, _ = strconv.Atoi(v)
		case "pidns":
			r.pidns = v
		case "cmd":
			r.cmd = v
		case "since":
			r.since, _ = time.Parse(time.RFC3339Nano, v)
		case "nonce":
			r.nonce = v
		case "subtree":
			r.subtree = v == "1"
		case "lane":
			r.lane = v
		}
	}
	return r, r.pid > 0
}

// queue is the waiting line: one locked ticket file per waiter, named so
// names sort by arrival, and by its order (order.go) after that.
type queue struct{ dir string }

type ticket struct {
	f    *os.File
	path string
	name string
}

// ticketGrace is how old an unlocked ticket must be before another waiter
// reaps it. A waiter creates its ticket and locks it microseconds later; the
// grace keeps a reaper from deleting a ticket inside that window.
const ticketGrace = 2 * time.Second

// ticketClock is a seam for the tests.
var ticketClock = time.Now

// enqueue files a ticket named by the time and the process. Two waiters of one
// process can read the same time (Windows' clock stands still for up to
// milliseconds), so a name that is taken moves on by a nanosecond: asking the
// clock again could name the same instant until the attempts ran out.
func (q queue) enqueue(rec record, ord order) (*ticket, error) {
	filed := ticketClock().UnixNano()
	for attempt := 0; ; attempt++ {
		name := fmt.Sprintf("%019d-%d%s", filed, os.Getpid(), ord.suffix())
		path := filepath.Join(q.dir, name)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
		if errors.Is(err, os.ErrExist) && attempt < 1000 {
			filed++
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("file a slot ticket: %w", err)
		}
		if ticketFiled != nil {
			ticketFiled(path)
		}
		if err := lockFreshTicket(f); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return nil, fmt.Errorf("lock slot ticket %s: %w", path, err)
		}
		_, _ = f.WriteAt(rec.encode(), 0)
		return &ticket{f: f, path: path, name: name}, nil
	}
}

// ticketFiled, when set (tests only), runs the moment a new ticket exists
// under its name and before its waiter has locked it.
var ticketFiled func(path string)

// freshTicketLockWait bounds how long a waiter keeps trying to lock the
// ticket it just created.
const freshTicketLockWait = time.Second

// lockFreshTicket locks a ticket this waiter has just created. Between the
// create and the lock the file is visible and unlocked, and another waiter's
// alive() probe may hold its lock right then: the probe takes the lock to
// test for a dead waiter, sees a ticket younger than ticketGrace, and lets
// go at once without removing it. A single try lost that race, and Acquire
// failed a healthy wait with "lock slot ticket …" (TestAcquire_
// NeverMoreThanNHolders, one Linux CI run in ~30). So try until the probe
// lets go; the bound is far above a probe's microseconds and far below the
// grace, so a ticket is never reaped while its waiter is still locking it.
func lockFreshTicket(f *os.File) error {
	deadline := time.Now().Add(freshTicketLockWait)
	for {
		ok, err := tryLock(f)
		switch {
		case err != nil:
			return err
		case ok:
			return nil
		case time.Now().After(deadline):
			return errors.New("another process holds the lock on a ticket this one just created")
		}
		time.Sleep(time.Millisecond)
	}
}

func (t *ticket) remove() {
	_ = unlock(t.f)
	_ = t.f.Close()
	_ = os.Remove(t.path)
}

// ahead counts the live tickets filed before mine ("" counts them all),
// reaping any whose waiter has died.
func (q queue) ahead(mine string) int { return len(q.live(mine)) }

// live lists the live waiters ahead of mine, oldest first.
func (q queue) live(mine string) []Holder {
	entries, err := os.ReadDir(q.dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	var out []Holder
	for _, name := range names {
		if name == mine {
			break
		}
		path := filepath.Join(q.dir, name)
		if !q.alive(path, name) {
			continue
		}
		rec, _ := readRecord(path)
		h := rec.holder(-1)
		h.Order = ticketOrder(name).String()
		out = append(out, h)
	}
	return out
}

// alive reports whether a ticket's waiter still holds it, removing it when
// not (and it is past the grace window).
func (q queue) alive(path, name string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	ok, err := tryLock(f)
	if err != nil || !ok {
		_ = f.Close()
		return true
	}
	stale := true
	if ts, _, found := strings.Cut(name, "-"); found {
		if ns, err := strconv.ParseInt(ts, 10, 64); err == nil && time.Since(time.Unix(0, ns)) < ticketGrace {
			stale = false
		}
	}
	_ = unlock(f)
	_ = f.Close()
	if stale {
		_ = os.Remove(path)
		return false
	}
	return true
}
