// Copyright (c) 2025 Reliant Labs
package chatupdates

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

func (s *service) CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error {
	return s.appendChat(ctx, chatID, updateType, entityID, data)
}

func (s *service) CreateUserUpdate(ctx context.Context, update *core.UserUpdate) error {
	// The ID is derived again on every attempt unless the caller chose one: the
	// scoped allocation of a failed attempt rolls back, so the retry takes the
	// then-current next value.
	callerChoseID := update.ID != ""
	return s.tx.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		if err := s.store.AppendUserUpdate(ctx, update, callerChoseID); err != nil {
			if chatDeletedUnder(err) {
				return chatGoneError{err}
			}
			return err
		}
		if s.publisher == nil {
			return nil
		}
		committed := *update
		return afterCommit(ctx, func() { s.publisher.PublishUser(&committed) })
	})
}

func (s *service) EmitNodeExecutionEvent(ctx context.Context, eventType string, state *core.NodeExecutionState) error {
	if state == nil {
		return fmt.Errorf("node execution state is nil")
	}
	eventData := map[string]interface{}{
		"update_type": "node_execution",
		"event_type":  eventType,
		"node_id":     state.NodeID,
		"node_type":   state.NodeType,
		"status":      state.Status,
		"workflow_id": state.WorkflowID,
		"chat_id":     state.ChatID,
	}
	if state.ParentNodeID != nil {
		eventData["parent_node_id"] = *state.ParentNodeID
	}
	if state.ActivityID != nil {
		eventData["activity_id"] = *state.ActivityID
	}
	if state.StartedAt != nil {
		eventData["started_at"] = state.StartedAt.UnixMilli()
	}
	if state.CompletedAt != nil {
		eventData["completed_at"] = state.CompletedAt.UnixMilli()
	}
	if state.DurationMs != nil {
		eventData["duration_ms"] = *state.DurationMs
	}
	if state.ExitCode != nil {
		eventData["exit_code"] = *state.ExitCode
	}
	if state.ErrorMessage != nil {
		eventData["error_message"] = *state.ErrorMessage
	}
	if state.Iteration != nil {
		eventData["iteration"] = *state.Iteration
	}
	if state.MaxIterations != nil {
		eventData["max_iterations"] = *state.MaxIterations
	}
	if len(state.Metadata) > 0 {
		eventData["metadata"] = state.Metadata
	}
	eventJSON, err := json.Marshal(eventData)
	if err != nil {
		return fmt.Errorf("failed to marshal node execution event: %w", err)
	}
	// One entity per node of one run, so the run's view reads each node's
	// newest state (GetLatestWorkflowNodeUpdates).
	entityID := fmt.Sprintf("%s:%s", state.WorkflowID, state.NodeID)
	return s.appendChat(ctx, state.ChatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION, entityID, string(eventJSON))
}

// chatDeletedUnder reports whether err is a user update refused because its
// chat row is gone: the chat was deleted after it was read (a delete racing a
// state change). That is the same "nothing left to announce" as a chat that
// was already gone when read, not a failure — it was an ERROR issue per race
// (prod 6faa21ee, 4e294eda).
func chatDeletedUnder(err error) bool {
	return err != nil && orm.ConstraintName(err) == store.UserUpdateConstraintChatIDFkey
}

// chatGoneError carries a chatDeletedUnder failure out of a transaction as a
// TxOutcome, so RunTx does not log it as "Transaction failed"; errors.As and
// orm.ConstraintName still see the driver error.
type chatGoneError struct{ err error }

func (e chatGoneError) Error() string { return e.err.Error() }
func (e chatGoneError) Unwrap() error { return e.err }
func (chatGoneError) TxOutcome()      {}
