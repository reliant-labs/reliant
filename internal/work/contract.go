// Copyright (c) 2026 Reliant Labs

// Package work is the domain of tasks and goals (dev-docs/design/work.md): an
// org's lanes, goals, tags and tasks, what a task waits on, which run is
// working on it (claims), links, comments and history. Both the Connect
// handler (internal/handlers/work) and the agent tools call it, so every rule
// of the design is decided here, once.
//
// A chat's plan (internal/handlers/task, add_task) is something else: one
// agent's private checklist. Nothing here reads or writes it.
//
// Every method that takes an Actor applies the same rules first:
//
//  1. The actor's org must be entitled to `work` and the actor a live member
//     of it (featuregate.Work). Anything else, a gate outage included, is
//     ErrNotFound: a caller outside the feature cannot tell it exists.
//  2. Every row is read and written WHERE org_id = the actor's org; an id of
//     another org is ErrNotFound.
//  3. A link never widens access: what the actor may not read (a chat, run or
//     project) comes back marked Private, with no id, title, URL or status.
//
// Only a person may manage lanes, close or reopen a goal, clear a wait on a
// person or on failed attempts, and move a task out of triage (or a run whose
// trigger a person enabled, Actor.MayAccept).
//
// Built by internal/app's work provider over control-plane's org entitlement.
//
//forge:provided
package work

import (
	"context"
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
)

// Deps is what the domain is built from.
type Deps struct {
	// DB is the database; every method's writes are one transaction on it.
	DB orm.Context
	// Gate answers featuregate.Work.
	Gate Gate
	// Membership says who is a live member of an org: who a wait may still
	// name. nil keeps every name.
	Membership featuregate.Membership
	// Logger is slog.Default() when nil.
	// forge:optional-dep
	Logger *slog.Logger
	// Now is the clock; nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
}

// ActorKind is who acts.
type ActorKind string

// ActorKind values.
const (
	// ActorPerson is a signed-in person.
	ActorPerson ActorKind = "person"
	// ActorAgent is an agent, or any credential that is not a person's.
	ActorAgent ActorKind = "agent"
	// ActorSystem is Reliant itself (a task wait clearing, the claim sweep).
	ActorSystem ActorKind = "system"
)

// AllActorKinds is every ActorKind.
var AllActorKinds = []ActorKind{ActorPerson, ActorAgent, ActorSystem}

// AllAuthorKinds is who creates a task, goal, comment or link.
var AllAuthorKinds = []ActorKind{ActorPerson, ActorAgent}

// Actor is who a call acts for. The handler builds it from the request's
// caller; a tool builds an agent from the run's execution context. No field
// of it ever comes from a tool argument or from the prompt.
type Actor struct {
	// UserID is the person, or the person an agent acts for.
	UserID string
	// OrgID is the org acted in.
	OrgID string
	// Kind is ActorPerson or ActorAgent.
	Kind ActorKind
	// RunID is the agent's chat's ROOT run: chat.MainThreadID(), else the
	// chat id. Never the thread a tool runs in (integrationRunID): a
	// `thread: new` node, a loop iteration and a sub-agent have threads of
	// their own, and some name no run record. So every step and sub-agent of
	// a run is one holder, a sub-agent cannot review what its parent built,
	// and the sweep reads the run's state from the root row. The same id is
	// reused by the chat's later turns.
	RunID string
	// ChatID is the agent's chat.
	ChatID string
	// WorkflowName is the run's workflow, shown as who holds a claim or asked
	// a question. Empty: the domain reads it from RunID's run record.
	WorkflowName string
	// MayAccept says this run may move a task out of triage, because it is a
	// trigger's own run that nothing outside it has prompted since launch. A
	// tool computes it from recorded facts and from nothing else, as BOTH of:
	// LaunchMayAccept of the launch event of the run's chat
	// (store.GetTriggerEventByChatID), and no later prompt from outside the run
	// anywhere in that chat (store.PromptedFromOutside is false). The launch's
	// own opening message does not count; a message from a person, a machine
	// credential or another run (send_to_run), a later trigger delivery into
	// the same chat, or an answer to one of the run's questions each removes
	// it. Either read failing is false.
	MayAccept bool
}

