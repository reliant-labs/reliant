// Copyright (c) 2025 Reliant Labs

// Package rowreads is the by-id reads of the rows every area shares, served by
// the generated stores over one database handle, for a consumer whose store
// role names both that handle (forge's orm.Context) and these reads.
//
// The reads check no owner: each caller already holds a row (a chat, a
// trigger) that names the id and decides what its user may see. They keep the
// guards of the repository reads they replace: an empty id fails closed rather
// than reaching the store, and a machine read that fails other than not-found
// names the machine. A handle with no database fails every read. A project's
// repo rows and their forge apps ride here too, writes included (repos.go),
// as do the trigger_events ledger's dedupe read and insert (trigger_events.go),
// the settings and presets (settings.go, presets.go), the tool-call rows
// (tool_calls.go), a thread's messages, their content blocks and its context
// usage (messages.go, context_usage.go), a thread's context windows
// (context_window_rows.go), a run's step executions and the run list (runs.go),
// the attachments (attachments.go), what a user hides (visibility.go),
// the thread rows and their writes (threads.go),
// the question by id (questions.go), the worktree rows with the checkout
// teardowns that hold back their creation (worktrees.go, checkout_teardown.go),
// the machine registry: the daemons rows and their attachment leases,
// writes included (daemons.go), a project's row and checkouts,
// writes included (projects.go), the chat row writes, the announced ones
// over internal/chatwrite (chat_writes.go), and the update streams over
// internal/chatupdates (updates.go).
//
//forge:exclude-contract: a set of by-id reads over a store handle; nothing to fake behind it
package rowreads

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// ErrNoDatabase is what a read over a handle with no database answers.
var ErrNoDatabase = errors.New("rowreads: no database")

// Reads is the by-id row reads over one database handle. The zero value reads
// nothing.
type Reads struct {
	daemons store.DaemonExtStore
	// attachments serves the daemons' attachment leases (daemons.go).
	attachments store.DaemonAttachmentExtStore
	repos       store.RepoExtStore
	threads     store.ThreadExtStore
	projects    store.ProjectExtStore
	worktrees   store.WorktreeExtStore
	// forgeApps serves the forge apps recorded in a project's repos (repos.go).
	forgeApps store.RepoForgeAppExtStore
	// triggerEvents serves the trigger_events ledger rows (trigger_events.go).
	triggerEvents store.TriggerEventExtStore
	// settings and presets serve the setting and preset rows (settings.go,
	// presets.go).
	settings store.SettingExtStore
	presets  store.PresetExtStore
	// toolCalls and toolCallResults serve the tool-call rows (tool_calls.go).
	toolCalls       store.ToolCallExtStore
	toolCallResults store.ToolCallResultExtStore
	// projectDaemons, generalChat and db serve a project's checkouts, its
	// general-chat backing project, its deletion and the org backfill
	// (projects.go).
	projectDaemons store.ProjectDaemonExtStore
	generalChat    store.GeneralChatExtStore
	db             orm.Context
	// conn serves the worktree rows and checkout teardowns (worktrees.go,
	// checkout_teardown.go), whose writes open their own transaction or join
	// the one ctx carries.
	conn orm.Context
	// messages and contentBlocks serve a thread's messages, their blocks and
	// its context usage (messages.go, context_usage.go); contextWindows serves
	// that usage too, and with counters a thread's context windows and the
	// counter that numbers them (context_window_rows.go).
	messages       store.MessageExtStore
	contentBlocks  store.MessageContentBlockExtStore
	contextWindows store.ContextWindowExtStore
	counters       store.MessageOrderCounterExtStore
	// stepExecutions and runLists serve a run's node attempts and the run
	// log (runs.go).
	stepExecutions store.StepExecutionExtStore
	runLists       store.RunListExtStore
	// fileAttachments, visibility, itemDefaults and questions serve
	// attachments.go, visibility.go and questions.go.
	fileAttachments store.AttachmentExtStore
	visibility      store.VisibilityOverrideExtStore
	itemDefaults    store.ItemDefaultExtStore
	questions       store.QuestionExtStore
	// chats serves the chat row's plain writes (chat_writes.go).
	chats store.ChatExtStore
	// engineRuns answers for Engine's record of a run (attachments.go).
	engineRuns store.EngineRunExtStore
	// threadActivity serves a chat's per-thread progress marker (threads.go).
	threadActivity store.MessageExtStore
}

