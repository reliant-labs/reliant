// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package wait

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Waits reads and cancels stored waits, with no access check of its own:
// every rpc decides the caller's access to the wait's chat first.
// store.WaitExtStore satisfies it.
//
// The store, not waits.Service: reading and cancelling a wait evaluates no
// condition, and waits.Service is built with the GitHub reader its Create
// needs, which the API process has no use for. The cancel is the same
// compare-and-set either way (store.CancelWait).
type Waits interface {
	GetWait(ctx context.Context, id string) (*core.Wait, error)
	ListWaits(ctx context.Context, f core.WaitListFilter) ([]*core.Wait, error)
	CancelWait(ctx context.Context, id, by, reason string) (*core.Wait, error)
}

// ChatRows reads a chat's own row, for the access check.
// store.ChatExtStore satisfies it.
type ChatRows interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}

// ChatRefetch tells a chat's open clients to re-read data of a given type
// (a chat_updates refetch). chatupdates.Service satisfies it.
type ChatRefetch interface {
	EmitChatRefetch(ctx context.Context, chatID string, refetchType core.RefetchType) error
}