// LaunchMayAccept is the launch-event half of Actor.MayAccept, for a run whose
// chat was launched by ev:
// true only for a stored trigger's own firing (a schedule, webhook,
// integration, run-outcome or due-record event naming its trigger). A chat a
// person started, "Run now", a builder test, a command-line run, an agent's
// start_run and a nil event are all false.
func LaunchMayAccept(ev *core.TriggerEvent) bool {
	return ev != nil && ev.TriggerID != nil && *ev.TriggerID != "" && ev.Kind.Unattended()
}

// Person reports whether a person acts.
func (a Actor) Person() bool { return a.Kind == ActorPerson }

// Category is what a lane means to code and workflows.
type Category string

// Category values.
const (
	CategoryTriage     Category = "triage"
	CategoryReady      Category = "ready"
	CategoryInProgress Category = "in_progress"
	CategoryReview     Category = "review"
	CategoryShipping   Category = "shipping"
	CategoryDone       Category = "done"
	CategoryDropped    Category = "dropped"
)

// AllCategories is every Category.
var AllCategories = []Category{CategoryTriage, CategoryReady, CategoryInProgress, CategoryReview, CategoryShipping, CategoryDone, CategoryDropped}

// Priority is how urgent a task is.
type Priority string

// Priority values, most urgent first.
const (
	PriorityUrgent Priority = "urgent"
	PriorityHigh   Priority = "high"
	PriorityMedium Priority = "medium"
	PriorityLow    Priority = "low"
	PriorityNone   Priority = "none"
)

// AllPriorities is every Priority.
var AllPriorities = []Priority{PriorityUrgent, PriorityHigh, PriorityMedium, PriorityLow, PriorityNone}

// AssigneeKind is what an assignee is.
type AssigneeKind string

// AssigneeKind values.
const (
	AssigneePerson AssigneeKind = "person"
	// AssigneeAgent is a workflow; the assignee id is its reference.
	AssigneeAgent AssigneeKind = "agent"
)

// AllAssigneeKinds is every AssigneeKind.
var AllAssigneeKinds = []AssigneeKind{AssigneePerson, AssigneeAgent}

// Source is where a task lives.
type Source string

// Source values. Only SourceReliant is written today.
const (
	SourceReliant Source = "reliant"
	SourceGitHub  Source = "github"
	SourceLinear  Source = "linear"
)

// AllSources is every Source.
var AllSources = []Source{SourceReliant, SourceGitHub, SourceLinear}

// WaitKind is what a task waits on.
type WaitKind string

// WaitKind values.
const (
	// WaitTask waits on another task; it clears itself when that task enters
	// a done or dropped lane.
	WaitTask WaitKind = "task"
	// WaitPerson waits on a person (no user: any member).
	WaitPerson WaitKind = "person"
	// WaitCondition waits on a condition written as text.
	WaitCondition WaitKind = "condition"
	// WaitAttempts is written when a role failed MaxFailedAttempts times in a
	// row; clearing it is what unblocks the role.
	WaitAttempts WaitKind = "attempts"
)

// AllWaitKinds is every WaitKind.
var AllWaitKinds = []WaitKind{WaitTask, WaitPerson, WaitCondition, WaitAttempts}

// HolderKind is who holds a claim.
type HolderKind string

// HolderKind values.
const (
	// HolderPerson's claim has no expiry.
	HolderPerson HolderKind = "person"
	// HolderRun's claim lapses at its lease unless renewed.
	HolderRun HolderKind = "run"
)

// AllHolderKinds is every HolderKind.
var AllHolderKinds = []HolderKind{HolderPerson, HolderRun}

// ClaimState is where a claim stands.
type ClaimState string

// ClaimState values.
const (
	ClaimActive   ClaimState = "active"
	ClaimDone     ClaimState = "done"
	ClaimFailed   ClaimState = "failed"
	ClaimReleased ClaimState = "released"
	// ClaimLapsed is a claim whose lease ran out.
	ClaimLapsed ClaimState = "lapsed"
)

// AllClaimStates is every ClaimState.
var AllClaimStates = []ClaimState{ClaimActive, ClaimDone, ClaimFailed, ClaimReleased, ClaimLapsed}

// ClaimRunState is what the run holding an active claim is doing. "" is
// unknown: a person's claim, an ended one, a run the actor may not read, or a
// run whose row does not say.
type ClaimRunState string

