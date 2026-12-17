// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package memories

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ChatRows reads a chat's own row, for the check that the caller may act in
// the chat a write names. store.ChatExtStore satisfies it.
type ChatRows interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}
