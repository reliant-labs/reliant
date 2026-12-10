// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// GrantRequestStore files access requests. store.ConnectionGrantRequestExtStore
// satisfies it: filing is idempotent for one pending (connection, workflow,
// digest) and writes the connection's grant_requested event in the same
// transaction.
type GrantRequestStore interface {
	UpsertGrantRequest(ctx context.Context, r *core.ConnectionGrantRequest) (out *core.ConnectionGrantRequest, created bool, err error)
}

// ChatReader reads a chat's owner.
type ChatReader interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

type requestFiler struct {
	chats    ChatReader
	requests GrantRequestStore
}

// NewGrantRequestFiler is the GrantRequestFiler over the access request table:
// the request is made on behalf of the person whose chat the refused run is
// in. It raises no card; a richer filer replaces it where there is one.
func NewGrantRequestFiler(chats ChatReader, requests GrantRequestStore) GrantRequestFiler {
	return requestFiler{chats: chats, requests: requests}
}

func (f requestFiler) File(ctx context.Context, connectionID string, principal core.GrantPrincipal, runID, chatID string) error {
	principal.Kind = core.GrantPrincipalWorkflow
	if err := principal.Validate(); err != nil {
		return err
	}
	if chatID == "" {
		return errors.New("an access request needs the run's chat to name who asked")
	}
	chat, err := f.chats.GetChat(ctx, chatID)
	if err != nil {
		return err
	}
	if chat == nil || chat.UserID == "" {
		return errors.New("an access request needs the run's chat to name who asked")
	}
	_, _, err = f.requests.UpsertGrantRequest(ctx, &core.ConnectionGrantRequest{
		ConnectionID: connectionID, Workflow: principal, RequestedBy: chat.UserID, RunID: runID,
	})
	return err
}
