// Copyright (c) 2026 Reliant Labs

// Package commandusage is what the commands of a workflow step used of the
// machine they ran on: CPU time, memory and disk writes.
//
// The daemon measures a command as it ends (proctree.Tree.Usage) and sends the
// figures with the command's result. The worker adds up those of one activity
// (Collector) and stores them on the step's own row, which is written anyway.
//
//forge:exclude-contract: a value type and its sum; there is no second implementation and nothing to fake
package commandusage

import (
	"context"
	"encoding/json"
	"sync"
)

// Usage is what a finished command, or several, used of its machine. A figure
// that is not known is nil, never 0.
type Usage struct {
	// CPUMs is CPU time, in the command's own code and in the kernel.
	CPUMs *int64 `json:"cpu_ms,omitempty"`
	// PeakMemoryBytes is the most memory one command held at once, the files
	// it had cached included.
	PeakMemoryBytes *int64 `json:"peak_memory_bytes,omitempty"`
	// WrittenBytes is what was written to files on disk, counted once however
	// many drives mirror them. A file deleted before the kernel wrote it back
	// counts too: the exit accounting does not say what was cancelled, and on
	// a build machine that made it 2 to 5 times what the disk wrote
	// (2026-12-26). A process that outlived its command, or that
	// nothing waited for, is not in it, and nor is work handed to another
	// service (docker).
	WrittenBytes *int64 `json:"written_bytes,omitempty"`
}

// Known reports whether u has any figure.
func (u Usage) Known() bool {
	return u.CPUMs != nil || u.PeakMemoryBytes != nil || u.WrittenBytes != nil
}

// Add adds what another command used: CPU time and writes are summed, the peak
// is the larger one, since the two need not have run at the same time. A
// negative figure, which no reading can be, is left out.
func (u *Usage) Add(o Usage) {
	u.CPUMs = sum(u.CPUMs, o.CPUMs)
	u.WrittenBytes = sum(u.WrittenBytes, o.WrittenBytes)
	if o.PeakMemoryBytes != nil && *o.PeakMemoryBytes >= 0 && (u.PeakMemoryBytes == nil || *o.PeakMemoryBytes > *u.PeakMemoryBytes) {
		peak := *o.PeakMemoryBytes
		u.PeakMemoryBytes = &peak
	}
}

func sum(a, b *int64) *int64 {
	if b == nil || *b < 0 {
		return a
	}
	total := *b
	if a != nil {
		total += *a
	}
	return &total
}

// FromMetadata is the usage in the shell tool's result metadata
// (tools.ShellResponseMetadata.Usage); empty when it has none, as from an
// older daemon.
func FromMetadata(metadata string) Usage {
	var m struct {
		Usage Usage `json:"usage"`
	}
	if metadata == "" || json.Unmarshal([]byte(metadata), &m) != nil {
		return Usage{}
	}
	return m.Usage
}

// Collector adds up what the commands of one activity used. Safe for
// concurrent use: the tool calls of a turn run in parallel.
type Collector struct {
	mu    sync.Mutex
	total Usage
}

type collectorKey struct{}

// Collect returns ctx carrying a new Collector.
func Collect(ctx context.Context) (context.Context, *Collector) {
	c := &Collector{}
	return context.WithValue(ctx, collectorKey{}, c), c
}

// Note adds u to ctx's Collector, if it carries one.
func Note(ctx context.Context, u Usage) {
	if c, _ := ctx.Value(collectorKey{}).(*Collector); c != nil {
		c.mu.Lock()
		c.total.Add(u)
		c.mu.Unlock()
	}
}

// Total is what was noted so far.
func (c *Collector) Total() Usage {
	if c == nil {
		return Usage{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.total
}
