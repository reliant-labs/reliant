package core

import (
	"sort"
	"time"
)

// RunDisplayState is the single status a user reads for a run, folded from the
// root workflow's (state, stop_reason) and the chat's activity. The values are
// the reliantv1.RunDisplayState wire values; the run list
// (internal/store/run_list.go) derives them with the same table.
type RunDisplayState int32

const (
	RunDisplayUnspecified RunDisplayState = 0
	RunDisplayQueued      RunDisplayState = 1
	RunDisplayRunning     RunDisplayState = 2
	RunDisplayNeedsInput  RunDisplayState = 3
	RunDisplayPaused      RunDisplayState = 4
	RunDisplayCompleted   RunDisplayState = 5
	RunDisplayFailed      RunDisplayState = 6
	RunDisplayCancelled   RunDisplayState = 7
	// RunDisplayWaitingForMachine is a live run whose last tool call could not
	// reach its suspended or starting machine (chats_with_activity.activity = 5).
	RunDisplayWaitingForMachine RunDisplayState = 8
)

// RunCursor is a keyset position in the run list, which is ordered by
// (CreatedAt, ChatID) descending.
type RunCursor struct {
	CreatedAt time.Time
	ChatID    string
}

// UnlaunchedTriggerEvent is one firing of a stored trigger that started no
// run (outcome skipped or failed), with the trigger columns the run log
// shows beside it.
type UnlaunchedTriggerEvent struct {
	ID              string
	TriggerID       string
	TriggerName     string
	WorkflowName    string
	WorkflowTrigger string
	ProjectID       string
	// Kind is the event kind, in the launch-kind vocabulary.
	Kind          string
	OccurredAt    time.Time
	Outcome       TriggerEventOutcome
	OutcomeDetail string
	// OrgID is the org of the event's trigger (nil: none yet), which decides
	// whether its owner may still see it (authz).
	OrgID *string
}

// RunListLimit is the runs a run limited as an end user's may list: the runs of
// its end user's chats ("" has none), and the runs ChatID started itself.
type RunListLimit struct {
	EndUserID string
	ChatID    string
}

// RunListFilters narrows the cross-cutting run list. UserID is mandatory and
// is the only scoping: it is never taken from a request.
//
// Slices and pointers mean "unset" when empty or nil, so an unset filter never
// narrows the result.
type RunListFilters struct {
	UserID string
	// Org narrows the list to one organization's runs (a run's is its
	// chat's); nil lists every run UserID owns (every client before orgs).
	Org *OrgScope
	// Orgs narrows the list, within Org, to these orgs; nil does not. ListRuns
	// and ListUnlaunchedTriggerEvents only.
	Orgs      *ChatOrgs
	ProjectID *string
	// ProjectIDs lists several projects' runs: the union with ProjectID.
	// Both empty lists every project.
	ProjectIDs    []string
	Workflows     []string
	TriggerID     *string
	LaunchKinds   []string
	DisplayStates []RunDisplayState
	StartedAfter  *time.Time
	StartedBefore *time.Time
	Query         *string
	After         *RunCursor
	// ParentChatID narrows to runs an agent started from this chat.
	ParentChatID *string
	// LimitedTo narrows to what a run limited as an end user's may list; nil
	// does not. ListRuns only.
	LimitedTo *RunListLimit
	// ByLastActive orders by most recent activity instead of start time: the
	// later of the chat's last_active and its root workflow's last start,
	// stop or completion (store.runRowsSQL's activity_at), which is not
	// RunListItem.LastActivityAt (that also counts the newest message, read
	// for a page's rows only). A keyset cursor only encodes start time, so it
	// cannot be combined with After.
	ByLastActive    bool
	IncludeArchived bool
	Limit           int
}

// RunListItem is one root run with the chat and trigger columns the Runs UI
// shows.
type RunListItem struct {
	RunID        string
	ChatID       string
	Title        string
	ProjectID    string
	WorkflowName string
	CreatedAt    time.Time
	// LastActive is chats.last_active, which only a rename or a state change
	// (archive, restore) writes: for a chat in use it is often its creation.
	// LastActivityAt is when the run was last active.
	LastActive time.Time
	// LastActivityAt is the latest of LastActive, the root workflow's last
	// start, stop or completion, and the chat's newest message. Set by
	// ListRuns only; zero from the other run reads.
	LastActivityAt time.Time
	CompletedAt    *time.Time
	// FailureDetail is why the root workflow failed, as recorded on it
	// (workflows.failure_detail); "" when none was.
	FailureDetail string
	Outcome       string
	// RunOutcome is the root workflow's Workflow.RunOutcome, "" when unset.
	RunOutcome string

	// RootStatus is the root workflow's lifecycle; the zero value when the chat
	// has no root workflow row yet.
	RootStatus   WorkflowStatus
	Activity     int
	DisplayState RunDisplayState

	LaunchKind  string
	TriggerID   string
	TriggerName string
	DaemonID    string

	// ParentChatID and ParentChatTitle are set for an agent.start_run launch.
	// The title is empty when the parent chat is gone or not the caller's.
	ParentChatID    string
	ParentChatTitle string

	// Archived is whether the run's chat is archived.
	Archived bool

	// OrgID is the org of the run's chat (nil: none yet), which decides
	// whether its owner may still see it (authz).
	OrgID *string
}

// NewestRunPerWorkflow keeps each workflow name's newest item (by created
// time, then chat id, as the run lists order), ordered by workflow name.
func NewestRunPerWorkflow(items []*RunListItem) []*RunListItem {
	newest := make(map[string]*RunListItem, len(items))
	for _, item := range items {
		cur, ok := newest[item.WorkflowName]
		if !ok || item.CreatedAt.After(cur.CreatedAt) ||
			(item.CreatedAt.Equal(cur.CreatedAt) && item.ChatID > cur.ChatID) {
			newest[item.WorkflowName] = item
		}
	}
	out := make([]*RunListItem, 0, len(newest))
	for _, item := range newest {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkflowName < out[j].WorkflowName })
	return out
}
