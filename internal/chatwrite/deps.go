// forge:deps — consumer-declared interfaces for this package's Deps.
// yours: scaffolded once, never touched again — forge will not overwrite this file
// Dependency interfaces; canonical pattern in `forge skill load service-layer`.
package chatwrite

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Tx opens the transaction a write runs in, joining one already on ctx.
// orm.Context satisfies it: its RunTx is forge's orm.Client.RunTx.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Chats writes the chat row's state, binding and flags.
// store.ChatExtStore satisfies it.
type Chats interface {
	UpdateChatState(ctx context.Context, chatID string, state core.ChatState, archivedWorktreeName *string, now time.Time) error
	GetLiveChatIDForWorktree(ctx context.Context, worktreeID string) (string, error)
	MoveChatToProject(ctx context.Context, m store.ChatMove) (bool, error)
	PinChatDaemonIfUnset(ctx context.Context, chatID, daemonID string) (string, *store.PinnedChat, error)
	SetChatAdopted(ctx context.Context, chatID, userID string, adopted bool) (bool, error)
	SetChatDaemonBlocked(ctx context.Context, chatID string, blocked bool) (bool, error)
	SetChatQueuedForMachine(ctx context.Context, chatID string, queued bool) (bool, error)
	QueueChatForMachine(ctx context.Context, chatID string, machine *core.QueuedMachine) (bool, error)
	UpdateChatUnread(ctx context.Context, chatID string, unread bool) error
}

// Views reads a chat with its computed state.
// store.ChatsWithActivityExtStore satisfies it.
type Views interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// Worktrees reads and archives the worktree a chat is bound to.
// store.WorktreeExtStore satisfies it.
type Worktrees interface {
	GetWorktree(ctx context.Context, id string) (*core.Worktree, error)
	ArchiveWorktree(ctx context.Context, id string) error
	UnarchiveWorktree(ctx context.Context, id string) error
}

// Orgs takes the owner's org lock a chat's move to another project holds.
// locks.Service satisfies it.
type Orgs interface {
	LockUserOrgs(ctx context.Context, userID string, reads ...store.OrgRead) error
}

// Activity announces a chat's activity after what it reads changed
// (chatactivity.Service).
type Activity interface {
	EmitChatActivityIfChanged(ctx context.Context, chatID string) error
}

// UserUpdates appends a typed update to the user's stream, published after
// it commits. chatupdates.Service satisfies it.
type UserUpdates interface {
	CreateUserUpdate(ctx context.Context, update *core.UserUpdate) error
}

// Refetch tells a user's open clients, or those watching one chat, to
// re-read one kind of data (chatupdates.Service).
type Refetch interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
	EmitChatRefetch(ctx context.Context, chatID string, refetchType core.RefetchType) error
}

// Waits cancels the waits of a chat being archived.
// store.WaitExtStore satisfies it.
type Waits interface {
	CancelChatWaits(ctx context.Context, chatID, by, reason string) (int64, error)
}
