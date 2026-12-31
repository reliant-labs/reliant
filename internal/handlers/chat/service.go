package chat

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"connectrpc.com/connect"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatselection"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow"
)

// Deps holds dependencies for the chat service. The composition graph
// constructs it (internal/app/compose.go), and the worker root builds its own
// for the run-management tools (internal/app/providers_worker.go). The rpc
// methods on *Service are where this service's logic lives; see the forge
// `api` / `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo stores chats, threads, messages and runs. Repository (deps.go)
	// is what the handlers call plus the roles of launch, threads, runs and
	// the other callees they hand it to.
	Repo Repository
	// Locks are the run-control lock the handlers' runs take and the org
	// lock their launches take (Locks, deps.go).
	Locks Locks
	// Chats reads a chat the caller may write, the owner check and the org
	// check in one call (chataccess).
	Chats chataccess.Service
	// Projects reads a project only when the caller may write it, the owner
	// check and the org check in one call (projectaccess); the launcher takes
	// the same service.
	Projects projectaccess.Service
	// ChatRows and ChatViews read a chat's own row and its computed view
	// (ChatRows, ChatViews; deps.go).
	ChatRows  ChatRows
	ChatViews ChatViews
	// ChatLists lists, searches and pages chats (ChatLists, deps.go).
	ChatLists ChatLists
	// StepExecutions reads a workflow node's step execution records.
	StepExecutions StepExecutions
	// LastRequests says whether a thread has a turn to compact with
	// (LastRequests, deps.go).
	LastRequests LastRequests
	// QuestionResolver resolves a question when a chat resumes past it.
	QuestionResolver QuestionResolver
	// Backoff reads and releases the provider-backoff markers of the chats' runs.
	Backoff Backoff
	// Questions lists the chat's open questions (Questions, deps.go).
	Questions Questions
	// Spawns reads the spawn tree (Spawns, deps.go).
	Spawns Spawns
	// ProjectGroups reads the group a chat is started on (StartChat's
	// project_group_id). Nil (a service built without groups: a worker
	// harness, a unit test) refuses a start on a group as UNIMPLEMENTED.
	//
	// forge:optional-dep
	ProjectGroups ProjectGroupReader
	// GroupMembers resolves a group's members for the caller; nil as
	// ProjectGroups.
	//
	// forge:optional-dep
	GroupMembers GroupMembers
	// ChatProjects records the projects attached to a chat beside its
	// primary (ChatProjects, deps.go).
	ChatProjects ChatProjects
	// Selections stores each chat's composer selection (chatselection.Store;
	// store.ChatSelectionExtStore satisfies it).
	Selections chatselection.Store
	// Mailbox queues messages for a thread and announces them (Mailbox,
	// deps.go).
	Mailbox Mailbox
	// AgentMessages reads and removes mailbox rows (AgentMessages, deps.go).
	AgentMessages AgentMessages
	// Writer saves model fallback notices and a send's messages
	// (MessageWriter, deps.go).
	Writer MessageWriter
	// Messages answers the send's idempotency checks (Messages, deps.go).
	Messages Messages
	// ToolBlocks reads tool-result blocks for the branch repair and
	// GetToolResult (ToolBlocks, deps.go).
	ToolBlocks ToolBlocks
	// MessageReads reads the messages containing requested tool results.
	MessageReads MessageReads
	// ContentBlockReads reads requested content block bodies.
	ContentBlockReads ContentBlockReads
	// Senders titles the senders of the messages a read assembles
	// (store.ThreadExtStore satisfies it).
	Senders Senders
	// Temporal starts, queries, signals and cancels chat runs.
	Temporal Temporal
	// DataConverter decodes the start input of an ended run, which holds who
	// it acted as: the Temporal client's own converter, claim-check store
	// included. nil: a converter with no store, which fails on an input above
	// the claim-check threshold.
	// forge:optional-dep
	DataConverter DataConverter
	// Pause pauses and resumes runs. runs.Service drives it; the handlers
	// never call it themselves.
	Pause runs.PauseController
	// Router reaches the user's daemon. Interrupting a thread cancels its
	// running tools through it, and an attended turn wakes a suspended
	// machine through it when the router can wake (toolexec.DaemonWaker).
	// Without it neither happens: the interrupt still lands, and the turn's
	// tool calls wait for the machine.
	// forge:optional-dep
	Router Router
	// LocalModels lists the models the user's machines and endpoints serve,
	// so an explicit pick of a local model is checked the way its run will
	// resolve it. Without it a local pick cannot be checked and is refused.
	// forge:optional-dep
	LocalModels local.Directory
	// Orgs says which organization a new chat acts in and verifies the org
	// a list names (internal/orgs). Nil, or a nil *orgs.Resolver, is a
	// deployment with no orgs: chats take their project's org, or none, and
	// lists ignore org_id.
	// forge:optional-dep
	Orgs OrgResolver

	// Collaboration gates chat collaboration (chat_collaboration.enabled;
	// control-plane docs/design/chat-collaboration.md §12): only with it set
	// may a chat's reply and manage members send and answer in it. nil is
	// off, and every send is the owner's alone, as before.
	// forge:optional-dep
	Collaboration *configv1.ChatCollaborationConfig
	// Members names the people who write in a chat: their display name in
	// its org, recorded on each message they send (messages.author_name).
	// *orgs.Resolver satisfies it. Without it, names are not recorded and the
	// transcript falls back to neutral ones.
	// forge:optional-dep
	Members MemberDirectory
	// FundingLeases, PersonPicks and Settings say whether the owner put a chat on
	// their own AI account, which a member's send is refused for (§5.3).
	// Without them a member's send to a chat in an org is refused (fail
	// closed); the owner's sends never read them.
	// forge:optional-dep
	FundingLeases FundingLeases
	// forge:optional-dep
	PersonPicks PersonPicks
	// Settings reads the owner's per-org funding preference
	// (orgfunding.SettingKey), which a chat with no order of its own follows.
	// rowreads.Reads satisfies it.
	// forge:optional-dep
	Settings SettingsReader

	// Workflows, Worktrees and ProjectRows are the by-id reads the run
	// lifecycle and the launcher make (store.WorkflowExtStore,
	// WorktreeExtStore, ProjectExtStore).
	Workflows   launch.WorkflowLoader
	Worktrees   launch.WorktreeReader
	ProjectRows launch.ProjectReader
	// TriggerEvents is the ledger a launch dedupes against
	// (store.TriggerEventExtStore).
	TriggerEvents launch.TriggerEventStore
	// TriggerReads reads the launch event of an existing chat, for the restarts
	// that rebuild its WorkflowInput.
	TriggerReads TriggerReads
	// Plans lists a chat's plans and copies them onto a branch
	// (planning.Service).
	Plans Plans

	// Waits reads the waits whose results DeliverWaitResult brings into
	// their chats, and records each delivery (WaitDeliveries, deps.go).
	// Nil delivers nothing: DeliverWaitResult refuses, and a run
	// ContinueQueued starts for a wait's result runs as the one that ended
	// (restartIdentity).
	// forge:optional-dep
	Waits WaitDeliveries
	// PersonTurns reads when a person last spoke in a chat (PersonTurns,
	// deps.go). Nil cannot tell, so an automation's wait result is not
	// delivered, nor its run started again. DeliverWaitResult fails, and is
	// retried. So does ContinueQueued, which is called again only for a chat
	// queued for its machine; any other is told to send a message.
	// forge:optional-dep
	PersonTurns PersonTurns
	// Attendance tells an automation's chat from a person's
	// (ChatAttendance, deps.go) when a run is started that nobody asked for.
	Attendance ChatAttendance
	// PRLinks reads the pull requests a chat opened, for its owner
	// (chatprlinks.Service). Nil fails ListChatPullRequests.
	// forge:optional-dep
	PRLinks PRLinks
}

