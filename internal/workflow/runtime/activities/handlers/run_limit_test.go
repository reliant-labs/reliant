// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentruns"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// faultyLaunches is one marked or unmarked launch event whose first failures
// reads fail.
type faultyLaunches struct {
	mu       sync.Mutex
	marked   bool
	failures int
	reads    int
}

func (f *faultyLaunches) GetTriggerEventByChat(_ context.Context, kind core.TriggerEventKind, _ string) (*core.TriggerEvent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.failures > 0 {
		f.failures--
		return nil, errors.New("database unavailable")
	}
	if kind != core.TriggerEventKindAgentStartRun || !f.marked {
		return nil, core.ErrTriggerEventNotFound
	}
	return &core.TriggerEvent{Kind: kind, Payload: map[string]any{core.PayloadEndUserRun: true, core.PayloadEndUserRunOf: "eu-a"}}, nil
}

func (f *faultyLaunches) GetTrigger(context.Context, string) (*core.Trigger, error) {
	return nil, core.ErrTriggerNotFound
}

func (f *faultyLaunches) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// launchChats is the chat reads a launch limit asks: every chat is there but
// the ones in gone, and err fails each read.
type launchChats struct {
	mu    sync.Mutex
	gone  map[string]bool
	err   error
	reads int
}

func (c *launchChats) GetChat(_ context.Context, id string) (*db.Chat, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	switch {
	case c.err != nil:
		return nil, c.err
	case c.gone[id]:
		return nil, core.ErrChatNotFound
	}
	return &db.Chat{ID: id}, nil
}

func (c *launchChats) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// deletedMidRead is a chat deleted right after the first read made of it,
// whichever read that is. Its delete takes the chat and the link to its launch
// event.
type deletedMidRead struct{ deleted bool }

func (d *deletedMidRead) GetTriggerEventByChat(_ context.Context, kind core.TriggerEventKind, _ string) (*core.TriggerEvent, error) {
	linked := !d.deleted
	d.deleted = true
	if !linked || kind != core.TriggerEventKindAgentStartRun {
		return nil, core.ErrTriggerEventNotFound
	}
	return &core.TriggerEvent{Kind: kind, Payload: map[string]any{core.PayloadEndUserRun: true}}, nil
}

func (d *deletedMidRead) GetChat(_ context.Context, id string) (*db.Chat, error) {
	gone := d.deleted
	d.deleted = true
	if gone {
		return nil, core.ErrChatNotFound
	}
	return &db.Chat{ID: id}, nil
}

// A chat with no launch event is ordinary only while it is there to be read.
func TestLaunchLimits_AChatThatIsGone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("deleted between the two reads", func(t *testing.T) {
		t.Parallel()
		deleted := &deletedMidRead{}
		limits := &launchLimits{chats: deleted}
		limit, err := limits.read(ctx, deleted, "chat")
		require.NoError(t, err)
		assert.True(t, limit.Limited, "the event is read before the chat")
	})

	t.Run("gone", func(t *testing.T) {
		t.Parallel()
		events, chats := &faultyLaunches{}, &launchChats{gone: map[string]bool{"chat": true}}
		limits := &launchLimits{chats: chats}
		for range 2 {
			limit, err := limits.read(ctx, events, "chat")
			require.NoError(t, err)
			assert.True(t, limit.Limited)
			assert.Empty(t, limit.EndUserID)
		}
		assert.Equal(t, 2, chats.count(), "not remembered")
	})

	t.Run("there", func(t *testing.T) {
		t.Parallel()
		events, chats := &faultyLaunches{}, &launchChats{}
		limits := &launchLimits{chats: chats}
		for range 3 {
			limit, err := limits.read(ctx, events, "chat")
			require.NoError(t, err)
			assert.False(t, limit.Limited)
		}
		assert.Equal(t, 1, chats.count(), "read once for a chat, not at every call")
	})

	t.Run("unreadable", func(t *testing.T) {
		t.Parallel()
		events, chats := &faultyLaunches{}, &launchChats{err: errors.New("chat not found: invalid connection")}
		limits := &launchLimits{chats: chats}
		_, err := limits.read(ctx, events, "chat")
		require.Error(t, err)
		assert.Equal(t, launchReadAttempts, chats.count())
		// Worth another attempt whatever the words around it say.
		var retried interface{ RetriedByIdentity() }
		assert.ErrorAs(t, fmt.Errorf("action node invalid: %w", err), &retried)
	})

	t.Run("a marked chat asks only for its event", func(t *testing.T) {
		t.Parallel()
		chats := &launchChats{gone: map[string]bool{"chat": true}}
		limit, err := (&launchLimits{chats: chats}).read(ctx, &faultyLaunches{marked: true}, "chat")
		require.NoError(t, err)
		assert.Equal(t, "eu-a", limit.EndUserID)
		assert.Zero(t, chats.count())
	})
}

