package core

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// ErrChatNotFound is returned by chat reads when no row matches. Anything else
// a chat read returns is a store failure, which callers must not mistake for
// absence: "not found" is final, a database error is worth retrying.
//
// It is a svcerr NotFound, so a handler's svcerr.Wrap answers CodeNotFound
// "chat not found" — and errors.Is(err, ErrChatNotFound) still holds.
var ErrChatNotFound = svcerr.NotFound("chat")

// ErrEndUserChatNoMachine is returned by a write that would put on a machine a
// chat started for an Engine end user, or from such a chat's run: it has none.
var ErrEndUserChatNoMachine = svcerr.FailedPrecondition("a chat for an end user has no machine")

// ErrEndUserRunNoBranch refuses to branch a chat that was started from an end
// user's run: a branch has no launch event to carry the mark.
var ErrEndUserRunNoBranch = svcerr.FailedPrecondition("This chat ran for one of your end users, so it can't be branched.")

// PayloadEndUserRun is the launch event payload key that marks a run started
// from an end user's run (runevents.MarkEndUserRun). Such a run has no machine.
const PayloadEndUserRun = "end_user_run"

// PayloadEndUserRunOf is the launch event payload key that names the one end
// user behind a run marked with PayloadEndUserRun. Without the mark it says
// nothing (runevents.ReadEndUserMark).
const PayloadEndUserRunOf = "end_user_run_of"

// ChatState represents the notification/lifecycle state of a chat.
type ChatState = reliantv1.ChatState

const (
	ChatStateUnspecified ChatState = reliantv1.ChatState_CHAT_STATE_UNSPECIFIED
	ChatStateIdle        ChatState = reliantv1.ChatState_CHAT_STATE_IDLE
	ChatStateArchived    ChatState = reliantv1.ChatState_CHAT_STATE_ARCHIVED
)

// ChatOrigin is who started a chat (chats.origin). It is the chat list's
// policy key: a USER chat lists in the sidebar, any other origin is a run that
// lists only once adopted (chats_with_activity.list_in_sidebar).
type ChatOrigin = reliantv1.ChatOrigin

const (
	ChatOriginUnspecified ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_UNSPECIFIED
	ChatOriginUser        ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_USER
	ChatOriginAutomation  ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_AUTOMATION
	ChatOriginAgent       ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_AGENT
	ChatOriginManualRun   ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_MANUAL_RUN
	ChatOriginBuilderTest ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_BUILDER_TEST
	ChatOriginCLI         ChatOrigin = reliantv1.ChatOrigin_CHAT_ORIGIN_CLI
)

// PhoneChatOpening is the message every app released before chats.phone_chat
// starts a call's chat with, and today's still sends (VOICE_CHAT_BOOTSTRAP in
// frontends/web/src/components/Voice/voiceChat.ts). It is how the server knows
// such a start for a phone chat, so the two must stay the same text.
const PhoneChatOpening = "A voice call started in this chat. Wait for voice call requests."

// PhoneChatTitlePrefix starts the title every app gives a phone chat until it is
// named (VOICE_CHAT_TITLE_PREFIX in the same file).
const PhoneChatTitlePrefix = "Voice call"

// PhoneChatRequestPrefix starts the messages a call's voice agent sends to the
// chat's own agent (RELAY_PREFIX in frontends/web/src/components/Voice/relayAnswer.ts).
// They are not the person's words.
const PhoneChatRequestPrefix = "Voice call request:"

// TitlePhoneChatWorkflowName is the workflow that names a phone chat; it takes a
// PhoneChatTitleJob.
const TitlePhoneChatWorkflowName = "TitlePhoneChatWorkflow"

// PhoneChatTitleJob is the phone chat to name, and the title the app started it
// with: the only one the job replaces.
type PhoneChatTitleJob struct {
	ChatID      string `json:"chat_id"`
	Placeholder string `json:"placeholder"`
}

// PhoneChatTitleTries is how often the model was asked to name a phone chat, and
// how much had been said, in characters, when it last answered that there was no
// topic yet.
type PhoneChatTitleTries struct {
	Asks int `bun:"asks"`
	Read int `bun:"read"`
}

// MaxPhoneChatTitleAsks is how often the model is asked to name one phone chat,
// over all its calls and counting the times it failed to answer. After that the
// chat keeps the title the app gave it.
const MaxPhoneChatTitleAsks = 6

