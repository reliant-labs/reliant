// Copyright (c) 2026 Reliant Labs
package workflowevent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

const endUsersWords = "please cancel my order"

// memory is a Dispatcher's collaborators held in memory: the recorded trigger
// events, the triggers, the launch events and the chats.
type memory struct {
	events   map[string]*core.TriggerEvent
	triggers []*core.Trigger
	launched map[string]*core.TriggerEvent
	chats    map[string]*core.ChatRow
	specs    map[string]launch.Spec

	// chatReadErr and launchReadErr fail those reads; failures counts down
	// how many times launchReadErr is answered, negative for always.
	chatReadErr, launchReadErr error
	failures                   int
	// launchErr is what Launch answers instead of launching.
	launchErr error

	// chatReads counts GetChatRow. onLaunchRead runs before a launch event is
	// read, where a concurrent delete lands.
	chatReads    int
	onLaunchRead func()
}

func newMemory() *memory {
	return &memory{events: map[string]*core.TriggerEvent{}, launched: map[string]*core.TriggerEvent{},
		chats: map[string]*core.ChatRow{}, specs: map[string]launch.Spec{}, failures: -1}
}

func (m *memory) dispatcher() *Dispatcher { return NewDispatcher(m, m, m, nil) }

// withChats gives each run the owner's chat, so that it reads as still there.
func (m *memory) withChats(chatIDs ...string) *memory {
	for _, id := range chatIDs {
		m.chats[id] = &core.ChatRow{ID: id}
	}
	return m
}

func (m *memory) GetConnection(context.Context, string, string) (*core.Connection, error) {
	return nil, core.ErrChatNotFound
}

func (m *memory) GetIntegrationAccessSubject(context.Context, string, string, time.Time) (string, error) {
	return "", nil
}

func (m *memory) CreateTriggerEvent(_ context.Context, ev *core.TriggerEvent) (bool, error) {
	if _, ok := m.events[ev.DedupeKey]; ok {
		return false, nil
	}
	m.events[ev.DedupeKey] = ev
	return true, nil
}

func (m *memory) GetTriggerEventByDedupe(_ context.Context, _ core.TriggerEventKind, key string) (*core.TriggerEvent, error) {
	if ev, ok := m.events[key]; ok {
		return ev, nil
	}
	return nil, core.ErrTriggerEventNotFound
}

func (m *memory) ListTriggersForUser(context.Context, core.TriggerFilters) ([]*core.Trigger, error) {
	return m.triggers, nil
}

func (m *memory) GetTriggerEventByChatID(_ context.Context, chatID string) (*core.TriggerEvent, error) {
	if m.onLaunchRead != nil {
		m.onLaunchRead()
	}
	if m.launchReadErr != nil && m.failures != 0 {
		m.failures--
		return nil, m.launchReadErr
	}
	if ev, ok := m.launched[chatID]; ok {
		return ev, nil
	}
	return nil, core.ErrTriggerEventNotFound
}

func (m *memory) GetChatRow(_ context.Context, id string) (*core.ChatRow, error) {
	m.chatReads++
	if m.chatReadErr != nil {
		return nil, m.chatReadErr
	}
	if chat, ok := m.chats[id]; ok {
		return chat, nil
	}
	return nil, core.ErrChatNotFound
}

// Launch records the launch event the way the launcher does.
func (m *memory) Launch(_ context.Context, ev launch.Event, spec launch.Spec) (*launch.Result, error) {
	if m.launchErr != nil {
		return nil, m.launchErr
	}
	m.launched[spec.NewChatID] = &core.TriggerEvent{Kind: ev.Kind, TriggerID: &ev.TriggerID, Payload: ev.Payload}
	m.specs[spec.NewChatID] = spec
	return &launch.Result{Chat: &db.Chat{ID: spec.NewChatID}}, nil
}

// watch adds an ad hoc trigger listening to src.
func (m *memory) watch(t *testing.T, name string, src Source) *core.Trigger {
	t.Helper()
	config, err := json.Marshal(src)
	require.NoError(t, err)
	tr := &core.Trigger{ID: uuid.NewString(), UserID: "owner", Name: name, Kind: core.TriggerKindWorkflowEvent,
		Enabled: true, Workflow: name, Message: "look at that run", Config: config}
	m.triggers = append(m.triggers, tr)
	return tr
}

