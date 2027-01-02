// Copyright (c) 2025 Reliant Labs

// Package launch is the one door through which a session's root run starts.
//
// Every source that starts work — an interactive chat's first send, a
// scheduled trigger, and later webhooks and buttons — produces an Event and a
// Spec, and Launch turns them into a running session: chat row, root workflow,
// thread, seed messages, the trigger_events row, and the Temporal start.
//
// Continuations are NOT launches. A message to a chat that has already started
// (live, paused, failed, completed) goes through ChatService.SendMessage, which
// never comes here.
//
// The package runs on both the api-server and the worker, so it never reads the
// caller from a request context — the owner is always explicit in the Spec.
// Its errors carry their svcerr kind (each typed error unwraps to one, with the
// underlying cause withheld from the client), so a handler returns them as they
// are and the svcerr interceptor picks the wire code.
//
// See research/TRIGGERS.md.
//
// forge:provided because there are two configurations of one type: the
// worker's NewRunLauncher provider (providers_worker.go) pins through its
// Router, and the chat handler builds its own with its chat pinner and its own
// runs. A single graph node could not be both.
//
//forge:provided
//forge:lint-disable-next-line forge-exclude-contract-multi-impl: the store roles here are consumer-declared seams (catalogpin.Repo, request memo, trigger batch stores and test fakes satisfy them), not alternative Services; a contract.go would add nothing
//forge:exclude-contract: a concrete launcher built by hand with a plain Deps; callers take the narrow roles they need, not a Service interface
package launch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
)

// Event is the uniform envelope every trigger source produces.
type Event struct {
	Kind       core.TriggerEventKind
	TriggerID  string         // stored trigger that fired; "" for ad hoc kinds
	DedupeKey  string         // unique within Kind
	OccurredAt time.Time      // when the source says it happened (scheduled time for a schedule)
	Payload    map[string]any // recorded verbatim on the event row
	// Sender is trigger.sender, as the source authenticated it. Nil for a
	// start a person made themselves.
	Sender *core.TriggerSender
	// Origin is trigger.origin, resolved at intake. nil for a source with no
	// attribution.
	Origin *core.TriggerOrigin
	// Definition is which workflow definition the firing resolved, recorded
	// on its event row. nil for a start that records none.
	Definition *core.TriggerEventDefinition
	// PlacementPriority is a FireTrigger request's own placement priority,
	// recorded on the event row (core.TriggerEvent.PlacementPriority). nil
	// for every other start.
	PlacementPriority *int32
	// PlacementDisk is the disk the firing's workflow asks of a pool member,
	// recorded on the event row (core.TriggerEvent.PlacementDisk): the
	// launched run holds its share from the launch transaction on.
	PlacementDisk *core.PlacementDisk
}

// SeedMessage is one message written to the root thread before the run starts.
type SeedMessage struct {
	Role         reliantv1.MessageRole
	Content      string
	DisplayStyle *reliantv1.DisplayStyle
}