// ClaimRunState values.
const (
	// ClaimRunWorking is a run that is going, or queued to.
	ClaimRunWorking ClaimRunState = "working"
	// ClaimRunChatWaitingForInput is a run that is going while some thread of
	// its chat, not necessarily the one on the task, waits for a person's
	// answer or approval.
	ClaimRunChatWaitingForInput ClaimRunState = "chat_waiting_for_input"
	// ClaimRunStopped is a run that is paused, or has ended and still holds
	// the claim.
	ClaimRunStopped ClaimRunState = "stopped"
)

// LinkKind is what a link points at.
type LinkKind string

// LinkKind values.
const (
	LinkChat        LinkKind = "chat"
	LinkRun         LinkKind = "run"
	LinkPullRequest LinkKind = "pull_request"
	LinkRelease     LinkKind = "release"
	LinkErrorIssue  LinkKind = "error_issue"
	LinkGitHubIssue LinkKind = "github_issue"
	LinkLinearIssue LinkKind = "linear_issue"
	LinkTask        LinkKind = "task"
	LinkURL         LinkKind = "url"
)

// AllLinkKinds is every LinkKind.
var AllLinkKinds = []LinkKind{LinkChat, LinkRun, LinkPullRequest, LinkRelease, LinkErrorIssue, LinkGitHubIssue, LinkLinearIssue, LinkTask, LinkURL}

// LinkStatus is a linked pull request's state, read when the link is read;
// "" is unknown.
type LinkStatus string

// LinkStatus values.
const (
	LinkStatusUnknown LinkStatus = ""
	LinkStatusOpen    LinkStatus = "open"
	LinkStatusDraft   LinkStatus = "draft"
	LinkStatusClosed  LinkStatus = "closed"
	LinkStatusMerged  LinkStatus = "merged"
)

// EventType is what a work_events row records.
type EventType string

// EventType values.
const (
	EventTaskCreated        EventType = "task.created"
	EventTaskUpdated        EventType = "task.updated"
	EventTaskLaneChanged    EventType = "task.lane_changed"
	EventTaskAssigned       EventType = "task.assigned"
	EventTaskWaitingChanged EventType = "task.waiting_changed"
	EventTaskCommented      EventType = "task.commented"
	EventTaskLinked         EventType = "task.linked"
	EventTaskUnlinked       EventType = "task.unlinked"
	EventTaskClaimed        EventType = "task.claimed"
	EventTaskClaimFinished  EventType = "task.claim_finished"
	EventTaskClaimReleased  EventType = "task.claim_released"
	EventTaskClaimFailed    EventType = "task.claim_failed"
	EventGoalCreated        EventType = "goal.created"
	EventGoalUpdated        EventType = "goal.updated"
	EventGoalCommented      EventType = "goal.commented"
	EventGoalLinked         EventType = "goal.linked"
	EventGoalUnlinked       EventType = "goal.unlinked"
	EventLaneCreated        EventType = "lane.created"
	EventLaneUpdated        EventType = "lane.updated"
	EventLaneDeleted        EventType = "lane.deleted"
	EventLaneReordered      EventType = "lane.reordered"
	EventTagCreated         EventType = "tag.created"
	EventTagUpdated         EventType = "tag.updated"
	EventTagDeleted         EventType = "tag.deleted"
)

// AllEventTypes is every EventType.
var AllEventTypes = []EventType{
	EventTaskCreated, EventTaskUpdated, EventTaskLaneChanged, EventTaskAssigned, EventTaskWaitingChanged, EventTaskCommented,
	EventTaskLinked, EventTaskUnlinked, EventTaskClaimed, EventTaskClaimFinished, EventTaskClaimReleased, EventTaskClaimFailed,
	EventGoalCreated, EventGoalUpdated, EventGoalCommented, EventGoalLinked, EventGoalUnlinked,
	EventLaneCreated, EventLaneUpdated, EventLaneDeleted, EventLaneReordered,
	EventTagCreated, EventTagUpdated, EventTagDeleted,
}

// The roles workflows use. Any slug is a role.
const (
	RoleBuild  = "build"
	RoleReview = "review"
	RoleFix    = "fix"
	RoleShip   = "ship"
)

