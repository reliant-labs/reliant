// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinehealth"
	"github.com/reliant-labs/reliant/internal/machinemonitor"
)

// machineSampleInterval is how often a connected machine's sample is stored
// (machine_samples): once a minute. It is a little under one, so that the
// fourth 15-second heartbeat is not missed by the jitter of its arrival, which
// would make it every 75 seconds.
const machineSampleInterval = 55 * time.Second

// machineSampleState gathers one connection's heartbeats into its next
// sample. Only the inbound state worker touches it.
type machineSampleState struct {
	storedAt                         time.Time
	cpuBusy, diskBusy, diskRequestMs mean
	// writers are the disk writers reported since the last sample. A report
	// comes with every heartbeat of its minute; writersTo is when the newest
	// one ended, so that each counts once.
	writers   []core.DiskWriter
	writersTo int64
}

// mean averages the readings that were sent.
type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v *float64) {
	if usable := finite(v); usable != nil {
		m.sum += *usable
		m.n++
	}
}

func (m *mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	v := m.sum / float64(m.n)
	return &v
}

// recordMachineSample stores what hb and the heartbeats since the last sample
// say of conn's machine, once a minute, and its first heartbeat at once: the
// machine's history, and what its alerts are judged from
// (internal/machinemonitor). A heartbeat without a reading still stores a
// sample: that the machine is there is one.
func (s *Service) recordMachineSample(ctx context.Context, conn *daemonConnection, hb *reliantv1.DaemonHeartbeat, now time.Time) {
	if s.deps.Samples == nil || hb == nil || conn.userID == "" {
		return
	}
	st, m := &conn.machineSample, hb.GetMachineStats()
	if m != nil {
		st.cpuBusy.add(m.CpuBusyRatio)
		st.diskBusy.add(m.DiskBusyRatio)
		st.diskRequestMs.add(m.DiskRequestMs)
	}
	if w := hb.GetDiskWriters(); w.GetToMs() > st.writersTo {
		st.writersTo = w.GetToMs()
		st.writers = append(st.writers, diskWriters(w)...)
	}
	if !st.storedAt.IsZero() && now.Sub(st.storedAt) < machineSampleInterval {
		return
	}
	sample := core.MachineSample{
		DaemonID: conn.daemonID, UserID: conn.userID, SampledAt: now,
		CPUBusy: st.cpuBusy.value(), DiskBusy: st.diskBusy.value(), DiskRequestMs: st.diskRequestMs.value(),
		Writers: st.writers,
	}
	if m != nil {
		sample.Load1 = finite(m.Load1)
		if cpus := m.GetCpus(); cpus > 0 {
			sample.CPUs = finite(&cpus)
		}
		if total := m.GetMemTotalBytes(); total > 0 {
			sample.MemTotalBytes, sample.MemAvailable = byteCount(total), byteCount(m.GetMemAvailableBytes())
		}
		sample.CPUSome, sample.MemSome = finite(m.CpuSomeAvg60), finite(m.MemorySomeAvg60)
		sample.IOSome, sample.IOFull = finite(m.IoSomeAvg60), finite(m.IoFullAvg60)
	}
	if v := machinehealth.FullestVolume(hb.GetDisk()); v != nil {
		sample.DiskTotalBytes, sample.DiskFreeBytes = byteCount(v.GetTotalBytes()), byteCount(v.GetFreeBytes())
		sample.DiskVolume = v.GetLabel()
	}
	// A failed write drops its minute: the next one says how the machine is.
	*st = machineSampleState{storedAt: now, writersTo: st.writersTo}
	if err := s.deps.Samples.RecordMachineSample(ctx, sample); err != nil {
		logging.WarnContext(ctx, LOG_PREFIX_TOOLS_DAEMON+" Failed to record a machine sample", "error", err, "daemonID", conn.daemonID)
	}
}

const (
	maxDiskWriters    = 10
	maxDiskWriterName = 200
	// maxDiskWriterBytes is more than any disk writes in a minute, and little
	// enough that a week of them adds up.
	maxDiskWriterBytes = 1 << 45
)

// diskWriters is what a report names, within bounds: a daemon is a client, and
// need not be ours.
func diskWriters(r *reliantv1.DiskWriterReport) []core.DiskWriter {
	var out []core.DiskWriter
	text := func(s string) string {
		s = strings.Map(func(c rune) rune {
			if unicode.IsControl(c) {
				return -1
			}
			return c
		}, s)
		if c := []rune(s); len(c) > maxDiskWriterName {
			s = string(c[:maxDiskWriterName])
		}
		return s
	}
	for _, w := range r.GetWriters()[:min(len(r.GetWriters()), maxDiskWriters)] {
		if kind := machinemonitor.WriterKindFromProto(w.GetKind()); kind != "" && w.GetBytes() > 0 {
			out = append(out, core.DiskWriter{
				Kind: kind, Name: text(w.GetName()), ChatID: text(w.GetChatId()), Bytes: int64(min(w.GetBytes(), maxDiskWriterBytes)), //nolint:gosec // capped
			})
		}
	}
	return out
}

// finite is v unless it is a number no reading can be.
func finite(v *float64) *float64 {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return nil
	}
	return v
}

func byteCount(v uint64) *int64 {
	n := int64(min(v, math.MaxInt64)) //nolint:gosec // capped above
	return &n
}
