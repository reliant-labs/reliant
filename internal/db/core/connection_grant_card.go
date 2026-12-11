// Copyright (c) 2025 Reliant Labs

package core

import (
	"encoding/json"
	"strings"
	"time"
)

// The approval card an access request raises in the chat of the run that was
// refused: an APPROVAL_TYPE_TOOL_CALL approval whose metadata names this kind.
// It is informational for the chat: an owner or admin of the connection's
// organization decides the request, not the chat's owner as such.
const (
	// ApprovalKindConnectionGrantRequest is the metadata kind of the card.
	ApprovalKindConnectionGrantRequest = "connection_grant_request"
	// ConnectionGrantCardEntityPrefix prefixes the card's entity id, which
	// ends in the request's id: a request has one card.
	ConnectionGrantCardEntityPrefix = "connection_grant_request:"
)

// ConnectionGrantCard is what an access-request card carries: ids and the
// workflow version asked for, never a credential or a definition.
type ConnectionGrantCard struct {
	Kind           string `json:"kind"`
	RequestID      string `json:"request_id"`
	ConnectionID   string `json:"connection_id"`
	ConnectionName string `json:"connection_name"`
	// OrgID is the connection's organization; empty for a personal one.
	OrgID string `json:"org_id,omitempty"`
	// OwnerUserID is the owner of a personal connection.
	OwnerUserID string         `json:"owner_user_id,omitempty"`
	Workflow    GrantPrincipal `json:"workflow"`
	// WorkflowName is the workflow's name when the request was made.
	WorkflowName string    `json:"workflow_name,omitempty"`
	RequestedBy  string    `json:"requested_by"`
	RunID        string    `json:"run_id,omitempty"`
	RequestedAt  time.Time `json:"requested_at"`
}

// IsInformationalApproval is whether an approval with this entity id is an
// informational card: one that waits on no run and blocks no one. It is the
// one Go predicate; InformationalApprovalSQL is its SQL twin, and a change to
// one is a change to the other.
func IsInformationalApproval(entityID string) bool {
	return strings.HasPrefix(entityID, ConnectionGrantCardEntityPrefix) ||
		strings.HasPrefix(entityID, SecretRequestCardEntityPrefix)
}

// IsInformational is IsInformationalApproval of the approval's entity id.
func (a *Approval) IsInformational() bool { return a != nil && IsInformationalApproval(a.EntityID) }

// ConnectionGrantCard returns the access request a card carries, or nil when
// the approval is not one. The entity id is what names the card, so a row
// whose metadata merely claims the kind, or names another request than its
// entity does, is not a card.
func (a *Approval) ConnectionGrantCard() *ConnectionGrantCard {
	if a == nil || a.Metadata == nil {
		return nil
	}
	var card ConnectionGrantCard
	if json.Unmarshal([]byte(*a.Metadata), &card) != nil || card.Kind != ApprovalKindConnectionGrantRequest || card.RequestID == "" {
		return nil
	}
	if a.EntityID != ConnectionGrantCardEntityPrefix+card.RequestID {
		return nil
	}
	return &card
}

// PendingGrantRequest is a pending access request with what the Inbox says
// of its connection.
type PendingGrantRequest struct {
	Request        ConnectionGrantRequest
	ConnectionName string
	// OrgID is the connection's organization; empty for a personal one.
	OrgID string
}
