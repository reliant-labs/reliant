// forge:deps — consumer-declared interfaces for this package's Deps.
// Copyright (c) 2025 Reliant Labs

package launch

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"github.com/reliant-labs/reliant/internal/chatselection"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/threads"
)

// TaskQueue names the Temporal task queue runs execute on. A workflow-engine
// constant the caller passes (workflow.SharedTaskQueue), not deployment
// configuration, so it is a named type rather than a bare string.
type TaskQueue string

// Deps is what a Launcher is built from. Plain Deps, not a forge contract
// package: it is built by hand by the worker provider and the chat handler.
type Deps struct {
	// Store is everything a launch reads and writes in the database.
	Store Store
	// Locks takes the owner's org lock in the launch transaction. Required
	// beside Store.
	Locks OrgLocks
	// Messages saves a launch's seed messages inside its transaction.
	Messages MessageWriter
	// Chats reads the chat a launch starts, re-reads and reports on.
	Chats ChatReader
	// MachineBinding pins a pending chat to the selected machine in its launch transaction.
	// If omitted, a launch requiring a binding fails closed.
	//
	// forge:optional-dep
	MachineBinding MachineBinding
	// TriggerEvents is the trigger_events ledger a launch dedupes against and
	// attaches its chat to (store.TriggerEventExtStore).
	TriggerEvents TriggerEventStore
	// Workflows reads the root workflow row a launch starts.
	Workflows WorkflowLoader
	// Worktrees reads the worktree a chat runs in.
	Worktrees WorktreeReader
	// Installs is each machine's checkout of a project (project_daemons) and
	// the machine records behind it: a chat's main checkout is its machine's,
	// never projects.path. daemonplacement.Records satisfies it.
	Installs daemonplacement.Installs
	// ProjectRows reads the project row of an already-authorized chat.
	ProjectRows ProjectReader
	// Projects reads the project a launch runs in, only when its owner may
	// write it (owner and org decided together: projectaccess).
	Projects projectaccess.Service
	// Selections is the chat selection store: the layer between a chat's
	// presets and a send's params, and where a start records its first choice.
	// store.ChatSelectionExtStore satisfies it.
	Selections chatselection.Store
	// Threads creates the root workflow and its thread inside the launch
	// transaction.
	Threads ThreadCreator
	// Temporal starts the run.
	Temporal TemporalStarter
	// Runs writes the run ids back onto the chat once Temporal accepted the
	// start.
	Runs RunRecorder
	// TaskQueue is the queue runs execute on: workflow.SharedTaskQueue.
	TaskQueue TaskQueue
	// Pinner pins an unpinned chat to a machine before its run starts. Nil
	// pins nothing: the chat runs wherever default resolution points on each
	// call.
	Pinner ChatPinner
	// ChatFollow is the switch that lets a new chat follow its project
	// (chat_follow.enabled). nil is off.
	//
	// forge:optional-dep
	ChatFollow *configv1.ChatFollowConfig
	// Follow reads and locks the projects such a chat is decided from
	// (store.ShareEventExtStore). Without one, every new chat is private: the
	// worker's launchers have none, because nothing they start is a person's
	// chat start.
	//
	// forge:optional-dep
	Follow ProjectFollowLocks
}

// ProjectFollowLocks reads which projects are shared, holding their rows
// until the transaction ends. store.ShareEventExtStore satisfies it.
type ProjectFollowLocks interface {
	LockSharedProjects(ctx context.Context, projectIDs []string) ([]*core.Project, error)
}

// WorkflowLoader reads a launch's root workflow row by id; inside the launch
// transaction it joins it (the ctx carries the tx). It also reads what an
// existing chat is held for. store.WorkflowExtStore satisfies it.
type WorkflowLoader interface {
	LoadWorkflow(ctx context.Context, id string) (*db.Workflow, error)
	ListChatHolds(ctx context.Context, chatID string) ([]core.ChatHold, error)
}

// WorktreeReader reads the worktree a chat runs in by id.
// store.WorktreeExtStore satisfies it.
type WorktreeReader interface {
	GetWorktree(ctx context.Context, id string) (*db.Worktree, error)
}

