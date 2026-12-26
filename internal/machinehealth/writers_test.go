// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// writersHost is a fake machine: two mirrored drives (9:3 on 259:0 and 259:1),
// each with a partition outside the mirror.
type writersHost struct {
	t         *testing.T
	proc, sys string
}

func newWritersHost(t *testing.T) *writersHost {
	h := &writersHost{t: t, proc: t.TempDir(), sys: t.TempDir()}
	h.put(h.sys, "block/md3/dev", "9:3\n")
	for i, d := range []string{"nvme1n1", "nvme0n1"} {
		h.put(h.sys, "block/"+d+"/dev", fmt.Sprintf("259:%d\n", i))
		h.put(h.sys, "block/"+d+"/"+d+"p3/holders/md3", "")
		h.put(h.sys, "block/"+d+"/"+d+"p5/dev", "259:9\n")
	}
	h.put(h.sys, "block/loop0/dev", "7:0\n")
	return h
}

func (h *writersHost) put(root, path, content string) {
	h.t.Helper()
	full := filepath.Join(root, path)
	require.NoError(h.t, os.MkdirAll(filepath.Dir(full), 0o755))
	require.NoError(h.t, os.WriteFile(full, []byte(content), 0o600))
}

func (h *writersHost) cgroup(path string) string { return filepath.Join(h.sys, "fs/cgroup", path) }

// wrote sets a cgroup's totals: through the mirror, and straight to a drive.
func (h *writersHost) wrote(cgroup string, mirror, direct int) {
	h.put(h.sys, "fs/cgroup/"+cgroup+"/io.stat", fmt.Sprintf(
		"259:0 rbytes=9 wbytes=%d rios=1\n259:1 rbytes=9 wbytes=%d rios=1\n9:3 rbytes=9 wbytes=%d rios=1\n7:0 rbytes=0 wbytes=777 rios=0\n",
		mirror+direct, mirror, mirror))
}

func (h *writersHost) process(cgroup, pid string, written, cancelled int) {
	h.put(h.sys, "fs/cgroup/"+cgroup+"/cgroup.procs", pid+"\n")
	h.put(h.proc, pid+"/io", fmt.Sprintf("wchar: 5\nwrite_bytes: %d\ncancelled_write_bytes: %d\n", written, cancelled))
}

func (h *writersHost) pressure(full string) {
	h.put(h.proc, "pressure/io", "some avg10=0.00 avg60=60.00 avg300=0.00 total=1\nfull avg10=0.00 avg60="+full+" avg300=0.00 total=1\n")
}

func TestWriters(t *testing.T) {
	t.Parallel()
	h := newWritersHost(t)
	id := strings.Repeat("ab", 32)
	daemon := "system.slice/reliant-daemon.service"
	build, test := daemon+"/commands/cmd-1", daemon+"/commands/cmd-2"
	running := []Command{{ChatID: "chat-a", Cgroup: h.cgroup(build)}}
	asked := 0
	w := NewWriters(h.proc, h.sys, WriterSources{
		Commands: func() []Command { return running }, CommandsCgroup: h.cgroup(daemon + "/commands"),
		ContainerNames: func(context.Context) (map[string]string, error) {
			asked++
			return map[string]string{id: "postgres"}, nil
		},
	})
	now := time.Date(2026, 12, 26, 0, 30, 0, 0, time.UTC)
	w.now = func() time.Time { return now }

	h.wrote(daemon, 1000, 0)
	h.wrote("system.slice/docker-"+id+".scope", 500, 0)
	h.wrote("system.slice/cron.service", 10, 0)
	h.wrote("user.slice", 70, 0)
	require.NoError(t, os.MkdirAll(h.cgroup("user.slice/user-1.slice"), 0o755))
	h.process(build, "11", 400, 0)
	h.pressure("25.00")
	w.Read(t.Context())
	assert.Nil(t, w.Report(), "the first reading has nothing to compare with")

	// A minute later. The second command started since, and most of what it
	// wrote was deleted before it reached the disk.
	now = now.Add(time.Minute)
	running = append(running, Command{ChatID: "chat-b", Cgroup: h.cgroup(test)}, Command{ChatID: "chat-c"})
	h.wrote(daemon, 8900, 0)
	h.wrote("system.slice/docker-"+id+".scope", 3500, 200)
	h.wrote("user.slice", 170, 0)
	h.process(build, "11", 6400, 0)
	h.process(test, "12", 5000, 4000)
	w.Read(t.Context())
	got := w.Report()
	require.NotNil(t, got)
	assert.Equal(t, now.Add(-time.Minute).UnixMilli(), got.FromMs)
	assert.Equal(t, now.UnixMilli(), got.ToMs)
	var lines []string
	for _, e := range got.Writers {
		lines = append(lines, fmt.Sprintf("%s %s%s %d", strings.TrimPrefix(e.Kind.String(), "DISK_WRITER_KIND_"), e.Name, e.ChatId, e.Bytes))
	}
	assert.Equal(t, []string{
		"CHAT chat-a 6000",
		"CONTAINER postgres 3200", // the mirror's write once, and the direct one
		"CHAT chat-b 1000",
		"RELIANT  900", // what its commands do not account for
		"SERVICE user.slice 100",
	}, lines, "the idle service is left out")

	// Work no longer waits: nothing is reported, and docker is not asked again.
	now = now.Add(time.Minute)
	h.pressure("1.00")
	h.wrote("system.slice/cron.service", 99999, 0)
	w.Read(t.Context())
	assert.Nil(t, w.Report())
	assert.Equal(t, 1, asked)
}

func TestWritersKeepsTheLargest(t *testing.T) {
	t.Parallel()
	h := newWritersHost(t)
	h.pressure("25.00")
	w := NewWriters(h.proc, h.sys, WriterSources{Commands: func() []Command { return nil }})
	w.Read(t.Context())
	for i := range 15 {
		h.wrote(fmt.Sprintf("system.slice/s%02d.service", i), 100+i, 0)
	}
	id := strings.Repeat("cd", 32)
	h.wrote("system.slice/docker-"+id+".scope", 1000, 0)
	w.Read(t.Context())
	got := w.Report().GetWriters()
	require.Len(t, got, maxWriters)
	assert.Equal(t, id[:12], got[0].Name, "a container docker does not name")
	assert.Equal(t, "s14", got[1].Name)
}

func TestWritersDirectWritesBelowMirror(t *testing.T) {
	t.Parallel()
	h := newWritersHost(t)
	w := NewWriters(h.proc, h.sys, WriterSources{})
	stack := w.readStack()
	prev := map[string]uint64{"9:3": 10, "259:0": 20, "259:1": 30}
	cur := map[string]uint64{"9:3": 60, "259:0": 170, "259:1": 180}
	assert.Equal(t, uint64(250), stack.written(prev, cur), "50 mirrored bytes plus 100 directly to each drive")

	// Another layer must subtract the mirror's whole traffic, including
	// writes directly to it, not just traffic from the top of the stack.
	h.put(h.sys, "block/dm-0/dev", "253:0\n")
	h.put(h.sys, "block/md3/holders/dm-0", "")
	stack = w.readStack()
	assert.Equal(t, uint64(250), stack.written(nil, map[string]uint64{
		"253:0": 30, "9:3": 50, "259:0": 150, "259:1": 150,
	}))
}

func TestWritersNil(t *testing.T) {
	t.Parallel()
	var w *Writers
	w.Run(t.Context())
	assert.Nil(t, w.Report())
	assert.Nil(t, (*reliantv1.DiskWriterReport)(nil).GetWriters())
}