// Temporal is the slice of the Temporal client the chat handlers use, and
// what they hand to runs and launch.
type Temporal interface {
	ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, workflow interface{}, args ...interface{}) (client.WorkflowRun, error)
	// QueryWorkflowWithOptions, not QueryWorkflow: every query goes through
	// temporal.QueryOpenRun, which targets the current run and refuses a
	// closed one instead of having a worker replay it.
	QueryWorkflowWithOptions(ctx context.Context, request *client.QueryWorkflowWithOptionsRequest) (*client.QueryWorkflowWithOptionsResponse, error)
	SignalWorkflow(ctx context.Context, workflowID string, runID string, signalName string, arg interface{}) error
	CancelWorkflow(ctx context.Context, workflowID string, runID string) error
	DescribeWorkflowExecution(ctx context.Context, workflowID, runID string) (*workflowservice.DescribeWorkflowExecutionResponse, error)
	// GetWorkflowHistory reads the start event of an ended run.
	GetWorkflowHistory(ctx context.Context, workflowID, runID string, isLongPoll bool, filterType enums.HistoryEventFilterType) client.HistoryEventIterator
}

// Router is the slice of the daemon router the chat handlers use: it cancels
// one running tool execution (threads.ToolCanceler).
type Router interface {
	SendToolExecutionCancel(ctx context.Context, userID, requestID, reason string) error
}