// Spec is what to launch.
type Spec struct {
	GeneralChat bool
	// PhoneChat marks a new chat as one a voice call started
	// (core.Chat.PhoneChat). Ignored for an existing chat.
	PhoneChat   bool
	OwnerUserID string
	ProjectID   string
	WorktreeID  *string // nil → the project's main worktree

	// OrgID is the organization the request acts in by name, already
	// verified (orgs.Named): a new chat belongs to it. A project that has
	// an org decides instead, and naming another org is FailedPrecondition:
	// a chat and its project are in one org. Ignored for an existing chat.
	OrgID string
	// DefaultOrgID is the creator's default org: a new chat's org when the
	// request named none and its project has none. Empty stores no org
	// (see core.Chat.OrgID), as every chat before orgs.
	DefaultOrgID string

	// AppName tags a new chat with the app it is about (core.Chat.AppName):
	// a forge.yaml name the caller already validated. nil tags nothing.
	// Ignored for an existing chat, whose tag was fixed at creation.
	AppName *string

	// ProjectGroupID records the project group a new chat was started on
	// (core.Chat.ProjectGroupID), for display; the caller already resolved
	// the group's members into ProjectID and OnChatCreated. Ignored for an
	// existing chat.
	ProjectGroupID *string

	// EndUserID attributes a new chat, and every run in it, to a Reliant
	// Engine end user (core.Chat.EndUserID; engine_end_users.id): the id
	// endusers.Resolver.Resolve returned for the caller's org, never one a
	// request named unchecked. An end-user session token then reaches the
	// chat and its runs (internal/authz, END USERS). nil attributes nothing.
	// Ignored for an existing chat, whose end user was fixed at creation and
	// is kept when that end user is deleted. A new chat for an end user that
	// is gone by the time it is created is refused.
	EndUserID *string
	// EngineAppID attributes a new chat to the Reliant Engine app (the
	// service-account user) that started it (core.Chat.EngineAppID), for
	// metering. Ignored for an existing chat.
	EngineAppID *string

	// ChatID names an existing PENDING chat to start (a branched chat's first
	// send). Empty creates a new chat.
	ChatID string
	// AnswerHeld starts the pending chat ChatID names on the messages its
	// thread already holds: a branch made at a message nobody answered
	// ("Continue without machine"). No seed message or attachment is required,
	// and none may be given: the message is already there.
	AnswerHeld bool
	// NewChatID is the id for a created chat. Empty means random. Idempotent
	// sources derive it (a schedule uses a name-based UUID of its fire id) so a
	// retried fire cannot create a second chat.
	NewChatID string

	Title       *string
	Workflow    string // "" → the owner's default workflow
	Presets     map[string]string
	Params      map[string]*structpb.Value
	Mode        *string
	Messages    []SeedMessage
	Attachments []string

	// ClientMessageID is the id of the first user message when the client
	// chose it (a canonical UUID). The message is written under it, which is
	// what lets a later send of the same message find it. Empty means a
	// generated id.
	ClientMessageID string

	// CatalogPin is the workflow catalog snapshot (catalogpin.Service.PinProjectCatalog)
	// this launch was decided against: a trigger pins the catalog when it
	// fires, records the definition it read there, and launches on the same
	// snapshot, so admission, inputs and every load of the run read exactly
	// that definition. Empty resolves against the live catalog and pins it
	// when the run first loads.
	CatalogPin string

	// DaemonID is the daemon every tool call in this run executes on. It
	// becomes the chat's ActiveDaemonID, which the launcher injects as
	// inputs.session_daemon_id. Empty leaves daemon selection to the runtime.
	DaemonID string

	// NewChatMachine is the machine the caller placed a new chat on because
	// the request named none (daemonplacement.PlaceNewChat). Unlike DaemonID it
	// is nobody's choice: it applies only while the chat is being created, so a
	// retry never moves a chat an earlier attempt already placed. Empty leaves
	// placement to the Pinner.
	NewChatMachine string

	// NoMachine launches a run that has no machine by design (research/
	// DAEMONLESS_RUNS.md). It becomes the chat's NoMachine, which every
	// activity reads: the run is offered only tools that run without the
	// user's machine, and nothing in it resolves or wakes a daemon. A workflow
	// with a node that cannot run without one (a shell `run`, a
	// `create_worktree`, …) is refused here. Mutually exclusive with DaemonID.
	NoMachine bool

	// MachinePool records that a machine pool placed this run: DaemonID is
	// the member it chose (empty when resuming a launch whose chat is already
	// pinned). It becomes the chat's MachinePoolID, which is how the pool
	// counts its members' live runs, and the run's inputs.machine_pool, so a
	// workflow can address every member (sync-checkouts). Requires DaemonID
	// on a new chat; mutually exclusive with NoMachine.
	MachinePool *PoolPlacement

	// Unattended sets inputs.unattended: no human will answer questions or
	// approvals, so the run must not block on one, and it is withheld the
	// tools tools.UnattendedWithholding names. Launch sets it for every event
	// kind core.TriggerEventKind.Unattended reports, so a caller can add it
	// and never remove it.
	Unattended bool
	// ActingIdentity is who the integration writes of this run speak as
	// (core.ActingIdentityApp: the GitHub App's bot). Empty is the owner. Set
	// from the trigger row by the fire paths; it is recorded on the run's
	// inputs only for an unattended launch, because the bot is an automation's
	// identity and a person's own chat start must never act as it.
	ActingIdentity core.ActingIdentity
	// Automation names the trigger, for the footer on what the bot writes.
	Automation string
	// OrgAccountsOnly is an unattended launch whose trigger is stamped
	// org_only (control-plane docs/design/org-provider-accounts.md §11.3):
	// its run may spend only its org's own sources. Launch resolves the
	// run's model over those sources first, and refuses with
	// *NoOrgAccountError when none serves it, before anything is written.
	// Ignored for an attended launch and for a chat with no org.
	OrgAccountsOnly bool
	// FiringTraceParent is the W3C traceparent of the span that fired this
	// launch, for an unattended one: its run is a trace of its own
	// (runTraceContext), linked to this span instead of parented under it.
	// Empty means the span current when Launch is called, which is the
	// firing span on every fire path that launches inside it; a caller that
	// launches away from its firing (a redrive of a parked event, say) names
	// it here. Ignored for an attended launch, whose run stays in its
	// caller's trace.
	FiringTraceParent string
	// UserJWT is the caller's JWT, carried on the run's execution context so a
	// cloud-daemon chat's first run resolves the control-plane daemon the same
	// way its later runs do. Interactive callers fill it; scheduled fires have
	// none and leave it empty.
	UserJWT string
	// GenerateTitle starts GenerateTitleWorkflow from the first user message.
	GenerateTitle bool
	// GreenfieldProbe marks this start as the chat's first turn of new work.
	// The run — not the launch — then asks the daemon whether the working
	// directory holds code before its first LLM call, and seeds the greenfield
	// guidance when it does not (WorkflowInput.GreenfieldProbe). Ignored for a
	// NoMachine run, which has no directory to ask about.
	GreenfieldProbe bool

	// Guard runs INSIDE the launch transaction, before anything is written, so
	// a check-then-launch decision (a schedule's overlap policy) is serialized
	// with the launch it protects instead of racing it. The ctx carries the
	// transaction: a guard that row-locks something holds the lock until the
	// launch commits or rolls back.
	//
	// A non-empty reason declines the launch: nothing is written and Launch
	// returns *DeclinedError. The guard may run more than once, because the
	// transaction retries on a serialization conflict. Applies to new chats
	// only; resuming an already-recorded launch never consults it.
	Guard func(ctx context.Context) (declineReason string, err error)

	// FollowProject asks for a new chat to be read as its project is
	// (StartChatRequest.start_access). authz.NewChatVisibility decides, in the
	// launch transaction; the chat is private unless every condition holds.
	// Ignored for an existing chat.
	FollowProject bool
	// AttachedProjectIDs are the projects OnChatCreated attaches: a chat
	// follows only when each of them is shared too.
	AttachedProjectIDs []string

	// OnChatCreated runs INSIDE the launch transaction, right after a new
	// chat's row is written and before its run exists, with the row as
	// written (its machine pin decided). It writes what must exist before the
	// chat's first turn — StartChat's attached projects. An error refuses the
	// launch: nothing is written, and Launch returns the error as it is, so a
	// typed refusal reaches the caller unchanged. It may run more than once
	// (the transaction retries). New chats only.
	OnChatCreated func(ctx context.Context, chat *core.Chat) error

	// RecordExecution persists immutable admission identity after Temporal accepts
	// the idempotent start. A failed write is retried, never treated as free capacity.
	RecordExecution func(ctx context.Context, eventID, workflowID, firstRunID string) error
	// PrepareExecution records the immutable workflow ID in the SAME launch
	// transaction, before Temporal may accept it or the activation disappears.
	PrepareExecution func(ctx context.Context, eventID, workflowID string) error
}

