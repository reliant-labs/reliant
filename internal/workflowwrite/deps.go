// forge:deps — consumer-declared interfaces for this package's Deps.
// yours: scaffolded once, never touched again — forge will not overwrite this file
// Dependency interfaces; canonical pattern in `forge skill load service-layer`.
package workflowwrite

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Tx opens the transaction a write runs in, joining one already on ctx.
// *db.Repo satisfies it: its RunTx is the retry ladder.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Workflows writes and reads workflow rows. store.WorkflowExtStore satisfies
// it.
type Workflows interface {
	InsertWorkflowIfAbsent(ctx context.Context, w *core.Workflow) error
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
	AbandonFailedWorkflowStart(ctx context.Context, id string) (bool, error)
	PauseRunningWorkflowsByChat(ctx context.Context, chatID string) error
	ResumeWorkflowsByChat(ctx context.Context, chatID string) error
}

// Activity announces a chat's activity after what it reads changed
// (chatactivity.Service).
type Activity interface {
	EmitChatActivityIfChanged(ctx context.Context, chatID string) error
}

// Statuses moves a workflow and ends its subtree: the status CAS and the two
// terminal cascades. The repository's CAS beside statuswrite.Service
// satisfies it (rowreads.WorkflowsOf); the thread cascade closes the
// subtree's questions in the same transaction.
type Statuses interface {
	CompareAndSwapWorkflowStatus(ctx context.Context, id string, newStatus, expectedStatus core.WorkflowStatus) (bool, error)
	CascadeTerminalStatusToDescendants(ctx context.Context, parentWorkflowID string, reason core.WorkflowStopReason) error
	CascadeTerminalStatusToThreadSubtree(ctx context.Context, workflowID string, reason core.WorkflowStopReason) error
}

// Mailboxes resolves a stopped subtree's still-queued mail.
// store.AgentMessageExtStore satisfies it.
type Mailboxes interface {
	MarkQueuedAgentMessagesUndeliveredForWorkflowSubtree(ctx context.Context, workflowID string) (int64, error)
}

// Refetch tells a chat's open clients to re-read one kind of data
// (chatupdates.Service).
type Refetch interface {
	EmitChatRefetch(ctx context.Context, chatID string, refetchType core.RefetchType) error
}