const (
	// DefaultLease is how long a run's claim holds without being renewed.
	//
	// It outlasts an unattended run's whole self-resume ladder
	// (workflow/runtime selfPauseBackoff: 33 minutes of waits). The run's
	// row is active only while each retried step runs, which the claim sweep
	// can miss every time, so the claim must hold from before the first
	// rung until the run recovers or ends failed, and with
	// PausedReleaseMargin to spare. Releasing it sooner would leave the
	// failure uncounted. A test in workflow/runtime holds the two together.
	DefaultLease = 45 * time.Minute
	// PausedReleaseMargin is how long before its lease ends the sweep
	// releases a paused run's claim: several passes, so that missed ones do
	// not leave it to lapse, which would count as a failed attempt.
	PausedReleaseMargin = 5 * time.Minute
	// MaxFailedAttempts failed or lapsed claims in a row on one (task, role)
	// set the task waiting on a person.
	MaxFailedAttempts = 3
	// MaxDepth is how deep goals and tags nest.
	MaxDepth = 5
	// DefaultPageSize and MaxPageSize bound a page of any list.
	DefaultPageSize = 50
	MaxPageSize     = 200
)

// What an organization may hold. MaxTags, MaxOpenGoals, MaxLinks and
// MaxOpenWaits are where agents stop; people may go on to PeopleHeadroom times
// as many, so agents never use a person's room.
const (
	// MaxLanes is the lanes of a board, which only people change.
	MaxLanes = 50
	// MaxTags is the organization's tags.
	MaxTags = 500
	// MaxOpenGoals is the organization's goals that are not closed.
	MaxOpenGoals = 1000
	// MaxLinks is the links of one task or goal.
	MaxLinks = 200
	// MaxOpenWaits is the open waits of one task.
	MaxOpenWaits = 50
	// PeopleHeadroom multiplies the four above for a person.
	PeopleHeadroom = 2

	// MaxAgentComments is the comments by agents on one task or goal. A
	// person's comments are not limited.
	MaxAgentComments = 500
	// MaxAgentTriageTasks is the tasks agents created that are in a triage
	// lane. Accepting or dropping one makes room; a person's filing is not
	// limited.
	MaxAgentTriageTasks = 500
	// MaxAgentTasks is the task number past which agents create no more.
	// Numbers are never reused.
	MaxAgentTasks = 100_000
)

// Author is who wrote or did something. A run is never named: its id is a
// link to a chat the reader may not be allowed to see.
type Author struct {
	Kind   ActorKind
	UserID string
	// WorkflowName is the agent's workflow, on waits and comments.
	WorkflowName string
}

// Lane is a board column.
type Lane struct {
	ID       string
	Name     string
	Category Category
	Position int32
}

// Assignee is who is accountable for a task. A claim never sets it, and it
// never sets a claim.
type Assignee struct {
	Kind AssigneeKind
	ID   string
}

// ProjectRef is a project a task concerns. Private: the actor may not read
// it, and ID is empty.
type ProjectRef struct {
	ID      string
	Private bool
}

// Task is one result someone can check.
type Task struct {
	ID          string
	Number      int64
	Title       string
	Description string
	DoneWhen    string
	LaneID      string
	Category    Category
	Position    float64
	Priority    Priority
	GoalID      string
	Assignee    *Assignee
	TagIDs      []string
	Projects    []ProjectRef
	Source      Source
	SourceRef   string
	SourceURL   string
	CreatedBy   Author
	Version     int32
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// OpenWaits is what the task waits on: it is waiting while any is open.
	OpenWaits []Wait
	// ActiveClaims is who is working on it now.
	ActiveClaims []Claim
}

// TaskRef is a task, compactly.
type TaskRef struct {
	ID       string
	Number   int64
	Title    string
	Priority Priority
	LaneID   string
	Category Category
	GoalID   string
	Assignee *Assignee
}

// Wait is one thing a task waits on.
type Wait struct {
	ID     string
	TaskID string
	// Task is the waiting task, in ListWaits.
	Task *TaskRef
	Kind WaitKind
	// OnTask is the task waited on (WaitTask).
	OnTask *TaskRef
	// OnUserID is who is asked (WaitPerson, WaitAttempts); "" is any member.
	OnUserID string
	// Role is the blocked role (WaitAttempts).
	Role      string
	Note      string
	CreatedBy Author
	CreatedAt time.Time
	ClearedAt *time.Time
	ClearedBy *Author
	// FailureCount and FailureReasons (newest first, at most
	// MaxFailedAttempts) say why a WaitAttempts was written.
	FailureCount   int32
	FailureReasons []string
}

