package inbox_test

import (
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// howKindsAreAnnounced says, for every kind of Inbox item, how a client that
// shows the Inbox learns that one came or went. A new kind must take a
// position here, and "announced" needs a writer that sends core.RefetchInbox.
var howKindsAreAnnounced = map[reliantv1.InboxItemKind]string{
	// A chat's items: with the chat's activity (chatactivity, store.RefreshChatInboxNote).
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_APPROVAL:              announced,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_WAITING_FOR_MACHINE:   announced,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_RUN_PAUSED: announced,
	// So are blocking questions. An async one is announced where it is asked,
	// answered or withdrawn (internal/questions, the ask_user handlers).
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_QUESTION: announced,
	// Asked: with the thread's wait. Answered: ResolvePersonalFundingChoice.
	// Gone without an answer: AccountRouting.announceQuestionGone.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_PERSONAL_FUNDING: announced,
	// Sent when created (the notify tool). Its expiry is silent.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE: announced,

	// A run that fails or works again (announceAutomationHealth), a source
	// that needs a new sign-in or got one, an alert connection that has failed
	// for a while or works again (both triggers.Stores), and an attention
	// incident (recordAttention). An incident whose recovery lease runs out
	// expires silently.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_FAILING: partly,
	// Recorded failed (triggers.Stores), launched again (triggers.LaunchLedger),
	// paused by the system (triggers.NewPauser), or edited, paused, resumed or
	// deleted by its owner (triggers.OwnerWrites, OwnerTriggers).
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_LAUNCH_FAILED: announced,
	// Paused and resumed, to the automation's owner (as above). The org's
	// admins, who are shown it too, are not told.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_NO_ORG_ACCOUNT: partly,
	// Marked, kept, approved, cancelled or reclaimed (worktreesweep.InboxMarks);
	// archived or restored by hand, or with its chat (rowreads inboxWorktrees).
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_WORKTREE_MARKED: announced,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_RECOVERY:        announced, // worktreesweep.InboxRecoveries

	// Opened and over (machinemonitor.Monitor). Leaving the list a day later
	// is silent.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_MACHINE_ALERT: announced,
	// To an item's reviewer, when one arrives, is dealt with or changes hands
	// (gtm tellReviewer). The org's owners and admins are not told of those
	// with no reviewer, nor anyone when a send comes to be in doubt.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_GTM_REVIEW: partly,

	// Nothing sends core.RefetchInbox for these.
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_STORAGE:                          safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_WORKTREE_RECLAIM:                 safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_NEEDS_SETUP:           safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_DEFINITION_BROKEN:     safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATIONS_ON_PERSONAL_ACCOUNTS: safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_ORG_PROVIDER_KEY_REJECTED:        safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_CONNECTION_GRANT_REQUEST:         safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_SECRET_REQUEST:                   safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_ML_REMEDIATION:                   safetyNet,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL:            safetyNet,

	reliantv1.InboxItemKind_INBOX_ITEM_KIND_UNSPECIFIED:  notListed,
	reliantv1.InboxItemKind_INBOX_ITEM_KIND_RUN_FINISHED: notListed,
}

const (
	// announced: a refetch of type "inbox" says so.
	announced = "announced"
	// partly: some of its causes do, the rest are the safety net's.
	partly = "partly"
	// safetyNet: the client finds out on its next read for another reason
	// (focus, a reconnect, a busy chat).
	safetyNet = "safety net"
	// notListed: ListInbox returns none.
	notListed = "not listed"
)

func TestEveryInboxKindSaysHowItIsAnnounced(t *testing.T) {
	t.Parallel()
	for n, name := range reliantv1.InboxItemKind_name {
		if howKindsAreAnnounced[reliantv1.InboxItemKind(n)] == "" {
			t.Errorf("%s says nowhere how clients learn that one came or went: add it to howKindsAreAnnounced, as announced (its writers send core.RefetchInbox) or as left to the safety net", name)
		}
	}
	if got, want := len(howKindsAreAnnounced), len(reliantv1.InboxItemKind_name); got != want {
		t.Errorf("howKindsAreAnnounced names %d kinds, the proto has %d", got, want)
	}
}
