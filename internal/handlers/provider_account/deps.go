// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package provider_account

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Chats is the part of chataccess.Service that this package uses through Deps.Chats:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Chats interface {
	GetChatRowWithUserCheck(ctx context.Context, id string, userID string) (*core.ChatRow, error)
}