// Claim is a run (or person) working on a task.
type Claim struct {
	ID     string
	TaskID string
	// Task is the claimed task, in ListClaims.
	Task       *TaskRef
	Role       string
	HolderKind HolderKind
	// UserID is the person who holds it, or whose run holds it.
	UserID string
	// WorkflowName is the holding run's workflow.
	WorkflowName string
	// RunID is the holding chat's root run id (Actor.RunID). RunID and
	// ChatID are empty, and Private true, when the actor may not read the
	// run's chat.
	RunID   string
	ChatID  string
	Private bool
	Fence   int64
	State   ClaimState
	Reason  string
	// RunState is what the holding run was doing when this was read.
	RunState ClaimRunState
	// LeaseUntil is when a run's claim lapses unless renewed.
	LeaseUntil *time.Time
	CreatedAt  time.Time
	EndedAt    *time.Time
}

// Goal is an outcome that takes several tasks.
type Goal struct {
	ID          string
	Title       string
	Description string
	DoneWhen    string
	OwnerUserID string
	// DueOn is YYYY-MM-DD, or "".
	DueOn        string
	ParentGoalID string
	// ClosedAt is set by a person; a goal never closes itself.
	ClosedAt  *time.Time
	Version   int32
	TagIDs    []string
	CreatedBy Author
	CreatedAt time.Time
	UpdatedAt time.Time
	// TasksDone of TasksTotal: the goal's and its descendants' tasks, dropped
	// ones counted in neither.
	TasksDone  int32
	TasksTotal int32
}

// Tag is a label on a task or goal.
type Tag struct {
	ID          string
	Name        string
	ParentTagID string
	Color       string
}

// Link points from a task or goal at something. A Private link carries only
// its kind: no ref, URL, title or status.
type Link struct {
	ID        string
	TaskID    string
	GoalID    string
	Kind      LinkKind
	Ref       string
	URL       string
	Title     string
	Private   bool
	Status    LinkStatus
	CreatedBy Author
	CreatedAt time.Time
}

// Comment is a comment on a task or goal. Its body is untrusted text when a
// workflow or a model reads it.
type Comment struct {
	ID        string
	TaskID    string
	GoalID    string
	Author    Author
	Body      string
	CreatedAt time.Time
}

// Event is one change.
type Event struct {
	ID         string
	TaskID     string
	GoalID     string
	Type       EventType
	Actor      Author
	Data       map[string]any
	OccurredAt time.Time
}

// PageInput pages a list. PageSize 0 is DefaultPageSize.
type PageInput struct {
	PageSize  int32
	PageToken string
}

// PageResult is where a page stands: the next one's token ("" at the end) and
// how many rows match in all.
type PageResult struct {
	NextPageToken string
	TotalCount    int32
}

// TaskFilter narrows tasks. Every set field must match.
type TaskFilter struct {
	LaneIDs    []string
	Categories []Category
	// GoalID and TagID include their descendants.
	GoalID string
	TagID  string
	// DirectGoalOnly leaves GoalID's descendants out; it needs GoalID.
	DirectGoalOnly bool
	// Assignee matches its kind, and its ID when set.
	Assignee   *Assignee
	Unassigned bool
	// ProjectIDs: tasks naming any of them; empty is no filter. The actor
	// must be able to read every one.
	ProjectIDs []string
	// Waiting: with (true) or without (false) an open wait.
	Waiting *bool
	// WaitingOnUserID: tasks with an open wait that asks this user, waits
	// that ask any member included.
	WaitingOnUserID string
	// Claimed: with (true) or without (false) an active claim.
	Claimed       *bool
	CreatedByKind ActorKind
	// Search matches the title.
	Search string
}

// ListTasksInput lists tasks by (priority, position, number): claim order.
type ListTasksInput struct {
	Filter TaskFilter
	Page   PageInput
}

// TaskPage is a page of tasks.
type TaskPage struct {
	Tasks []Task
	PageResult
}

// GetTaskInput names a task by id or number.
type GetTaskInput struct {
	TaskID string
	Number int64
}

// TaskDetail is a task with what hangs off it. Comments are the newest, oldest
// first; CommentCount is all of them.
type TaskDetail struct {
	Task         Task
	Links        []Link
	Comments     []Comment
	CommentCount int32
	// Claims is the newest claims, ended ones included, newest first.
	Claims []Claim
}

