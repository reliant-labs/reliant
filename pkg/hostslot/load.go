package hostslot

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Load ceiling: the second criterion of pressure admission (pressure.go). CPU
// PSI discriminates badly on a many-CPU host — on a 48-CPU machine some avg10
// read 43% at a load average of 760 — and a storm of builds stalls as much on
// memory and IO (tasks in D state, which the load average counts and CPU PSI
// does not) as on CPU. So a class may also hold bulk waiters while the
// 1-minute load average (/proc/loadavg) is above factor × the host's online
// CPUs.
//
// It is configured apart from CPU pressure, by LoadCeilingEnv in Options.Env,
// else the class directory's load-ceiling file (LoadCeilingFile), holding
// "<factor>" or "off". A separate file, not a field of cpu-pressure: every
// forge on a machine reads the class directory, pinned older ones included,
// and an extra field in cpu-pressure would turn their admission off.
//
// It holds back what CPU pressure holds back and nothing else (bulk waiters,
// never express, priority or re-entrant ones), for as long: the cpu-pressure
// setting's max wait when that is configured, else DefaultPressureMaxWait.

// LoadCeilingFile is the class directory's file that configures the load
// ceiling for every waiter on the machine (LoadCeilingEnv overrides it).
const LoadCeilingFile = "load-ceiling"

// LoadCeilingEnv is the variable that configures the load ceiling for a
// class: FORGE_HEAVY_LOAD_CEILING for "heavy". "<factor>" ("1.5") holds bulk
// waiters while the 1-minute load average is above factor × online CPUs;
// "off" (or 0) turns it off for this process whatever the machine's file says.
func LoadCeilingEnv(class string) string {
	return "FORGE_" + strings.ToUpper(strings.ReplaceAll(class, "-", "_")) + "_LOAD_CEILING"
}

// LoadCeiling is a class's load ceiling as resolved.
type LoadCeiling struct {
	// Factor times CPUs is the 1-minute load average above which bulk
	// waiters wait; 0 is off.
	Factor float64
	// CPUs is the host's online CPU count (onlineCPUs).
	CPUs int
	// Source says where the setting came from (or why it is off).
	Source string
}

// On reports whether the load ceiling holds anything back.
func (l LoadCeiling) On() bool { return l.Factor > 0 }

// Limit is the load average above which bulk waiters wait.
func (l LoadCeiling) Limit() float64 { return l.Factor * float64(l.CPUs) }

func (l LoadCeiling) String() string {
	if !l.On() {
		return "off (" + l.Source + ")"
	}
	return fmt.Sprintf("bulk waiters hold while the 1-minute load average is above %s (%s × %d online CPUs) (%s)",
		trimFloat(l.Limit()), trimFloat(l.Factor), l.CPUs, l.Source)
}

// LoadCeilingFor resolves a class's load ceiling: LoadCeilingEnv in env,
// else the class directory's LoadCeilingFile, else off. A value that does not
// parse is off: a stray setting must never fail or stall a command.
func LoadCeilingFor(class string, opt Options) LoadCeiling {
	name := LoadCeilingEnv(class)
	if v, ok := lookupEnvOK(opt.Env, name); ok {
		return parseLoadCeiling(v, name+"="+v)
	}
	path := filepath.Join(opt.BaseDir(), class, LoadCeilingFile)
	data, err := os.ReadFile(path)
	if err != nil {
		return LoadCeiling{Source: "not configured: " + name + " unset, no " + path}
	}
	line, _, _ := strings.Cut(string(data), "\n")
	return parseLoadCeiling(line, path)
}

func parseLoadCeiling(v, source string) LoadCeiling {
	v = strings.TrimSpace(v)
	switch strings.ToLower(v) {
	case "", "off", "none", "0":
		return LoadCeiling{Source: source}
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || !(f > 0) || math.IsInf(f, 0) {
		return LoadCeiling{Source: fmt.Sprintf("%s: %q is not a positive factor of the CPU count: off", source, v)}
	}
	return LoadCeiling{Factor: f, CPUs: onlineCPUs(), Source: source}
}

// SetLoadCeiling writes the machine's load ceiling for class, the file every
// waiter reads (LoadCeilingFor): factor 0 removes it (off).
func SetLoadCeiling(class string, opt Options, factor float64) error {
	if err := validClass(class); err != nil {
		return err
	}
	if math.IsNaN(factor) || math.IsInf(factor, 0) {
		return fmt.Errorf("load ceiling %v: want a positive factor of the CPU count", factor)
	}
	dir, err := opt.classDir(class)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, LoadCeilingFile)
	if factor <= 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.FormatFloat(factor, 'f', -1, 64)+"\n"), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// LoadAverage is the machine's 1-minute load average now, /proc/loadavg's
