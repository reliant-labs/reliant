package core

import "time"

// EndUser is a Reliant Engine end user (engine_end_users;
// dev-docs/design/reliant-engine.md §4.2, D3): a customer's own user, under
// the customer's org, keyed by the customer's own id for them. A chat and its
// runs started for one carry its ID (Chat.EndUserID, Workflow.EndUserID), and
// an end-user session token bound to it reaches only those (internal/authz,
// END USERS). internal/endusers owns it.
type EndUser struct {
	// ID is Reliant's id for the end user, what a chat, a run and a session
	// token name.
	ID string
	// OrgID is the customer's org (control-plane organizations.id).
	OrgID string
	// ExternalID is the customer's own id for the end user, unique in OrgID.
	ExternalID string
	// DisplayName is nil when the customer named none.
	DisplayName *string
	// Metadata is the customer's own tags, never nil once read. Never a
	// security boundary.
	Metadata  map[string]string
	CreatedAt time.Time
	UpdatedAt time.Time
}