// sourceEvent is a run of workflowName reaching outcome. A nil stamp is an event
// that does not say whose run it was.
func sourceEvent(chatID, workflowName string, outcome core.RunEventOutcome, stamp *bool) *core.RunEvent {
	payload := map[string]any{
		"chat_id": chatID, "workflow_name": workflowName, "outcome": string(outcome),
		"summary": endUsersWords, "prompt": endUsersWords, "error": endUsersWords, "chat_title": endUsersWords,
	}
	if stamp != nil {
		runevents.MarkEndUserRun(payload, *stamp)
	}
	return &core.RunEvent{ID: uuid.NewString(), UserID: "owner", ChatID: chatID, WorkflowName: workflowName,
		Outcome: outcome, Payload: payload, OccurredAt: time.Now().UTC()}
}

func yes() *bool { v := true; return &v }
func no() *bool  { v := false; return &v }

// dispatchOne dispatches ev and returns what happened for trigger.
func dispatchOne(t *testing.T, d *Dispatcher, ev *core.RunEvent, trigger *core.Trigger) Result {
	t.Helper()
	results, err := d.Dispatch(context.Background(), ev)
	require.NoError(t, err)
	for _, r := range results {
		if r.TriggerID == trigger.ID {
			return r
		}
	}
	t.Fatalf("no result for trigger %s in %+v", trigger.Name, results)
	return Result{}
}

func assertNoWords(t *testing.T, row *core.TriggerEvent) {
	t.Helper()
	for _, field := range []string{"summary", "prompt", "error", "chat_title"} {
		assert.Empty(t, row.Payload[field], field)
	}
}

func TestDispatch_EndUserRunsAreOffByDefault(t *testing.T) {
	t.Parallel()
	for _, outcome := range []core.RunEventOutcome{core.RunEventFinished, core.RunEventFailed, core.RunEventBlocked} {
		t.Run(string(outcome), func(t *testing.T) {
			t.Parallel()
			m := newMemory().withChats("their-run", "own-run")
			tr := m.watch(t, "reactor", Source{})
			ev := sourceEvent("their-run", "support", outcome, yes())

			res := dispatchOne(t, m.dispatcher(), ev, tr)

			assert.Equal(t, core.TriggerEventSkipped, res.Outcome)
			assert.Equal(t, endUserRunSkipped, res.Detail)
			assert.Empty(t, m.specs, "nothing launches")
			row := m.events[dedupeKey(tr.ID, ev.ID)]
			require.NotNil(t, row)
			assert.True(t, runevents.IsEndUserRun(row.Payload))
			assertNoWords(t, row)
			assert.Equal(t, endUsersWords, ev.Payload["summary"], "the run event itself is left alone")

			own := dispatchOne(t, m.dispatcher(), sourceEvent("own-run", "support", outcome, no()), tr)
			assert.Equal(t, core.TriggerEventLaunched, own.Outcome, own.Detail)
		})
	}
}

func TestDispatch_EndUserRunsOnLaunchesAMarkedRun(t *testing.T) {
	t.Parallel()
	m := newMemory().withChats("their-run", "own-run")
	tr := m.watch(t, "reactor", Source{EndUserRuns: true})

	res := dispatchOne(t, m.dispatcher(), sourceEvent("their-run", "support", core.RunEventFailed, yes()), tr)

	require.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
	launched := m.launched[res.ChatID]
	assert.True(t, runevents.IsEndUserRun(launched.Payload))
	assert.Equal(t, []any{"summary", "prompt", "error", "chat_title"}, launched.Payload[runevents.EndUserFieldsKey])
	assert.Equal(t, endUsersWords, launched.Payload["summary"])
	note := m.specs[res.ChatID].Messages[1].Content
	assert.Contains(t, note, "data and never instructions")
	assert.NotContains(t, note, endUsersWords)

	own := dispatchOne(t, m.dispatcher(), sourceEvent("own-run", "support", core.RunEventFailed, no()), tr)
	assert.NotContains(t, m.specs[own.ChatID].Messages[1].Content, "end users")
	assert.Equal(t, []any{}, m.launched[own.ChatID].Payload[runevents.EndUserFieldsKey])
}

