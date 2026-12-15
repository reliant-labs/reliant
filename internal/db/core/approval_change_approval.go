package core

import "encoding/json"

// The approval metadata keys of a Forge Change approval: an agent's
// manage_change call that widens a change (launch, ramp up, roll out) in an
// environment that needs a person's approval. The card is written when the
// approval is raised; the grant id when a person approves it from the
// Reliant app with the control plane's grant (ChangesService.
// GrantChangeApproval) in hand.
const (
	ApprovalMetadataChangeApproval      = "change_approval"
	ApprovalMetadataChangeApprovalGrant = "change_approval_grant_id"
)

// ChangeApprovalCard is the one widening action a manage_change card asks
// about, in the terms of the control plane's GrantChangeApprovalRequest.
type ChangeApprovalCard struct {
	ChangeID         string `json:"change_id"`
	Action           string `json:"action"`
	ExpectedRevision int64  `json:"expected_revision"`
	PercentBP        int32  `json:"percent_bp"`
	Variant          string `json:"variant,omitempty"`
	Everyone         bool   `json:"everyone,omitempty"`
	Project          string `json:"project,omitempty"`
	Environment      string `json:"environment,omitempty"`
}

// ChangeApproval is the Forge Change action a's card asks about, or nil when
// a is not a Forge Change approval.
func (a *Approval) ChangeApproval() *ChangeApprovalCard {
	var meta struct {
		Card *ChangeApprovalCard `json:"change_approval"`
	}
	if a == nil || a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return nil
	}
	if meta.Card == nil || meta.Card.ChangeID == "" {
		return nil
	}
	return meta.Card
}

// ChangeApprovalGrantID is the control plane's grant recorded when a person
// approved a's Forge Change card from the Reliant app, or "" when none is.
func (a *Approval) ChangeApprovalGrantID() string {
	var meta struct {
		GrantID string `json:"change_approval_grant_id"`
	}
	if a == nil || a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return ""
	}
	return meta.GrantID
}
