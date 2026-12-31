// Copyright (c) 2025 Reliant Labs
package launch

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// markedStart is an agent's start from an end user's run.
func markedStart() Event {
	payload := map[string]any{}
	runevents.MarkEndUserRun(payload, true)
	return Event{Kind: core.TriggerEventKindAgentStartRun, DedupeKey: "start-" + uuid.NewString(), OccurredAt: time.Now().UTC(), Payload: payload}
}

func webOnlyParams(t *testing.T) map[string]*structpb.Value {
	t.Helper()
	tools, err := structpb.NewValue([]any{"tag:web"})
	require.NoError(t, err)
	params := mockModelParams(t)
	params["tools"] = tools
	return params
}

// A run started from an end user's run has no machine, whether or not whatever
// started it said so.
func TestLaunchFromAnEndUsersRunHasNoMachine(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)

	result, err := launcher.Launch(ctx, markedStart(), Spec{
		OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "builtin://agent",
		Params: webOnlyParams(t), Messages: userSeed("summarise the news"),
	})
	require.NoError(t, err)

	chat, err := store.GetChat(ctx, repo.ORM(), result.Chat.ID)
	require.NoError(t, err)
	assert.True(t, chat.NoMachine)
	assert.Nil(t, chat.ActiveDaemonID)
	has, err := store.ChatHasEndUser(ctx, repo.ORM(), result.Chat.ID)
	require.NoError(t, err)
	assert.True(t, has)
}

// It is refused, before anything is written, when it names a machine or its
// workflow asks for one, a tool list included. The refusal keeps its words
// where an end user's words are left out of errors.
func TestLaunchFromAnEndUsersRunRefusesWhatNeedsAMachine(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)

	for name, tc := range map[string]struct {
		change func(*Spec)
		says   string
	}{
		"a named machine":   {change: func(s *Spec) { s.DaemonID = "daemon-x" }, says: "name no machine or pool"},
		"its machine tools": {change: func(s *Spec) { s.Params = mockModelParams(t) }, says: "needs one"},
	} {
		ev := markedStart()
		spec := Spec{
			OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: "builtin://agent",
			Params: webOnlyParams(t), Messages: userSeed("go"),
		}
		tc.change(&spec)

		_, err := launcher.Launch(ctx, ev, spec)
		var validation *ValidationError
		require.ErrorAs(t, err, &validation, name)
		assert.Equal(t, ValidationFailedPrecondition, validation.Kind, name)
		assert.Contains(t, runevents.ErrorFor(ev.Payload, "the run could not be launched", err).Error(), tc.says, name)
	}
	assert.Empty(t, starter.calls, "a refused launch starts nothing")
}

// A workflow that cannot be read is not taken to need no machine.
func TestMachineCheckOfAnEndUsersRunFailsWhenAWorkflowCannotBeRead(t *testing.T) {
	t.Parallel()
	unavailable := errors.New("database unavailable")
	check := func(unreadable string) error {
		store := verdictStore(map[string]string{"root": verdictRoot, "child": verdictValidChild})
		read := store.GetUsableWorkflowBySlugFunc
		store.GetUsableWorkflowBySlugFunc = func(ctx context.Context, userID, slug string) (*db.WorkflowDraft, error) {
			if slug == unreadable {
				return nil, unavailable
			}
			return read(ctx, userID, slug)
		}
		launcher := &Launcher{reads: store}
		return launcher.validateNeedsNoMachine(context.Background(), Scope{UserID: uuid.NewString()}, "root", nil)
	}

	require.NoError(t, check(""), "control: both read, and neither needs a machine")
	for name, unreadable := range map[string]string{"the workflow": "root", "a sub-workflow": "child"} {
		err := check(unreadable)
		var internal *InternalError
		require.ErrorAs(t, err, &internal, name)
		require.ErrorIs(t, err, unavailable, name)
	}
}
