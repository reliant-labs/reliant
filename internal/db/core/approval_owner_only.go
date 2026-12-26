// Copyright (c) 2026 Reliant Labs

package core

import "encoding/json"

// ApprovalMetadataOwnerOnly marks a card only its chat's owner decides,
// whatever the run's `approval.decider` says: a GTM email leaves from the
// owner's own mailbox, as the email's reviewer.
const ApprovalMetadataOwnerOnly = "owner_only"

// OwnerOnly reports whether a carries ApprovalMetadataOwnerOnly.
func (a *Approval) OwnerOnly() bool {
	var meta struct {
		OwnerOnly bool `json:"owner_only"`
	}
	return a != nil && a.Metadata != nil && json.Unmarshal([]byte(*a.Metadata), &meta) == nil && meta.OwnerOnly
}