// The chat.start payload keys of a phone chat's naming.
const (
	// PayloadPhoneTitle is the title an app gave the chat until it can be
	// named. Only a chat still titled exactly that is given a generated title;
	// one without the key keeps the title it has.
	PayloadPhoneTitle = "phone_title"
	// PayloadPhoneTitleAsks and PayloadPhoneTitleRead are its
	// PhoneChatTitleTries (store.GetPhoneChatTitleTries); absent: none.
	PayloadPhoneTitleAsks = "phone_title_asks"
	PayloadPhoneTitleRead = "phone_title_read"
)

// ChatKind narrows a chat list by chats.phone_chat.
type ChatKind = reliantv1.ChatKindFilter

const (
	ChatKindAny   ChatKind = reliantv1.ChatKindFilter_CHAT_KIND_FILTER_UNSPECIFIED
	ChatKindText  ChatKind = reliantv1.ChatKindFilter_CHAT_KIND_FILTER_TEXT
	ChatKindPhone ChatKind = reliantv1.ChatKindFilter_CHAT_KIND_FILTER_PHONE
)

// ChatOriginUnknownLabel is ChatOriginLabel's value for an origin it cannot
// name: unspecified, or a number this build does not know.
const ChatOriginUnknownLabel = "unknown"

// ChatOriginLabel is an origin's stable lowercase name — user, automation,
// agent, manual_run, builder_test, cli — the enum value's name without its
// CHAT_ORIGIN_ prefix. Product events carry it (the origin prop), so a value
// never changes once shipped.
func ChatOriginLabel(o ChatOrigin) string {
	if o == ChatOriginUnspecified {
		return ChatOriginUnknownLabel
	}
	name, ok := reliantv1.ChatOrigin_name[int32(o)]
	if !ok {
		return ChatOriginUnknownLabel
	}
	return strings.ToLower(strings.TrimPrefix(name, "CHAT_ORIGIN_"))
}

// WorkflowState is where a run IS; WorkflowStopReason is why a stopped run
// stopped. They are always read together — see WorkflowStatus below, which is
// the pair, and the Live/Resumable predicates, which are what callers should
// actually consult instead of comparing these directly.
type (
	WorkflowState      = reliantv1.WorkflowState
	WorkflowStopReason = reliantv1.WorkflowStopReason
)

const (
	WorkflowStateUnspecified WorkflowState = reliantv1.WorkflowState_WORKFLOW_STATE_UNSPECIFIED
	WorkflowStatePending     WorkflowState = reliantv1.WorkflowState_WORKFLOW_STATE_PENDING
	WorkflowStateActive      WorkflowState = reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE
	WorkflowStateStopped     WorkflowState = reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED

	StopReasonUnspecified WorkflowStopReason = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_UNSPECIFIED
	StopReasonCompleted   WorkflowStopReason = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_COMPLETED
	StopReasonFailed      WorkflowStopReason = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_FAILED
	StopReasonPaused      WorkflowStopReason = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_PAUSED
	StopReasonCancelled   WorkflowStopReason = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_CANCELLED
)

// WorkflowStatus is a run's lifecycle: the state, plus the reason it stopped.
// The two travel together because neither answers a useful question alone —
// STOPPED without a reason cannot distinguish a finished run from a parked
// one, and a reason without a state is meaningless.
//
// Prefer the predicates below to comparing these fields. Most callers do not
// actually care which of five ways a run stopped; they care whether more work
// is coming (Live) or whether there is a position to continue from
// (Resumable). Those two questions are what the old eight-value enum was being
// asked, one ad-hoc comparison at a time.
type WorkflowStatus struct {
	State      WorkflowState      `json:"state"`
	StopReason WorkflowStopReason `json:"stop_reason"`
}

// Constructors for the states a run can actually be in. Using these rather
// than struct literals keeps the invariant "a reason accompanies STOPPED and
// only STOPPED" in one place.
func Pending() WorkflowStatus {
	return WorkflowStatus{State: WorkflowStatePending}
}

func Active() WorkflowStatus {
	return WorkflowStatus{State: WorkflowStateActive}
}

func Stopped(reason WorkflowStopReason) WorkflowStatus {
	return WorkflowStatus{State: WorkflowStateStopped, StopReason: reason}
}

