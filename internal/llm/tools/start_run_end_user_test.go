// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// A run an agent starts from an end user's chat acts for the same end user.
func TestStartRun_CarriesTheCallersEndUser(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// The app's own run names no end user, as before.
	own := newCaller(t, repo)
	_, err := repo.DB().Exec(`UPDATE chats SET engine_app_id = $2 WHERE id = $1`, own, runTestUser)
	require.NoError(t, err)
	theirs := newCaller(t, repo)
	_, err = repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
	require.NoError(t, err)
	_, err = repo.DB().Exec(`UPDATE chats SET end_user_id = 'eu-a', engine_app_id = $2 WHERE id = $1`, theirs, runTestUser)
	require.NoError(t, err)

	starter := &fakeRunStarter{}
	for i, caller := range []string{own, theirs} {
		resp := startRunCall(t, repo, starter, caller, "toolu_"+caller, StartRunParams{Workflow: "builtin://agent", Message: "go"})
		require.False(t, resp.IsError, "%d: %s", i, resp.Content)
	}
	calls := starter.calls()
	require.Len(t, calls, 2)
	assert.Empty(t, calls[0].EndUserID)
	assert.Empty(t, calls[0].EngineAppID)
	assert.Equal(t, "eu-a", calls[1].EndUserID)
	assert.Equal(t, runTestUser, calls[1].EngineAppID)
}

// launchRows answers the launch-event reads start_run makes, from memory.
type launchRows struct {
	LaunchedRunCounter
	events map[core.TriggerEventKind]*core.TriggerEvent
	err    error
}

func (r launchRows) GetTriggerEventByChat(_ context.Context, kind core.TriggerEventKind, _ string) (*core.TriggerEvent, error) {
	if r.err != nil {
		return nil, r.err
	}
	if ev, ok := r.events[kind]; ok {
		return ev, nil
	}
	return nil, core.ErrTriggerEventNotFound
}

// A run started by a run that came from an end user's run carries the mark.
func TestStartedFromEndUserRun(t *testing.T) {
	t.Parallel()
	marked := &core.TriggerEvent{Payload: map[string]any{"end_user_run": true}}
	unmarked := &core.TriggerEvent{Payload: map[string]any{"parent_chat_id": "p"}}
	call := func(rows launchRows) (bool, error) {
		mark, err := runevents.LaunchEndUserMark(context.Background(), rows, "chat")
		return mark.Marked, err
	}
	for name, tc := range map[string]struct {
		events map[core.TriggerEventKind]*core.TriggerEvent
		want   bool
	}{
		"a person's run":          {},
		"a marked workflow event": {events: map[core.TriggerEventKind]*core.TriggerEvent{core.TriggerEventKindWorkflowEvent: marked}, want: true},
		"a marked agent start":    {events: map[core.TriggerEventKind]*core.TriggerEvent{core.TriggerEventKindAgentStartRun: marked}, want: true},
		"an unmarked agent start": {events: map[core.TriggerEventKind]*core.TriggerEvent{core.TriggerEventKindAgentStartRun: unmarked}},
	} {
		got, err := call(launchRows{events: tc.events})
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
	_, err := call(launchRows{err: errors.New("database unavailable")})
	require.Error(t, err, "an unread launch event refuses the start")
}

// startRows is start_run's store in memory: a calling chat and no earlier start.
type startRows struct{ startRunStore }

func (startRows) GetChat(_ context.Context, id string) (*db.Chat, error) {
	return &db.Chat{ID: id, UserID: "owner", ProjectID: "proj"}, nil
}

func (startRows) GetTriggerEventByDedupe(context.Context, core.TriggerEventKind, string) (*core.TriggerEvent, error) {
	return nil, core.ErrTriggerEventNotFound
}

func (launchRows) CountLiveLaunchedRuns(context.Context, string, core.TriggerEventKind) (int, error) {
	return 0, nil
}

// The calling run has no end user of its own; its launch event is what says
// the new run is to be marked, and for which end user.
func TestStartRun_PassesTheEndUserRunMarkOn(t *testing.T) {
	t.Parallel()
	for name, marked := range map[string]bool{"from a marked run": true, "from a person's run": false} {
		rows := launchRows{}
		if marked {
			rows.events = map[core.TriggerEventKind]*core.TriggerEvent{
				core.TriggerEventKindWorkflowEvent: {Payload: map[string]any{"end_user_run": true, "end_user_run_of": "eu-a"}},
			}
		}
		starter := &fakeRunStarter{}
		resp := callRunTool(t, NewStartRunTool(startRows{}, rows, starter), callerRC("chat", "toolu_1"),
			StartRunToolName, StartRunParams{Workflow: "builtin://agent", Message: "go",
				// The model's inputs are the run's inputs, never its mark.
				Inputs: map[string]any{"end_user_run_of": "eu-b"}})
		require.False(t, resp.IsError, "%s: %s", name, resp.Content)
		require.Len(t, starter.calls(), 1, name)
		assert.Equal(t, marked, starter.calls()[0].EndUserRun, name)
		want := ""
		if marked {
			want = "eu-a"
		}
		assert.Equal(t, want, starter.calls()[0].EndUserRunOf, name)
	}
}

// markReadFails answers the read of the calling run's depth and fails the read
// of its mark, which asks for a workflow event first.
type markReadFails struct{ launchRows }

func (markReadFails) GetTriggerEventByChat(_ context.Context, kind core.TriggerEventKind, _ string) (*core.TriggerEvent, error) {
	if kind == core.TriggerEventKindWorkflowEvent {
		return nil, errors.New("dial tcp db-host:5432: connection refused")
	}
	return nil, core.ErrTriggerEventNotFound
}

// A run that cannot tell how it was launched starts nothing, and what the
// model is answered does not quote the database.
func TestStartRun_AMarkThatCannotBeReadSaysNothingOfTheDatabase(t *testing.T) {
	t.Parallel()
	starter := &fakeRunStarter{}
	resp := callRunTool(t, NewStartRunTool(startRows{}, markReadFails{}, starter), callerRC("chat", "toolu_1"),
		StartRunToolName, StartRunParams{Workflow: "builtin://agent", Message: "go"})
	require.True(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "could not be read; try again")
	assert.NotContains(t, resp.Content, "db-host")
	assert.Empty(t, starter.calls())
}
