// Copyright (c) 2025 Reliant Labs
//
//go:build replayfixtures

package replaytest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	enums "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/api/workflowservice/v1"
	temporalclient "go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/configadapter"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/handlers/question"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/mcp"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/planningtest"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/providerbackoff/providerbackofftest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/streaming"
	"github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workersetup"
	"github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// This harness is a trimmed replica of the e2e story harness
// (e2e/stories/main_test.go + harness_test.go). That package is test-only and
// build-tagged, so it is not importable; the minimal pieces needed to drive
// real workflow executions through the PRODUCTION paths (StartChat handler →
// workersetup.NewWorker worker → scripted LLM → local tool execution) are
// replicated here. Fixture generation must run the production registration
// path so the captured histories are representative of production runs.

func init() { generatorMode = true }

// temporalDev holds the shared ephemeral Temporal dev server for the whole
// generator binary.
var temporalDev struct {
	server   *testsuite.DevServer
	hostPort string
}

const temporalNamespace = "reliant"

func setupQuietLogging() {
	if os.Getenv("E2E_VERBOSE") == "1" {
		return
	}
	log.SetOutput(io.Discard)
	silent := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{
		Level: slog.LevelError + 10,
	}))
	slog.SetDefault(silent)
	logging.DefaultOutput = io.Discard
	logging.Setup(logging.Settings{}, slog.LevelError+10)
}

func TestMain(m *testing.M) {
	setupQuietLogging()

	// Fixture generation (task replay-fixtures) needs no database
	// configuration: its database is internal/db's test database.
	if err := startTemporalDevServer(); err != nil {
		fmt.Fprintf(os.Stderr, "replaytest generator: failed to start Temporal dev server: %v\n", err)
		os.Exit(1)
	}

	code := m.Run()

	if temporalDev.server != nil {
		_ = temporalDev.server.Stop()
	}
	os.Exit(code)
}

// startTemporalDevServer boots an ephemeral (in-memory) Temporal dev server,
// same pattern as e2e/stories.
func startTemporalDevServer() error {
	opts := testsuite.DevServerOptions{
		LogLevel: "never",
		ExtraArgs: []string{
			"--dynamic-config-value", "system.forceSearchAttributesCacheRefreshOnRead=true",
		},
	}
	if path, err := exec.LookPath("temporal"); err == nil {
		opts.ExistingPath = path
	}
	opts.ClientOptions = &temporalclient.Options{Namespace: temporalNamespace}

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	server, err := testsuite.StartDevServer(ctx, opts)
	if err != nil {
		return err
	}
	temporalDev.server = server
	temporalDev.hostPort = server.FrontendHostPort()

	conn, err := net.DialTimeout("tcp", temporalDev.hostPort, 10*time.Second)
	if err != nil {
		_ = server.Stop()
		return fmt.Errorf("temporal dev server not reachable at %s: %w", temporalDev.hostPort, err)
	}
	_ = conn.Close()
	return nil
}

// ---------------------------------------------------------------------------
// Shared per-binary stack
// ---------------------------------------------------------------------------

type Stack struct {
	Repo     *db.TestDB
	Temporal temporalclient.Client
}

var (
	stackOnce sync.Once
	stack     *Stack
	stackErr  error
)

func requireStack(t *testing.T) *Stack {
	t.Helper()

	stackOnce.Do(func() {
		repo, _ := db.SetupTestDB(t)

		host, portStr, err := net.SplitHostPort(temporalDev.hostPort)
		if err != nil {
			stackErr = fmt.Errorf("bad temporal dev server address %q: %w", temporalDev.hostPort, err)
			return
		}
		port, err := strconv.Atoi(portStr)
		if err != nil {
			stackErr = fmt.Errorf("bad temporal dev server port %q: %w", portStr, err)
			return
		}

		// Same client construction as the production api-server / worker
		// (FlexibleDataConverter, keepalive).
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		tc, err := temporal.NewExternalClient(ctx, temporal.ExternalClientConfig{
			Host:      host,
			Port:      port,
			Namespace: temporalNamespace,
			LogLevel:  "silent",
		})
		if err != nil {
			stackErr = fmt.Errorf("dial temporal dev server: %w", err)
			return
		}

		// Global registries, mirroring the worker root (internal/app ProcessSettings).
		if err := models.InitGlobalRegistryWithUserConfig(nil); err != nil {
			stackErr = fmt.Errorf("init model registry: %w", err)
			return
		}
		drivers.InitializeAPIKeyProvider(db.TestAccounts(t, repo), rowreads.WithRepo(repo))

		stack = &Stack{Repo: repo, Temporal: tc}
	})

	if stackErr != nil {
		t.Fatalf("shared generator stack failed to initialize: %v", stackErr)
	}
	if stack == nil {
		t.Fatal("shared generator stack failed to initialize in an earlier test")
	}
	return stack
}