// Named stopped statuses, for the five terminal writes the system performs.
func Completed() WorkflowStatus { return Stopped(StopReasonCompleted) }
func Failed() WorkflowStatus    { return Stopped(StopReasonFailed) }
func Paused() WorkflowStatus    { return Stopped(StopReasonPaused) }
func Cancelled() WorkflowStatus { return Stopped(StopReasonCancelled) }

// IsStopped reports whether the run is not executing, whatever the reason.
func (s WorkflowStatus) IsStopped() bool { return s.State == WorkflowStateStopped }

// Live reports whether a run is still executing, or will execute again on its
// own. It is what any caller asking "is there a next agent turn to deliver
// into" should consult.
//
// PENDING and PAUSED are deliberately live. PENDING is a chat whose run has
// not started yet — its first loop iteration is still ahead of it, so work
// queued now IS drained when it starts. PAUSED resumes and finishes. Treating
// either as dead would drop a message that would in fact have been delivered.
func (s WorkflowStatus) Live() bool {
	switch s.State {
	case WorkflowStatePending, WorkflowStateActive:
		return true
	case WorkflowStateStopped:
		return s.StopReason == StopReasonPaused
	default:
		return false
	}
}

// Executable reports whether work may run for this status RIGHT NOW.
//
// This is deliberately NOT Live(), and the difference is the whole point.
// Live() answers "will this run produce another turn" — a queueing question,
// for which PAUSED is correctly alive, because a paused run resumes and drains
// what was queued. Executable answers "should an activity execute this
// instant", and a paused run must answer no: the entire purpose of pausing is
// that work stops.
//
// Conflating the two is not hypothetical. A paused run kept issuing LLM calls
// because the only predicate available treated PAUSED as alive: on chat
// 128cf4f5 a retry-exhaustion self-pause resumed at 17:41:51, re-ran the same
// failing step, and failed identically at 17:42:08, with the workflow row at
// STOPPED/PAUSED throughout. Every one of those turns was work issued by a run
// that was not running.
//
// PENDING is executable: its run has not started, and starting is exactly what
// its first activity does. Only STOPPED — for any reason — is not.
func (s WorkflowStatus) Executable() bool {
	return s.State != WorkflowStateStopped
}

// Resumable reports whether a stopped run may have a position to continue
// from, so the next message continues it rather than starting a new run.
//
// A COMPLETED run has no position left — it reached a terminal node, so there
// is nowhere to resume TO, and starting fresh is correct rather than a
// fallback. A CANCELLED run had its position deliberately dropped by the hard
// stop; resuming it would defeat the point of the verb. Everything else that
// stopped did so mid-run and kept its checkpoint.
func (s WorkflowStatus) Resumable() bool {
	if s.State != WorkflowStateStopped {
		return false
	}
	switch s.StopReason {
	case StopReasonCompleted, StopReasonCancelled:
		return false
	default:
		return true
	}
}

// Label renders a status for display in user-facing messages, matching
// ThreadStatusLabel's role for threads.
func (s WorkflowStatus) Label() string {
	switch s.State {
	case WorkflowStatePending:
		return "pending"
	case WorkflowStateActive:
		return "running"
	case WorkflowStateStopped:
		switch s.StopReason {
		case StopReasonCompleted:
			return "completed"
		case StopReasonFailed:
			return "failed"
		case StopReasonPaused:
			return "paused"
		case StopReasonCancelled:
			return "cancelled"
		default:
			return "stopped"
		}
	default:
		return "unknown"
	}
}