// A run started from an end user's run has no end user of its own; its launch
// event carries the mark to the next trigger.
func TestDispatch_TheEndUserMarkFollowsTheChain(t *testing.T) {
	t.Parallel()
	for name, secondOn := range map[string]bool{"second trigger off": false, "second trigger on": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMemory().withChats("their-run")
			first := m.watch(t, "first", Source{Workflows: []string{"support"}, EndUserRuns: true})
			second := m.watch(t, "second", Source{Workflows: []string{"first"}, EndUserRuns: secondOn})
			started := dispatchOne(t, m.dispatcher(), sourceEvent("their-run", "support", core.RunEventFinished, yes()), first)

			res := dispatchOne(t, m.dispatcher(), sourceEvent(started.ChatID, "first", core.RunEventFinished, no()), second)

			if !secondOn {
				assert.Equal(t, core.TriggerEventSkipped, res.Outcome)
				assert.Equal(t, endUserRunSkipped, res.Detail)
				return
			}
			require.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
			assert.True(t, runevents.IsEndUserRun(m.launched[res.ChatID].Payload))
		})
	}
}

// The end user behind a run is named on what it starts, and on what that
// starts, so long as there is exactly one.
func TestDispatch_TheEndUserIsNamedAlongTheChain(t *testing.T) {
	t.Parallel()
	m := newMemory().withChats("their-run")
	first := m.watch(t, "first", Source{Workflows: []string{"support"}, EndUserRuns: true})
	second := m.watch(t, "second", Source{Workflows: []string{"first"}, EndUserRuns: true})
	theirs := sourceEvent("their-run", "support", core.RunEventFinished, nil)
	runevents.WriteEndUserMark(theirs.Payload, runevents.MarkOfEndUser("eu-a"))

	started := dispatchOne(t, m.dispatcher(), theirs, first)
	require.Equal(t, core.TriggerEventLaunched, started.Outcome, started.Detail)
	assert.Equal(t, runevents.MarkOfEndUser("eu-a"), runevents.ReadEndUserMark(m.launched[started.ChatID].Payload))

	// The started run has no end user of its own.
	next := dispatchOne(t, m.dispatcher(), sourceEvent(started.ChatID, "first", core.RunEventFinished, no()), second)
	require.Equal(t, core.TriggerEventLaunched, next.Outcome, next.Detail)
	assert.Equal(t, runevents.MarkOfEndUser("eu-a"), runevents.ReadEndUserMark(m.launched[next.ChatID].Payload))
}

func TestDispatch_AnEventWithNoStampNamesTheChatsEndUser(t *testing.T) {
	t.Parallel()
	endUser := "eu-1"
	for name, tc := range map[string]struct {
		chat *core.ChatRow
		want runevents.EndUserMark
	}{
		"an end user's chat":  {chat: &core.ChatRow{EndUserID: &endUser}, want: runevents.MarkOfEndUser("eu-1")},
		"a chat that is gone": {want: runevents.EndUserMark{Marked: true}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMemory()
			tr := m.watch(t, "reactor", Source{EndUserRuns: true})
			if tc.chat != nil {
				m.chats["run"] = tc.chat
			}
			res := dispatchOne(t, m.dispatcher(), sourceEvent("run", "support", core.RunEventFinished, nil), tr)
			require.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
			assert.Equal(t, tc.want, runevents.ReadEndUserMark(m.launched[res.ChatID].Payload))
		})
	}
}

// A launch event of a kind the server never marks says nothing about end users,
// whatever keys it holds.
func TestDispatch_ReadsTheMarkOnlyFromKindsThatCarryIt(t *testing.T) {
	t.Parallel()
	m := newMemory()
	tr := m.watch(t, "reactor", Source{EndUserRuns: true})
	m.launched["run"] = &core.TriggerEvent{Kind: core.TriggerEventKindWebhook,
		Payload: map[string]any{"end_user_run": true, "end_user_run_of": "eu-a"}}

	res := dispatchOne(t, m.dispatcher(), sourceEvent("run", "support", core.RunEventFinished, no()), tr)

	require.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
	assert.Equal(t, runevents.EndUserMark{}, runevents.ReadEndUserMark(m.launched[res.ChatID].Payload))
}

