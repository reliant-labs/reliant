package hostslot

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// CPU pressure admission. A slot counts jobs, not CPU: on a machine whose CPUs
// are already saturated (by work outside the slots, or by holders running
// wide), every slot can be free and a new bulk job still only adds to the
// contention. So a class may also hold bulk waiters back while the machine's
// CPU pressure — Linux PSI, the share of time some runnable task waited for a
// CPU over the last 10 seconds (/proc/pressure/cpu "some avg10") — is above a
// threshold.
//
// It is off unless configured: by CPUPressureEnv in Options.Env, else by the
// class directory's cpu-pressure file (PressureFile), which a machine's
// operator writes once (`forge machine slot pressure 40`) and every waiter on the
// machine reads at once, with nothing to restart. The value is
// "<percent>[,<max wait>]", or "off".
//
// A second criterion of the same admission, the load ceiling (load.go),
// holds bulk waiters while the 1-minute load average is above a factor of
// the host's CPUs, configured apart (`forge machine slot pressure --load
// 1.5`, its own load-ceiling file). Either one configured turns admission on;
// a waiter is held while either is over its limit, and everything below
// applies to both.
//
// What it holds back, and what never:
//
//   - Only the bulk lane. An express waiter (a command bounded to minutes)
//     never waits on pressure.
//   - Never a priority waiter: one whose cgroup — its own, or any ancestor
//     below the outermost delegation boundary (the cgroups a daemon manages
//     for its commands; with no boundary, any ancestor) — has a cpu.weight
//     above the kernel's default of 100. A daemon that weights the runs it must not delay (a CI pipeline)
//     above its agents' commands has declared them priority; the same weight
//     makes the kernel's scheduler favor them once they run.
//   - Never past its max wait (DefaultPressureMaxWait): admission smooths a
//     storm, it never starves a job. A machine that stays saturated only
//     delays each bulk job by the bound.
//   - A process already inside a slot (re-entrancy), and an unlimited class.
//
// The wait comes before the slot queue: a waiter held for pressure files no
// slot ticket, so a priority waiter behind it is never stuck in the FIFO.
// While warm (pressure or load above half its limit) bulk waiters are released
// one per pressureSpacing machine-wide, so a burst of them — four sibling
// worktrees each starting a codegen — starts staggered and the pressure each
// adds shows in avg10 before the next decides.

// PressureFile is the class directory's file that configures CPU pressure
// admission for every waiter on the machine (CPUPressureEnv overrides it).
const PressureFile = "cpu-pressure"

// pressureQueueDir holds a ticket per waiter held for CPU pressure. Status
// lists them; Acquire never counts them.
const pressureQueueDir = "queue-pressure"

// pressureTurnFile records, machine-wide, when a bulk waiter was last
// released by the pressure gate while it was warm.
const pressureTurnFile = "pressure-turn"

// DefaultPressureMaxWait is how long a bulk waiter waits on CPU pressure at
// most when the configuration names no bound.
const DefaultPressureMaxWait = 5 * time.Minute

// defaultCgroupWeight is the kernel's cpu.weight for a cgroup no one set.
const defaultCgroupWeight = 100

// pressureSpacing is how far apart the pressure gate releases bulk waiters
// while warm. A var so tests can shrink it.
var pressureSpacing = 30 * time.Second

// CPUPressureEnv is the variable that configures CPU pressure admission for
// a class: FORGE_HEAVY_CPU_PRESSURE for "heavy". "<percent>[,<max wait>]"
// ("40", "40,10m") holds bulk waiters while /proc/pressure/cpu's some avg10
// is above percent; "off" (or 0) turns it off for this process whatever the
// machine's file says.
func CPUPressureEnv(class string) string {
	return "FORGE_" + strings.ToUpper(strings.ReplaceAll(class, "-", "_")) + "_CPU_PRESSURE"
}

// Pressure is a class's CPU pressure admission as resolved.
type Pressure struct {
	// Threshold is the some avg10 percent above which bulk waiters wait;
	// 0 is off.
	Threshold float64
	// MaxWait bounds one waiter's wait.
	MaxWait time.Duration
	// Source says where the setting came from (or why it is off).
	Source string
}

// On reports whether pressure admission holds anything back.
func (p Pressure) On() bool { return p.Threshold > 0 }

func (p Pressure) String() string {
	if !p.On() {
		return "off (" + p.Source + ")"
	}
	return fmt.Sprintf("bulk waiters hold while CPU pressure (some avg10) is above %s%%, %s at most (%s)",
		trimFloat(p.Threshold), p.MaxWait, p.Source)
}

