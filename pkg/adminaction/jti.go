package adminaction

import (
	"container/heap"
	"context"
	"errors"
	"sync"
	"time"
)

// JTIStore records spent operator-token ids, making every token single use.
//
// A token pinned to one pod (the inst claim) needs only the in-process
// [MemoryJTIStore]. A runtime whose tokens carry no inst and whose app runs
// several processes (compose, a host) must explicitly configure a shared
// store, such as a table with a unique key on jti. A single-process runtime
// can explicitly configure MemoryJTIStore to accept tokens without inst.
type JTIStore interface {
	// Use spends jti until the given time, after which the token is expired
	// anyway and the record may be dropped. It returns false when jti was
	// already spent. An error refuses the call (fail closed).
	Use(ctx context.Context, jti string, until time.Time) (fresh bool, err error)
}

// DefaultJTICapacity is the number of live ids a [MemoryJTIStore] holds when
// constructed with capacity 0. Tokens live at most MaxTTL plus the leeway, so
// it admits a sustained ~1,000 admin calls a second per process.
const DefaultJTICapacity = 100_000

// ErrJTIStoreFull is returned by [MemoryJTIStore.Use] when every slot holds
// an id that has not expired yet. The store refuses the new token rather
// than forget a live one, which would let that one be replayed.
var ErrJTIStoreFull = errors.New("adminaction: the single-use token cache is full")

// MemoryJTIStore is a bounded in-process [JTIStore]: each id is kept until
// its token expires, then dropped.
type MemoryJTIStore struct {
	capacity int
	now      func() time.Time

	mu    sync.Mutex
	until map[string]time.Time
	order expiryHeap
}

// NewMemoryJTIStore returns a store holding at most capacity live ids
// (DefaultJTICapacity when capacity ≤ 0).
func NewMemoryJTIStore(capacity int) *MemoryJTIStore {
	if capacity <= 0 {
		capacity = DefaultJTICapacity
	}
	return &MemoryJTIStore{capacity: capacity, now: time.Now, until: map[string]time.Time{}}
}

// Use implements [JTIStore].
func (s *MemoryJTIStore) Use(_ context.Context, jti string, until time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for len(s.order) > 0 && !s.order[0].until.After(now) {
		e := heap.Pop(&s.order).(expiry)
		if t, ok := s.until[e.jti]; ok && t.Equal(e.until) {
			delete(s.until, e.jti)
		}
	}
	if _, spent := s.until[jti]; spent {
		return false, nil
	}
	if len(s.until) >= s.capacity {
		return false, ErrJTIStoreFull
	}
	s.until[jti] = until
	heap.Push(&s.order, expiry{jti: jti, until: until})
	return true, nil
}

// Len reports how many ids the store holds (expired ones included until
// the next Use drops them).
func (s *MemoryJTIStore) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.until)
}

type expiry struct {
	jti   string
	until time.Time
}

// expiryHeap is a min-heap on until.
type expiryHeap []expiry

func (h expiryHeap) Len() int           { return len(h) }
func (h expiryHeap) Less(i, j int) bool { return h[i].until.Before(h[j].until) }
func (h expiryHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *expiryHeap) Push(x any)        { *h = append(*h, x.(expiry)) }
func (h *expiryHeap) Pop() any {
	old := *h
	e := old[len(old)-1]
	*h = old[:len(old)-1]
	return e
}