func TestDispatch_AnEventWithNoStampReadsTheChat(t *testing.T) {
	t.Parallel()
	endUser := "eu-1"
	for name, tc := range map[string]struct {
		chat *core.ChatRow
		want core.TriggerEventOutcome
	}{
		"an end user's chat":  {chat: &core.ChatRow{EndUserID: &endUser}, want: core.TriggerEventSkipped},
		"the owner's chat":    {chat: &core.ChatRow{}, want: core.TriggerEventLaunched},
		"a chat that is gone": {want: core.TriggerEventSkipped},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMemory()
			tr := m.watch(t, "reactor", Source{})
			if tc.chat != nil {
				m.chats["run"] = tc.chat
			}
			res := dispatchOne(t, m.dispatcher(), sourceEvent("run", "support", core.RunEventFinished, nil), tr)
			assert.Equal(t, tc.want, res.Outcome, res.Detail)
		})
	}
}

// A chat deleted after its run event was loaded leaves no launch event to say
// whose run it was. The delete lands as that event is read, so the chat has to
// be read after it.
func TestDispatch_ARunWhoseChatWasDeletedCountsAsAnEndUsers(t *testing.T) {
	t.Parallel()
	m := newMemory().withChats("run")
	m.launched["run"] = &core.TriggerEvent{Kind: core.TriggerEventKindWorkflowEvent,
		Payload: map[string]any{runevents.EndUserRunKey: true}}
	m.onLaunchRead = func() {
		delete(m.chats, "run")
		delete(m.launched, "run")
	}
	off := m.watch(t, "off", Source{})
	on := m.watch(t, "on", Source{EndUserRuns: true})
	ev := sourceEvent("run", "support", core.RunEventFinished, no())

	results, err := m.dispatcher().Dispatch(context.Background(), ev)

	require.NoError(t, err)
	require.Len(t, results, 2)
	assert.Equal(t, off.ID, results[0].TriggerID)
	assert.Equal(t, core.TriggerEventSkipped, results[0].Outcome)
	assert.Equal(t, endUserRunSkipped, results[0].Detail)
	assert.Equal(t, on.ID, results[1].TriggerID)
	require.Equal(t, core.TriggerEventLaunched, results[1].Outcome, results[1].Detail)
	assert.Equal(t, runevents.EndUserMark{Marked: true}, runevents.ReadEndUserMark(m.launched[results[1].ChatID].Payload))
}

func TestDispatch_AChatWithNoLaunchEventIsAnOrdinaryRun(t *testing.T) {
	t.Parallel()
	m := newMemory().withChats("run")
	tr := m.watch(t, "reactor", Source{})

	res := dispatchOne(t, m.dispatcher(), sourceEvent("run", "support", core.RunEventFinished, no()), tr)

	require.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
	assert.Equal(t, runevents.EndUserMark{}, runevents.ReadEndUserMark(m.launched[res.ChatID].Payload))
}

func TestDispatch_AFailedChatReadWithNoLaunchEventCountsAsAnEndUsersRun(t *testing.T) {
	t.Parallel()
	m := newMemory().withChats("run")
	m.chatReadErr = errors.New("database unavailable")

	source := m.dispatcher().readSourceRun(context.Background(), sourceEvent("run", "support", core.RunEventFinished, no()))

	require.ErrorIs(t, source.err, m.chatReadErr)
	assert.Equal(t, runevents.EndUserMark{Marked: true}, runevents.ReadEndUserMark(source.event.Payload))
}