// PressureFor resolves a class's CPU pressure admission: CPUPressureEnv in
// env, else the class directory's PressureFile, else off. A value that does
// not parse is off: a stray setting must never fail or stall a command.
func PressureFor(class string, opt Options) Pressure {
	name := CPUPressureEnv(class)
	if v, ok := lookupEnvOK(opt.Env, name); ok {
		return parsePressure(v, name+"="+v)
	}
	path := filepath.Join(opt.BaseDir(), class, PressureFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return Pressure{Source: "not configured: " + name + " unset, no " + path}
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return parsePressure(line, path)
}

func parsePressure(v, source string) Pressure {
	v = strings.TrimSpace(v)
	switch strings.ToLower(v) {
	case "", "off", "none", "0":
		return Pressure{Source: source}
	}
	pct, wait, hasWait := strings.Cut(v, ",")
	th, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(pct), "%"), 64)
	if err != nil || th <= 0 || th >= 100 {
		return Pressure{Source: fmt.Sprintf("%s: %q is not a percent in (0, 100): off", source, v)}
	}
	p := Pressure{Threshold: th, MaxWait: DefaultPressureMaxWait, Source: source}
	if hasWait {
		d, err := time.ParseDuration(strings.TrimSpace(wait))
		if err != nil || d <= 0 {
			return Pressure{Source: fmt.Sprintf("%s: max wait %q is not a positive duration: off", source, wait)}
		}
		p.MaxWait = d
	}
	return p
}

// SetPressure writes the machine's CPU pressure admission for class, the
// file every waiter reads (PressureFor): threshold 0 removes it (off).
func SetPressure(class string, opt Options, threshold float64, maxWait time.Duration) error {
	if err := validClass(class); err != nil {
		return err
	}
	dir, err := opt.classDir(class)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, PressureFile)
	if threshold <= 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if threshold >= 100 {
		return fmt.Errorf("cpu pressure %s%%: want a percent in (0, 100)", trimFloat(threshold))
	}
	v := trimFloat(threshold)
	if maxWait > 0 {
		v += "," + maxWait.String()
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(v+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// CPUPressure is the machine's CPU pressure now, /proc/pressure/cpu's some
// avg10 in percent; false where the kernel has no PSI (not Linux, or
// CONFIG_PSI off), and then pressure admission holds nothing.
func CPUPressure() (float64, bool) { return readCPUPressure() }

// readCPUPressure is CPUPressure's reader; tests replace it.
var readCPUPressure = func() (float64, bool) {
	data, err := os.ReadFile("/proc/pressure/cpu")
	if err != nil {
		return 0, false
	}
	return parsePSISomeAvg10(string(data))
}

// parsePSISomeAvg10 reads the "some" line's avg10 from a PSI file.
func parsePSISomeAvg10(s string) (float64, bool) {
	for _, line := range strings.Split(s, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "some" {
			continue
		}
		for _, kv := range f[1:] {
			if v, ok := strings.CutPrefix(kv, "avg10="); ok {
				x, err := strconv.ParseFloat(v, 64)
				return x, err == nil
			}
		}
	}
	return 0, false
}

// priorityWeight is the highest cpu.weight above the default on this
// process's cgroup path below the outermost delegation boundary (cgroup
// v2), and whether there is one: a priority waiter. Tests replace it.
var priorityWeight = platformPriorityWeight

// cgroupPriorityWeight is priorityWeight over a cgroup v2 tree at root, for
// the process whose /proc/<pid>/cgroup is selfCgroup. It reads the process's
// own cgroup, then each ancestor up to (not including) the outermost level
// delegated reports: the daemon's delegated root, whose own weight its
// manager set for everything the daemon runs. With no delegation boundary on
// the path it reads every level up to root. A weight usually sits above the
// waiter itself: reliant weights a command's cmd-* cgroup and its heavy-slot
// wrapper then splits it into heavy-<pid>-caller / heavy-<pid>-command
// children at the default 100, so the leaf alone would miss it.
func cgroupPriorityWeight(root, selfCgroup string, delegated func(dir string) bool) (int, bool) {
	data, err := os.ReadFile(selfCgroup)
	if err != nil {
		return 0, false
	}
	rel, found := "", false
	for _, line := range strings.Split(string(data), "\n") {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			rel, found = p, true
			break
		}
	}
	if !found || rel == "/" || rel == "" {
		return 0, false
	}
	root = filepath.Clean(root)
	var levels []string // innermost first, root excluded
	for dir := filepath.Join(root, filepath.FromSlash(rel)); dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)); dir = filepath.Dir(dir) {
		levels = append(levels, dir)
	}
	if len(levels) == 0 {
		return 0, false
	}
	boundary := -1 // the outermost delegated level
	if delegated != nil {
		for i, dir := range levels {
			if delegated(dir) {
				boundary = i
			}
		}
	}
	consider := levels
	if boundary >= 0 {
		consider = levels[:boundary] // none when the process sits in the boundary itself
	}
	best := 0
	for _, dir := range consider {
		b, err := os.ReadFile(filepath.Join(dir, "cpu.weight"))
		if err != nil {
			continue
		}
		if w, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && w > best {
			best = w
		}
	}
	return best, best > defaultCgroupWeight
}

