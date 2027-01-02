// forge:deps — consumer-declared interfaces for this package's Deps.
// yours: scaffolded once, never touched again — forge will not overwrite this file
// Dependency interfaces; canonical pattern in `forge skill load service-layer`.
package statuswrite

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

// Workflows writes workflow statuses and reads the row a write announces.
// store.WorkflowExtStore satisfies it.
type Workflows interface {
	UpdateWorkflowStatus(ctx context.Context, id string, status core.WorkflowStatus) error
	CompareAndSwapWorkflowStatus(ctx context.Context, id string, newStatus, expected core.WorkflowStatus) (bool, error)
	LoadWorkflow(ctx context.Context, id string) (*core.Workflow, error)
	CascadeTerminalStatusToDescendants(ctx context.Context, parentID string, reason core.WorkflowStopReason) error
	ReapOrphanedWorkflowDescendants(ctx context.Context) ([]core.ReapedWorkflow, error)
	ReviveSubtreeLiveAt(ctx context.Context, rootWorkflowID string, at time.Time) (workflowsRevived int64, threadsRevived int64, err error)
}

// Threads writes thread statuses. store.ThreadExtStore satisfies it.
type Threads interface {
	UpdateThreadStatus(ctx context.Context, threadID string, status core.ThreadStatus, completedAt *time.Time) (*core.Thread, error)
	ReviveThread(ctx context.Context, threadID string) (int64, error)
	CascadeTerminalStatusToThreadSubtree(ctx context.Context, workflowID string, status core.ThreadStatus) error
	ReapOrphanedThreads(ctx context.Context) ([]core.ReapedThread, error)
}

// Questions closes the pending questions of threads that finished.
// store.QuestionExtStore satisfies it.
type Questions interface {
	ClosePendingQuestionsForThreads(ctx context.Context, threadIDs []string, responseData *string) ([]store.ClosedQuestion, error)
	ClosePendingQuestionsInWorkflowSubtree(ctx context.Context, workflowID string, responseData *string) ([]store.ClosedQuestion, error)
}

// Activity announces a chat's activity after what it reads changed
// (chatactivity.Service).
type Activity interface {
	EmitChatActivityIfChanged(ctx context.Context, chatID string) error
}

// Updates tells a chat's open clients that one of its questions changed
// (chatupdates.Service).
type Updates interface {
	EmitQuestionUpdate(ctx context.Context, chatID string, update core.QuestionUpdate) error
}
