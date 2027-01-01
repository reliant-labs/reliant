package core

import "time"

// InboxNoticesPerRun is the maximum number of notices a run may create.
const InboxNoticesPerRun = 20

// The notice that says a workflow's trigger was turned on for a person by
// default (trigger.Service.EnsureDefaultTriggers) has a DedupeKey starting
// with DefaultTriggerOnPrefix and a Link of AutomationPathPrefix and the
// trigger's id. Together they tell such a trigger from one a person made
// (store's appProjectColumns).
const (
	DefaultTriggerOnPrefix = "default_trigger.on:"
	AutomationPathPrefix   = "/workflows/automations/"
)

// InboxNotice is a notice a workflow put in a person's Inbox (inbox_notices):
// a read-only digest or result the notify tool wrote. UserID is the
// recipient; SenderUserID the owner of the run that sent it. OrgID is that
// run's org, nil for a run of no org.
type InboxNotice struct {
	ID           string
	UserID       string
	SenderUserID string
	OrgID        *string
	// The sending run: the chat that called notify, its root run, project
	// and workflow.
	ChatID       string
	RunID        string
	ProjectID    string
	WorkflowName string
	Title        string
	BodyMD       string
	Link         string
	// DedupeKey, when set, makes a second notice with the same key to the
	// same recipient a no-op.
	DedupeKey string
	CreatedAt time.Time
	ExpiresAt time.Time

	// Read only, by ListInboxNotices: the project's name, and the chat's
	// title, when they still exist. ChatLive is false once the chat is gone,
	// so the item does not link to a run that cannot be opened.
	ProjectName string
	ChatTitle   string
	ChatLive    bool
}