// waitForPressure holds a bulk waiter while the machine's CPU pressure is
// above the class's threshold, or its load average above the class's load
// ceiling (load.go; see the comment at the top of this file). It returns how
// long it held, and ctx's error if ctx ended first. Both settings are read
// again on every poll, so an operator's `forge machine slot pressure off`
// (or a new threshold, ceiling or bound) reaches waiters already held.
func waitForPressure(ctx context.Context, dir, class string, opt Options, lane string) (time.Duration, error) {
	a := admissionFor(class, opt)
	if !a.on() || lane != LaneBulk {
		return 0, nil
	}
	if _, ok := priorityWeight(); ok {
		return 0, nil
	}
	start := time.Now()
	var t *ticket
	defer func() {
		if t != nil {
			t.remove()
		}
	}()
	every := opt.NoticeEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	var lastNotice time.Time
	for {
		r := readMachineBusy()
		waited := time.Since(start)
		if waited > 0 {
			a = admissionFor(class, opt)
		}
		over, warm, judged := a.judge(r)
		switch {
		case !a.on():
			return waited, nil // turned off while this waiter was held
		case !judged:
			return waited, nil // no PSI, no load average: nothing to judge by
		case waited >= a.maxWait():
			if opt.Out != nil && t != nil {
				fmt.Fprintf(opt.Out, "▶ forge: still %s after %s, the most a bulk command waits on it: queueing for a slot\n",
					a.describe(r), waited.Round(time.Second))
			}
			return waited, nil
		case !over && (!warm || takePressureTurn(dir)):
			return waited, nil
		}
		if t == nil {
			pq := queue{dir: filepath.Join(dir, pressureQueueDir)}
			if err := os.MkdirAll(pq.dir, 0o755); err == nil {
				t, _ = pq.enqueue(opt.record("", lane))
			}
		}
		if opt.Out != nil && time.Since(lastNotice) >= every {
			fmt.Fprintln(opt.Out, pressureLine(a, r, waited))
			lastNotice = time.Now()
		}
		select {
		case <-ctx.Done():
			return time.Since(start), ctx.Err()
		case <-time.After(opt.jitteredPoll()):
		}
	}
}

// takePressureTurn claims the machine-wide release turn: true when the last
// warm release was at least pressureSpacing ago (and records this one).
func takePressureTurn(dir string) bool {
	f, err := os.OpenFile(filepath.Join(dir, pressureTurnFile), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return true // a turn that cannot be recorded is never a reason to wait
	}
	defer func() { _ = f.Close() }()
	ok, err := tryLock(f)
	if err != nil {
		return true
	}
	if !ok {
		return false // another waiter is taking the turn right now
	}
	defer func() { _ = unlock(f) }()
	b, _ := io.ReadAll(f)
	if last, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && time.Since(time.Unix(0, last)) < pressureSpacing {
		return false
	}
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.FormatInt(time.Now().UnixNano(), 10)+"\n"), 0)
	}
	return true
}

func pressureLine(a admission, r reading, waited time.Duration) string {
	return fmt.Sprintf("⏳ forge: holding a bulk heavy command while the machine is saturated "+
		"(%s, %s waited, %s at most; %s). "+
		"Scoped work (the tests or lint of the packages you changed) runs in the express lane and does not wait: %s=%s. "+
		"A whole-repo test suite or e2e run that the PR pipeline runs anyway can be left to it.",
		a.describe(r), waited.Round(time.Second), a.maxWait(), a.sources(), EnvLane, LaneExpress)
}

// lookupEnvOK is lookupEnv that also says whether key is set at all.
func lookupEnvOK(env []string, key string) (string, bool) {
	val, found := "", false
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			val, found = v, true
		}
	}
	return val, found
}