// ---------------------------------------------------------------------------
// Per-scenario harness
// ---------------------------------------------------------------------------

type Harness struct {
	T     *testing.T
	Stack *Stack

	UserID      string
	ProjectID   string
	ProjectPath string

	LLM *ScriptedLLM

	ChatSvc     *chat.Service
	QuestionSvc *question.Service
	Pause       *workflow.PauseService

	Ctx context.Context
}

func newHarness(t *testing.T, llmScript *ScriptedLLM) *Harness {
	t.Helper()
	return newHarnessWith(t, llmScript, nil)
}

// newHarnessWith is newHarness with the worker's tool executor chosen by the
// scenario: nil means the hermetic local "daemon" every other scenario uses.
// A scenario that must exercise the run's machine wait passes a
// RemoteExecutor over a router it controls (see machineStartingRouter).
func newHarnessWith(t *testing.T, llmScript *ScriptedLLM, executor toolexec.ToolExecutor) *Harness {
	t.Helper()
	return buildHarness(t, llmScript, executor, "")
}

// buildHarness is newHarnessWith, with the scenario project in orgID when it
// is not "" (newCollabHarness): every caller then acts as a live member of
// it, through a person's session, and chat collaboration is on.
func buildHarness(t *testing.T, llmScript *ScriptedLLM, executor toolexec.ToolExecutor, orgID string) *Harness {
	t.Helper()
	s := requireStack(t)

	userID := "replayfix-user-" + shortID()
	projectID := uuid.New().String()
	projectPath := t.TempDir()

	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	var projectOrg *string
	if orgID != "" {
		projectOrg = &orgID
		ctx = collabContext(ctx, s)
	}

	now := time.Now().UTC()
	require.NoError(t, rowreads.Of(s.Repo).CreateProject(ctx, &db.Project{
		ID:         projectID,
		Name:       "replayfix-" + t.Name(),
		Path:       projectPath,
		UserID:     userID,
		OrgID:      projectOrg,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}), "create scenario project")

	// StartChat requires every project to have a main worktree
	// (resolveChatWorktreeID in chat_helpers.go) — an omitted worktree id on
	// StartChat resolves to it. Production project creation provisions this
	// automatically; this harness must do the same or every StartChat below
	// fails FailedPrecondition.
	require.NoError(t, rowreads.Of(s.Repo).CreateWorktree(ctx, &db.Worktree{
		ID:         uuid.New().String(),
		Name:       "main",
		Path:       projectPath,
		Branch:     "main",
		BaseBranch: "main",
		ProjectID:  projectID,
		IsMain:     true,
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}), "create scenario project's main worktree")

	// Stand in for the daemon's config-snapshot push.
	//
	// CreateProject seeds a placeholder project_configs row stamped
	// config.SeedDaemonID, and a real daemon overwrites it on connect. This
	// harness has no daemon (DaemonRouter is nil), so without this the row
	// keeps the seed id forever and Config.SnapshotSynced stays false — which
	// is a hard blocker, not a cosmetic gap: a node that preloads skills
	// (the spawn scenario's `general` child requests general-agent) treats an
	// unsynced catalog as RETRYABLE, so CallLLM retries to its attempt limit
	// and the workflow fails. Pushing an empty snapshot under a non-seed
	// daemon id is the truthful hermetic answer: a daemon has reported, and
	// this project genuinely has no skills, so the miss is permanent rather
	// than not-yet-known.
	require.NoError(t, store.UpsertProjectConfigRecord(ctx, s.Repo.ORM(), &db.ProjectConfigRecord{
		ProjectID: projectID,
		DaemonID:  "replayfix-daemon-" + shortID(),
		PushedAt:  now,
	}), "seed synced (empty) project config snapshot")

	toolsFactory := tools.NewToolsFactory(&tools.ToolsOptions{Repo: s.Repo.ORM()})
	if executor == nil {
		executor = newLocalDaemonExecutor(toolsFactory)
	}

	resolver := func(ctx context.Context, userID string, prefs models.Preferences, o ...llm.DriverOption) (llm.Driver, error) {
		return llmScript, nil
	}

	hub := noopStreamingHub{}
	// The shared queue, no suffix: chat starts every run on
	// workflow.SharedTaskQueue (#1676 removed chat.Deps.TaskQueue), so a
	// suffixed worker would never see the scenario's workflows. Scenarios run
	// one at a time against the one dev server, and each one's cleanup
	// terminates whatever it left open before its worker drains
	// (terminateOpenWorkflows), so the next scenario's worker cannot pick up a
	// previous scenario's run.
	const taskQueueSuffix = ""

	// Production worker registration path — the same code the real worker
	// binary runs. This is what makes the captured histories representative.
	pins := catalogpintest.New(t, s.Repo)
	temporalWorker, _, err := workersetup.NewWorker(&workersetup.Config{
		CatalogPins:     pins,
		TemporalClient:  s.Temporal,
		Database:        s.Repo.ORM(),
		StreamingHub:    hub,
		ToolsFactory:    toolsFactory,
		ToolExecutor:    executor,
		DaemonRouter:    nil, // hermetic: no daemon transport
		MCPBinder:       toolexec.NewLocalMCPContextBinder(mcp.NewManager(mcp.RoleDaemon)),
		ConfigProvider:  projectconfig.NewStoredConfigProvider(configadapter.NewRepoConfigStore(configadapter.NewORMRecordReader(s.Repo.ORM()))),
		DriverResolver:  resolver,
		TaskQueueSuffix: taskQueueSuffix,
		// Each is inert for every workflow but its own scenario's.
		WorkflowInterceptors: []interceptor.WorkerInterceptor{&workflowPanicInjector{}, &rootLoadOutageInjector{}},
	})
	require.NoError(t, err, "create scenario worker")
	workerRun := make(chan error, 1)
	go func() { workerRun <- temporalWorker.Run(context.Background()) }()
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		terminateOpenWorkflows(t, s.Temporal)
		if err := temporalWorker.Drain(stopCtx); err != nil {
			t.Logf("worker did not stop: %v", err)
		}
		if err := <-workerRun; err != nil {
			t.Logf("worker stopped with: %v", err)
		}
	})

	waitForWorkerPollers(t, s.Temporal, workersetup.TaskQueueName(taskQueueSuffix))

	pause := workflow.NewPauseService(workflow.PauseServiceDeps{Temporal: s.Temporal, Store: rowreads.WithRepo(s.Repo), Workflows: store.NewWorkflowExtStore(s.Repo.ORM())})
	// No daemon router: the replay harness has no daemon. A new chat's run
	// still schedules the greenfield probe (StartChat asks for it on every
	// first turn); the worker above has no router either, so the activity
	// settles as skipped_no_daemon_router without touching a filesystem.
	chatDeps := chat.Deps{
		Locks:             locks.NewFromORM(s.Repo.ORM()),
		ChatLists:         store.NewChatsWithActivityExtStore(s.Repo.ORM()),
		StepExecutions:    store.NewStepExecutionExtStore(s.Repo.ORM()),
		LastRequests:      store.NewThreadRequestSnapshotExtStore(s.Repo.ORM()),
		Logger:            slog.Default(),
		Config:            &typedconfig.Config{},
		Repo:              catalogpin.WithRepo(s.Repo, pins),
		Writer:            messagewrite.Over(s.Repo),
		TriggerReads:      store.NewTriggerEventExtStore(s.Repo.ORM()),
		Chats:             chataccess.NewFromORM(s.Repo.ORM()),
		Projects:          projectaccess.NewFromORM(s.Repo.ORM()),
		ChatRows:          store.NewChatExtStore(s.Repo.ORM()),
		ChatViews:         store.NewChatsWithActivityExtStore(s.Repo.ORM()),
		QuestionResolver:  questions.NewFromRepo(s.Repo),
		Workflows:         store.NewWorkflowExtStore(s.Repo.ORM()),
		Worktrees:         store.NewWorktreeExtStore(s.Repo.ORM()),
		ProjectRows:       store.NewProjectExtStore(s.Repo.ORM()),
		TriggerEvents:     store.NewTriggerEventExtStore(s.Repo.ORM()),
		Questions:         store.NewQuestionExtStore(s.Repo.ORM()),
		Spawns:            store.NewToolCallExtStore(s.Repo.ORM()),
		ChatProjects:      store.NewChatProjectExtStore(s.Repo.ORM()),
		Selections:        store.NewChatSelectionExtStore(s.Repo.ORM()),
		Backoff:           providerbackofftest.New(t, s.Repo),
		Mailbox:           agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(s.Repo.ORM()), Announcer: chatupdates.Over(s.Repo)}),
		AgentMessages:     store.NewAgentMessageExtStore(s.Repo.ORM()),
		Messages:          store.NewMessageExtStore(s.Repo.ORM()),
		ToolBlocks:        store.NewMessageContentBlockExtStore(s.Repo.ORM()),
		MessageReads:      store.NewMessageExtStore(s.Repo.ORM()),
		ContentBlockReads: store.NewMessageContentBlockExtStore(s.Repo.ORM()),
		Senders:           store.NewThreadExtStore(s.Repo.ORM()),
		Temporal:          s.Temporal,
		Pause:             pause,
		Plans:             planningtest.New(t, s.Repo),
		Attendance:        handlers.Attendance{Store: rowreads.WithRepo(s.Repo), Triggers: handlers.NewTriggerReads(s.Repo.ORM())},
	}
	if orgID != "" {
		chatDeps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
		chatDeps.Members = collabDirectory{}
		chatDeps.FundingLeases = store.NewChatPersonalFundingExtStore(s.Repo.ORM())
		chatDeps.PersonPicks = store.NewChatPersonPickExtStore(s.Repo.ORM())
		chatDeps.Settings = rowreads.Of(s.Repo.ORM())
	}
	chatSvc, err := chat.New(chatDeps)
	require.NoError(t, err, "chat service")
	questionSvc, err := question.New(question.Deps{
		Attendance: handlers.Attendance{Store: rowreads.WithRepo(s.Repo), Triggers: handlers.NewTriggerReads(s.Repo.ORM())},
		Writer:     messagewrite.Over(s.Repo),
		Refetch:    chatupdates.Over(s.Repo),
		Logger:     slog.Default(),
		Config:     &typedconfig.Config{},
		Repo:       rowreads.WithRepo(s.Repo),
		ChatRows:   store.NewChatExtStore(s.Repo.ORM()),
		ChatViews:  store.NewChatsWithActivityExtStore(s.Repo.ORM()),
		Resolver:   questions.NewFromRepo(s.Repo),
		Questions:  store.NewQuestionExtStore(s.Repo.ORM()),
		Mailbox:    agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(s.Repo.ORM()), Announcer: chatupdates.Over(s.Repo)}),
		Signals:    pause,
		Messages:   chatSvc,
	})
	require.NoError(t, err, "question service")

	return &Harness{
		T:           t,
		Stack:       s,
		UserID:      userID,
		ProjectID:   projectID,
		ProjectPath: projectPath,
		LLM:         llmScript,
		ChatSvc:     chatSvc,
		QuestionSvc: questionSvc,
		Pause:       pause,
		Ctx:         ctx,
	}
}