// One failed read is tried again and the answer is remembered; a failure that
// lasts is an error, never an answer, and is not remembered.
func TestLaunchLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	for _, marked := range []bool{true, false} {
		events := &faultyLaunches{marked: marked, failures: 1}
		limits := &launchLimits{chats: &launchChats{}}
		limit, err := limits.read(ctx, events, "chat")
		require.NoError(t, err)
		assert.Equal(t, marked, limit.Limited)
		if marked {
			assert.Equal(t, "eu-a", limit.EndUserID)
		}
		read := events.count()
		_, err = limits.read(ctx, events, "chat")
		require.NoError(t, err)
		assert.Equal(t, read, events.count(), "remembered")
	}

	events := &faultyLaunches{failures: 1000}
	limits := &launchLimits{chats: &launchChats{}}
	_, err := limits.read(ctx, events, "chat")
	require.Error(t, err)
	assert.Equal(t, launchReadAttempts, events.count())
	events.mu.Lock()
	events.failures, events.marked = 0, true
	events.mu.Unlock()
	limit, err := limits.read(ctx, events, "chat")
	require.NoError(t, err)
	assert.True(t, limit.Limited, "a failure was not remembered")

	// No chat and no database have no launch to read.
	for name, chatID := range map[string]string{"no chat": "", "no database": "chat"} {
		var none *launchLimits
		source := runevents.LaunchEvents(events)
		if name == "no database" {
			source = nil
		}
		limit, err := none.read(ctx, source, chatID)
		require.NoError(t, err, name)
		assert.False(t, limit.Limited, name)
	}
}

// With no chat, by a chat or by its id, nothing says how the run was launched:
// that is not "no limit", and another attempt would answer the same.
func TestLaunchLimits_OfNoChat(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	limits, events := &launchLimits{}, &faultyLaunches{}

	_, ofNil := limits.of(ctx, events, nil)
	_, byID := limits.read(ctx, events, "")
	_, onContext := authz.LimitOf(limits.context(ctx, events, ""), &db.Chat{})
	step, stepErr := limits.step(ctx, events, RuntimeContext{})

	for name, err := range map[string]error{"no chat": ofNil, "no chat id": byID, "a context": onContext, "a step": stepErr} {
		require.ErrorIs(t, err, authz.ErrLimitNotSaid, name)
		var app *temporal.ApplicationError
		require.ErrorAs(t, err, &app, name)
		assert.True(t, app.NonRetryable(), name)
	}
	assert.False(t, step.EndUserRun)
	assert.Zero(t, events.reads, "there is no launch event to look for")
}

// An ordinary run whose launch event cannot be read is not handed fewer tools:
// the turn fails, to be run again.
func TestCallLLM_AnUnreadableLaunchFailsTheTurn(t *testing.T) {
	t.Parallel()
	preloaded := []string{tools.ToolFetch, tools.ToolListRuns, tools.ToolListTriggers}

	f := setupNoMachineFixture(t, false)
	want := f.offeredTools(t, preloaded, nil)

	f.callLLM.triggers = &faultyLaunches{failures: 1}
	f.callLLM.limits = &launchLimits{chats: &launchChats{}}
	assert.Equal(t, want, f.offeredTools(t, preloaded, nil), "one failed read changes nothing")

	f.callLLM.triggers = &faultyLaunches{failures: 1000}
	f.callLLM.limits = &launchLimits{chats: &launchChats{}}
	var out CallLLMOutput
	err := f.h.ExecuteActivity(f.callLLM.Execute, callLLMInput(f.chat.ID, f.chat.ID, "mock-model"), &out)
	require.ErrorContains(t, err, "started from an end user's run")
}

