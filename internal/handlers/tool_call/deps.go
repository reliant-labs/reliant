// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them. rowreads.Repo satisfies Repository.
package tool_call

import (
	"context"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Repository is the slice of rowreads.Repo the tool_call handlers use. It
// includes db.ToolCallStatusStore (the durable status write) and
// temporal.SpawnWorkflowReconciler (the spawn stopper's reconcile).
type Repository interface {
	GetMessage(ctx context.Context, id string) (*db.Message, error)
	GetContentBlockByToolCallID(ctx context.Context, toolCallID string) (*db.MessageContentBlock, error)
	CancelStoppedSpawn(ctx context.Context, workflowID string) (bool, error)
	GetToolCall(ctx context.Context, id string) (*db.ToolCall, error)
	ListToolCallsByIDs(ctx context.Context, toolCallIDs []string) ([]*db.ToolCall, error)
	CreateToolCallStatus(ctx context.Context, call *db.ToolCall) error
	UpdateToolCallStatus(ctx context.Context, call *db.ToolCall) error
	// CreateChatUpdate is where the cancelled and backgrounded status
	// updates go (db.EmitToolCallCancelledUpdate,
	// db.EmitToolCallBackgroundedUpdate).
	CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error
}

// WorkflowLoader reads one workflow row by id. store.WorkflowExtStore
// satisfies it.
type WorkflowLoader interface {
	LoadWorkflow(ctx context.Context, id string) (*db.Workflow, error)
}

// Chats reads the chat a tool call belongs to: its owner for the access check,
// its workflow id for a spawn's stop. store.ChatExtStore satisfies it.
type Chats interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}

// ExecutionSignaler reaches the daemon running one tool execution, addressed
// by tool call id. toolexec.DaemonRouter implements it.
type ExecutionSignaler interface {
	SendToolExecutionCancel(ctx context.Context, userID, requestID, reason string) error
	SendToolExecutionBackground(ctx context.Context, userID, requestID, toolCallID string) error
}
