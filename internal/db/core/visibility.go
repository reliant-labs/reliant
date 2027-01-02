// Copyright (c) 2025 Reliant Labs

package core

import "time"

// Visibility is who besides its owner may read a project, chat or saved
// workflow (control-plane docs/design/org-sharing.md §2). It is a closed set
// stored as text so a later value (explicit per-person shares) widens it
// without a rename.
//
// Only internal/authz decides from it and only internal/store reads or writes
// it: every other package asks authz (CanRead*, IsViewer) rather than reading
// the field, so the sharing rule lives in one place.
type Visibility string

const (
	// VisibilityPrivate is the owner alone: every row before sharing, and
	// NULL in the database.
	VisibilityPrivate Visibility = ""
	// VisibilityOrg is every live member of the row's org, read-only. A row
	// with no org cannot be shared (the database refuses it).
	VisibilityOrg Visibility = "org"
	// VisibilityProject is a chat's alone: "the same as its project". It is
	// read as VisibilityOrg while the chat's project is shared with the
	// chat's org, and as private otherwise (internal/authz).
	VisibilityProject Visibility = "project"
)

// Valid reports whether v is a visibility SetChatVisibility and the other
// share rpcs may set. VisibilityProject is not: it is set only by following
// (ShareChange.Follow, NewChatVisibility), which needs the project shared.
func (v Visibility) Valid() bool {
	return v == VisibilityPrivate || v == VisibilityOrg
}

// ShareKind is the kind of a shared resource, as share_events records it.
type ShareKind string

const (
	ShareKindProject  ShareKind = "project"
	ShareKindChat     ShareKind = "chat"
	ShareKindWorkflow ShareKind = "workflow"
)

// ShareAction is one change of a resource's visibility.
type ShareAction string

const (
	// ShareActionShare is the owner sharing it with the org.
	ShareActionShare ShareAction = "share"
	// ShareActionUnshare is the owner making it private again.
	ShareActionUnshare ShareAction = "unshare"
	// ShareActionAdminUnshare is an org admin clearing a member's share.
	ShareActionAdminUnshare ShareAction = "admin_unshare"
)

// ShareChange is one visibility change of one resource and the audit row it
// writes (share_events), applied together.
type ShareChange struct {
	Kind       ShareKind
	ResourceID string
	// OrgID is the resource's org, the share's audience; OwnerUserID whose
	// resource it is. The write applies only while the row still has both,
	// so a change decided on a stale read writes nothing.
	OrgID       string
	OwnerUserID string
	// ActorUserID is who made the change: the owner, or an org admin
	// (ShareActionAdminUnshare).
	ActorUserID string
	Action      ShareAction
	// Follow makes a chat's share "the same as its project"
	// (VisibilityProject) instead of org: a ShareActionShare of a chat only.
	Follow bool
	At     time.Time
}

// To is the visibility the change leaves the resource with.
func (c ShareChange) To() Visibility {
	if c.Action == ShareActionShare {
		if c.Follow {
			return VisibilityProject
		}
		return VisibilityOrg
	}
	return VisibilityPrivate
}

// ShareEvent is one recorded visibility change (share_events).
type ShareEvent struct {
	ID          string
	OrgID       string
	Kind        ShareKind
	ResourceID  string
	OwnerUserID string
	ActorUserID string
	Action      ShareAction
	// TargetUserID is the person a member change is about (grant,
	// role_change, revoke); empty for a visibility change.
	TargetUserID string
	// Role is the level a grant or role_change leaves; empty otherwise.
	Role      ChatMemberRole
	CreatedAt time.Time
}

// SharedChatFilters lists the chats shared with an org that a viewer did not
// create.
type SharedChatFilters struct {
	// OrgID is the org whose shared chats to list (required).
	OrgID string
	// ViewerUserID is the caller: their own chats are in their own list,
	// never in the shared one (required).
	ViewerUserID string
	// ProjectID narrows the list to one project's shared chats.
	ProjectID *string
	// ProjectIDs narrows the list to several projects' shared chats; with
	// ProjectID, to their union (Projects).
	ProjectIDs []string
	// AppName narrows the list to chats tagged with that app (chats.app_name).
	AppName *string
	Limit   int
	Offset  int
}

// Projects is the set of projects the list is narrowed to: ProjectID and
// ProjectIDs together, each once. Nil narrows nothing; a present-but-empty
// ProjectID with no ProjectIDs narrows to project "" and lists nothing, as
// it always did (projectUnion).
func (f SharedChatFilters) Projects() []string { return projectUnion(f.ProjectID, f.ProjectIDs) }

// GrantedChatFilters lists the chats of an org a person holds a grant on.
type GrantedChatFilters struct {
	// OrgID is the org whose chats to list (required).
	OrgID string
	// ViewerUserID is the caller, whose grants these are (required).
	ViewerUserID string
	Limit        int
	Offset       int
}

// SharedProjectFilters lists the projects shared with an org that a viewer
// did not create.
type SharedProjectFilters struct {
	OrgID        string
	ViewerUserID string
	Limit        int
	Offset       int
}

// SharedWorkflowDraftFilters lists the saved workflows shared with an org
// that a viewer did not create.
type SharedWorkflowDraftFilters struct {
	OrgID        string
	ViewerUserID string
	Limit        int
	Offset       int
}

// OrgUpdate is one row of an org's feed (org_updates): a coarse event about
// a chat or project shared with the org. The database writes them
// (org_feed_* triggers); nothing in Go does.
type OrgUpdate struct {
	OrgID          string
	SequenceNumber int64
	// UpdateType is a reliantv1.OrgUpdateType.
	UpdateType  int32
	Kind        ShareKind
	ResourceID  string
	OwnerUserID string
	ProjectID   *string
	// Title is the chat's title or the project's name; nil on a marker.
	Title *string
	// Data is the coarse state the event carried: a chat activity
	// announcement's own payload (chat id, activity, working threads).
	Data      string
	CreatedAt time.Time
}