// A run started from an end user's run has, of every registered tool, what an
// end user's own run has: for an agent's turn and for a step.
func TestARunStartedFromAnEndUsersRunHasAnEndUsersTools(t *testing.T) {
	t.Parallel()
	var names []string
	for _, def := range tools.GetToolRegistry() {
		names = append(names, def.Name)
	}
	names = append(names, tools.ToolSpawn)

	f := setupNoMachineFixture(t, false)
	endUser := setupNoMachineFixture(t, false)
	_, err := endUser.h.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
	require.NoError(t, err)
	_, err = endUser.h.DB().Exec(`UPDATE chats SET end_user_id = 'eu-a', no_machine = true WHERE id = $1`, endUser.chat.ID)
	require.NoError(t, err)
	markChatNoMachine(t, f.h, f.chat.ID)
	markLaunchedFromEndUserRun(t, f)
	f.callLLM.triggers = NewTriggerReads(f.h.Repo().ORM())

	// Every name written by the workflow, so the classes that need one get
	// it; a name no end user's run may write is judged without it below.
	for _, written := range []bool{false, true} {
		var declared []string
		for _, name := range names {
			if !written || tools.EndUserNamingRefusal([]string{name}) == "" {
				declared = append(declared, name)
			}
		}
		turn := func(f *noMachineFixture) []string {
			t.Helper()
			input := callLLMInput(f.chat.ID, f.chat.ID, "mock-model")
			if written {
				input.Runtime.Written = &activitytypes.WrittenConfig{Tools: declared}
			}
			input.Node.GetCallLlm().ToolsConfig = &reliantv1.ToolsConfig{
				PreloadedTools: celStringListLiteral(declared),
				LoadableTools:  celStringListLiteral([]string{"*"}),
			}
			var out CallLLMOutput
			require.NoError(t, f.h.ExecuteActivity(f.callLLM.Execute, input, &out))
			caps := tools.CapabilitiesFromProto(out.GetCapabilities())
			require.True(t, caps.EndUserRun)
			var has []string
			for _, name := range names {
				if caps.Offers(name) || caps.CanLoad(name) {
					has = append(has, name)
				}
			}
			slices.Sort(has)
			return has
		}
		assert.Equal(t, turn(endUser), turn(f), "written: %v", written)
	}

	// A step is refused by one rule, on the one flag both kinds of run carry.
	ctx := context.Background()
	marked := &launchLimits{}
	rtx, err := marked.step(ctx, NewTriggerReads(f.h.Repo().ORM()), RuntimeContext{ChatID: f.chat.ID})
	require.NoError(t, err)
	require.True(t, rtx.EndUserRun)
	for _, name := range names {
		assert.Equal(t, endUserStepRefusal(RuntimeContext{EndUserRun: true}, name, nil), endUserStepRefusal(rtx, name, nil), name)
	}
}