// PoolPlacement is the pool a run was placed by, and its members as
// placement saw them.
type PoolPlacement struct {
	ID      string
	Name    string
	Members []PoolMember
}

// PoolMember is one member of a PoolPlacement.
type PoolMember struct {
	ID    string
	Name  string
	State string
}

// Result is what Launch produced.
type Result struct {
	Chat       *db.Chat
	WorkflowID string
	RunID      string
	EventID    string
	// UserMessageID is the stored id of the user message this call saved
	// (the client's id when it named one); empty when it saved none, as a
	// replay or a retry of an earlier start does.
	UserMessageID string
}

// ErrAlreadyLaunched reports that the (Kind, DedupeKey) — or the NewChatID —
// has already launched a run. Match with errors.Is; the concrete
// *AlreadyLaunchedError carries the existing chat id.
var ErrAlreadyLaunched = errors.New("already launched")

// AlreadyLaunchedError is the concrete ErrAlreadyLaunched.
type AlreadyLaunchedError struct {
	ChatID  string
	EventID string
	// ChatDeleted: the chat it launched was deleted for good since.
	ChatDeleted bool
}

func (e *AlreadyLaunchedError) Error() string {
	if e.ChatDeleted {
		return "already launched: its chat was deleted"
	}
	return fmt.Sprintf("already launched: chat %s", e.ChatID)
}

