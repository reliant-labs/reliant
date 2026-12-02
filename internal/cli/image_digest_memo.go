package cli

import (
	"context"
	"sync"
)

// imageDigestMemo answers each distinct image reference's registry read once,
// for one pass that binds many slots naming the same few images (an evidence
// seal). A read's answer is its error too: a reference that failed once fails
// every slot that names it, exactly as reading it again in the same pass
// would.
//
// It lives for one pass and no longer. A registry descriptor is immutable
// for a digest-pinned reference, which is what every slot here names, but a
// memo that outlived its pass would also be the one place a tag read could go
// stale.
type imageDigestMemo struct {
	read    imageDigestResolver
	mu      sync.Mutex
	entries map[string]*imageDigestEntry
}

type imageDigestEntry struct {
	once      sync.Once
	digest    string
	platforms []string
	err       error
}

// newImageDigestMemo returns a memo over read. read is captured here, so a
// test that swaps externalImageDigestResolver after the memo exists is not
// raced by a read still in flight.
func newImageDigestMemo(read imageDigestResolver) *imageDigestMemo {
	return &imageDigestMemo{read: read, entries: map[string]*imageDigestEntry{}}
}

// resolve is an imageDigestResolver. Concurrent callers for one reference
// share one read.
func (m *imageDigestMemo) resolve(ctx context.Context, ref string) (string, []string, error) {
	m.mu.Lock()
	e, ok := m.entries[ref]
	if !ok {
		e = &imageDigestEntry{}
		m.entries[ref] = e
	}
	m.mu.Unlock()
	e.once.Do(func() { e.digest, e.platforms, e.err = m.read(ctx, ref) })
	// Each caller gets its own platforms slice: the artifacts built from
	// one answer must not share a backing array.
	return e.digest, append([]string(nil), e.platforms...), e.err
}

// prefetch reads every distinct reference in refs, at most parallelism at a
// time, and returns when all have answered. Errors are kept for resolve to
// return; prefetch itself never fails.
func (m *imageDigestMemo) prefetch(ctx context.Context, refs []string, parallelism int) {
	if parallelism < 1 {
		parallelism = 1
	}
	seen := map[string]bool{}
	sem := make(chan struct{}, parallelism)
	var wg sync.WaitGroup
	for _, ref := range refs {
		if seen[ref] {
			continue
		}
		seen[ref] = true
		wg.Add(1)
		go func(ref string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			_, _, _ = m.resolve(ctx, ref)
		}(ref)
	}
	wg.Wait()
}