// What was refused to a run started from an end user's run before it was
// limited as one is still refused, to a call and to the model's set.
func TestARunStartedFromAnEndUsersRunGainsNothing(t *testing.T) {
	t.Parallel()
	// The tools refused by name then; every go-to-market tool was too.
	refused := []string{
		tools.ToolCreateTriggerActivation, tools.ToolUpdateTriggerActivation, tools.ToolEnableTrigger,
		tools.ToolPauseTrigger, tools.ToolDeleteTrigger, tools.ToolFireTrigger,
		tools.ToolCreateWorkflow, tools.ToolEditWorkflow, tools.ToolWriteWorkflow,
		tools.ToolWriteScenario, tools.ToolEditScenario, tools.ToolDeleteScenario, tools.RunScenarioToolName,
		tools.ToolManageMachine, tools.ToolManageMachinePool, tools.ToolManageChange,
		tools.ToolStopChangeArm,
	}
	for _, def := range tools.GetToolRegistry() {
		if slices.Contains(def.Tags, tools.TagGTM) {
			refused = append(refused, def.Name)
		}
	}
	require.Greater(t, len(refused), 17)

	ctx := context.Background()
	marked := &ExecuteToolsActivity{triggers: markedLaunch{}}
	for _, name := range refused {
		assert.True(t, tools.EndUserNeverHas(name), name)
		why := marked.endUserStartedRefusal(ctx, "chat", name)
		assert.Contains(t, why, "was not run", name)
		assert.Contains(t, why, "end users' runs", name)
		caps := tools.ResolveCapabilities(tools.CapabilityInputs{
			Access:     tools.ResolveToolAccess([]string{name}, []string{"*"}, nil),
			Permission: tools.PermissionOrchestrator,
			EndUserRun: true,
			Written:    []string{name},
		})
		assert.False(t, caps.Offers(name) || caps.CanLoad(name), name)
	}
}

// Each refusal says which step is refused and what to write instead, in words
// that hold for an end user's run and for one started from it.
func TestLimitedRunRefusalsHoldForBothKindsOfRun(t *testing.T) {
	t.Parallel()
	for _, name := range []string{tools.ToolListRuns, tools.ToolStartRun, tools.ShellToolName, tools.ToolRemember, tools.ToolFireTrigger} {
		why := tools.EndUserStepRefusal(name, false, nil, nil)
		require.NotEmpty(t, why, name)
		assert.True(t, strings.HasPrefix(why, "'"+name+"'"), why)
		assert.Contains(t, why, "The same holds for a run started from one of your end users' runs", name)
	}
}

// The run start_run starts from such a run is limited from its first load and
// its first turn.
func TestARunStartRunStartsFromAnEndUsersRunIsLimited(t *testing.T) {
	t.Parallel()
	f := setupNoMachineFixture(t, false)
	markLaunchedFromEndUserRun(t, f)
	launcher := &chatLauncher{t: t, f: f}
	starter := startRunNodeExecutor{tool: tools.NewStartRunTool(tools.WithChats(f.h.Repo()),
		store.NewTriggerEventExtStore(f.h.Repo().ORM()), agentruns.New(launcher, nil))}
	out := f.execute(t, starter, orchestratorOffering(tools.StartRunToolName), message.ToolCall{ID: "call-start", Name: tools.StartRunToolName,
		Input: `{"workflow":"builtin://agent","message":"go"}`})
	require.Len(t, out.GetToolResults(), 1)
	require.False(t, out.GetToolResults()[0].GetIsError(), out.GetToolResults()[0].GetContent())
	require.NotNil(t, launcher.started)
	child := launcher.started.chat.ID

	loaded, err := NewLoadWorkflowActivity(catalogpintest.Repo(t, f.h.Repo()), workspaceRowsOf(f.h.Repo())).
		WithLaunchEvents(NewTriggerReads(f.h.Repo().ORM())).
		Execute(context.Background(), LoadWorkflowInput{WorkflowName: "builtin://agent", ChatID: child, Root: true})
	require.NoError(t, err)
	assert.Equal(t, activitytypes.EndUserInputsFromElsewhere, loaded.EndUserInputs)

	// A turn whose load did not say goes by the launch event.
	_, err = store.InsertContextWindow(context.Background(), f.h.Repo().ORM(), &db.ContextWindow{ID: child + ":" + child + ":0", ThreadID: child})
	require.NoError(t, err)
	f.h.CreateTestUserMessage(context.Background(), child, child)
	f.callLLM.triggers = NewTriggerReads(f.h.Repo().ORM())
	turn := &noMachineFixture{h: f.h, chat: launcher.started.chat, callLLM: f.callLLM, driver: f.driver}
	offered := turn.offeredTools(t, []string{tools.ToolFetch, tools.ToolCreateTriggerActivation}, nil)
	assert.True(t, turn.caps.EndUserRun)
	assert.Contains(t, offered, tools.ToolFetch)
	assert.NotContains(t, offered, tools.ToolCreateTriggerActivation)
}
