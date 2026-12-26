package core

import "encoding/json"

// ApprovalMetadataStandingApproval is the approval metadata key of an
// approval nobody was asked for: the owner's own approvals setting gave it
// ahead of time. The approval's decided_by is that owner.
const ApprovalMetadataStandingApproval = "standing_approval"

// StandingApproval names the setting that approved a call and whose it is.
type StandingApproval struct {
	// Setting and Value are the setting as stored: automation.approvals and
	// skip_all.
	Setting string `json:"setting"`
	Value   string `json:"value"`
	// UserID is the person whose setting it is, the chat's owner.
	UserID string `json:"user_id"`
}

// StandingApproval is the setting that approved a, or nil when a was put to
// a person.
func (a *Approval) StandingApproval() *StandingApproval {
	var meta struct {
		Standing *StandingApproval `json:"standing_approval"`
	}
	if a == nil || a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return nil
	}
	return meta.Standing
}