// CreateTaskInput creates a task. An agent's starts in the first triage lane
// whatever LaneID says.
type CreateTaskInput struct {
	Title       string
	Description string
	DoneWhen    string
	// LaneID "" is the first triage lane.
	LaneID     string
	Priority   Priority
	GoalID     string
	Assignee   *Assignee
	TagIDs     []string
	ProjectIDs []string
}

// UpdateTaskInput changes the fields that are set, if the task is still at
// ExpectedVersion.
type UpdateTaskInput struct {
	TaskID          string
	ExpectedVersion int32
	Title           *string
	Description     *string
	DoneWhen        *string
	Priority        *Priority
	// GoalID "" takes the task out of its goal.
	GoalID *string
	// Assignee with an empty Kind unassigns.
	Assignee *Assignee
	// TagIDs replaces the tags.
	TagIDs *[]string
	// ProjectIDs replaces the projects the actor may read; the others stay.
	ProjectIDs *[]string
}

// MoveTaskInput moves a task to a lane and a place among its tasks of equal
// priority: before or after another task of the lane, else last.
type MoveTaskInput struct {
	TaskID          string
	ExpectedVersion int32
	LaneID          string
	BeforeTaskID    string
	AfterTaskID     string
	// Fence, when set by a run, must be that of an active claim it holds on
	// the task. Set or not, a run whose claim on the task lapsed, was given
	// back or was replaced is refused (ErrStaleClaim).
	Fence int64
}

// CreateLaneInput adds a lane after the others.
type CreateLaneInput struct {
	Name     string
	Category Category
}

// UpdateLaneInput renames a lane or changes its category.
type UpdateLaneInput struct {
	LaneID   string
	Name     *string
	Category *Category
}

// DeleteLaneInput removes a lane; MoveToLaneID takes its tasks and is
// required when it has any.
type DeleteLaneInput struct {
	LaneID       string
	MoveToLaneID string
}

// CreateTagInput adds a tag.
type CreateTagInput struct {
	Name        string
	ParentTagID string
	Color       string
}

// UpdateTagInput changes the fields that are set. ParentTagID "" makes it a
// root tag.
type UpdateTagInput struct {
	TagID       string
	Name        *string
	ParentTagID *string
	Color       *string
}

// ListGoalsInput lists goals, oldest first.
type ListGoalsInput struct {
	IncludeClosed bool
	// TagID includes its descendants.
	TagID string
	Page  PageInput
}

// GoalPage is a page of goals.
type GoalPage struct {
	Goals []Goal
	PageResult
}

// GoalDetail is a goal with its links and newest comments.
type GoalDetail struct {
	Goal         Goal
	Links        []Link
	Comments     []Comment
	CommentCount int32
}

// CreateGoalInput creates a goal.
type CreateGoalInput struct {
	Title        string
	Description  string
	DoneWhen     string
	OwnerUserID  string
	DueOn        string
	ParentGoalID string
	TagIDs       []string
}

// UpdateGoalInput changes the fields that are set, if the goal is still at
// ExpectedVersion. "" clears OwnerUserID, DueOn and ParentGoalID.
type UpdateGoalInput struct {
	GoalID          string
	ExpectedVersion int32
	Title           *string
	Description     *string
	DoneWhen        *string
	OwnerUserID     *string
	DueOn           *string
	ParentGoalID    *string
	// Closed closes or reopens the goal: a person only.
	Closed *bool
	TagIDs *[]string
}

// WaitScope picks whose open waits ListWaits returns.
type WaitScope int

// WaitScope values.
const (
	// WaitsAll is every open wait.
	WaitsAll WaitScope = iota
	// WaitsMine asks the actor: naming them, or asking any member.
	WaitsMine
	// WaitsOthers is the waits of tasks that ask nothing of the actor.
	WaitsOthers
)

// ListWaitsInput lists open waits, in their tasks' claim order.
type ListWaitsInput struct {
	Scope WaitScope
	Page  PageInput
}

// WaitPage is a page of waits. TaskCount is how many tasks the matching waits
// are on.
type WaitPage struct {
	Waits     []Wait
	TaskCount int32
	PageResult
}

// AddWaitInput sets a task waiting.
type AddWaitInput struct {
	TaskID string
	// Kind is WaitTask, WaitPerson or WaitCondition.
	Kind     WaitKind
	OnTaskID string
	OnUserID string
	Note     string
}

// AnswerWaitInput comments on the waiting task and clears the wait.
type AnswerWaitInput struct {
	WaitID string
	Body   string
}