// Backoff reads and releases the provider-backoff markers of a chat's runs.
// providerbackoff.Service satisfies it.
type Backoff interface {
	// ClearUsageLimitWait releases a stopped run's markers (runs.UsageLimitWaits).
	ClearUsageLimitWait(ctx context.Context, chatID, threadID string, now time.Time) error
	// ListCapacityWakeTargets lists the root runs of a user's chats that may
	// have a thread blocked on a provider (WakeUserChats).
	ListCapacityWakeTargets(ctx context.Context, userID string) ([]string, error)
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("chat: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("chat: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("chat: Deps.Repo is required")
	}
	if d.Locks == nil {
		return fmt.Errorf("chat: Deps.Locks is required")
	}
	if d.Writer == nil {
		return fmt.Errorf("chat: Deps.Writer is required")
	}
	if d.TriggerReads == nil {
		return fmt.Errorf("chat: Deps.TriggerReads is required")
	}
	if d.Plans == nil {
		return fmt.Errorf("chat: Deps.Plans is required")
	}
	if d.Attendance == nil {
		return fmt.Errorf("chat: Deps.Attendance is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("chat: Deps.Chats is required")
	}
	if d.Projects == nil {
		return fmt.Errorf("chat: Deps.Projects is required")
	}
	if d.ChatRows == nil {
		return fmt.Errorf("chat: Deps.ChatRows is required")
	}
	if d.ChatViews == nil {
		return fmt.Errorf("chat: Deps.ChatViews is required")
	}
	if d.ChatLists == nil {
		return fmt.Errorf("chat: Deps.ChatLists is required")
	}
	if d.StepExecutions == nil {
		return fmt.Errorf("chat: Deps.StepExecutions is required")
	}
	if d.LastRequests == nil {
		return fmt.Errorf("chat: Deps.LastRequests is required")
	}
	if d.QuestionResolver == nil {
		return fmt.Errorf("chat: Deps.QuestionResolver is required")
	}
	if d.Backoff == nil {
		return fmt.Errorf("chat: Deps.Backoff is required")
	}
	if d.Questions == nil {
		return fmt.Errorf("chat: Deps.Questions is required")
	}
	if d.Spawns == nil {
		return fmt.Errorf("chat: Deps.Spawns is required")
	}
	if d.ChatProjects == nil {
		return fmt.Errorf("chat: Deps.ChatProjects is required")
	}
	if d.Selections == nil {
		return fmt.Errorf("chat: Deps.Selections is required")
	}
	if d.Mailbox == nil {
		return fmt.Errorf("chat: Deps.Mailbox is required")
	}
	if d.AgentMessages == nil {
		return fmt.Errorf("chat: Deps.AgentMessages is required")
	}
	if d.Messages == nil {
		return fmt.Errorf("chat: Deps.Messages is required")
	}
	if d.ToolBlocks == nil {
		return fmt.Errorf("chat: Deps.ToolBlocks is required")
	}
	if d.MessageReads == nil {
		return fmt.Errorf("chat: Deps.MessageReads is required")
	}
	if d.ContentBlockReads == nil {
		return fmt.Errorf("chat: Deps.ContentBlockReads is required")
	}
	if d.Senders == nil {
		return fmt.Errorf("chat: Deps.Senders is required")
	}
	if d.Temporal == nil {
		return fmt.Errorf("chat: Deps.Temporal is required")
	}
	if d.Pause == nil {
		return fmt.Errorf("chat: Deps.Pause is required")
	}
	return nil
}

// Service implements the chat Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedChatServiceHandler
	deps Deps

	// runs owns pause/resume. Handlers ask it for an outcome and render that;
	// they hold no PauseService handle, so the lifecycle machinery has exactly
	// one door. See internal/runs.
	runs    *runs.Service
	threads *threads.Service

	// launcher owns the start path — see internal/launch. It is shared with the
	// worker, which cannot import this package, so every helper StartChat and
	// SendMessage need lives there and this service calls through.
	launcherOnce sync.Once
	launcherImpl *launch.Launcher

	// pinner chooses and stores the machine of a chat that names none. Lazy
	// for the same reason the launcher is.
	pinnerOnce sync.Once
	pinnerImpl *daemonplacement.Pinner
}