// Is makes errors.Is(err, ErrAlreadyLaunched) match.
func (e *AlreadyLaunchedError) Is(target error) bool { return target == ErrAlreadyLaunched }

// Unwrap makes it an AlreadyExists, with its own text as the client message.
func (e *AlreadyLaunchedError) Unwrap() error { return svcerr.AlreadyExists(e.Error()) }

// ErrClientMessageReused reports that Spec.ClientMessageID already names a
// different message: the same id with other text or attachments. A repeat of
// the same message is not an error; it is answered with the chat it started.
// Its text is what the client reads.
var ErrClientMessageReused = svcerr.AlreadyExists("client_message_id was already used for a different message; use a new id for a new message")

// errEndUserDeleted refuses a new chat for an end user deleted since the
// caller resolved them. Nothing is written.
var errEndUserDeleted = &ValidationError{Kind: ValidationFailedPrecondition,
	Reason: "the end user this run is for was deleted; nothing was started"}

// ErrDeclined reports that Spec.Guard declined the launch. Nothing was
// written. Match with errors.Is; *DeclinedError carries the reason.
var ErrDeclined = errors.New("launch declined")

// DeclinedError is the concrete ErrDeclined.
type DeclinedError struct {
	Reason string
}

func (e *DeclinedError) Error() string { return "launch declined: " + e.Reason }

// Is makes errors.Is(err, ErrDeclined) match.
func (e *DeclinedError) Is(target error) bool { return target == ErrDeclined }

// chatCreatedError carries Spec.OnChatCreated's refusal out of the launch
// transaction, so Launch returns it unchanged instead of as an InternalError.
type chatCreatedError struct{ err error }

func (e *chatCreatedError) Error() string { return e.err.Error() }
func (e *chatCreatedError) Unwrap() error { return e.err }

// ErrorClass implements svcerr.Classed: a guard declining a launch ("waiting
// for workflow capacity") is the system working, never a fault, wherever the
// error surfaces.
func (e *DeclinedError) ErrorClass() svcerr.Class { return svcerr.ClassUser }

// ErrNotPending reports that Spec.ChatID names a chat whose root run has
// already started; the caller should continue it with SendMessage instead.
var ErrNotPending = svcerr.FailedPrecondition("chat has already started; use SendMessage")

// ValidationKind distinguishes "the request is malformed" from "the world is
// not in a state where this request can succeed". Both are validation failures
// that retrying will not fix, but they are different wire codes, and a handler
// must not have to pattern-match the message text to tell them apart.
type ValidationKind int

const (
	// ValidationInvalidArgument is a malformed Spec: a missing project id,
	// a dotted param key, inputs that do not satisfy the workflow schema.
	// Handlers map it to InvalidArgument.
	ValidationInvalidArgument ValidationKind = iota
	// ValidationFailedPrecondition is a well-formed Spec against a world that
	// cannot host it: a workflow whose tree does not validate, a project with
	// no main worktree. Handlers map it to FailedPrecondition.
	ValidationFailedPrecondition
)

// ValidationError reports a Spec that can never launch as written — an unknown
// workflow, a missing required input, an unavailable model. Retrying will not
// help. It is an InvalidArgument or a FailedPrecondition per Kind, reading
// Reason; the schedule fire path records it as a failed event without
// retrying.
type ValidationError struct {
	Kind   ValidationKind
	Reason string
	Err    error
}

func (e *ValidationError) Error() string {
	if e.Err != nil {
		return e.Reason + ": " + e.Err.Error()
	}
	return e.Reason
}

