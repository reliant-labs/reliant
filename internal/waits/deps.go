// forge:deps — consumer-declared interfaces for this package's Deps.

package waits

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Store holds the waits. store.WaitExtStore satisfies it.
type Store interface {
	AdmitWait(ctx context.Context, w *core.Wait, watches []core.WaitWatch, caps core.WaitCaps) (core.WaitAdmission, error)
	GetWaitByToolCall(ctx context.Context, chatID string, toolCallID string) (*core.Wait, error)
	GetWait(ctx context.Context, id string) (*core.Wait, error)
	ListWaits(ctx context.Context, f core.WaitListFilter) ([]*core.Wait, error)
	CancelWait(ctx context.Context, id string, by string, reason string) (*core.Wait, error)
}

// Chats reads the chat a wait is registered in, with no owner check: the
// caller is the chat's own run. store.ChatsWithActivityExtStore satisfies
// it.
type Chats interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// Threads reads the thread that asks to wait. store.ThreadExtStore
// satisfies it.
type Threads interface {
	GetThread(ctx context.Context, id string) (*core.Thread, error)
}
