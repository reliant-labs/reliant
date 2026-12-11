// Copyright (c) 2025 Reliant Labs

package core

import (
	"encoding/json"
	"time"
)

// The approval card a control-plane credential request raises in the chat it
// was filed from (internal/secretrequests): an APPROVAL_TYPE_TOOL_CALL
// approval whose metadata names this kind. It is informational for the chat:
// control-plane owns the request, an owner or admin of its organization
// decides it there as a person, and the card records the outcome.
const (
	// ApprovalKindSecretRequest is the metadata kind of the card.
	ApprovalKindSecretRequest = "secret_request"
	// SecretRequestCardEntityPrefix prefixes the card's entity id, which ends
	// in control-plane's request id: a request has one card.
	SecretRequestCardEntityPrefix = "secret_request:"
)

// The outcomes a secret-request card is closed with: control-plane's final
// CredentialRequestStatus values, lower case.
const (
	SecretRequestApproved  = "approved"
	SecretRequestDenied    = "denied"
	SecretRequestExpired   = "expired"
	SecretRequestCancelled = "cancelled"
)

// SecretRequestCard is what a secret-request card carries: names, the
// workflow version asked for and the hosts the secret may be sent to, never a
// value or a credential.
type SecretRequestCard struct {
	Kind      string `json:"kind"`
	RequestID string `json:"request_id"`
	// OrgID is the organization whose owners and admins decide it.
	OrgID string `json:"org_id"`
	// EnvironmentID is control-plane's environment id; Environment is how
	// the requester named it ("project/name", or the id).
	EnvironmentID string `json:"environment_id"`
	Environment   string `json:"environment,omitempty"`
	SecretName    string `json:"secret_name"`
	// RequestKind is control-plane's request kind, lower case: "grant",
	// "mint" or "provide".
	RequestKind string   `json:"request_kind"`
	Scopes      []string `json:"scopes,omitempty"`
	TTL         string   `json:"ttl,omitempty"`
	// Workflow is the workflow version asked for.
	Workflow GrantPrincipal `json:"workflow"`
	// WorkflowName is the workflow's name: the access list's principal name.
	WorkflowName string    `json:"workflow_name,omitempty"`
	Hosts        []string  `json:"hosts"`
	Reason       string    `json:"reason,omitempty"`
	RequestedBy  string    `json:"requested_by"`
	RunID        string    `json:"run_id,omitempty"`
	RequestedAt  time.Time `json:"requested_at"`
	ExpiresAt    time.Time `json:"expires_at"`
	// Outcome and DecidedBy are set when the card is closed: one of the
	// SecretRequest* outcomes, and the person control-plane recorded.
	Outcome   string `json:"outcome,omitempty"`
	DecidedBy string `json:"decided_by,omitempty"`
	// ToolCallID is the workflow tool call whose approved save filed it.
	ToolCallID string `json:"tool_call_id,omitempty"`
}

// SecretRequestCard returns the credential request a card carries, or nil
// when the approval is not one. As for ConnectionGrantCard, the entity id is
// what names the card: a row whose metadata merely claims the kind, or names
// another request than its entity does, is not a card.
func (a *Approval) SecretRequestCard() *SecretRequestCard {
	if a == nil || a.Metadata == nil {
		return nil
	}
	var card SecretRequestCard
	if json.Unmarshal([]byte(*a.Metadata), &card) != nil || card.Kind != ApprovalKindSecretRequest || card.RequestID == "" {
		return nil
	}
	if a.EntityID != SecretRequestCardEntityPrefix+card.RequestID {
		return nil
	}
	return &card
}
