// Copyright (c) 2025 Reliant Labs
package db

import (
	"encoding/json"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ApprovalFeedStatus is the status string a chat feed approval update carries
// for status. Clients map it back; an unknown one must never read as pending.
func ApprovalFeedStatus(status int32) string {
	switch reliantv1.ApprovalStatus(status) {
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING:
		return "pending"
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED:
		return "approved"
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED:
		return "denied"
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED:
		return "expired"
	default:
		return "cancelled"
	}
}

// AttributeApprovalUpdate adds to an approval's chat feed update the workflow
// that raised it (the workflow_id Approval.workflow_id reports) and its thread,
// when known. Every approval update carries them, its resolution included, so
// a client replaying the feed attributes an approval to its run on its own:
// once resolved it is gone from the pending-only ListApprovalsByChat.
func AttributeApprovalUpdate(update map[string]any, a *core.Approval) {
	if a.Metadata != nil {
		var metadata struct {
			WorkflowID string `json:"workflow_id"`
		}
		if err := json.Unmarshal([]byte(*a.Metadata), &metadata); err == nil && metadata.WorkflowID != "" {
			update["workflow_id"] = metadata.WorkflowID
		}
	}
	if a.ThreadID != nil && *a.ThreadID != "" {
		update["thread_id"] = *a.ThreadID
	}
}

// ConnectionGrantCardProto is the access request card an approval carries, as
// Approval.connection_grant reports it, or nil. The status is the request's as
// the card last said it: pending until it is decided, then what decided it.
func ConnectionGrantCardProto(a *core.Approval) *reliantv1.ConnectionGrantCard {
	c := a.ConnectionGrantCard()
	if c == nil {
		return nil
	}
	return &reliantv1.ConnectionGrantCard{
		RequestId: c.RequestID, ConnectionId: c.ConnectionID, ConnectionName: c.ConnectionName, OrgId: c.OrgID,
		OwnerUserId: c.OwnerUserID, RequestedBy: c.RequestedBy, RunId: c.RunID,
		RequestedAt: c.RequestedAt.UTC().Format(time.RFC3339), Status: connectionGrantCardStatus(a),
		Workflow: &reliantv1.ConnectionGrantWorkflow{
			Source: c.Workflow.Source, WorkflowId: c.Workflow.WorkflowID, ProjectId: c.Workflow.ProjectID, Path: c.Workflow.Path,
			DefinitionDigest: c.Workflow.Digest, DisplayName: c.WorkflowName,
		},
	}
}

// ConnectionGrantCardFeed is ConnectionGrantCardProto as a chat feed update
// carries it under "connection_grant": the same message, as proto JSON with
// the proto field names the rest of the feed uses (request_id, connection_name,
// ...), so a client reads it as it reads the listed card. nil when a is not
// such a card.
func ConnectionGrantCardFeed(a *core.Approval) map[string]any {
	card := ConnectionGrantCardProto(a)
	if card == nil {
		return nil
	}
	raw, err := protojson.MarshalOptions{UseProtoNames: true, UseEnumNumbers: false}.Marshal(card)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

// connectionGrantCardStatus is the request's state a card shows, from the
// approval row and the outcome the card was closed with.
func connectionGrantCardStatus(a *core.Approval) reliantv1.ConnectionGrantCardStatus {
	switch reliantv1.ApprovalStatus(a.Status) {
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING:
		return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_PENDING
	case reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED:
		return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_APPROVED
	}
	if a.Metadata != nil {
		var m struct {
			Outcome string `json:"outcome"`
		}
		if json.Unmarshal([]byte(*a.Metadata), &m) == nil && m.Outcome == core.GrantRequestStale {
			return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_STALE
		}
	}
	return reliantv1.ConnectionGrantCardStatus_CONNECTION_GRANT_CARD_STATUS_DENIED
}