// fixtureChats is nil in every binary, so production must supply
// Deps.Chats: validateDeps refuses a nil one, and the composition root's
// wiring is held to it by internal/app's TestChatAccessIsWired. Only this
// package's tests set it (chats_fixture_test.go), so the many fixtures that
// build a Service over a repository without naming Chats read chats through
// that repository (chataccesstest.For) instead of each wiring it by hand.
var fixtureChats func(Repository) chataccess.Service

// chats is Deps.Chats; in this package's tests, a fixture that left it nil
// gets the one fixtureChats builds over its repository.
func (s *Service) chats() chataccess.Service {
	if s.deps.Chats == nil && fixtureChats != nil {
		return fixtureChats(s.deps.Repo)
	}
	return s.deps.Chats
}

// fixtureLocks fills Locks for the tests, as fixtureChats fills Chats: nil in
// every binary.
var fixtureLocks func(Repository) Locks

// locks is Deps.Locks; in this package's tests, a fixture that left it nil
// gets the one fixtureLocks builds over its repository.
func (s *Service) locks() Locks {
	if s.deps.Locks == nil && fixtureLocks != nil {
		return fixtureLocks(s.deps.Repo)
	}
	return s.deps.Locks
}

// isMockLocks reports Locks the harness filled with its generated mock and
// no test programmed.
func isMockLocks(v Locks) bool {
	switch m := v.(type) {
	case nil:
		return true
	case *MockLocks:
		return m.LockChatRunControlFunc == nil && m.LockUserOrgsSharedFunc == nil
	}
	return false
}

// fixtureChatReads fills ChatRows and ChatViews for the tests (nil in every
// binary, like fixtureChats). The generated test harness hands an unnamed role
// its mock, so a fixture that named neither is recognized by that mock and
// reads through its own repository instead.
var fixtureChatReads func(Repository) (ChatRows, ChatViews)

// isMockReads reports a role the harness filled with its generated mock.
func isMockReads(v any) bool {
	switch v.(type) {
	case nil, *MockChatRows, *MockChatViews:
		return true
	}
	return false
}

// fixtureQuestionResolver fills QuestionResolver for the tests, as
// fixtureChatReads fills the chat reads: nil in every binary.
var fixtureQuestionResolver func(Repository) QuestionResolver

// fixtureStores fills ChatLists and StepExecutions for the tests, as
// fixtureChatReads fills the chat reads: nil in every binary.
var fixtureStores func(Repository) (ChatLists, StepExecutions)

// fixtureBodyReads fills message and content-block reads for tests only.
// Production must supply both roles explicitly.
var fixtureBodyReads func(Repository, MessageReads, ContentBlockReads) (MessageReads, ContentBlockReads)

func (s *Service) messageReads() MessageReads {
	if fixtureBodyReads != nil {
		reads, _ := fixtureBodyReads(s.deps.Repo, s.deps.MessageReads, s.deps.ContentBlockReads)
		return reads
	}
	return s.deps.MessageReads
}

func (s *Service) contentBlockReads() ContentBlockReads {
	if fixtureBodyReads != nil {
		_, reads := fixtureBodyReads(s.deps.Repo, s.deps.MessageReads, s.deps.ContentBlockReads)
		return reads
	}
	return s.deps.ContentBlockReads
}

// isMockStores reports a role the harness filled with its generated mock.
func isMockStores(v any) bool {
	switch m := v.(type) {
	case nil:
		return true
	case *MockChatLists:
		return m.ListChatsFunc == nil && m.SearchChatsFunc == nil && m.ListArchivedChatsFunc == nil
	case *MockStepExecutions:
		return m.ListStepExecutionRecordsForChatFunc == nil
	}
	return false
}

// isMockResolver reports a role the harness filled with its generated mock.
func isMockResolver(v QuestionResolver) bool {
	switch v.(type) {
	case nil, *MockQuestionResolver:
		return true
	}
	return false
}