// New returns the reads over db. A nil db yields reads that all fail with
// ErrNoDatabase.
func New(db orm.Context) Reads {
	if db == nil {
		return Reads{}
	}
	return Reads{daemons: store.NewDaemonExtStore(db), repos: store.NewRepoExtStore(db), threads: store.NewThreadExtStore(db), projects: store.NewProjectExtStore(db), worktrees: store.NewWorktreeExtStore(db),
		forgeApps: store.NewRepoForgeAppExtStore(db), triggerEvents: store.NewTriggerEventExtStore(db), settings: store.NewSettingExtStore(db), presets: store.NewPresetExtStore(db),
		toolCalls: store.NewToolCallExtStore(db), toolCallResults: store.NewToolCallResultExtStore(db), conn: db,
		messages: store.NewMessageExtStore(db), contentBlocks: store.NewMessageContentBlockExtStore(db),
		contextWindows: store.NewContextWindowExtStore(db), counters: store.NewMessageOrderCounterExtStore(db),
		stepExecutions: store.NewStepExecutionExtStore(db), runLists: store.NewRunListExtStore(db),
		fileAttachments: store.NewAttachmentExtStore(db), visibility: store.NewVisibilityOverrideExtStore(db),
		itemDefaults: store.NewItemDefaultExtStore(db), questions: store.NewQuestionExtStore(db),
		attachments: store.NewDaemonAttachmentExtStore(db), chats: store.NewChatExtStore(db),
		engineRuns:     store.NewEngineRunExtStore(db),
		threadActivity: store.NewMessageExtStore(db),
		projectDaemons: store.NewProjectDaemonExtStore(db), generalChat: store.NewGeneralChatExtStore(db), db: db}
}

// Of is the reads over db, or reads that fail every call when db is nil (or a
// nil pointer in one): New for a caller that may hold no handle.
func Of(db orm.Context) Reads {
	if noHandle(db) {
		return Reads{}
	}
	return New(db)
}

// noHandle reports whether db holds no database: a nil interface, a nil
// pointer in one, or a *db.TestDB with no client (a test's zero database).
func noHandle(db orm.Context) bool {
	if db == nil {
		return true
	}
	if v := reflect.ValueOf(db); v.Kind() == reflect.Pointer && v.IsNil() {
		return true
	}
	c, ok := db.(interface{ ORM() *orm.Client })
	return ok && c.ORM() == nil
}

// GetDaemon reads a machine's record; a missing row is svcerr.NotFound.
func (r Reads) GetDaemon(ctx context.Context, id string) (*core.Daemon, error) {
	if r.daemons == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("daemon ID cannot be empty")
	}
	d, err := r.daemons.GetDaemon(ctx, id)
	if err != nil && !svcerr.IsNotFound(err) {
		return nil, fmt.Errorf("failed to get daemon %s: %w", id, err)
	}
	return d, err
}

// GetThread reads a thread row. It checks no owner: every caller holds a chat
// or run it already authorized.
func (r Reads) GetThread(ctx context.Context, id string) (*core.Thread, error) {
	if r.threads == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}
	return r.threads.GetThread(ctx, id)
}

// GetProject reads a project row. It checks no owner: a read that must is
// projectaccess.Service.GetProjectWithUserCheck.
func (r Reads) GetProject(ctx context.Context, id string) (*core.Project, error) {
	if r.projects == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return r.projects.GetProject(ctx, id)
}

// GetWorktree reads a worktree row. It checks no owner: every caller holds a
// chat or worktree id it already authorized.
func (r Reads) GetWorktree(ctx context.Context, id string) (*core.Worktree, error) {
	if r.worktrees == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("worktree ID cannot be empty")
	}
	return r.worktrees.GetWorktree(ctx, id)
}

// ListReposByProject lists a project's repos, ordered by relative path.
func (r Reads) ListReposByProject(ctx context.Context, projectID string) ([]*core.Repo, error) {
	if r.repos == nil {
		return nil, ErrNoDatabase
	}
	if projectID == "" {
		return nil, fmt.Errorf("project ID cannot be empty")
	}
	return r.repos.ListReposByProject(ctx, projectID)
}

// Repo is one database handle (forge's orm.Context: its transactions and raw
// SQL) with the by-id row reads served by the generated stores, and the live
// workflow catalog's reads (catalogreads: the synced workflow and preset
// columns, provenance, source diagnostics and machine names). The embedded
// Drafts are the saved-workflow reads, scoped to the caller as the drafts
// service scopes them. Its writes publish through the publisher it was built
// with (Publishing), never one read from the handle.
type Repo struct {
	orm.Context
	Reads
	Drafts
	// Workflows are the workflow rows, their checkpoints and the workflow
	// writes that announce a chat's activity (workflows.go).
	Workflows
	// ChatWrites are the chat writes that announce themselves to clients
	// (chat_writes.go).
	ChatWrites
	// Statuses are the status writes of a run's workflow and thread rows
	// (statuses.go).
	Statuses
	catalogreads.Catalog
	// MessageWrites are the message writes, once the deleted facade's
	// (message_writes.go).
	MessageWrites
	// Updates are the update streams' reads and appends (updates.go).
	Updates
	// pub is where the writes above publish what they commit.
	pub core.UpdatePublisher
}