// first field; false where there is none (not Linux), and then the load
// ceiling holds nothing.
func LoadAverage() (float64, bool) { return readLoadAvg() }

// readLoadAvg is LoadAverage's reader; tests replace it.
var readLoadAvg = func() (float64, bool) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, false
	}
	return parseLoadAvg(string(data))
}

// parseLoadAvg reads the 1-minute load average from /proc/loadavg.
func parseLoadAvg(s string) (float64, bool) {
	f := strings.Fields(s)
	if len(f) == 0 {
		return 0, false
	}
	x, err := strconv.ParseFloat(f[0], 64)
	return x, err == nil && x >= 0
}

// onlineCPUs is the host's online CPU count, the scale of its load average;
// tests replace it. Not Machine.CPUs nor runtime.NumCPU: the load average
// counts every runnable and uninterruptible task on the host (in a container
// without its own /proc, the host's; in a VM, the VM's, and so is
// /sys/devices/system/cpu), while Machine.CPUs is this process's cgroup
// quota and runtime.NumCPU its affinity mask. Scaling a host-wide number by
// either would put the ceiling far too low inside a sandbox. Without sysfs
// it falls back to runtime.NumCPU.
var onlineCPUs = func() int {
	data, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err == nil {
		if n := parseCPUList(string(data)); n > 0 {
			return n
		}
	}
	return runtime.NumCPU()
}

// parseCPUList counts the CPUs in a kernel CPU list ("0-47", "0-3,8-11", "0").
func parseCPUList(s string) int {
	n := 0
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		if part == "" {
			continue
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return 0
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return 0
			}
		}
		n += b - a + 1
	}
	return n
}

// admission is a class's pressure admission as resolved: both criteria.
type admission struct {
	cpu  Pressure
	load LoadCeiling
}

func admissionFor(class string, opt Options) admission {
	return admission{cpu: PressureFor(class, opt), load: LoadCeilingFor(class, opt)}
}

// on reports whether either criterion is configured.
func (a admission) on() bool { return a.cpu.On() || a.load.On() }

// maxWait bounds one waiter's wait: the cpu-pressure setting's bound when it
// is configured, else DefaultPressureMaxWait.
func (a admission) maxWait() time.Duration {
	if a.cpu.On() && a.cpu.MaxWait > 0 {
		return a.cpu.MaxWait
	}
	return DefaultPressureMaxWait
}

// reading is the machine's state as one poll saw it.
type reading struct {
	cpu    float64
	cpuOK  bool
	load   float64
	loadOK bool
}

func readMachineBusy() reading {
	var r reading
	r.cpu, r.cpuOK = readCPUPressure()
	r.load, r.loadOK = readLoadAvg()
	return r
}

// judge says whether a reading is over either configured limit, and whether
// it is warm (at or above half of either). judged is false when no
// configured criterion has a reading (no PSI, no /proc/loadavg).
func (a admission) judge(r reading) (over, warm, judged bool) {
	if a.cpu.On() && r.cpuOK {
		judged = true
		over = over || r.cpu > a.cpu.Threshold
		warm = warm || r.cpu >= a.cpu.Threshold/2
	}
	if a.load.On() && r.loadOK {
		judged = true
		over = over || r.load > a.load.Limit()
		warm = warm || r.load >= a.load.Limit()/2
	}
	return over, warm, judged
}

// describe names the configured criteria's readings against their limits:
// "CPU pressure 90% > 40%, load average 760 > 72 (1.5 × 48 CPUs)".
func (a admission) describe(r reading) string {
	var parts []string
	if a.cpu.On() && r.cpuOK {
		parts = append(parts, fmt.Sprintf("CPU pressure %s%% %s %s%%", trimFloat(r.cpu), cmpSign(r.cpu, a.cpu.Threshold), trimFloat(a.cpu.Threshold)))
	}
	if a.load.On() && r.loadOK {
		parts = append(parts, fmt.Sprintf("load average %s %s %s (%s × %d CPUs)",
			trimFloat(r.load), cmpSign(r.load, a.load.Limit()), trimFloat(a.load.Limit()), trimFloat(a.load.Factor), a.load.CPUs))
	}
	return strings.Join(parts, ", ")
}

// sources names where each configured criterion came from.
func (a admission) sources() string {
	var parts []string
	if a.cpu.On() {
		parts = append(parts, a.cpu.Source)
	}
	if a.load.On() {
		parts = append(parts, a.load.Source)
	}
	return strings.Join(parts, ", ")
}

func cmpSign(v, limit float64) string {
	if v > limit {
		return ">"
	}
	return "≤"
}