// questionResolver is Deps.QuestionResolver; in this package's tests a fixture
// that left it unnamed resolves through its own repository.
func (s *Service) questionResolver() QuestionResolver {
	if isMockResolver(s.deps.QuestionResolver) && fixtureQuestionResolver != nil {
		return fixtureQuestionResolver(s.deps.Repo)
	}
	return s.deps.QuestionResolver
}

// chatRows is Deps.ChatRows; in this package's tests, a fixture that left it
// unnamed gets the one fixtureChatReads builds over its repository.
func (s *Service) chatRows() ChatRows {
	if isMockReads(s.deps.ChatRows) && fixtureChatReads != nil {
		rows, _ := fixtureChatReads(s.deps.Repo)
		return rows
	}
	return s.deps.ChatRows
}

// chatViews is Deps.ChatViews, with the same fixture default.
func (s *Service) chatViews() ChatViews {
	if isMockReads(s.deps.ChatViews) && fixtureChatReads != nil {
		_, views := fixtureChatReads(s.deps.Repo)
		return views
	}
	return s.deps.ChatViews
}

// fixtureTriggerReads fills TriggerReads for the tests (nil in every binary:
// validateDeps refuses a nil one), as fixtureChatReads fills the chat reads.
var fixtureTriggerReads func(Repository, TriggerReads) TriggerReads

// triggerReads is Deps.TriggerReads; in this package's tests a fixture that
// left it unnamed (the harness's mock) reads through its own repository.
func (s *Service) triggerReads() TriggerReads {
	if fixtureTriggerReads != nil {
		return fixtureTriggerReads(s.deps.Repo, s.deps.TriggerReads)
	}
	return s.deps.TriggerReads
}

// fixtureAttendance fills Attendance for the tests (nil in every binary:
// validateDeps refuses a nil one), as fixtureTriggerReads fills TriggerReads.
var fixtureAttendance func(Repository, ChatAttendance) ChatAttendance

// attendance is Deps.Attendance; in this package's tests a fixture that left
// it unnamed (the harness's mock) decides from its own repository.
func (s *Service) attendance() ChatAttendance {
	if fixtureAttendance != nil {
		return fixtureAttendance(s.deps.Repo, s.deps.Attendance)
	}
	return s.deps.Attendance
}

// fixtureChatProjects fills ChatProjects for the tests (nil in every binary:
// validateDeps refuses a nil one), as fixtureTriggerReads fills TriggerReads.
var fixtureChatProjects func(Repository, ChatProjects) ChatProjects

// chatProjectStore is Deps.ChatProjects; in this package's tests a fixture
// that left it unnamed (the harness's mock) reads through its own repository.
func (s *Service) chatProjectStore() ChatProjects {
	if fixtureChatProjects != nil {
		return fixtureChatProjects(s.deps.Repo, s.deps.ChatProjects)
	}
	return s.deps.ChatProjects
}

// fixturePlans fills Plans for the tests (nil in every binary: validateDeps
// refuses a nil one), as fixtureTriggerReads fills TriggerReads.
var fixturePlans func(Repository, Plans) Plans

// plans is Deps.Plans; in this package's tests a fixture that left it
// unnamed (the harness's mock) reads and writes through its own repository.
func (s *Service) plans() Plans {
	if fixturePlans != nil {
		return fixturePlans(s.deps.Repo, s.deps.Plans)
	}
	return s.deps.Plans
}

