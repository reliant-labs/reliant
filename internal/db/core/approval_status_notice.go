package core

import "encoding/json"

// The approval metadata keys of a status notice approval: an agent's
// manage_status_notice call that publishes, hides, cancels or changes a
// notice. The card is written when the approval is raised; the grant id when
// the chat's owner approves it from the Reliant app with the control plane's
// grant (StatusService.GrantStatusNotice) in hand. Without a grant there is no
// approval.
const (
	ApprovalMetadataStatusNotice      = "status_notice"
	ApprovalMetadataStatusNoticeGrant = "status_notice_grant_id"
)

// StatusNoticeCard is the one action a status notice card asks about.
type StatusNoticeCard struct {
	// Environment is the environment's name.
	Environment string `json:"environment"`
	// GrantRequestJSON is the control plane's GrantStatusNoticeRequest in the
	// protobuf JSON form: the target, revision, action, change and everything
	// the person is shown. The app shows it and sends it back unchanged.
	GrantRequestJSON string `json:"grant_request_json"`
}

// StatusNotice is the status notice action a's card asks about, or nil when a
// is not a status notice approval.
func (a *Approval) StatusNotice() *StatusNoticeCard {
	var meta struct {
		Card *StatusNoticeCard `json:"status_notice"`
	}
	if a == nil || a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return nil
	}
	if meta.Card == nil || meta.Card.GrantRequestJSON == "" {
		return nil
	}
	return meta.Card
}

// StatusNoticeGrantID is the grant a's status notice card was approved with,
// or "".
func (a *Approval) StatusNoticeGrantID() string {
	var meta struct {
		GrantID string `json:"status_notice_grant_id"`
	}
	if a == nil || a.Metadata == nil || json.Unmarshal([]byte(*a.Metadata), &meta) != nil {
		return ""
	}
	return meta.GrantID
}
