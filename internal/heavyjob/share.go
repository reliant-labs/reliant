// Copyright (c) 2025 Reliant Labs
package heavyjob

import (
	"math"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/pkg/hostslot"
)

const gomaxprocsVar = "GOMAXPROCS"

// childEnv is the environment the wrapper runs its command with: its own,
// without the variables the Gate passes the wrapper alone (boundsEnv), and
// except that when the gate started it on one P (childGOMAXPROCS non-nil) the
// command gets its own GOMAXPROCS back — the value it had, or none — rather
// than the wrapper's 1.
func childEnv(env []string, childGOMAXPROCS *string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		switch k, _, _ := strings.Cut(kv, "="); {
		case k == cpuWeightEnv, k == memoryHighEnv:
		case k == gomaxprocsVar && childGOMAXPROCS != nil:
		default:
			out = append(out, kv)
		}
	}
	if childGOMAXPROCS != nil && *childGOMAXPROCS != "" {
		out = append(out, gomaxprocsVar+"="+*childGOMAXPROCS)
	}
	return out
}

// shareEnvVar is forge's knob for the heavy class's CPU share,
// FORGE_HEAVY_SHARE: a positive integer fixes every holder's share, "off"
// exports none, unset or "auto" is hostslot.DefaultShare.
var shareEnvVar = hostslot.ShareEnv(hostslot.Heavy)

// pinShare returns opt with the share its slot will run on fixed in its
// environment (FORGE_HEAVY_SHARE), so the slot's Share and CPUEnv — forge's
// own — give the command exactly that share: want when the daemon configured
// one (--share), otherwise the pool's Capacity().Share, the share
// hostslot.DefaultShare gives a holder when every slot is held. Either is
// clamped to inheritedCap, the cpu.max this wrapper already runs under, so
// neither the cap nor the GOMAXPROCS it exports goes above what it inherited.
// opt is returned as it is when there is no share to pin: the limit or the
// share is switched off, or the environment holds a value Acquire will refuse
// (and report).
//
// Fixed, not forge's default of the share for the holders busy when the slot
// is taken (Slot.Share without a pin). forge exports that as GOMAXPROCS
// alone, a hint read once at process start. Here the share is also a hard
// cap, cpu.max on the command's own cgroup (cpumax_linux.go), set once when
// the command starts and never resized: a command that started on an idle
// machine would keep a cap of the whole machine (48 CPUs on 48) while the
// other fifteen slots filled up, and the slots' total would again be many
// times the machine — the overload the cap exists to prevent. The share of a
// full pool is the one that stays correct for the command's whole life. What
// a lone build loses on an idle machine is bounded: the share already allows
// 1.5x an even split of the CPUs.
func pinShare(opt hostslot.Options, want int, inheritedCap func() (float64, bool)) hostslot.Options {
	share := want
	if share < 1 {
		env := opt.Env
		if opt.Slots > 0 {
			// --slots overrides the slot count as Options.Slots does.
			env = append(append([]string(nil), env...), hostslot.SlotsEnv(hostslot.Heavy)+"="+strconv.Itoa(opt.Slots))
		}
		capy, err := hostslot.CapacityFor(hostslot.Heavy, env)
		if err != nil || capy.Unlimited || capy.Share < 1 {
			return opt
		}
		share = capy.Share
	}
	if cpus, capped := inheritedCap(); capped {
		share = min(share, max(1, int(math.Floor(cpus))))
	}
	// Replace ambient assignments so the pin wins regardless of whether an
	// environment consumer reads the first or last occurrence.
	env := make([]string, 0, len(opt.Env)+1)
	for _, kv := range opt.Env {
		if k, _, _ := strings.Cut(kv, "="); k != shareEnvVar {
			env = append(env, kv)
		}
	}
	opt.Env = append(env, shareEnvVar+"="+strconv.Itoa(share))
	return opt
}