// Chat represents a top-level conversation.
type Chat struct {
	SourceGeneralChatID *string `json:"source_general_chat_id,omitempty"`
	GeneralChat         bool    `json:"general_chat,omitempty"`
	// PhoneChat is a chat a voice call started (chats.phone_chat). Written only
	// on insert; a branch, and a copy into a project, are text chats.
	PhoneChat bool `json:"phone_chat,omitempty"`
	// HistoryUnattended is a branch whose inherited history comes from a run
	// nobody watched (chats.history_unattended). Written only on insert.
	HistoryUnattended    bool    `json:"history_unattended,omitempty"`
	ID                   string  `json:"id"`
	Title                string  `json:"title"`
	ProjectID            string  `json:"project_id"`
	WorktreeID           *string `json:"worktree_id,omitempty"`
	ArchivedWorktreeName *string `json:"archived_worktree_name,omitempty"`
	UserID               string  `json:"user_id"`
	// OrgID is the organization the chat belongs to, fixed at creation; its
	// LLM usage bills this org. nil: written before orgs, or no org could be
	// resolved (see Project.OrgID).
	OrgID           *string           `json:"org_id,omitempty"`
	WorkflowName    *string           `json:"workflow_name,omitempty"`
	State           ChatState         `json:"state"`
	WorkflowID      *string           `json:"workflow_id,omitempty"`
	RunID           *string           `json:"run_id,omitempty"`
	SelectedPresets map[string]string `json:"selected_presets,omitempty"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
	LastActive      time.Time         `json:"last_active"`
	LastMessageAt   *time.Time        `json:"last_message_at,omitempty"`
	Activity        *int              `json:"activity,omitempty"`
	Unread          bool              `json:"unread"`
	ActiveDaemonID  *string           `json:"active_daemon_id,omitempty"`
	// NoMachine records that this chat's runs have no machine by design: set
	// at launch, never inferred from a daemon being absent (an absent pinned
	// daemon is asleep and gets woken). Every run in the chat is offered only
	// tools that run without the user's machine. See research/DAEMONLESS_RUNS.md.
	NoMachine bool `json:"no_machine,omitempty"`
	// MachinePoolID is the machine pool that placed this chat's run on
	// ActiveDaemonID (one of its members); nil when no pool placed it.
	// Written at launch, where the pool counts its members' live runs from
	// it; reads through chats_with_activity do not carry it yet.
	MachinePoolID *string `json:"machine_pool_id,omitempty"`
	// AdoptedAt is when the user adopted this run into their chats; nil if not.
	AdoptedAt *time.Time `json:"adopted_at,omitempty"`
	// ListInSidebar is the view's sidebar policy for this chat: Origin is USER,
	// or the user adopted the run.
	ListInSidebar bool `json:"list_in_sidebar"`
	// Origin is who started the chat, written once at launch (ChatOriginOf the
	// launch event's kind; USER for a branch). Unspecified on insert stores
	// USER, the column's default.
	Origin ChatOrigin `json:"origin,omitempty"`

	// UsageLimitResumesAt is when the chat's root run retries, while it is parked
	// until a provider's usage limit resets (activity 7); nil otherwise.
	UsageLimitResumesAt *time.Time `json:"usage_limit_resumes_at,omitempty"`
	// UsageLimitProvider names who imposed the limit; empty when unknown.
	UsageLimitProvider string `json:"usage_limit_provider,omitempty"`
	// UsageLimitProbing is true when the provider named no reset, so
	// UsageLimitResumesAt is only the next probe.
	UsageLimitProbing bool `json:"usage_limit_probing,omitempty"`

	// WorkingThreads is how many of the chat's threads are doing work right
	// now: a live run not blocked on the user and not only waiting on its own
	// sub-agents. Orthogonal to Activity — an AWAITING_INPUT chat with
	// WorkingThreads > 0 needs the user and is still running.
	WorkingThreads int `json:"working_threads,omitempty"`

	// RootStatus is the lifecycle of the chat's ROOT workflow — the row whose
	// id is WorkflowID. It travels with every chat read because callers that
	// ask "is this chat paused" or "has this chat started yet" are asking
	// about that one run, and looking it up separately made the question an
	// N+1 that most call sites simply skipped: Chat.workflow_state on the wire
	// was never populated at all, so the web's paused detection was
	// permanently false.
	//
	// A chat with no root workflow row (a branch that has not started) leaves
	// this at the zero WorkflowStatus, i.e. WORKFLOW_STATE_UNSPECIFIED. That
	// is distinct from PENDING, which is a root row that exists and has not
	// begun.
	RootStatus WorkflowStatus `json:"root_status"`

	// LaunchKind is the kind of the chat's launch event ("chat.start",
	// "schedule"); empty for a chat that predates trigger events. TriggerID is
	// the stored trigger that fired it, nil for ad hoc kinds.
	LaunchKind string  `json:"launch_kind,omitempty"`
	TriggerID  *string `json:"trigger_id,omitempty"`

	// Visibility is who besides UserID may read the chat; SharedAt when it
	// was shared (nil while private). Read by internal/authz only.
	Visibility Visibility `json:"visibility,omitempty"`
	SharedAt   *time.Time `json:"shared_at,omitempty"`

	// AppName is the app the chat is about: a forge.yaml name in the chat's
	// org, set at creation when the chat was started from that app and never
	// inferred (chats.app_name). nil: about no particular app. Written only
	// on insert; a branch copies it.
	AppName *string `json:"app_name,omitempty"`
	// ProjectGroupID is the project group the chat was started on
	// (chats.project_group_id), for display. Its projects were snapshotted
	// into chat_projects at the start; the group may since have changed or
	// gone. nil: started on one project. Written only on insert; a branch
	// copies it.
	ProjectGroupID *string `json:"project_group_id,omitempty"`
	// EndUserID is the Reliant Engine end user (engine_end_users.id) the
	// chat was started for (chats.end_user_id); nil for every other chat. It
	// is kept when that end user is deleted. An end-user session token reaches
	// only its own end user's chats: read by internal/authz. Written only on
	// insert, from the Chat the chat is created from; a branch copies it.
	EndUserID *string `json:"end_user_id,omitempty"`
	// EngineAppID is the Reliant Engine app (the service-account user) that
	// started the chat through reliant.engine.v1's StartRun
	// (chats.engine_app_id); nil for every other chat. Attribution only: the
	// worker stamps it on the run's metered calls (RunAttribution). Written
	// only on insert; a branch (a person's) does not copy it. Read from the chat's own row
	// (ChatRow), not the chats_with_activity view.
	EngineAppID *string `json:"engine_app_id,omitempty"`

	// ProjectDeleted: the chat's project is scheduled for deletion, so the
	// chat is hidden with it and internal/authz treats it as absent. Set by
	// the store's by-id reads (store.GetChat, GetChatWithUserCheck); a list
	// leaves such chats out instead. Read by internal/authz only.
	ProjectDeleted bool `json:"-"`

	// ProjectVisibility and ProjectOrgID are the chat's project's: who it is
	// shared with, and its org. A chat that follows its project is read by
	// them, and so is whether a reader of the chat who is not its owner may
	// see the project. Set by the store's by-id
	// reads, by the shared list, and by a list on the rows that follow; empty
	// means private. Read by internal/authz only.
	ProjectVisibility Visibility `json:"-"`
	ProjectOrgID      *string    `json:"-"`
}

// CarriesUnattendedHistory reports whether what this chat holds comes from a
// run nobody watched: its own, or one it was branched from.
func (c *Chat) CarriesUnattendedHistory() bool {
	return c.HistoryUnattended || TriggerEventKind(c.LaunchKind).Unattended()
}

// MainThreadID returns the chat's root thread id, or "" if no root workflow
// has been created yet. The root workflow's thread id equals its workflow id.
func (c *Chat) MainThreadID() string {
	if c.WorkflowID != nil && *c.WorkflowID != "" {
		return *c.WorkflowID
	}
	return ""
}

// IsMainThread reports whether t is the chat's main thread: the one its root
// run works in and the person talks to. Sub-agents' threads, workflow nodes'
// threads and forks inside the chat are not; a branched chat's own root is,
// though it was forked from the chat it was branched from.
//
// It goes by the thread's id and not by its origin: a chat's root thread is
// recorded with origin "node" when the chat is started and "fork" when it is
// branched. Only a chat with no root workflow recorded is judged by what its
// thread says of itself: origin main, or, from before origins were recorded,
// no origin and no parent.
func (c *Chat) IsMainThread(t *Thread) bool {
	if c == nil || t == nil || t.ID == "" || t.ChatID != c.ID {
		return false
	}
	if main := c.MainThreadID(); main != "" {
		return t.ID == main
	}
	return t.Origin == ThreadOriginMain || (t.Origin == "" && t.ParentThreadID == nil)
}

// ChatRow is a chat's own row, the chats table alone: who it belongs to, its
// lifecycle, root workflow, workspace and machine flags. It is what an
// ownership check reads. Chat is read from the chats_with_activity view, whose
// activity, last-message, root-workflow-state, working-thread, usage-limit and
// launch columns are subqueries over the chat's messages, workflows, threads
// and trigger events — a cost every RPC that only authorizes paid; such a
// caller reads this instead, and one that needs a derived field reads Chat.
type ChatRow struct {
	GeneralChat    bool
	ID             string
	Title          string
	ProjectID      string
	UserID         string
	OrgID          *string
	State          ChatState
	WorkflowID     *string
	WorkflowName   *string
	RunID          *string
	WorktreeID     *string
	ActiveDaemonID *string
	Unread         bool
	NoMachine      bool
	AdoptedAt      *time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
	LastActive     time.Time
	// Visibility is who besides UserID may read the chat (see Chat).
	Visibility Visibility
	SharedAt   *time.Time
	// EndUserID is Chat.EndUserID: the Engine end user the chat was started
	// for, read by internal/authz.
	EndUserID *string
	// EngineAppID is Chat.EngineAppID: the Engine app that started the chat.
	EngineAppID *string
	// ProjectDeleted is Chat.ProjectDeleted, set by store.GetChatRow.
	ProjectDeleted bool
	// ProjectVisibility and ProjectOrgID are Chat's, set by store.GetChatRow.
	ProjectVisibility Visibility
	ProjectOrgID      *string
}

// MainThreadID is Chat.MainThreadID for the row's root workflow.
func (c *ChatRow) MainThreadID() string {
	if c.WorkflowID != nil && *c.WorkflowID != "" {
		return *c.WorkflowID
	}
	return ""
}

// ArchivedChatInfo represents an archived chat with worktree information.
type ArchivedChatInfo struct {
	Chat
	WorktreeName      *string    `json:"worktree_name,omitempty"`
	WorktreeDeletedAt *time.Time `json:"worktree_deleted_at,omitempty"`
}

// ArchivedChatCursor is a position in the archived chat list: the last listed
// chat's updated time and id, the list's sort key.
type ArchivedChatCursor struct {
	UpdatedAt time.Time
	ChatID    string
}

// ArchivedChatPage pages the archived chat list. Limit 0 lists every archived
// chat, the unpaged read clients made before paging; After continues past a
// previous page's last chat.
type ArchivedChatPage struct {
	Limit int
	After *ArchivedChatCursor
	// Kind narrows the list to text or phone chats.
	Kind ChatKind
	// Orgs narrows the list, within its org, to the chats of these orgs; nil
	// does not narrow it.
	Orgs *ChatOrgs
}

// ChatCursor is a position in the chat list: a listed chat's last activity and
// id, the list's sort key.
type ChatCursor struct {
	LastActive time.Time
	ChatID     string
}

// ChatOrgs is a set of orgs, and whether the chats (or runs) with no org are in it.
type ChatOrgs struct {
	IDs        []string
	Unassigned bool
}

// ChatFilters contains options for filtering chats.
type ChatFilters struct {
	UserID    string
	ProjectID *string
	// ProjectIDs narrows the list to several projects. With ProjectID the
	// list is narrowed to their union (Projects); with neither it is not
	// narrowed by project at all.
	ProjectIDs []string
	// Org narrows the list to one organization; nil lists every chat UserID
	// owns, in any org or none (every client before orgs).
	Org *OrgScope
	// Orgs narrows the list, within Org, to the chats of these orgs; nil does
	// not narrow it.
	Orgs *ChatOrgs
	// AppName narrows the list to chats tagged with that app (chats.app_name).
	AppName *string
	// ProjectGroupID narrows the list to chats started on that project group
	// (chats.project_group_id), whatever their primary project.
	ProjectGroupID  *string
	State           *ChatState
	ExcludeArchived bool
	// SidebarOnly keeps only chats the sidebar lists: the view's
	// list_in_sidebar column is the single definition of that policy. The
	// ListChats rpc always sets it; internal sweeps (a worktree's chats) do
	// not, because they act on runs too.
	SidebarOnly bool
	// Kind narrows the list to text or phone chats.
	Kind ChatKind
	// Before keeps only the chats after this position in the list, less
	// recently active. Since keeps only those before it, more recently active,
	// and lists them the other way round: least recently active first. At most
	// one is set.
	Before *ChatCursor
	Since  *ChatCursor
	Limit  int
	Offset int
}

// MaxListProjectIDs is how many project ids one list request may name
// (ListChatsRequest.project_ids, ListSharedChatsRequest.project_ids).
const MaxListProjectIDs = 200

// Projects is the set of projects the list is narrowed to: ProjectID and
// ProjectIDs together, each once, in the order given. Nil narrows nothing.
func (f ChatFilters) Projects() []string { return projectUnion(f.ProjectID, f.ProjectIDs) }

// projectUnion is one optional project id and a list of them as one set,
// each id once, in the order given; nil narrows nothing.
//
// With no list, a set ProjectID is the one project exactly as it was before
// lists existed, an empty one included: a present-but-empty id narrows to
// project "" and so lists nothing, never every project. With a list, an
// empty ProjectID adds nothing to it (the list alone is the set); the
// handlers refuse an empty id inside the list.
func projectUnion(one *string, many []string) []string {
	if len(many) == 0 {
		if one == nil {
			return nil
		}
		return []string{*one}
	}
	out := make([]string, 0, len(many)+1)
	seen := make(map[string]struct{}, len(many)+1)
	add := func(id string) {
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if one != nil {
		add(*one)
	}
	for _, id := range many {
		add(id)
	}
	if len(out) == 0 {
		// A list of only empty ids still narrows; it never widens to all.
		return []string{""}
	}
	return out
}

// ChatSearchFilters contains options for searching chats.
type ChatSearchFilters struct {
	UserID string
	// ProjectID narrows the search to one project; empty searches all of the
	// user's projects.
	ProjectID string
	// ProjectIDs narrows the search to several projects: with ProjectID, to
	// their union (Projects); with neither it is not narrowed by project.
	ProjectIDs  []string
	SearchQuery string
	// Org narrows the search to one organization; nil searches every chat
	// UserID owns, in any org or none (every client before orgs).
	Org *OrgScope
	// ProjectGroupID narrows the search to chats started on that project
	// group (chats.project_group_id), whatever their primary project; empty
	// does not narrow it.
	ProjectGroupID string
	// Kind narrows the search to text or phone chats.
	Kind   ChatKind
	State  *ChatState
	Limit  int
	Offset int
}

// Projects is the set of projects the search is narrowed to: ProjectID and
// ProjectIDs together, each once, in the order given. Empty narrows nothing.
func (f ChatSearchFilters) Projects() []string {
	var one *string
	if f.ProjectID != "" {
		one = &f.ProjectID
	}
	return projectUnion(one, f.ProjectIDs)
}

// ChatUpdate represents an update in the chat_updates table.
type ChatUpdate struct {
	ID             string                   `json:"id"`
	ChatID         string                   `json:"chat_id"`
	SequenceNumber int64                    `json:"sequence_number"`
	UpdateType     reliantv1.ChatUpdateType `json:"update_type"`
	EntityID       string                   `json:"entity_id"`
	Data           json.RawMessage          `json:"data"`
	CreatedAt      time.Time                `json:"created_at"`
}

// WorktreeChat is a chat bound to a worktree (chats.worktree_id), as the
// worktree tool's get shows it.
type WorktreeChat struct {
	ChatID     string
	Title      string
	State      ChatState
	LastActive time.Time
}

// QueuedForMachineChat is a chat holding a message queued for its machine: its
// last run ended because the machine never came up, and the message it was
// started for is still owed a reply (chats.queued_for_machine_at).
type QueuedForMachineChat struct {
	ChatID string
	UserID string
	// ActiveDaemonID is the machine the chat is pinned to; nil means the
	// user's default machine.
	ActiveDaemonID *string
	// Machine is the machine the run that queued the message was waiting
	// for (chats.queued_for_machine_selector). It wins over ActiveDaemonID:
	// a workflow-level daemon selector targets a machine the chat's pin does
	// not name. Nil when the run named none.
	Machine  *QueuedMachine
	QueuedAt time.Time
}

// QueuedMachine is the machine a queued message waits for, as the run that
// queued it selected it: the fields of its daemon selector.
type QueuedMachine struct {
	ID     string            `json:"id,omitempty"`
	Name   string            `json:"name,omitempty"`
	Type   string            `json:"type,omitempty"`
	Labels map[string]string `json:"labels,omitempty"`
}

// PausedForMachineChat is a chat whose root run the daemon-offline circuit
// breaker paused (chats.paused_for_machine_at) and nothing has resumed.
type PausedForMachineChat struct {
	ChatID string
	UserID string
	// WorkflowID is the paused root run.
	WorkflowID string
	// ActiveDaemonID is the machine the chat is pinned to; nil means the
	// user's default machine.
	ActiveDaemonID *string
	PausedAt       time.Time
}

// WaitingForMachineRun is a chat's live root run parked waiting for its
// machine.
type WaitingForMachineRun struct {
	ChatID     string
	WorkflowID string
}

// ChatActivityState is what the chats_with_activity view derives for one chat
// that the activity stream carries: its folded activity (a reliantv1.ChatActivity
// value) and how many of its threads are working (Chat.WorkingThreads).
type ChatActivityState struct {
	Activity       int
	WorkingThreads int
}
