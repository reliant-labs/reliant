// Copyright (c) 2026 Reliant Labs
package workersetup

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	natsserver "github.com/nats-io/nats-server/v2/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/planningtest"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/providerbackoff/providerbackofftest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// The router asks which chats have an end user through these, and this keeps
// which chats it asked about.
type askedRecords struct {
	rowreads.Reads

	mu    sync.Mutex
	asked []string
}

func (r *askedRecords) ChatHasEndUser(ctx context.Context, chatID string) (bool, error) {
	r.mu.Lock()
	r.asked = append(r.asked, chatID)
	r.mu.Unlock()
	return r.Reads.ChatHasEndUser(ctx, chatID)
}

// SetChatDaemon on an idle chat starts and signals nothing: these panic if it
// ever does.
type unusedTemporal struct{ chat.Temporal }

type unusedPause struct{ runs.PauseController }

// An owner's chat with no machine is connected to one while its run goes on.
// The mark that keeps a call off a machine is set per call from the chat's row,
// so the next tool call reaches the machine, through a send that names it.
func TestAMachineConnectedMidRunIsReachedByTheNextToolCall(t *testing.T) {
	t.Parallel()
	const owner, machine, checkout = "owner-1", "d1", "/home/u/projects/p"
	env := storetest.New(t)
	repo := env.Repo
	ctx, now := context.Background(), time.Now().UTC()
	projectID, chatID := uuid.NewString(), uuid.NewString()

	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: owner, Name: "p", Path: checkout,
		CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, rowreads.Of(repo).CreateRepo(ctx, &core.Repo{ID: uuid.NewString(), ProjectID: projectID, Name: "root",
		CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: owner, ProjectID: projectID, Title: "c",
		NoMachine: true, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now}))
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: machine, UserID: owner}))
	require.NoError(t, rowreads.Of(repo).UpsertProjectDaemon(ctx, projectID, machine, checkout, nil))
	_, err := store.UpsertDaemonAttachment(ctx, env.ORM, &core.DaemonAttachment{DaemonID: machine, UserID: owner,
		Source: core.DaemonAttachmentSourceInbound, AttachedAt: now.Add(-time.Hour), LastStreamActivity: now})
	require.NoError(t, err)

	// The machine: it answers that it is there, and keeps the commands it gets.
	opts := natsserver.DefaultTestOptions
	opts.Port = -1
	server := natsserver.RunServer(&opts)
	t.Cleanup(server.Shutdown)
	nc, err := nats.Connect(server.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	_, err = nc.Subscribe("tools.online."+owner+"."+machine, func(m *nats.Msg) { _ = m.Respond([]byte("true")) })
	require.NoError(t, err)
	var mu sync.Mutex
	var commands []string
	_, err = nc.Subscribe("daemon.command."+owner+"."+machine, func(m *nats.Msg) {
		var sent struct {
			CommandType string `json:"command_type"`
		}
		_ = json.Unmarshal(m.Data, &sent)
		mu.Lock()
		commands = append(commands, sent.CommandType)
		mu.Unlock()
		_ = m.Respond([]byte(`{"success":false,"error_message":"not this time"}`))
	})
	require.NoError(t, err)
	require.NoError(t, nc.Flush())
	received := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), commands...)
	}

	// The worker's router, executor and ExecuteTools activity, under the
	// interceptor that names each activity's chat.
	records := &askedRecords{Reads: rowreads.Of(repo)}
	router := toolexec.NewNATSDaemonRouter(nc, toolexec.WithDatabase(records))
	t.Cleanup(func() { _ = router.Close() })
	factory := tools.NewToolsFactory(&tools.ToolsOptions{Repo: env.ORM, Placement: daemonplacement.NewRecords(env.ORM),
		WorktreeChats: store.NewChatExtStore(env.ORM), RunMachine: toolexec.NewRunMachine(router)})
	executor := toolexec.NewRemoteExecutor(router)
	executor.SetServerExecutor(toolexec.NewLocalToolExecutor(factory))
	executeTools := handlers.NewExecuteToolsActivity(handlers.ExecuteToolsDeps{Store: rowreads.WithRepo(repo),
		Rows: handlers.NewWorkspaceRows(env.ORM), ToolCalls: handlers.NewToolCalls(env.ORM), ToolExecutor: executor,
		Preemption: store.NewAgentMessageExtStore(env.ORM), Triggers: handlers.NewTriggerReads(env.ORM)})
	activities := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	activities.SetWorkerOptions(worker.Options{Interceptors: []interceptor.WorkerInterceptor{&machineFence{}}})
	activities.RegisterActivity(executeTools.Execute)
	// A tool that runs on the server and sends to the machine it names.
	createWorktree := func() (string, bool) {
		value, err := activities.ExecuteActivity(executeTools.Execute, activitytypes.ActivityInput{
			Runtime: activitytypes.RuntimeContext{ChatID: chatID, Thread: chatID},
			Node: &reliantv1.Node{Type: "execute_tools", Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls: []*reliantv1.ToolCallMsg{{Id: "call-" + uuid.NewString(), Name: tools.WorktreeToolName,
					Input: `{"action":"create","name":"feature-a"}`}},
			}}},
		})
		require.NoError(t, err)
		var out handlers.ExecuteToolsOutput
		require.NoError(t, value.Get(&out))
		require.Len(t, out.GetToolResults(), 1)
		return out.GetToolResults()[0].GetContent(), out.GetToolResults()[0].GetIsError()
	}

	content, failed := createWorktree()
	assert.True(t, failed)
	assert.Equal(t, nomachine.Refusal(tools.WorktreeToolName), content, "refused while the chat has no machine")
	assert.Empty(t, received(), "nothing reaches a machine")

	chats, err := chat.New(chat.Deps{
		Logger: slog.Default(), Config: &typedconfig.Config{}, Repo: catalogpintest.Repo(t, repo), Writer: messagewrite.Over(repo),
		Locks: locks.NewFromORM(env.ORM), Chats: chataccess.NewFromORM(env.ORM), Projects: projectaccess.NewFromORM(env.ORM),
		ChatRows: store.NewChatExtStore(env.ORM), ChatViews: store.NewChatsWithActivityExtStore(env.ORM),
		ChatLists: store.NewChatsWithActivityExtStore(env.ORM), ChatProjects: store.NewChatProjectExtStore(env.ORM),
		Selections: store.NewChatSelectionExtStore(env.ORM), Workflows: store.NewWorkflowExtStore(env.ORM),
		Worktrees: store.NewWorktreeExtStore(env.ORM), ProjectRows: store.NewProjectExtStore(env.ORM),
		TriggerEvents: store.NewTriggerEventExtStore(env.ORM), TriggerReads: store.NewTriggerEventExtStore(env.ORM),
		StepExecutions: store.NewStepExecutionExtStore(env.ORM), LastRequests: store.NewThreadRequestSnapshotExtStore(env.ORM),
		QuestionResolver: questions.NewFromRepo(repo), Questions: store.NewQuestionExtStore(env.ORM),
		Spawns: store.NewToolCallExtStore(env.ORM), Backoff: providerbackofftest.New(t, repo),
		Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(env.ORM), Announcer: chatupdates.Over(repo)}),
		AgentMessages: store.NewAgentMessageExtStore(env.ORM), Messages: store.NewMessageExtStore(env.ORM),
		ToolBlocks: store.NewMessageContentBlockExtStore(env.ORM), MessageReads: store.NewMessageExtStore(env.ORM),
		ContentBlockReads: store.NewMessageContentBlockExtStore(env.ORM), Senders: store.NewThreadExtStore(env.ORM),
		Plans: planningtest.New(t, repo), Temporal: unusedTemporal{}, Pause: unusedPause{},
		Attendance: handlers.Attendance{Store: rowreads.WithRepo(repo), Triggers: handlers.NewTriggerReads(env.ORM)},
	})
	require.NoError(t, err)
	_, err = chats.SetChatDaemon(context.WithValue(ctx, auth.UserIDContextKey, owner),
		connect.NewRequest(&reliantv1.SetChatDaemonRequest{ChatId: chatID, DaemonId: machine}))
	require.NoError(t, err)

	content, _ = createWorktree()
	assert.NotContains(t, content, nomachine.ErrNoMachine.Error())
	// The worktree tool sends this one with SendDaemonCommandToDaemon.
	assert.Contains(t, received(), "worktree.create", "the next call reaches the connected machine: %s", content)
	assert.Contains(t, records.asked, chatID, "the router was told whose work it is")
}
