// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestRecordMachineSample(t *testing.T) {
	var got []core.MachineSample
	var fail error
	svc := newTestService(&MockRepository{})
	t.Cleanup(svc.Close)
	svc.deps.Samples = &MockMachineSamples{
		RecordMachineSampleFunc: func(_ context.Context, m core.MachineSample) error {
			got = append(got, m)
			return fail
		},
	}
	conn := &daemonConnection{daemonID: "daemon-1", userID: "user-1"}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	f := func(v float64) *float64 { return &v }
	beat := func(cpu, disk float64) *reliantv1.DaemonHeartbeat {
		return &reliantv1.DaemonHeartbeat{
			MachineStats: &reliantv1.MachineStats{
				Cpus: 48, Load1: f(24), CpuBusyRatio: f(cpu), MemTotalBytes: 1000, MemAvailableBytes: 400,
				IoSomeAvg60: f(0.61), IoFullAvg60: f(0.25), DiskBusyRatio: f(disk), DiskRequestMs: f(40),
			},
			Disk: &reliantv1.DiskReport{Volumes: []*reliantv1.DiskVolume{
				{Label: "home", TotalBytes: 1000, FreeBytes: 500},
				{Label: "system", TotalBytes: 2000, FreeBytes: 600},
			}},
		}
	}

	// The first heartbeat is a sample; the next three only add to the second.
	svc.recordMachineSample(ctx, conn, beat(0.5, 0.9), t0)
	require.Len(t, got, 1)
	assert.Equal(t, core.MachineSample{
		DaemonID: "daemon-1", UserID: "user-1", SampledAt: t0,
		CPUs: f(48), Load1: f(24), CPUBusy: f(0.5), MemTotalBytes: byteCount(1000), MemAvailable: byteCount(400),
		IOSome: f(0.61), IOFull: f(0.25), DiskBusy: f(0.9), DiskRequestMs: f(40),
		DiskTotalBytes: byteCount(2000), DiskFreeBytes: byteCount(600), DiskVolume: "system",
	}, got[0], "the fullest volume, and no pressure the daemon did not send")
	for i, cpu := range []float64{0.2, 0.4, 0.6} {
		svc.recordMachineSample(ctx, conn, beat(cpu, 1), t0.Add(time.Duration(i+1)*15*time.Second))
	}
	require.Len(t, got, 1)
	// The fourth arrives a moment early and still completes the minute.
	fail = errors.New("database away")
	svc.recordMachineSample(ctx, conn, beat(0.8, 1), t0.Add(59*time.Second))
	require.Len(t, got, 2)
	assert.InDelta(t, 0.5, *got[1].CPUBusy, 1e-9, "the mean of the minute's four")

	// A failed write is not retried on the next heartbeat, and a heartbeat
	// that carries nothing still says the machine is there.
	svc.recordMachineSample(ctx, conn, beat(0.8, 1), t0.Add(74*time.Second))
	require.Len(t, got, 2)
	fail = nil
	conn = &daemonConnection{daemonID: "old-daemon", userID: "user-1"}
	svc.recordMachineSample(ctx, conn, &reliantv1.DaemonHeartbeat{}, t0)
	require.Len(t, got, 3)
	assert.Equal(t, core.MachineSample{DaemonID: "old-daemon", UserID: "user-1", SampledAt: t0}, got[2])

	// What no reading can be is left out.
	conn = &daemonConnection{daemonID: "odd", userID: "user-1"}
	svc.recordMachineSample(ctx, conn, beat(math.NaN(), -1), t0)
	assert.Nil(t, got[3].CPUBusy)
	assert.Nil(t, got[3].DiskBusy)
}

// A report comes with every heartbeat of its minute and is stored once; what a
// daemon says of itself is bounded.
func TestRecordMachineSampleWriters(t *testing.T) {
	var got []core.MachineSample
	svc := newTestService(&MockRepository{})
	t.Cleanup(svc.Close)
	svc.deps.Samples = &MockMachineSamples{RecordMachineSampleFunc: func(_ context.Context, m core.MachineSample) error {
		got = append(got, m)
		return nil
	}}
	conn := &daemonConnection{daemonID: "daemon-1", userID: "user-1"}
	t0 := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	beat := func(after time.Duration, to int64, writers ...*reliantv1.DiskWriter) {
		svc.recordMachineSample(context.Background(), conn, &reliantv1.DaemonHeartbeat{DiskWriters: &reliantv1.DiskWriterReport{ToMs: to, Writers: writers}}, t0.Add(after))
	}
	chat := &reliantv1.DiskWriter{Kind: reliantv1.DiskWriterKind_DISK_WRITER_KIND_CHAT, ChatId: "c1", Bytes: 5}
	beat(0, 1, chat)
	beat(15*time.Second, 1, chat)
	beat(30*time.Second, 2, &reliantv1.DiskWriter{Kind: reliantv1.DiskWriterKind_DISK_WRITER_KIND_SERVICE, Name: "a\x00b" + strings.Repeat("x", 300), Bytes: math.MaxUint64},
		&reliantv1.DiskWriter{Kind: 99, Name: "unknown", Bytes: 1}, &reliantv1.DiskWriter{Kind: reliantv1.DiskWriterKind_DISK_WRITER_KIND_RELIANT})
	beat(60*time.Second, 2, chat)
	beat(120*time.Second, 2, chat)

	require.Len(t, got, 3)
	assert.Equal(t, []core.DiskWriter{{Kind: core.DiskWriterChat, ChatID: "c1", Bytes: 5}}, got[0].Writers)
	assert.Equal(t, []core.DiskWriter{{Kind: core.DiskWriterService, Name: "ab" + strings.Repeat("x", 198), Bytes: maxDiskWriterBytes}}, got[1].Writers)
	assert.Empty(t, got[2].Writers)
}