// ProjectReader reads a project row by id, with no owner check: the chat it
// is read for was already authorized. store.ProjectExtStore satisfies it.
type ProjectReader interface {
	GetProject(ctx context.Context, id string) (*db.Project, error)
}

// ChatReader reads a chat with its computed state, inside a launch
// transaction when ctx carries one. store.ChatsWithActivityExtStore satisfies
// it.
type ChatReader interface {
	GetChat(ctx context.Context, id string) (*db.Chat, error)
}

// MachineBinding updates the active daemon in the caller's transaction.
// store.ChatExtStore satisfies it.
type MachineBinding interface {
	UpdateChatActiveDaemon(ctx context.Context, chatID string, daemonID *string) error
}

// OrgLocks takes the owner's org lock a launch holds. locks.Service satisfies
// it.
type OrgLocks interface {
	// LockUserOrgsShared takes the owner's org lock, shared, for the
	// launch's transaction, before any row lock, and re-checks the orgs a new
	// chat's org was decided from (db.ErrOrgChanged when a backfill changed
	// one). Shared: the owner's other launches hold it beside this one, while
	// the backfill, a move and every exclusive holder are still kept out
	// (store.LockUserOrgsShared).
	LockUserOrgsShared(ctx context.Context, userID string, reads ...db.OrgRead) error
}

// ChatWriter creates and updates the chat a launch materializes.
type ChatWriter interface {
	CreateChat(ctx context.Context, chat *db.Chat) error
	// HoldEndUser keeps the end user a new chat is created for from being
	// deleted until the transaction ends; false means it is already gone.
	HoldEndUser(ctx context.Context, endUserID string) (bool, error)
	UpdateChat(ctx context.Context, chat *db.Chat) error
	CountMessagesInChat(ctx context.Context, chatID string) (int, error)
	CreateUserUpdate(ctx context.Context, update *db.UserUpdate) error
}

// MessageWriter saves a launch's seed messages to the chat's main thread, in
// the launch transaction ctx carries. messagewrite.Service satisfies it.
type MessageWriter interface {
	SaveMessageToThread(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32) (*db.Message, error)
	// SaveMessageToThreadOnce saves under a caller-chosen id at most once:
	// when a row already holds messageID it writes nothing and returns
	// created=false with a nil message.
	SaveMessageToThreadOnce(ctx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachmentIDs []string, displayStyle *int32, messageID string) (msg *db.Message, created bool, err error)
}

// TriggerEventStore is the trigger_events ledger a launch dedupes against.
// store.TriggerEventExtStore satisfies it.
type TriggerEventStore interface {
	// InsertTriggerEventIfAbsent records a firing; created is false when one
	// for (kind, dedupe key) already exists.
	InsertTriggerEventIfAbsent(ctx context.Context, ev *core.TriggerEvent) (created bool, err error)
	GetTriggerEventByDedupe(ctx context.Context, kind core.TriggerEventKind, dedupeKey string) (*core.TriggerEvent, error)
	UpdateTriggerEventOutcome(ctx context.Context, id string, outcome core.TriggerEventOutcome, detail string, chatID *string) error
	UpdateTriggerEventPayload(ctx context.Context, id string, payload map[string]any) error
	// ClaimPendingTriggerEvent adopts an inbound event a receiver recorded
	// as pending; claimed=false means another launch got it first.
	ClaimPendingTriggerEvent(ctx context.Context, id string, payload map[string]any, def *core.TriggerEventDefinition) (claimed bool, err error)
}

// WorkflowStore is the root workflow row a launch starts.
type WorkflowStore interface {
	CompareAndSwapWorkflowStatus(ctx context.Context, id string, newStatus, expectedStatus db.WorkflowStatus) (bool, error)
	UpdateWorkflowName(ctx context.Context, id string, workflowName string) error
	// MarkWorkflowStartFailed records a failed Temporal start on a PENDING
	// root; ClaimWorkflowStart clears it before a retry, and false means the
	// root left PENDING, so the start is no longer the caller's to make.
	MarkWorkflowStartFailed(ctx context.Context, id string) (bool, error)
	ClaimWorkflowStart(ctx context.Context, id string) (bool, error)
}

