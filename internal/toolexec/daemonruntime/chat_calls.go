// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"sort"
	"strings"
	"sync"

	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// chatCalls counts the tool calls running on this daemon per chat, from each
// request's context (chat_id). The owner's restart guard reads it
// (upgrade_owner.go): a restart pauses every chat with a call in flight, so it
// is refused unless the request accepts that. The zero value is ready.
type chatCalls struct {
	mu      sync.Mutex
	running map[string]int
}

// begin records a call for chatID and returns the func that ends it. A call
// with no chat (a worker-side probe) is not counted.
func (c *chatCalls) begin(chatID string) (end func()) {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return func() {}
	}
	c.mu.Lock()
	if c.running == nil {
		c.running = make(map[string]int)
	}
	c.running[chatID]++
	c.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.running[chatID]--; c.running[chatID] <= 0 {
				delete(c.running, chatID)
			}
		})
	}
}

// others is every chat but except with a call running, sorted by chat id.
func (c *chatCalls) others(except string) []daemonstate.ChatCalls {
	except = strings.TrimSpace(except)
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []daemonstate.ChatCalls
	for id, n := range c.running {
		if id != except && n > 0 {
			out = append(out, daemonstate.ChatCalls{ChatID: id, Calls: n})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChatID < out[j].ChatID })
	return out
}
