// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package secret_exec

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// Repository is the slice of rowreads.Repo that raises a card beside its approval
// row: the chat feed update and the chat's unread mark, in one transaction.
type Repository interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error
	UpdateChatUnread(ctx context.Context, chatID string, unread bool, reason string) error
	CreateChatUpdate(ctx context.Context, chatID string, updateType pb.ChatUpdateType, entityID string, data string) error
}

// ApprovalWriter records a card's approval row and announces the chat
// activity it changes. approvalwrite.Service satisfies it.
type ApprovalWriter interface {
	CreateApproval(ctx context.Context, approval *db.Approval) error
}

// Approvals reads a card. store.ApprovalExtStore satisfies it.
type Approvals interface {
	GetApproval(ctx context.Context, id string) (*db.Approval, error)
}

// Chats reads the chat a card is raised in. store.ChatExtStore satisfies it.
type Chats interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
	ChatHasEndUser(ctx context.Context, chatID string) (bool, error)
}

// Threads checks that a thread belongs to a chat. store.ThreadExtStore
// satisfies it.
type Threads interface {
	RequireThreadInChat(ctx context.Context, chatID, threadID string) error
}

// Daemons reads a machine's registration. store.DaemonExtStore satisfies it.
type Daemons interface {
	GetDaemon(ctx context.Context, id string) (*core.Daemon, error)
}

// Closer closes a pending card nobody will act on, and announces it.
// *approvalclose.Closer satisfies it.
type Closer interface {
	ResolvePendingApproval(ctx context.Context, id string, status int32, reason, actionTaken string) (bool, error)
}

// Tickets reports whether an approval's one ticket was minted.
// store.SecretExecTicketExtStore satisfies it.
type Tickets interface {
	SecretExecTicketIssued(ctx context.Context, approvalID string) (bool, error)
}

// Catalogs finds the secrets the caller may use, asking the control plane
// with the caller's own bearer, so it authorizes exactly what the caller may
// list (internal/app builds it over secretlisting).
type Catalogs interface {
	ForBearer(bearer string) tools.SecretUseCatalog
}