// Unwrap is the svcerr kind the client reads, Reason as its message; Err is
// the withheld cause, still reachable by errors.Is and errors.As.
func (e *ValidationError) Unwrap() error {
	kind := svcerr.InvalidArgument(e.Reason)
	if e.Kind == ValidationFailedPrecondition {
		kind = svcerr.FailedPrecondition(e.Reason)
	}
	return svcerr.WithCause(kind, e.Err)
}

// ErrNotFound reports that the project, worktree or chat named in the Spec does
// not exist or does not belong to the owner.
var ErrNotFound = errors.New("not found")

// NotFoundError is the concrete ErrNotFound. Reason is the message a handler
// surfaces; it deliberately does not disclose whether the row is absent or
// merely owned by someone else.
type NotFoundError struct {
	Reason string
	Err    error
}

func (e *NotFoundError) Error() string {
	if e.Err != nil {
		return e.Reason + ": " + e.Err.Error()
	}
	return e.Reason
}

// Unwrap is a NotFound reading Reason; Err is the withheld cause.
func (e *NotFoundError) Unwrap() error {
	return svcerr.WithCause(svcerr.WithMessage(svcerr.ErrNotFound, e.Reason), e.Err)
}

// Is makes errors.Is(err, ErrNotFound) match.
func (e *NotFoundError) Is(target error) bool { return target == ErrNotFound }

// OwnerLeftOrg reports whether a launch was refused because its owner is no
// longer a live member of the org the launch acts in: the project lookup's
// authz.ErrNotOrgMember, or a refusal carrying the not_org_member reason. It
// is an answer, so an unattended launch may act on it for good (a trigger
// pauses). A membership check that failed is never this: the launch returns
// ErrInternal, retryably.
func OwnerLeftOrg(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, authz.ErrNotOrgMember) {
		return true
	}
	return svcerr.IsPermissionDenied(err) && svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader) == orgs.ReasonNotOrgMember
}

// ReasonNoOrgAccount is the svcerr reason of a NoOrgAccountError.
const ReasonNoOrgAccount = "no_org_account"

// ErrNoOrgAccount reports that a Spec.OrgAccountsOnly launch was refused
// because none of its org's own sources serves the run's model (§11.4, I5).
// Nothing was written. It is an answer, not a fault: the caller records it,
// and never retries the launch on a personal account. Match with errors.Is;
// *NoOrgAccountError carries the model.
var ErrNoOrgAccount = errors.New(ReasonNoOrgAccount)

// NoOrgAccountError is the concrete ErrNoOrgAccount.
type NoOrgAccountError struct {
	// Model is the run's model as its inputs name it ("claude-opus-4-6",
	// a tag), for the message.
	Model string
}

func (e *NoOrgAccountError) Error() string {
	return fmt.Sprintf("none of the organization's own AI accounts can run %s", e.Model)
}

// Is makes errors.Is(err, ErrNoOrgAccount) match.
func (e *NoOrgAccountError) Is(target error) bool { return target == ErrNoOrgAccount }

// Unwrap is a FailedPrecondition with the no_org_account reason.
func (e *NoOrgAccountError) Unwrap() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(e.Error()), ReasonNoOrgAccount)
}

// ErrInternal reports that the launch failed for a reason the caller cannot
// act on — a failed transaction, a Temporal start that was refused, a chat that
// committed but could not be read back.
var ErrInternal = errors.New("internal")

// InternalError is the concrete ErrInternal. Reason is the message the client
// reads; Err is the detail, which stays in the logs rather than on the wire.
type InternalError struct {
	Reason string
	Err    error
}

func (e *InternalError) Error() string {
	if e.Err != nil {
		return e.Reason + ": " + e.Err.Error()
	}
	return e.Reason
}

// Unwrap is an Internal reading Reason; Err is the withheld cause, which the
// observe interceptor logs.
func (e *InternalError) Unwrap() error { return svcerr.WithCause(svcerr.Internal(e.Reason), e.Err) }

// Is makes errors.Is(err, ErrInternal) match.
func (e *InternalError) Is(target error) bool { return target == ErrInternal }

// The Launcher reads and writes through these role interfaces instead of one
// whole repository, so each dependency of a launch is visible here and a
// fake implements only what a test exercises. Production's Store is the row
// and catalog reads (rowreads.Repo) joined with the catalog pins
// (catalogpin.Repo).

var (
	_ Store         = catalogpin.Repo{}
	_ ThreadCreator = (*threads.Service)(nil)
)