// terminateOpenWorkflows ends every workflow still running in the harness
// namespace. Scenarios share one dev server and the shared task queue, so a
// run a scenario left open (parked on a question, a wait) must not outlive it.
func terminateOpenWorkflows(t *testing.T, c temporalclient.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := c.ListOpenWorkflow(ctx, &workflowservice.ListOpenWorkflowExecutionsRequest{Namespace: temporalNamespace, MaximumPageSize: 1000})
	if err != nil {
		t.Logf("list open workflows: %v", err)
		return
	}
	for _, e := range resp.GetExecutions() {
		ex := e.GetExecution()
		if err := c.TerminateWorkflow(ctx, ex.GetWorkflowId(), ex.GetRunId(), "replay harness: scenario finished"); err != nil {
			t.Logf("terminate %s: %v", ex.GetWorkflowId(), err)
		}
	}
}

func waitForWorkerPollers(t *testing.T, c temporalclient.Client, taskQueue string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, tqType := range []enums.TaskQueueType{
		enums.TASK_QUEUE_TYPE_WORKFLOW,
		enums.TASK_QUEUE_TYPE_ACTIVITY,
	} {
		for {
			resp, err := c.DescribeTaskQueue(ctx, taskQueue, tqType)
			if err == nil && len(resp.GetPollers()) > 0 {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("worker pollers for %s (%s) never registered: %v", taskQueue, tqType, err)
			case <-time.After(50 * time.Millisecond):
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Scenario actions
// ---------------------------------------------------------------------------

// StartChat drives the production StartChat handler.
func (h *Harness) StartChat(workflowRef, prompt string, params map[string]any) *reliantv1.StartChatResponse {
	h.T.Helper()

	if params == nil {
		params = map[string]any{}
	}
	if _, ok := params["model"]; !ok {
		params["model"] = map[string]any{"id": "mock"}
	}

	protoParams := make(map[string]*structpb.Value, len(params))
	for k, v := range params {
		pv, err := structpb.NewValue(v)
		require.NoError(h.T, err, "workflow param %q must be structpb-encodable", k)
		protoParams[k] = pv
	}

	req := connect.NewRequest(&reliantv1.StartChatRequest{
		ProjectId: h.ProjectID,
		Workflow:  workflowRef,
		Messages: []*reliantv1.InputMessage{
			{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: prompt},
		},
		WorkflowParams: protoParams,
	})
	resp, err := h.ChatSvc.StartChat(h.Ctx, req)
	require.NoError(h.T, err, "StartChat")
	require.NotNil(h.T, resp.Msg.Chat)
	return resp.Msg
}

// SendMessage sends a follow-up user message to a started chat through the
// production ChatService handler, with the same mock model StartChat uses.
// It returns the error rather than failing the test, so it is safe to call
// from a scripted turn's During hook, which runs on an activity goroutine.
func (h *Harness) SendMessage(chatID, content string) error {
	model, err := structpb.NewValue(map[string]any{"id": "mock"})
	if err != nil {
		return err
	}
	_, err = h.ChatSvc.SendMessage(h.Ctx, connect.NewRequest(&reliantv1.SendMessageRequest{
		ChatId: chatID,
		Messages: []*reliantv1.InputMessage{
			{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: content},
		},
		WorkflowParams: map[string]*structpb.Value{"model": model},
	}))
	return err
}

// SendAgentMessage messages one thread of a started chat — a sub-agent —
// through the production ChatService handler, as the composer does. Like
// SendMessage it returns rather than failing the test, so a During hook can
// call it.
func (h *Harness) SendAgentMessage(chatID, threadID, content string) (*reliantv1.SendAgentMessageResponse, error) {
	resp, err := h.ChatSvc.SendAgentMessage(h.Ctx, connect.NewRequest(&reliantv1.SendAgentMessageRequest{
		ChatId:   chatID,
		ThreadId: threadID,
		Message:  content,
	}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

// ResolveQuestion answers a pending ask_question through the production
// QuestionService handler (same double-shape payload as the e2e stories —
// "answers" for the workflow, "reply" for thread persistence).
func (h *Harness) ResolveQuestion(questionID string, selected []string, freetext string) {
	h.T.Helper()
	answer := map[string]any{
		"answers": []any{
			map[string]any{
				"question": "The workflow is ready to continue. What would you like to do?",
				"selected": selected,
				"freetext": freetext,
			},
		},
	}
	if freetext != "" {
		answer["reply"] = freetext
	}
	data, err := json.Marshal(answer)
	require.NoError(h.T, err)
	dataStr := string(data)

	_, err = h.QuestionSvc.ResolveQuestion(h.Ctx, connect.NewRequest(&reliantv1.ResolveQuestionRequest{
		QuestionId:   questionID,
		Action:       "reply",
		ResponseData: &dataStr,
	}))
	require.NoError(h.T, err, "ResolveQuestion")
}

// ---------------------------------------------------------------------------
// Waiting
// ---------------------------------------------------------------------------

const (
	waitTimeout  = 60 * time.Second
	pollInterval = 100 * time.Millisecond
)

func (h *Harness) eventually(what string, cond func() (bool, string)) {
	h.T.Helper()
	deadline := time.Now().Add(waitTimeout)
	var last string
	for time.Now().Before(deadline) {
		ok, detail := cond()
		if ok {
			return
		}
		last = detail
		time.Sleep(pollInterval)
	}
	h.T.Fatalf("timed out after %s waiting for %s (last state: %s)", waitTimeout, what, last)
}

// WaitTemporalWorkflowDone blocks until the Temporal execution finishes
// cleanly.
func (h *Harness) WaitTemporalWorkflowDone(workflowID string) {
	h.T.Helper()
	h.WaitTemporalWorkflowDoneWithin(workflowID, waitTimeout)
}

// WaitTemporalWorkflowDoneWithin is WaitTemporalWorkflowDone for a scenario
// whose run is slower than waitTimeout by design (a machine wait).
func (h *Harness) WaitTemporalWorkflowDoneWithin(workflowID string, timeout time.Duration) {
	h.T.Helper()
	ctx, cancel := context.WithTimeout(h.Ctx, timeout)
	defer cancel()
	run := h.Stack.Temporal.GetWorkflow(ctx, workflowID, "")
	require.NoError(h.T, run.Get(ctx, nil), "temporal workflow %s should complete cleanly", workflowID)
}

// WaitWorkflowStatus polls the workflows table until the wanted status.
func (h *Harness) WaitWorkflowStatus(workflowID string, want db.WorkflowStatus) {
	h.T.Helper()
	h.eventually(fmt.Sprintf("workflow %s to reach status %s", workflowID, want), func() (bool, string) {
		wf, err := store.LoadWorkflow(h.Ctx, h.Stack.Repo.ORM(), workflowID)
		if err != nil || wf == nil {
			return false, fmt.Sprintf("get workflow: %v", err)
		}
		return wf.Status == want, fmt.Sprintf("status=%s", wf.Status)
	})
}

// RequireToolCallStatus fails unless a scripted tool call's durable row ended
// in want, and reports the row's recorded error. For a call the turn's
// capability set refused, that error is the refusal itself.
func (h *Harness) RequireToolCallStatus(toolCallID string, want core.ToolCallStatus) {
	h.T.Helper()
	tc, err := rowreads.Of(h.Stack.Repo).GetToolCall(h.Ctx, toolCallID)
	require.NoError(h.T, err, "get tool call %s", toolCallID)
	reason := "(no error recorded)"
	if tc.ErrorMessage != nil {
		reason = *tc.ErrorMessage
	}
	require.Equal(h.T, want, tc.Status, "tool call %s (%s) ended in status %d, want %d: %s",
		toolCallID, tc.ToolName, tc.Status, want, reason)
}

// WaitPendingQuestion polls until the chat has a pending ask_question.
func (h *Harness) WaitPendingQuestion(chatID string) *db.Question {
	h.T.Helper()
	var q *db.Question
	h.eventually("pending question on chat "+chatID, func() (bool, string) {
		// Oldest first: the newest pending question is the last.
		pending, err := store.NewQuestionExtStore(h.Stack.Repo.ORM()).ListPendingQuestionsByChat(h.Ctx, chatID)
		if err != nil || len(pending) == 0 {
			return false, fmt.Sprintf("pending questions: %d, %v", len(pending), err)
		}
		q = pending[len(pending)-1]
		return true, ""
	})
	return q
}

// ---------------------------------------------------------------------------
// History export
// ---------------------------------------------------------------------------

// ExportHistory fetches the full event history of the workflow's latest run
// and writes it as protojson (the `temporal workflow show --output json`
// compatible format that worker.ReplayWorkflowHistoryFromJSONFile consumes)
// to fixtures/<name>.json.
//
// Determinism note: protojson deliberately randomizes whitespace between
// runs, so the output is compact-marshaled and re-indented with
// encoding/json to keep the file layout stable. Event CONTENT (timestamps,
// run IDs, DB-generated IDs inside payloads) necessarily differs between
// generation runs — see fixtures/README.md.
//
// It also refuses to export a fixture whose scenario did not play its whole
// script. A partially-consumed script means the recorded history is a shorter
// shape than the scenario describes, and such a fixture still replays green —
// so it silently pins the wrong contract instead of failing. See
// ScriptedLLM.Consumed.
func (h *Harness) ExportHistory(workflowID, name string) {
	h.T.Helper()
	h.ExportRunHistory(workflowID, "", name)
}

// ExportRunHistory is ExportHistory for one execution of workflowID: runID
// "" is the latest, which is not the one a continue-as-new left behind.
func (h *Harness) ExportRunHistory(workflowID, runID, name string) {
	h.T.Helper()

	// Exhausted means the loop asked for a turn the script did not have, so it
	// got the SCRIPT EXHAUSTED filler instead of the intended reply. The
	// scenarios already assert this, but with assert (not require), so the
	// export still ran and overwrote a good fixture with a degenerate one —
	// which is exactly how the turn-stealing regression reached main wearing a
	// green suite. Refusing to write is the part that makes the check bite.
	require.False(h.T, h.LLM.Exhausted(),
		"fixture %s: the scenario ran past the end of its script, so at least one turn "+
			"was the SCRIPT EXHAUSTED filler rather than the reply the scenario intended. "+
			"Refusing to export. An auxiliary LLM request (title generation, compaction) "+
			"consuming a scripted turn is the usual cause — see ScriptedLLM.StreamResponse.",
		name)

	require.Equal(h.T, h.LLM.Scripted(), h.LLM.Consumed(),
		"fixture %s: scenario consumed %d of %d scripted turns — the exported history "+
			"would pin a shorter shape than this scenario describes. Either an auxiliary "+
			"LLM request (title generation, compaction) consumed a turn — see "+
			"ScriptedLLM.StreamResponse — or a scripted tool call was refused, so the "+
			"turns it would have led to never ran; check that call's tool result.",
		name, h.LLM.Consumed(), h.LLM.Scripted())

	ctx, cancel := context.WithTimeout(h.Ctx, 30*time.Second)
	defer cancel()

	iter := h.Stack.Temporal.GetWorkflowHistory(ctx, workflowID, runID, false, enums.HISTORY_EVENT_FILTER_TYPE_ALL_EVENT)
	var events []*historypb.HistoryEvent
	for iter.HasNext() {
		event, err := iter.Next()
		require.NoError(h.T, err, "iterate history for %s", workflowID)
		events = append(events, event)
	}
	require.NotEmpty(h.T, events, "workflow %s must have history events", workflowID)

	hist := &historypb.History{Events: events}
	raw, err := protojson.Marshal(hist)
	require.NoError(h.T, err, "marshal history for %s", workflowID)

	// Normalize whitespace: protojson injects non-deterministic spacing.
	var compact bytes.Buffer
	require.NoError(h.T, json.Compact(&compact, raw))
	var indented bytes.Buffer
	require.NoError(h.T, json.Indent(&indented, compact.Bytes(), "", "  "))
	indented.WriteByte('\n')

	path := filepath.Join("fixtures", name+".json")
	require.NoError(h.T, os.WriteFile(path, indented.Bytes(), 0o644), "write fixture %s", path)

	h.T.Logf("fixture %s: %d history events, %d bytes", path, len(events), indented.Len())
}

// ---------------------------------------------------------------------------
// Local tool execution (hermetic "daemon"), replica of e2e/stories
// ---------------------------------------------------------------------------

type localDaemonExecutor struct {
	inner  *toolexec.LocalToolExecutor
	client daemon.Client
}

func newLocalDaemonExecutor(factory *tools.ToolsFactory) *localDaemonExecutor {
	inner := toolexec.NewLocalToolExecutor(factory)
	client := daemon.NewLocalClient()
	inner.SetDaemonClient(client)
	return &localDaemonExecutor{inner: inner, client: client}
}

func (e *localDaemonExecutor) ExecuteTool(ctx context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	start := time.Now()
	timeoutMs := 0
	if req.Timeout > 0 {
		timeoutMs = int(req.Timeout.Milliseconds())
	}

	contextMap := map[string]interface{}{
		"user_id":    req.UserID,
		"chat_id":    req.ChatID,
		"thread":     req.Thread,
		"message_id": req.MessageID,
		"project": map[string]interface{}{
			"id":   req.ProjectID,
			"path": req.ProjectPath,
			"name": req.ProjectName,
		},
	}
	if req.WorktreePath != "" {
		contextMap["worktree"] = map[string]interface{}{
			"id":   req.WorktreeID,
			"path": req.WorktreePath,
		}
	}

	res := e.inner.ExecuteToolWithDaemon(ctx, req.ToolName, req.ToolInput, req.ToolCallID, timeoutMs, contextMap, e.client)
	return &toolexec.ToolResult{
		Success:      res.Success,
		IsError:      res.IsError,
		Backgrounded: res.Backgrounded,
		Content:      res.Content,
		Metadata:     res.Metadata,
		BinaryParts:  res.BinaryParts,
		StartTime:    start,
		EndTime:      time.Now(),
		ErrorMessage: res.ErrorMessage,
		ErrorCode:    res.ErrorCode,
	}, nil
}

func (e *localDaemonExecutor) Close() error { return nil }

// ---------------------------------------------------------------------------
// A machine that is still starting when the run begins
// ---------------------------------------------------------------------------

// machineStartingRouter is the daemon router of a chat whose machine is still
// coming up: offline (and "still starting" when woken) until upAfter has
// passed since the run's first check, online from then on. Only the methods
// the run's preflight touches are implemented, so the scenario that uses it
// must make no tool calls.
type machineStartingRouter struct {
	toolexec.DaemonRouter

	upAfter time.Duration

	mu         sync.Mutex
	firstCheck time.Time
}

func (r *machineStartingRouter) up() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.firstCheck.IsZero() {
		r.firstCheck = time.Now()
	}
	return time.Since(r.firstCheck) >= r.upAfter
}

func (r *machineStartingRouter) IsDaemonOnline(context.Context, string, *toolexec.DaemonSelector) (bool, error) {
	return r.up(), nil
}

func (r *machineStartingRouter) EnsureAwake(context.Context, string, *toolexec.DaemonSelector) (string, error) {
	if r.up() {
		return "replayfix-machine", nil
	}
	return "replayfix-machine", fmt.Errorf("your machine is still starting: %w", toolexec.ErrDaemonPending)
}

// ---------------------------------------------------------------------------
// No-op streaming hub
// ---------------------------------------------------------------------------

type noopStreamingHub struct{}

func (noopStreamingHub) Publish(ctx context.Context, chatID string, delta streaming.StreamingDelta) {
}
func (noopStreamingHub) PublishEvent(ctx context.Context, event streaming.ChatEvent) {}
func (noopStreamingHub) Subscribe(ctx context.Context, chatID string) streaming.Subscription {
	return noopSubscription{}
}
func (noopStreamingHub) SubscriberCount(chatID string) int { return 0 }
func (noopStreamingHub) TotalSubscriberCount() int         { return 0 }
func (noopStreamingHub) Stats() streaming.HubStats         { return streaming.HubStats{} }
func (noopStreamingHub) IsConnected() bool                 { return true }
func (noopStreamingHub) Close() error                      { return nil }

type noopSubscription struct{}

func (noopSubscription) Events() <-chan streaming.StreamingDelta { return nil }
func (noopSubscription) Unsubscribe()                            {}

// ---------------------------------------------------------------------------
// Misc
// ---------------------------------------------------------------------------

func shortID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}
