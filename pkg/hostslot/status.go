package hostslot

import (
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Report is a class's state: its capacity, who holds a slot, who waits.
type Report struct {
	Capacity Capacity
	// Dir is the class's slot directory.
	Dir     string
	Holders []Holder
	// Waiting is the queue in the order it is served: express waiters by
	// their order (Holder.Order), then bulk waiters, oldest first within
	// each. Holder.Lane names the lane.
	Waiting []Holder
	// Share is the CPU share a holder taking a slot now would run on
	// (Capacity.ShareFor beside the current holders), and ShareSource why.
	Share       int
	ShareSource string
	// Pressure is the class's CPU pressure admission (pressure.go), CPU
	// the machine's CPU pressure now (some avg10, percent; CPUKnown false
	// without PSI), and Held the bulk waiters it holds back, oldest first.
	// A waiter held for pressure has no place in Waiting yet.
	Pressure Pressure
	CPU      float64
	CPUKnown bool
	Held     []Holder
	// Load is the class's load ceiling (load.go), LoadAvg the machine's
	// 1-minute load average now (LoadKnown false without /proc/loadavg)
	// over OnlineCPUs. Held lists the waiters it holds back too.
	Load       LoadCeiling
	LoadAvg    float64
	LoadKnown  bool
	OnlineCPUs int
}

// Status reads a class's state. It takes no slot: each slot file is probed
// for an instant, so a concurrent acquirer may skip one slot once.
func Status(class string, opt Options) (Report, error) {
	capy, err := opt.capacity(class)
	if err != nil {
		return Report{}, err
	}
	dir, err := opt.classDir(class)
	if err != nil {
		return Report{}, err
	}
	rep := Report{Capacity: capy, Dir: dir}
	paths, _ := filepath.Glob(filepath.Join(dir, "slot-*.lock"))
	for _, path := range paths {
		i, ok := slotIndex(path)
		if !ok || !locked(path) {
			continue
		}
		rec, _ := readRecord(path)
		h := rec.holder(i)
		h.Slot = i
		rep.Holders = append(rep.Holders, h)
	}
	sort.Slice(rep.Holders, func(a, b int) bool { return rep.Holders[a].Slot < rep.Holders[b].Slot })
	busy := len(rep.Holders) + 1
	if !capy.Unlimited {
		busy = min(busy, max(1, capy.Slots))
	}
	rep.Share, rep.ShareSource = capy.ShareFor(busy), capy.shareSourceFor(busy)
	for _, w := range (queue{dir: filepath.Join(dir, expressQueueDir)}).live("") {
		w.Lane = LaneExpress // the queue it sits in decides, whatever its record says
		rep.Waiting = append(rep.Waiting, w)
	}
	sort.SliceStable(rep.Waiting, func(a, b int) bool {
		return parseOrder(rep.Waiting[a].Order) > parseOrder(rep.Waiting[b].Order)
	})
	for _, w := range (queue{dir: filepath.Join(dir, "queue")}).live("") {
		w.Lane = LaneBulk
		rep.Waiting = append(rep.Waiting, w)
	}
	rep.Pressure = PressureFor(class, opt)
	rep.CPU, rep.CPUKnown = readCPUPressure()
	rep.Load = LoadCeilingFor(class, opt)
	rep.LoadAvg, rep.LoadKnown = readLoadAvg()
	rep.OnlineCPUs = onlineCPUs()
	for _, w := range (queue{dir: filepath.Join(dir, pressureQueueDir)}).live("") {
		w.Lane = LaneBulk
		rep.Held = append(rep.Held, w)
	}
	return rep, nil
}

func slotIndex(path string) (int, bool) {
	name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "slot-"), ".lock")
	i, err := strconv.Atoi(name)
	return i, err == nil && i >= 0
}
