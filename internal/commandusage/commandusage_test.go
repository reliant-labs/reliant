// Copyright (c) 2026 Reliant Labs
package commandusage

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
)

func n(v int64) *int64 { return &v }

func TestAddSumsAndKeepsTheLargestPeak(t *testing.T) {
	var u Usage
	assert.False(t, u.Known())
	u.Add(Usage{CPUMs: n(10), PeakMemoryBytes: n(500)})
	u.Add(Usage{CPUMs: n(5), PeakMemoryBytes: n(300), WrittenBytes: n(7)})
	u.Add(Usage{CPUMs: n(-1), PeakMemoryBytes: n(-1), WrittenBytes: n(-1)})
	assert.Equal(t, Usage{CPUMs: n(15), PeakMemoryBytes: n(500), WrittenBytes: n(7)}, u)
	assert.True(t, u.Known())
}

func TestFromMetadata(t *testing.T) {
	assert.Equal(t, Usage{CPUMs: n(0), WrittenBytes: n(4096)}, FromMetadata(`{"start_time":1,"usage":{"cpu_ms":0,"written_bytes":4096}}`))
	for _, metadata := range []string{"", "not json", `{"start_time":1}`, `{"usage":"text"}`} {
		assert.False(t, FromMetadata(metadata).Known(), metadata)
	}
}

func TestCollectorAddsUpParallelCalls(t *testing.T) {
	ctx, c := Collect(context.Background())
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { Note(ctx, Usage{CPUMs: n(3)}) })
	}
	wg.Wait()
	assert.Equal(t, Usage{CPUMs: n(30)}, c.Total())
	Note(context.Background(), Usage{CPUMs: n(1)}) // no collector: ignored
}