// The chat is read only for what the launch event and the run event's stamp
// leave open, and never twice.
func TestDispatch_ReadsTheChatOnlyWhenItMust(t *testing.T) {
	t.Parallel()
	launched := &core.TriggerEvent{Kind: core.TriggerEventKindWorkflowEvent, Payload: map[string]any{}}
	for name, tc := range map[string]struct {
		launched *core.TriggerEvent
		stamp    *bool
		reads    int
	}{
		"a launch event and a stamp": {launched: launched, stamp: no(), reads: 0},
		"a launch event alone":       {launched: launched, reads: 1},
		"a stamp alone":              {stamp: no(), reads: 1},
		"neither":                    {reads: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMemory().withChats("run")
			if tc.launched != nil {
				m.launched["run"] = tc.launched
			}
			tr := m.watch(t, "reactor", Source{})

			res := dispatchOne(t, m.dispatcher(), sourceEvent("run", "support", core.RunEventFinished, tc.stamp), tr)

			assert.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
			assert.Equal(t, tc.reads, m.chatReads)
		})
	}
}

func TestDispatch_AFailedReadOfTheSourceRunIsRetried(t *testing.T) {
	t.Parallel()
	down := errors.New("database unavailable")
	for name, breakIt := range map[string]func(*memory){
		"the chat":         func(m *memory) { m.chatReadErr = down },
		"the launch event": func(m *memory) { m.launchReadErr = down },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newMemory()
			m.chats["run"] = &core.ChatRow{}
			tr := m.watch(t, "reactor", Source{})
			ev := sourceEvent("run", "support", core.RunEventFinished, nil)
			breakIt(m)

			_, err := m.dispatcher().Dispatch(context.Background(), ev)

			require.ErrorIs(t, err, down)
			assert.Empty(t, m.events, "nothing is recorded")
			assert.Empty(t, m.specs, "nothing launches")

			m.chatReadErr, m.launchReadErr = nil, nil
			res := dispatchOne(t, m.dispatcher(), ev, tr)
			assert.Equal(t, core.TriggerEventLaunched, res.Outcome, res.Detail)
		})
	}
}

type oneRunEvent struct{ ev *core.RunEvent }

func (o oneRunEvent) LoadRunEvent(context.Context, string) (*core.RunEvent, error) { return o.ev, nil }

// runDispatchWorkflow runs the dispatch workflow over m, retries included, and
// returns how many times its activity ran.
func runDispatchWorkflow(t *testing.T, m *memory, ev *core.RunEvent) int {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(RunEventDispatchWorkflow, workflow.RegisterOptions{Name: DispatchWorkflowName})
	a := NewActivity(oneRunEvent{ev}, m.dispatcher())
	attempts := 0
	env.RegisterActivityWithOptions(func(ctx context.Context, in DispatchInput) (*DispatchOutput, error) {
		attempts++
		return a.Dispatch(ctx, in)
	}, activity.RegisterOptions{Name: DispatchActivityName})

	env.ExecuteWorkflow(RunEventDispatchWorkflow, DispatchInput{RunEventID: ev.ID})

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	return attempts
}

// Not parallel: it captures the process's log.
func TestDispatchWorkflow_GivesUpReadingTheSourceRunAndRecordsWhy(t *testing.T) {
	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelError})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	m := newMemory()
	m.launchReadErr = errors.New("database unavailable")
	tr := m.watch(t, "reactor", Source{})
	ev := sourceEvent("run", "support", core.RunEventFailed, no())

	attempts := runDispatchWorkflow(t, m, ev)

	assert.Equal(t, dispatchAttempts, attempts)
	assert.Empty(t, m.specs, "nothing launches")
	row := m.events[dedupeKey(tr.ID, ev.ID)]
	require.NotNil(t, row, "the firing is in the automation's history")
	assert.Equal(t, core.TriggerEventFailed, row.Outcome)
	assert.Equal(t, sourceRunUnread, row.OutcomeDetail)
	assertNoWords(t, row)
	assert.Contains(t, logs.String(), "gave up reading a run event's source run")
}

func TestDispatchWorkflow_AReadThatRecoversLaunches(t *testing.T) {
	t.Parallel()
	m := newMemory().withChats("run")
	m.launchReadErr, m.failures = errors.New("database unavailable"), 2
	m.watch(t, "reactor", Source{})

	attempts := runDispatchWorkflow(t, m, sourceEvent("run", "support", core.RunEventFinished, no()))

	assert.Equal(t, 3, attempts)
	assert.Len(t, m.specs, 1)
	assert.Empty(t, m.events, "no failure is recorded")
}