// WorkflowProvenanceReader and MachineNamer are the reads a trigger's
// definition is attributed with (triggers.describeDefinition asks its store
// for them by assertion): which machine synced the file, and that machine's
// name. The per-request resolver (requestResolver) serves both, memoized,
// when the store it wraps does (#2283).
type WorkflowProvenanceReader interface {
	ProjectWorkflowProvenance(ctx context.Context, projectID string) ([]projectconfig.WorkflowProvenance, error)
}

// MachineNamer names a machine for display: see WorkflowProvenanceReader.
type MachineNamer interface {
	MachineDisplayName(ctx context.Context, daemonID string) string
}

// WorkflowResolver looks up the workflow definition and presets a spec names.
type WorkflowResolver interface {
	GetWorkflowDraftBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error)
	GetUsableWorkflowBySlug(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error)
	GetPresetBySlug(ctx context.Context, userID, slug string) (*db.Preset, error)
	GetPresetBySlugAndProject(ctx context.Context, userID, slug, projectID string) (*db.Preset, error)
	// One column each, never the whole project config record: see
	// catalogreads.Catalog.GetProjectWorkflowsJSON.
	GetProjectWorkflowsJSON(ctx context.Context, projectID string) (*string, error)
	GetProjectPresetsJSON(ctx context.Context, projectID string) (*string, error)
	// One machine's own synced catalog (workflowsource.MachineStore), which a
	// trigger's run on that machine resolves against; synced is false when
	// the machine has never synced the project.
	GetProjectMachineWorkflowsJSON(ctx context.Context, projectID, daemonID string) (workflows *string, synced bool, err error)
	GetProjectMachinePresetsJSON(ctx context.Context, projectID, daemonID string) (presets *string, synced bool, err error)
	// WorkflowSourceDiagnostic (workflowsource.SourceDiagnostics) says, on a
	// miss, which machine provides the workflow and at which path.
	WorkflowSourceDiagnostic(ctx context.Context, projectID, daemonID, ref string) (string, error)
	// GetPinnedProjectCatalog reads the catalog a pinned scope resolves
	// against (workflowsource.PinnedStore; catalogpin.Service).
	GetPinnedProjectCatalog(ctx context.Context, pin string) (*db.PinnedCatalog, bool, error)
}

// ProjectLookup resolves the worktrees and settings a launch runs in.
type ProjectLookup interface {
	ListWorktrees(ctx context.Context, filters db.WorktreeFilters) ([]*db.Worktree, error)
	GetSetting(ctx context.Context, userID string, projectID *string, key string) (*db.Setting, error)
}

// Transactor runs f in one transaction; repository calls made with the ctx f
// receives join it.
type Transactor interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, f func(ctx context.Context) error) error
}

// Store is everything a Launcher needs from the database. catalogpin.Repo
// satisfies it.
type Store interface {
	ChatWriter
	WorkflowStore
	WorkflowResolver
	ProjectLookup
	Transactor
	CatalogPinner
}

// CatalogPinner snapshots the catalog an attended launch runs on
// (pinAttendedDefinition). catalogpin.Service satisfies it.
type CatalogPinner interface {
	PinProjectCatalog(ctx context.Context, scope db.CatalogPinScope) (string, error)
}

// CatalogPins pins catalogs and reads them back: the two halves of a run's
// catalog pin the Store a launch runs on serves. catalogpin.Service
// satisfies it.
type CatalogPins interface {
	CatalogPinner
	GetPinnedProjectCatalog(ctx context.Context, pin string) (*db.PinnedCatalog, bool, error)
}

// ThreadCreator creates the root workflow and its thread inside the launch
// transaction. Satisfied by *threads.Service.
type ThreadCreator interface {
	CreateWorkflowWithThread(ctx context.Context, opts threads.CreateWorkflowWithThreadOpts) (*db.Workflow, *db.Thread, *db.ContextWindow, error)
}
