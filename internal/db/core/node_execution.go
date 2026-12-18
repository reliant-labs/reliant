// Copyright (c) 2025 Reliant Labs
package core

import (
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// NodeExecutionState represents the current execution state of a workflow node
// This is used for streaming node status to the UI
type NodeExecutionState struct {
	NodeID        string                        `json:"node_id"`                  // Step/node identifier from workflow definition
	NodeType      string                        `json:"node_type"`                // "agent", "run", "action", "approval", "loop", "join", "workflow"
	Status        reliantv1.NodeExecutionStatus `json:"status"`                   // Current execution status
	WorkflowID    string                        `json:"workflow_id"`              // Parent workflow UUID
	ChatID        string                        `json:"chat_id"`                  // Associated chat for routing
	ParentNodeID  *string                       `json:"parent_node_id,omitempty"` // Parent node for nested workflows/loops
	ActivityID    *string                       `json:"activity_id,omitempty"`    // Temporal activity ID for correlation
	StartedAt     *time.Time                    `json:"started_at,omitempty"`     // When execution started
	CompletedAt   *time.Time                    `json:"completed_at,omitempty"`   // When execution completed
	DurationMs    *int64                        `json:"duration_ms,omitempty"`    // Execution duration in milliseconds
	ExitCode      *int                          `json:"exit_code,omitempty"`      // Exit code for run steps
	ErrorMessage  *string                       `json:"error_message,omitempty"`  // Error message if failed
	Iteration     *int                          `json:"iteration,omitempty"`      // Current iteration for loop nodes
	MaxIterations *int                          `json:"max_iterations,omitempty"` // Max iterations for loop nodes
	Metadata      map[string]string             `json:"metadata,omitempty"`       // Additional node-specific metadata
}