// UpdatePublisher is where the Repo's writes publish what they commit: the
// publisher it was built with.
func (r Repo) UpdatePublisher() core.UpdatePublisher { return r.pub }

// GetChat is the chat id with its computed state (chatviews), the read the
// deleted facade used to serve.
func (r Repo) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	return chatviews.Over(r.Context).GetChat(ctx, id)
}

// LatestHumanTurnAuthor is who took the chat's latest human turn: a chat
// member's id, or "" for the owner's own message; stamped is false when the
// chat has none (chatviews.LatestHumanTurnAuthor).
func (r Repo) LatestHumanTurnAuthor(ctx context.Context, chatID string) (author string, stamped bool, err error) {
	return chatviews.LatestHumanTurnAuthor(ctx, r.Context, chatID)
}

// OwnerPromptedLast reports whether the chat's owner, checked by the send
// path, prompted it and nobody else has since
// (chatviews.OwnerPromptedLast).
func (r Repo) OwnerPromptedLast(ctx context.Context, chatID string) (bool, error) {
	return chatviews.OwnerPromptedLast(ctx, r.Context, chatID)
}

// ChatPersonTurnAt is when a person last sent a message into the chat, or nil.
func (r Repo) ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error) {
	return chatviews.PersonTurnAt(ctx, r.Context, chatID)
}

// ListPendingApprovalsByChat lists the chat's approvals that wait on a person.
func (r Repo) ListPendingApprovalsByChat(ctx context.Context, chatID string) ([]*core.Approval, error) {
	return chatviews.PendingApprovals(ctx, r.Context, chatID)
}

// ResolveThreadAmbientMemoryExclusion latches a thread's ambient-memory
// exclusion once and answers the value in force.
func (r Repo) ResolveThreadAmbientMemoryExclusion(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	return chatviews.AmbientMemoryOver(r.Context)(ctx, chatID, threadID, requested)
}

// TakeUnreadTranscript hands over, once, the voice-call lines the thread's
// agent has not been given (store.TakeUnreadTranscript).
func (r Repo) TakeUnreadTranscript(ctx context.Context, chatID, threadID string, limit int) (*core.UnreadTranscript, error) {
	if r.Context == nil {
		return nil, ErrNoDatabase
	}
	return store.TakeUnreadTranscript(ctx, r.Context, chatID, threadID, limit)
}

// WithRepo returns repo with its row reads, whose writes publish through the
// test database's publisher (db.TestDB.Pub): the tests'
// form. Production passes the app's publisher (Publishing). A nil repo yields
// a Repo whose every read fails.
func WithRepo(repo *db.TestDB) Repo {
	return Publishing(repo, repoPublisher(repo))
}

// Publishing returns the row reads over db, whose writes publish what they
// commit through pub: the update hubs, in the app. db is forge's client, or a
// value that embeds it (catalogreads.DB: the catalog cache is the pool's). A
// nil db yields the zero Repo, and a handle with no database one whose every
// read fails.
func Publishing(db catalogreads.DB, pub core.UpdatePublisher) Repo {
	if db == nil {
		return Repo{}
	}
	if v := reflect.ValueOf(db); v.Kind() == reflect.Pointer && v.IsNil() {
		return Repo{}
	}
	var catalog catalogreads.Catalog
	if !noHandle(db) {
		catalog = catalogreads.Over(db)
	}
	return Repo{Context: db, Reads: Of(db), Drafts: draftsOf(db, pub), Workflows: WorkflowsPublishing(db, pub), ChatWrites: chatWritesOf(db, pub), Statuses: statusesOf(db, pub), Catalog: catalog, MessageWrites: messageWritesOf(db, pub), Updates: updatesOf(db, pub), pub: pub}
}

// repoPublisher is the test database's publisher (db.TestDB.Pub), nil
// without one: what the tests' forms (WithRepo, DraftsOf, ...) publish through.
func repoPublisher(repo *db.TestDB) core.UpdatePublisher {
	if repo == nil {
		return nil
	}
	return repo.UpdatePublisher()
}

// updatesOver is the update streams over db, publishing through pub.
func updatesOver(db orm.Context, pub core.UpdatePublisher) chatupdates.Service {
	return chatupdates.NewFromORM(db, db, pub)
}

// activityOver is the chat activity announcer over db, publishing through
// pub.
func activityOver(db orm.Context, pub core.UpdatePublisher) chatactivity.Service {
	return chatactivity.NewFromORM(db, db, pub)
}
