// Copyright (c) 2025 Reliant Labs

package toolexec

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/nomachine"
)

// EndUserChats answers whether a chat has an Engine end user behind it, started
// for one or from one's run: such a chat has no machine. A router's records implement it (rowreads.Reads,
// WithDatabase). A router whose records do not can't tell, so it refuses every
// machine call that names a chat.
type EndUserChats interface {
	// ChatHasEndUser reports it for one chat, and fails for a chat it
	// cannot read, one that does not exist included.
	ChatHasEndUser(ctx context.Context, chatID string) (bool, error)
}

// ErrMachineCheckFailed refuses one call that wanted a machine because whether
// its chat may use one could not be read. It is retryable. Like ErrNoMachine
// its text does not contain daemonoffline.ErrorSubstring.
var ErrMachineCheckFailed = svcerr.Unavailable("could not check whether this chat may use a machine; try again")

// endUserChatCacheMax bounds the cache; it starts over when full.
const endUserChatCacheMax = 10000

var errNoEndUserChats = errors.New("the daemon records cannot say which chats have an end user")

// endUserChatCache remembers ChatHasEndUser's answers. A chat's end user
// and its launch are written when it is created and never change, so an answer
// does not expire. A failed read is not remembered.
type endUserChatCache struct {
	source EndUserChats

	mu    sync.Mutex
	known map[string]bool
}

func (c *endUserChatCache) has(ctx context.Context, chatID string) (bool, error) {
	c.mu.Lock()
	has, ok := c.known[chatID]
	c.mu.Unlock()
	if ok {
		return has, nil
	}
	if c.source == nil {
		return false, errNoEndUserChats
	}
	has, err := c.source.ChatHasEndUser(ctx, chatID)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known == nil || len(c.known) >= endUserChatCacheMax {
		c.known = map[string]bool{}
	}
	c.known[chatID] = has
	return has, nil
}

// refuseNoMachine is asked by every call that wants to run something on a
// machine. It refuses a context marked nomachine.With, and work for a chat with
// an end user (nomachine.ChatID), whatever named the machine. Work for no chat
// is not judged here. A chat that cannot be read refuses this call: it is never
// taken to have no end user. A cancel and a move to the background run nothing
// and do not ask (resolveSignalDaemonID).
func (r *NATSDaemonRouter) refuseNoMachine(ctx context.Context) error {
	if nomachine.Is(ctx) {
		return nomachine.ErrNoMachine
	}
	chatID := nomachine.ChatID(ctx)
	if chatID == "" {
		return nil
	}
	has, err := r.endUserChats.has(ctx, chatID)
	if err != nil {
		logging.WarnContext(ctx, "[DaemonRouter] could not check whether this chat may use a machine; refusing the call",
			"chatID", chatID, "error", err)
		return fmt.Errorf("%w: %w", ErrMachineCheckFailed, err)
	}
	if has {
		return nomachine.ErrNoMachine
	}
	return nil
}