// ListClaimsInput lists active claims, oldest first.
type ListClaimsInput struct {
	TaskID string
	Page   PageInput
}

// ClaimPage is a page of claims.
type ClaimPage struct {
	Claims []Claim
	PageResult
}

// ClaimInput claims a role on a task, by the actor's run, or by the actor
// when they are a person.
type ClaimInput struct {
	TaskID string
	Role   string
}

// ClaimNextInput claims the highest-priority claimable task: in a ready lane
// (or Filter's categories), not waiting, with no active claim for Role.
type ClaimNextInput struct {
	Role   string
	Filter TaskFilter
}

// ClaimResult is a claim and the task it is on.
type ClaimResult struct {
	Claim Claim
	Task  Task
	// AlreadyHeld says the holder had this claim before the call: nothing
	// new was taken and the fence is the one it had.
	AlreadyHeld bool
}

// ClaimRef names a claim; Fence is the number it took. A run must give it.
type ClaimRef struct {
	ClaimID string
	Fence   int64
}

// ClaimOutcome is how a claim is closed.
type ClaimOutcome string

// ClaimOutcome values.
const (
	OutcomeDone   ClaimOutcome = "done"
	OutcomeFailed ClaimOutcome = "failed"
	// OutcomeReleased gives it back, no fault.
	OutcomeReleased ClaimOutcome = "released"
)

// FinishClaimInput closes a claim. A person may release any claim of the
// org; done and failed are the holder's.
type FinishClaimInput struct {
	ClaimRef
	Outcome ClaimOutcome
	// Reason is short, for a failure.
	Reason string
}

// RunState is what the claim sweep knows of a claim's run.
//
// A run ends when its turn completes, so the sweep releases its claims then,
// though the chat reuses the same run id for its next turn: the agent claims
// again in that turn.
type RunState int

// RunState values.
const (
	// RunRunning renews the claim.
	RunRunning RunState = iota + 1
	// RunPaused releases it when its lease is nearly over
	// (PausedReleaseMargin). Being paused is not a failed attempt.
	RunPaused
	// RunEnded releases it: the run completed or was cancelled.
	RunEnded
	// RunFailed closes it as failed.
	RunFailed
)

// RunClaim is an active claim held by a run, as the sweep reads it.
type RunClaim struct {
	ID     string
	OrgID  string
	TaskID string
	RunID  string
	Fence  int64
	// LeaseUntil is the lease as listed. A claim its holder has renewed
	// since is not ended on a state read before that.
	LeaseUntil time.Time
}

// AddCommentInput comments on a task or a goal (exactly one).
type AddCommentInput struct {
	TaskID string
	GoalID string
	Body   string
}

// ListCommentsInput lists a task's or goal's comments, oldest first.
type ListCommentsInput struct {
	TaskID string
	GoalID string
	// CommentID narrows the list to that one comment of the subject.
	CommentID string
	Page      PageInput
}

// CommentPage is a page of comments.
type CommentPage struct {
	Comments []Comment
	PageResult
}

// AddLinkInput links a task or a goal (exactly one). Adding the same kind and
// ref again returns the link that is there.
type AddLinkInput struct {
	TaskID string
	GoalID string
	Kind   LinkKind
	Ref    string
	URL    string
	Title  string
}

// ListEventsInput lists history, newest first: a task's, a goal's, or the
// org's when neither is set.
type ListEventsInput struct {
	TaskID string
	GoalID string
	Page   PageInput
}

// EventPage is a page of events.
type EventPage struct {
	Events []Event
	PageResult
}

