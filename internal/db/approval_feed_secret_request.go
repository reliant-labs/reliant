// Copyright (c) 2025 Reliant Labs

package db

import (
	"encoding/json"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// SecretRequestCardProto is the credential request an approval carries, as
// Approval.secret_request reports it, or nil. The status is control-plane's,
// as the card last recorded it: pending until a person decided it there and
// the card was closed with the outcome.
func SecretRequestCardProto(a *core.Approval) *reliantv1.SecretRequestCard {
	c := a.SecretRequestCard()
	if c == nil {
		return nil
	}
	return SecretRequestCardMessage(c, a.Status)
}

// SecretRequestCardMessage is c as the wire's SecretRequestCard, with the
// status an approval in status (an ApprovalStatus) and c's outcome mean.
func SecretRequestCardMessage(c *core.SecretRequestCard, status int32) *reliantv1.SecretRequestCard {
	out := &reliantv1.SecretRequestCard{
		RequestId: c.RequestID, OrgId: c.OrgID, EnvironmentId: c.EnvironmentID, Environment: c.Environment,
		SecretName: c.SecretName, Kind: c.RequestKind, Scopes: c.Scopes, Ttl: c.TTL, Hosts: c.Hosts,
		Reason: c.Reason, RequestedBy: c.RequestedBy, RunId: c.RunID, DecidedBy: c.DecidedBy, ToolCallId: c.ToolCallID,
		RequestedAt: c.RequestedAt.UTC().Format(time.RFC3339),
		Status:      secretRequestCardStatus(c, status),
		Workflow: &reliantv1.ConnectionGrantWorkflow{
			Source: c.Workflow.Source, WorkflowId: c.Workflow.WorkflowID, ProjectId: c.Workflow.ProjectID, Path: c.Workflow.Path,
			DefinitionDigest: c.Workflow.Digest, DisplayName: c.WorkflowName,
		},
	}
	if !c.ExpiresAt.IsZero() {
		out.ExpiresAt = c.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

// SecretRequestCardFeed is SecretRequestCardProto as a chat feed update
// carries it under "secret_request", in the proto field names the rest of the
// feed uses. nil when a is not such a card.
func SecretRequestCardFeed(a *core.Approval) map[string]any {
	card := SecretRequestCardProto(a)
	if card == nil {
		return nil
	}
	raw, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(card)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil {
		return nil
	}
	return out
}

func secretRequestCardStatus(c *core.SecretRequestCard, status int32) reliantv1.SecretRequestCardStatus {
	if reliantv1.ApprovalStatus(status) == reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING {
		return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_PENDING
	}
	switch c.Outcome {
	case core.SecretRequestApproved:
		return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_APPROVED
	case core.SecretRequestExpired:
		return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_EXPIRED
	case core.SecretRequestCancelled:
		return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_CANCELLED
	case core.SecretRequestDenied:
		return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_DENIED
	}
	if reliantv1.ApprovalStatus(status) == reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED {
		return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_APPROVED
	}
	return reliantv1.SecretRequestCardStatus_SECRET_REQUEST_CARD_STATUS_DENIED
}
