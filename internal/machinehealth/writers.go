// Copyright (c) 2026 Reliant Labs
package machinehealth

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

const (
	writersInterval = time.Minute
	// writersPressure is the share of the last minute in which all work waited
	// for the disk ("full") from which the minute's writers are reported. It is
	// under what the overloaded-disk alert opens at (internal/machinemonitor),
	// so that the minutes that led up to it are there; a quiet machine reports
	// none.
	writersPressure = 0.05
	maxWriters      = 10
)

// Command is one command the daemon started: the chat it belongs to and its
// cgroup directory.
type Command struct{ ChatID, Cgroup string }

// WriterSources are what Writers asks of the rest of the daemon.
type WriterSources struct {
	// Commands lists the daemon's running commands.
	Commands func() []Command
	// CommandsCgroup is the directory their cgroups are in, "" for none.
	CommandsCgroup string
	// ContainerNames is the running containers' names by id; nil without
	// docker.
	ContainerNames func(context.Context) (map[string]string, error)
}

// Writers measures once a minute what each service, container and chat wrote
// to the machine's disks, and reports the largest while work waits for them.
//
// A service's or container's figure is its cgroup's (io.stat): what reached
// the disk. The io controller is not enabled for the commands' cgroups, so
// those are read from their processes (/proc/<pid>/io), without the writes
// cancelled because the file was deleted first. A command that starts and ends
// between two readings, and one whose processes cannot be read, stays in the
// daemon's own remainder.
//
// Safe for concurrent use, and nil-safe.
type Writers struct {
	procRoot, sysRoot string
	src               WriterSources
	now               func() time.Time

	// Only Read's caller touches these.
	at       time.Time
	services map[string]map[string]uint64 // cgroup, device: bytes since boot
	commands map[string]int64             // cgroup: net bytes since it started
	names    map[string]string            // container id: name

	mu     sync.Mutex
	report *reliantv1.DiskWriterReport
}

// NewWriters reads under procRoot ("/proc") and sysRoot ("/sys").
func NewWriters(procRoot, sysRoot string, src WriterSources) *Writers {
	return &Writers{procRoot: procRoot, sysRoot: sysRoot, src: src, now: time.Now}
}

// Report is the last minute's writers; nil when work did not wait for the
// disk.
func (w *Writers) Report() *reliantv1.DiskWriterReport {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.report
}

// Run reads once a minute until ctx ends.
func (w *Writers) Run(ctx context.Context) {
	if w == nil {
		return
	}
	t := time.NewTicker(writersInterval)
	defer t.Stop()
	for {
		w.Read(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Read takes one reading. The first only says where the counters stand.
func (w *Writers) Read(ctx context.Context) {
	now := w.now()
	services := w.readServices()
	running := w.src.Commands()
	commands := make(map[string]int64, len(running))
	for _, c := range running {
		if c.Cgroup != "" {
			commands[c.Cgroup] = w.commandBytes(c.Cgroup)
		}
	}
	var report *reliantv1.DiskWriterReport
	if _, full, ok := Pressure(w.procRoot, "io"); ok && full/100 >= writersPressure && !w.at.IsZero() {
		report = &reliantv1.DiskWriterReport{
			FromMs: w.at.UnixMilli(), ToMs: now.UnixMilli(),
			Writers: w.largest(ctx, services, running, commands),
		}
	}
	w.at, w.services, w.commands = now, services, commands
	w.mu.Lock()
	w.report = report
	w.mu.Unlock()
}

// largest is what wrote most since the last reading, the largest first.
func (w *Writers) largest(ctx context.Context, services map[string]map[string]uint64, running []Command, commands map[string]int64) []*reliantv1.DiskWriter {
	var out []*reliantv1.DiskWriter
	add := func(kind reliantv1.DiskWriterKind, name, chatID string, bytes uint64) {
		if bytes > 0 {
			out = append(out, &reliantv1.DiskWriter{Kind: kind, Name: name, ChatId: chatID, Bytes: bytes})
		}
	}
	chats := map[string]uint64{}
	var named uint64
	for _, c := range running {
		// One that was not there at the last reading started since.
		if n := commands[c.Cgroup] - w.commands[c.Cgroup]; n > 0 && c.ChatID != "" && c.Cgroup != "" {
			chats[c.ChatID] += uint64(n)
			named += uint64(n)
		}
	}
	for id, n := range chats {
		add(reliantv1.DiskWriterKind_DISK_WRITER_KIND_CHAT, "", id, n)
	}
	stack := w.readStack()
	for dir, cur := range services {
		// One that was not there at the last reading started since.
		n := stack.written(w.services[dir], cur)
		name := filepath.Base(dir)
		if w.src.CommandsCgroup != "" && strings.HasPrefix(w.src.CommandsCgroup, dir+"/") {
			// The daemon is in it: what no running command accounts for.
			n -= min(n, named)
			if !strings.HasSuffix(name, ".slice") {
				add(reliantv1.DiskWriterKind_DISK_WRITER_KIND_RELIANT, "", "", n)
				continue
			}
		}
		if m := dockerScope.FindStringSubmatch(name); m != nil {
			add(reliantv1.DiskWriterKind_DISK_WRITER_KIND_CONTAINER, m[1], "", n)
			continue
		}
		add(reliantv1.DiskWriterKind_DISK_WRITER_KIND_SERVICE, strings.TrimSuffix(name, ".service"), "", n)
	}
	slices.SortFunc(out, func(a, b *reliantv1.DiskWriter) int {
		return cmp.Or(cmp.Compare(b.Bytes, a.Bytes), cmp.Compare(a.Name+a.ChatId, b.Name+b.ChatId))
	})
	out = out[:min(len(out), maxWriters)]
	w.nameContainers(ctx, out)
	return out
}

// dockerScope is the cgroup of a container under systemd.
var dockerScope = regexp.MustCompile(`^docker-([0-9a-f]{64})\.scope$`)

// nameContainers replaces the ids of the containers listed by their names, or
// by the short id where docker does not say.
func (w *Writers) nameContainers(ctx context.Context, list []*reliantv1.DiskWriter) {
	asked := w.src.ContainerNames == nil
	for _, e := range list {
		if e.Kind != reliantv1.DiskWriterKind_DISK_WRITER_KIND_CONTAINER {
			continue
		}
		if w.names[e.Name] == "" && !asked {
			asked = true
			if names, err := w.src.ContainerNames(ctx); err == nil {
				w.names = names
			}
		}
		e.Name = cmp.Or(w.names[e.Name], e.Name[:12])
	}
}

// readServices is the write counters of every service, container and other
// unit, by cgroup directory. A slice is read through its members, unless they
// have no counters of their own (a login session's).
func (w *Writers) readServices() map[string]map[string]uint64 {
	out := map[string]map[string]uint64{}
	var walk func(dir string) bool
	walk = func(dir string) (found bool) {
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			child := filepath.Join(dir, e.Name())
			if strings.HasSuffix(e.Name(), ".slice") && walk(child) {
				found = true
				continue
			}
			if data, err := os.ReadFile(filepath.Join(child, "io.stat")); err == nil {
				out[child], found = parseIOStat(string(data)), true
			}
		}
		return found
	}
	walk(filepath.Join(w.sysRoot, "fs/cgroup"))
	return out
}

// parseIOStat is the bytes written per device ("259:0") of an io.stat.
func parseIOStat(data string) map[string]uint64 {
	out := map[string]uint64{}
	for line := range strings.Lines(data) {
		f := strings.Fields(line)
		for _, kv := range f[min(1, len(f)):] {
			if v, ok := strings.CutPrefix(kv, "wbytes="); ok {
				if n, err := strconv.ParseUint(v, 10, 64); err == nil {
					out[f[0]] = n
				}
			}
		}
	}
	return out
}

// commandBytes is what the processes in cgroup dir, and in those under it,
// wrote to disk, less what was cancelled before it got there. The kernel adds
// a process's figures to its parent's when the parent waits for it.
func (w *Writers) commandBytes(dir string) (total int64) {
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir // it ended
		}
		if !d.IsDir() {
			return nil
		}
		pids, _ := os.ReadFile(filepath.Join(path, "cgroup.procs"))
		for pid := range strings.FieldsSeq(string(pids)) {
			data, err := os.ReadFile(filepath.Join(w.procRoot, pid, "io"))
			if err != nil {
				continue
			}
			for line := range strings.Lines(string(data)) {
				key, v, _ := strings.Cut(line, ":")
				n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
				switch {
				case err != nil:
				case key == "write_bytes":
					total += n
				case key == "cancelled_write_bytes":
					total -= n
				}
			}
		}
		return nil
	})
	return total
}