// Service is the work domain boundary.
type Service interface {
	// GetAccess reports whether the actor may use work at all. A refusal is
	// false with a nil error.
	GetAccess(ctx context.Context, actor Actor) (bool, error)

	// ListLanes is the org's lanes in order, seeded on first use.
	ListLanes(ctx context.Context, actor Actor) ([]Lane, error)
	CreateLane(ctx context.Context, actor Actor, in CreateLaneInput) (Lane, error)
	UpdateLane(ctx context.Context, actor Actor, in UpdateLaneInput) (Lane, error)
	// ReorderLanes sets the order; laneIDs names every lane once.
	ReorderLanes(ctx context.Context, actor Actor, laneIDs []string) ([]Lane, error)
	DeleteLane(ctx context.Context, actor Actor, in DeleteLaneInput) error

	ListTags(ctx context.Context, actor Actor) ([]Tag, error)
	CreateTag(ctx context.Context, actor Actor, in CreateTagInput) (Tag, error)
	UpdateTag(ctx context.Context, actor Actor, in UpdateTagInput) (Tag, error)
	// DeleteTag removes a tag with no child tags from everything that had it.
	DeleteTag(ctx context.Context, actor Actor, tagID string) error

	ListGoals(ctx context.Context, actor Actor, in ListGoalsInput) (GoalPage, error)
	GetGoal(ctx context.Context, actor Actor, goalID string) (GoalDetail, error)
	CreateGoal(ctx context.Context, actor Actor, in CreateGoalInput) (Goal, error)
	UpdateGoal(ctx context.Context, actor Actor, in UpdateGoalInput) (Goal, error)

	ListTasks(ctx context.Context, actor Actor, in ListTasksInput) (TaskPage, error)
	GetTask(ctx context.Context, actor Actor, in GetTaskInput) (TaskDetail, error)
	CreateTask(ctx context.Context, actor Actor, in CreateTaskInput) (Task, error)
	UpdateTask(ctx context.Context, actor Actor, in UpdateTaskInput) (Task, error)
	// MoveTask moves a task. A run whose claim on it lapsed or was replaced
	// is refused (ErrStaleClaim, naming the holder).
	MoveTask(ctx context.Context, actor Actor, in MoveTaskInput) (Task, error)

	ListWaits(ctx context.Context, actor Actor, in ListWaitsInput) (WaitPage, error)
	AddWait(ctx context.Context, actor Actor, in AddWaitInput) (Wait, error)
	// ClearWait clears a wait. A wait on a person or on failed attempts is a
	// person's to clear; clearing the latter unblocks its role.
	ClearWait(ctx context.Context, actor Actor, waitID string) (Wait, error)
	// AnswerWait comments and clears in one transaction.
	AnswerWait(ctx context.Context, actor Actor, in AnswerWaitInput) (Wait, Comment, error)
	// TakeOverWait is a person taking a blocked task themselves: the attempts
	// wait cleared, the task assigned to them and the role claimed for them,
	// in one transaction.
	TakeOverWait(ctx context.Context, actor Actor, waitID string) (ClaimResult, error)

	ListClaims(ctx context.Context, actor Actor, in ListClaimsInput) (ClaimPage, error)
	// Claim claims a role on a task. Asking again for a role the holder has
	// returns that claim. A run may not newly claim build, fix or ship on a
	// task in a triage lane (ErrTriage), MayAccept or not: it is accepted by
	// moving it first. A person may.
	Claim(ctx context.Context, actor Actor, in ClaimInput) (ClaimResult, error)
	// ClaimNext claims the next claimable task, or returns nil when there is
	// none. Concurrent calls never get the same task. For a run claiming
	// build, fix or ship, a task in triage is not claimable, whatever
	// categories the filter names.
	ClaimNext(ctx context.Context, actor Actor, in ClaimNextInput) (*ClaimResult, error)
	// RenewClaim extends the actor's run's lease.
	RenewClaim(ctx context.Context, actor Actor, ref ClaimRef) (Claim, error)
	FinishClaim(ctx context.Context, actor Actor, in FinishClaimInput) (Claim, error)

	AddComment(ctx context.Context, actor Actor, in AddCommentInput) (Comment, error)
	ListComments(ctx context.Context, actor Actor, in ListCommentsInput) (CommentPage, error)
	AddLink(ctx context.Context, actor Actor, in AddLinkInput) (Link, error)
	RemoveLink(ctx context.Context, actor Actor, linkID string) error
	ListEvents(ctx context.Context, actor Actor, in ListEventsInput) (EventPage, error)

	// ListRunClaims pages every org's active run claims by id, for the claim
	// sweep. It takes no actor: it is Reliant's own.
	ListRunClaims(ctx context.Context, afterID string, limit int) ([]RunClaim, error)
	// SweepClaim applies a run's state to its claim. A claim that ended or
	// moved on since it was listed is left alone.
	SweepClaim(ctx context.Context, claim RunClaim, state RunState) error
}

// Gate is the part of featuregate.Gate that this package uses through Deps.Gate:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Gate interface {
	Allowed(ctx context.Context, f featuregate.Feature, userID string, orgID string) (bool, error)
}
