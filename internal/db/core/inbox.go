package core

import "time"

// InboxPendingKind identifies which source an InboxPending row came from. The
// values are the reliantv1.InboxItemKind wire values for the kinds SQL
// produces; AUTOMATION_FAILING (4) is derived from trigger health in the
// service, not read from a table.
type InboxPendingKind int32

const (
	InboxPendingApproval          InboxPendingKind = 1
	InboxPendingQuestion          InboxPendingKind = 2
	InboxPendingWaitingForMachine InboxPendingKind = 3
	InboxPendingLaunchFailed      InboxPendingKind = 5
	InboxPendingRunPaused         InboxPendingKind = 10
	InboxPendingPersonalFunding   InboxPendingKind = 14
)

// InboxPending is one row of the cross-chat pending list. Text1, Text2 and
// Int1 are kind-specific:
//
//	approval:        Text1 title, Text2 batch id, Int1 approval type
//	question:        Text1 thread id, Text2 metadata JSON
//	launch failed:   Text1 newest outcome detail, Text2 event kind, Int1 failures in the episode; ItemKey is the episode's first failed event
//	run paused:      Text1 the failure that paused it; ItemKey is the chat id and when that failure happened
//	personal funding: Text1 the reason (limited, unusable, unserved), Text2 the model; ItemKey is the chat id and when it asked
//	waiting machine: Text1 daemon id, Text2 daemon name; ItemKey is the chat id and the block's start
type InboxPending struct {
	Kind         InboxPendingKind
	ItemKey      string
	ChatID       string
	RunID        string
	TriggerID    string
	ProjectID    string
	ProjectName  string
	WorkflowName string
	ChatTitle    string
	TriggerName  string
	WaitingSince time.Time
	Text1        string
	Text2        string
	Int1         int32
}

// The Inbox item id prefix of each pending kind: an item id is its kind's
// prefix and its ItemKey, and is what a dismissal records
// (inbox_dismissals.item_id). The Inbox (internal/handlers/inbox) and the
// list_inbox tool both name items by them, so a dismissal in one holds in
// the other.
const (
	InboxApprovalItemPrefix          = "approval:"
	InboxQuestionItemPrefix          = "question:"
	InboxWaitingForMachineItemPrefix = "waiting_for_machine:"
	InboxLaunchFailedItemPrefix      = "automation_launch_failed:"
	InboxRunPausedItemPrefix         = "automation_run_paused:"
	InboxPersonalFundingItemPrefix   = "personal_funding:"
)

// InboxGtmReviewItemPrefix is the prefix of an org's GTM item, which is no
// pending row: it is counted (InboxGtmReviewItemID).
const InboxGtmReviewItemPrefix = "gtm_review:"

// InboxGtmReviewItemID is the Inbox item id of the GTM work of orgID waiting
// on a person, the newest of which arrived at newest: something new is a new
// item, and fewer waiting is the same one.
func InboxGtmReviewItemID(orgID string, newest time.Time) string {
	return InboxGtmReviewItemPrefix + orgID + "@" + newest.UTC().Format("20060102T150405.000000")
}

// ItemID is the pending row's Inbox item id; "" for a kind with no prefix.
func (p *InboxPending) ItemID() string {
	var prefix string
	switch p.Kind {
	case InboxPendingApproval:
		prefix = InboxApprovalItemPrefix
	case InboxPendingQuestion:
		prefix = InboxQuestionItemPrefix
	case InboxPendingWaitingForMachine:
		prefix = InboxWaitingForMachineItemPrefix
	case InboxPendingLaunchFailed:
		prefix = InboxLaunchFailedItemPrefix
	case InboxPendingRunPaused:
		prefix = InboxRunPausedItemPrefix
	case InboxPendingPersonalFunding:
		prefix = InboxPersonalFundingItemPrefix
	default:
		return ""
	}
	return prefix + p.ItemKey
}