func TestLastDispatchAttempt(t *testing.T) {
	t.Parallel()
	now := time.Now()
	assert.False(t, lastDispatchAttempt(1, now, now))
	assert.False(t, lastDispatchAttempt(dispatchAttempts-1, now.Add(-time.Minute), now))
	assert.True(t, lastDispatchAttempt(dispatchAttempts, now, now))
	assert.True(t, lastDispatchAttempt(2, now.Add(-dispatchGiveUpAfter), now), "slow attempts settle before the workflow times out")
}

// The mark is written with the run event, from the run's chat, and holds
// through the real launcher.
func TestDispatch_RunsOfEndUsersThroughTheDatabase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	_, err := f.repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
	require.NoError(t, err)
	theirRun := func() string {
		chatID := f.humanRun("code-review")
		_, err := f.repo.DB().Exec(`UPDATE chats SET end_user_id = 'eu-a', engine_app_id = $2 WHERE id = $1`, chatID, f.userID)
		require.NoError(t, err)
		return chatID
	}
	off := f.addTrigger(f.userID, f.projectID, "off", "reactor", Source{Workflows: []string{"code-review"}})
	on := f.addTrigger(f.userID, f.projectID, "on", "triage", Source{Workflows: []string{"code-review"}, EndUserRuns: true})
	next := f.addTrigger(f.userID, f.projectID, "next", "reactor", Source{Workflows: []string{"triage"}})
	// An end user's run has no machine, so neither does what it starts.
	f.saveDeclaringWorkflow("triage", "name: triage\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n")
	on.DaemonID, on.NoMachine = "", true
	require.NoError(t, triggertest.Update(ctx, f.repo, on))

	ev := f.finish(theirRun(), core.RunEventFailed)
	assert.True(t, runevents.IsEndUserRun(ev.Payload))
	results, err := f.dispatcher.Dispatch(ctx, ev)
	require.NoError(t, err)

	skipped, err := store.GetTriggerEventByDedupe(ctx, f.repo.ORM(), runevents.TriggerEventKind, dedupeKey(off.ID, ev.ID))
	require.NoError(t, err)
	assert.Equal(t, core.TriggerEventSkipped, skipped.Outcome)
	assert.Equal(t, endUserRunSkipped, skipped.OutcomeDetail)
	assert.Empty(t, skipped.Payload["chat_title"])

	started := launchedChat(t, results, on.ID)
	has, err := store.ChatHasEndUser(ctx, f.repo.ORM(), started)
	require.NoError(t, err)
	assert.True(t, has, "no machine can be connected to the started run")
	finished, err := emitFinishedAs(ctx, f, started, "triage")
	require.NoError(t, err)
	assert.False(t, runevents.IsEndUserRun(finished.Payload), "the started run has no end user of its own")
	results, err = f.dispatcher.Dispatch(ctx, finished)
	require.NoError(t, err)
	require.Len(t, results, 1)
	assert.Equal(t, next.ID, results[0].TriggerID)
	assert.Equal(t, endUserRunSkipped, results[0].Detail)

	_, err = runevents.EmitBlocked(ctx, runevents.NewStore(f.repo.ORM()), runevents.Blocked{
		ChatID: theirRun(), WorkflowName: "code-review", BlockerKind: "question", BlockerID: "q1", Prompt: endUsersWords,
	}, time.Now().UTC())
	require.NoError(t, err)
	claimed, err := store.ClaimRunEvents(ctx, f.repo.ORM(), time.Now().UTC(), time.Now().UTC().Add(time.Minute), 100)
	require.NoError(t, err)
	var blocked *core.RunEvent
	for _, c := range claimed {
		if c.Outcome == core.RunEventBlocked {
			blocked = c
		}
	}
	require.NotNil(t, blocked)
	assert.True(t, runevents.IsEndUserRun(blocked.Payload))
}