// diskStack is how the machine's block devices lie on each other: for each
// device number, the devices on top of the stack it is in; itself when nothing
// is on it. A mirror and each of its drives count the same write.
type diskStack map[string][]string

// readStack reads the stack from sysfs. Loop and memory devices are not in it:
// what goes to a loop device is written again to the file under it.
func (w *Writers) readStack() diskStack {
	root := filepath.Join(w.sysRoot, "block")
	number := func(dir string) string {
		data, _ := os.ReadFile(filepath.Join(dir, "dev"))
		return strings.TrimSpace(string(data))
	}
	var tops func(name string) []string
	tops = func(name string) (out []string) {
		dir := filepath.Join(root, name)
		// What lies on the device or on one of its partitions.
		on, _ := filepath.Glob(filepath.Join(dir, "holders/*"))
		parts, _ := filepath.Glob(filepath.Join(dir, "*/holders/*"))
		for _, h := range append(on, parts...) {
			for _, t := range tops(filepath.Base(h)) {
				if !slices.Contains(out, t) {
					out = append(out, t)
				}
			}
		}
		if out == nil {
			out = []string{number(dir)}
		}
		return out
	}
	stack := diskStack{}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "loop") || strings.HasPrefix(name, "ram") || strings.HasPrefix(name, "zram") {
			continue
		}
		if n := number(filepath.Join(root, name)); n != "" {
			stack[n] = tops(name)
		}
	}
	return stack
}

// written is the bytes written between two readings of one cgroup, each write
// once: what went to the devices on top, and what a device under them wrote
// beyond that, which went to it directly (another partition of the drive).
func (s diskStack) written(prev, cur map[string]uint64) (total uint64) {
	since := func(dev string) uint64 { return cur[dev] - min(cur[dev], prev[dev]) }
	for dev := range cur {
		tops, ok := s[dev]
		if !ok {
			continue
		}
		if len(tops) == 1 && tops[0] == dev {
			total += since(dev)
		}
	}
	// Of the drives of one mirror, the one with the most: each holds the same.
	beyond := map[string]uint64{}
	for dev := range cur {
		tops, ok := s[dev]
		if !ok || slices.Contains(tops, dev) {
			continue
		}
		var above uint64
		for _, t := range tops {
			above += since(t)
		}
		n := since(dev)
		key := strings.Join(tops, ",")
		beyond[key] = max(beyond[key], n-min(n, above))
	}
	for _, n := range beyond {
		total += n
	}
	return total
}