// New creates a new chat service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if deps.Chats == nil && fixtureChats != nil {
		deps.Chats = fixtureChats(deps.Repo)
	}
	if fixtureLocks != nil && isMockLocks(deps.Locks) {
		deps.Locks = fixtureLocks(deps.Repo)
	}
	if fixtureQuestionResolver != nil && isMockResolver(deps.QuestionResolver) {
		deps.QuestionResolver = fixtureQuestionResolver(deps.Repo)
	}
	if fixtureStores != nil {
		lists, steps := fixtureStores(deps.Repo)
		if isMockStores(deps.ChatLists) {
			deps.ChatLists = lists
		}
		if isMockStores(deps.StepExecutions) {
			deps.StepExecutions = steps
		}
	}
	if fixtureChatReads != nil {
		rows, views := fixtureChatReads(deps.Repo)
		if isMockReads(deps.ChatRows) {
			deps.ChatRows = rows
		}
		if isMockReads(deps.ChatViews) {
			deps.ChatViews = views
		}
	}
	if fixtureBodyReads != nil {
		deps.MessageReads, deps.ContentBlockReads = fixtureBodyReads(deps.Repo, deps.MessageReads, deps.ContentBlockReads)
	}
	if fixtureChatProjects != nil {
		deps.ChatProjects = fixtureChatProjects(deps.Repo, deps.ChatProjects)
	}
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	return &Service{
		deps:    deps,
		runs:    runs.New(runs.Deps{Repo: deps.Repo, Locks: deps.Locks, Chats: deps.ChatViews, Resolver: deps.QuestionResolver, Workflows: deps.Workflows, Questions: deps.Questions, Temporal: deps.Temporal, Pause: deps.Pause, Waits: deps.Backoff}),
		threads: threads.New(threads.Deps{Repo: deps.Repo, Chats: deps.Chats, Signaler: deps.Temporal, ToolCanceler: deps.Router}),
	}, nil
}

// launcher returns this service's start-path launcher, building it on first use.
//
// It is built lazily rather than in New because tests construct Service as a
// struct literal (`&Service{deps: Deps{Repo: repo}}`) to exercise one method,
// and a launcher that only existed when the constructor ran would make every
// one of those a nil dereference. The dependencies it takes are the service's
// own fields, so a lazily built launcher and an eagerly built one cannot
// disagree.
func (s *Service) launcher() *launch.Launcher {
	s.launcherOnce.Do(func() {
		s.launcherImpl = launch.New(launch.Deps{Store: s.deps.Repo, Locks: s.locks(), Messages: s.deps.Writer, Chats: s.chatViews(), MachineBinding: s.chatRows(), Workflows: s.deps.Workflows, Worktrees: s.deps.Worktrees, Installs: s.deps.Repo, ProjectRows: s.deps.ProjectRows, TriggerEvents: s.deps.TriggerEvents, Projects: s.deps.Projects, Selections: s.deps.Selections, Threads: threads.New(threads.Deps{Repo: s.deps.Repo}), Temporal: s.deps.Temporal, Runs: s.runs, TaskQueue: workflow.SharedTaskQueue, Pinner: s.chatPinner()})
	})
	return s.launcherImpl
}

// chatPinner returns the pinner every run start in this service goes through:
// a chat that names no machine is pinned to one before its run starts, so it
// stays there when another machine connects (research/CHAT_MACHINE_PLACEMENT.md).
// A router that cannot place (none wired, or a test double) leaves only the
// chat's own pin and its worktree's owner to place it.
func (s *Service) chatPinner() *daemonplacement.Pinner {
	s.pinnerOnce.Do(func() {
		machines, _ := s.deps.Router.(daemonplacement.Machines)
		s.pinnerImpl = daemonplacement.NewPinner(s.deps.Repo, machines)
	})
	return s.pinnerImpl
}

// durable is the repository and spawn tree together, for the runtime's
// *FromDurableState helpers.
func (s *Service) durable() durableState {
	return durableState{Repository: s.deps.Repo, Spawns: s.deps.Spawns}
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "chat"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewChatServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. The stack provides recovery/logging/audit; auth is
// per-route. Override to add endpoints — forge.yaml webhooks are wired
// automatically (do not call RegisterWebhookRoutes here). See the forge
// `api` skill.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {
	// No HTTP endpoints by default. Example:
	//   mux.Handle("POST /api/callbacks/oauth", stack(http.HandlerFunc(s.HandleOAuthCallback)))
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_chat_proto

// chatLists is Deps.ChatLists; in this package's tests, a fixture that left it
// unnamed gets the one fixtureStores builds over its repository.
func (s *Service) chatLists() ChatLists {
	if isMockStores(s.deps.ChatLists) && fixtureStores != nil {
		lists, _ := fixtureStores(s.deps.Repo)
		return lists
	}
	return s.deps.ChatLists
}

// stepExecutions is Deps.StepExecutions, with the same fixture default.
func (s *Service) stepExecutions() StepExecutions {
	if isMockStores(s.deps.StepExecutions) && fixtureStores != nil {
		_, steps := fixtureStores(s.deps.Repo)
		return steps
	}
	return s.deps.StepExecutions
}
