// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
)

// launchReadFails is the run tools' store whose launch-event read fails.
type launchReadFails struct{ RepoWithChats }

func (launchReadFails) GetTriggerEventByChat(context.Context, core.TriggerEventKind, string) (*core.TriggerEvent, error) {
	return nil, errors.New("dial tcp db-host:5432: connection refused")
}

// In an end user's run list_runs and get_run answer with that end user's runs
// only; a run with no end user is not narrowed.
func TestRunTools_AnEndUsersRunReadsOnlyThatEndUsersRuns(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	seed := func(endUser string) string {
		t.Helper()
		id := uuid.NewString()
		seedRun(t, repo, runSeed{id: id, user: runTestUser, title: "run", status: db.Completed()})
		if endUser != "" {
			_, err := repo.DB().Exec(`UPDATE chats SET end_user_id = $2 WHERE id = $1`, id, endUser)
			require.NoError(t, err)
		}
		return id
	}
	for _, id := range []string{"eu-a", "eu-b"} {
		_, err := repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ($1, 'o1', $1)`, id)
		require.NoError(t, err)
	}
	callerA, earlierA, otherB, own := seed("eu-a"), seed("eu-a"), seed("eu-b"), seed("")

	listed := listRuns(t, repo, callerA, ListRunsParams{})
	assert.Contains(t, listed, earlierA)
	assert.NotContains(t, listed, otherB)
	assert.NotContains(t, listed, own)

	getRun := NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM()))
	read := func(caller, target string) ToolResponse {
		t.Helper()
		return callRunTool(t, getRun, callerRC(caller, "tc-"+target), GetRunToolName, GetRunParams{RunID: target})
	}
	assert.False(t, read(callerA, earlierA).IsError)
	missing := read(callerA, uuid.NewString())
	require.True(t, missing.IsError)
	for _, target := range []string{otherB, own} {
		resp := read(callerA, target)
		require.True(t, resp.IsError, resp.Content)
		assert.Contains(t, resp.Content, "not found")
	}

	// A read of whether the calling chat started a run that fails is not
	// quoted to the model.
	failing := NewGetRunTool(launchReadFails{WithChats(repo)}, store.NewWorkflowExtStore(repo.ORM()))
	unread := callRunTool(t, failing, callerRC(callerA, "tc-unread"), GetRunToolName, GetRunParams{RunID: own})
	require.True(t, unread.IsError, unread.Content)
	assert.Contains(t, unread.Content, "could not be read; try again")
	assert.NotContains(t, unread.Content, "db-host")

	// Nor can it message or stop another's run, though one owner has them all.
	ctl := &fakeRunController{delivered: true}
	control, send := NewControlRunTool(WithChats(repo), ctl), NewSendToRunTool(WithChats(repo), ctl)
	for _, target := range []string{otherB, own} {
		for name, resp := range map[string]ToolResponse{
			"cancel": callRunTool(t, control, callerRC(callerA, "tc-c-"+target), ControlRunToolName, ControlRunParams{RunID: target, Action: "cancel"}),
			"send":   callRunTool(t, send, callerRC(callerA, "tc-s-"+target), SendToRunToolName, SendToRunParams{RunID: target, Message: "hi"}),
		} {
			require.True(t, resp.IsError, "%s: %s", name, resp.Content)
			assert.Contains(t, resp.Content, "not found", name)
		}
	}
	assert.Empty(t, ctl.cancels)
	assert.Empty(t, ctl.deliveries)

	everything := listRuns(t, repo, own, ListRunsParams{})
	for _, id := range []string{callerA, earlierA, otherB} {
		assert.Contains(t, everything, id)
		assert.False(t, read(own, id).IsError)
	}
}

// A run started from an end user's run reads that end user's runs and the ones
// it started itself, and no other: not what those started, not its siblings,
// not the owner's. It cannot message or stop any.
func TestRunTools_ARunStartedFromAnEndUsersRunReadsItsEndUsersAndItsOwn(t *testing.T) {
	t.Parallel()
	for name, endUser := range map[string]string{"naming an end user": "eu-a", "naming none": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, cleanup := setupTestDB(t)
			defer cleanup()
			_, err := repo.DB().Exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ('eu-a', 'o1', 'eu-a')`)
			require.NoError(t, err)

			// seed makes a run of the owner's, started by parent when one is
			// named, from an end user's run when marked.
			seed := func(parent string, marked bool) string {
				t.Helper()
				id := uuid.NewString()
				seedRun(t, repo, runSeed{id: id, user: runTestUser, title: "run", status: db.Completed()})
				payload := map[string]any{}
				if parent != "" {
					payload["parent_chat_id"] = parent
				}
				if marked {
					runevents.WriteEndUserMark(payload, runevents.EndUserMark{Marked: true, EndUserID: endUser})
				}
				_, err := rowreads.Of(repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
					ID: uuid.NewString(), UserID: runTestUser, Kind: core.TriggerEventKindAgentStartRun,
					DedupeKey: id, OccurredAt: time.Now().UTC(), Payload: payload,
					Outcome: core.TriggerEventLaunched, ChatID: &id,
				})
				require.NoError(t, err)
				return id
			}
			caller := seed("", true)
			child := seed(caller, true)
			grandchild := seed(child, true)
			sibling := seed(uuid.NewString(), true)
			// Named as its parent by a run that is not marked: not one this
			// chat started from an end user's run.
			unmarked := seed(caller, false)
			ordinary := seed("", false)
			theirs := seed("", false)
			_, err = repo.DB().Exec(`UPDATE chats SET end_user_id = 'eu-a' WHERE id = $1`, theirs)
			require.NoError(t, err)

			visible := []string{child}
			hidden := []string{grandchild, sibling, unmarked, ordinary}
			if endUser != "" {
				visible = append(visible, theirs)
			} else {
				hidden = append(hidden, theirs)
			}

			listed := listRuns(t, repo, caller, ListRunsParams{})
			getRun := NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM()))
			launches := WithChats(repo)
			// As execute_tools hands it: how to read the caller's launch.
			rc := func(toolCallID string) *rctx.ToolContext {
				tc := callerRC(caller, toolCallID)
				tc.Context = authz.WithLaunchLimit(tc.Context, func(ctx context.Context) (authz.RunLimit, error) {
					mark, err := runevents.LaunchEndUserMark(ctx, launches, caller)
					return authz.RunLimit{Limited: mark.Marked, EndUserID: mark.EndUserID}, err
				})
				return tc
			}
			resp := callRunTool(t, NewListRunsTool(WithChats(repo)), rc("tc-list"), ListRunsToolName, ListRunsParams{})
			require.False(t, resp.IsError, resp.Content)
			for _, id := range visible {
				assert.Contains(t, resp.Content, id)
				assert.False(t, callRunTool(t, getRun, rc("tc-"+id), GetRunToolName, GetRunParams{RunID: id}).IsError)
			}
			for _, id := range hidden {
				assert.NotContains(t, resp.Content, id)
				got := callRunTool(t, getRun, rc("tc-"+id), GetRunToolName, GetRunParams{RunID: id})
				require.True(t, got.IsError, got.Content)
				assert.Contains(t, got.Content, "not found")
			}
			// With no launch to limit the run, the tools are the owner's.
			for _, id := range hidden {
				assert.Contains(t, listed, id)
			}

			unread := callerRC(caller, "tc-unread")
			unread.Context = authz.WithLaunchLimit(unread.Context, func(context.Context) (authz.RunLimit, error) {
				return authz.RunLimit{}, errors.New("database unavailable")
			})
			for _, resp := range []ToolResponse{
				callRunTool(t, NewListRunsTool(WithChats(repo)), unread, ListRunsToolName, ListRunsParams{}),
				callRunTool(t, getRun, unread, GetRunToolName, GetRunParams{RunID: child}),
			} {
				require.True(t, resp.IsError, resp.Content)
				assert.Contains(t, resp.Content, "database unavailable")
			}
		})
	}
}

// launchReads records the chats whose launch event a tool read.
type launchReads struct {
	RepoWithChats
	chats []string
}

func (l *launchReads) GetTriggerEventByChat(ctx context.Context, kind core.TriggerEventKind, chatID string) (*core.TriggerEvent, error) {
	l.chats = append(l.chats, chatID)
	return l.RepoWithChats.GetTriggerEventByChat(ctx, kind, chatID)
}

// Who owns a chat is asked before how it was started: get_run reads no launch
// of another owner's chat, and does not show it whatever that launch says.
func TestGetRun_ReadsNoLaunchOfAnotherOwnersChat(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	caller := newCaller(t, repo)
	// Both say the caller started them from an end user's run.
	seed := func(owner, title string) string {
		t.Helper()
		id := uuid.NewString()
		seedRun(t, repo, runSeed{id: id, user: owner, title: title, status: db.Completed()})
		payload := map[string]any{"parent_chat_id": caller}
		runevents.WriteEndUserMark(payload, runevents.EndUserMark{Marked: true})
		_, err := rowreads.Of(repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
			ID: uuid.NewString(), UserID: owner, Kind: core.TriggerEventKindAgentStartRun,
			DedupeKey: id, OccurredAt: time.Now().UTC(), Payload: payload,
			Outcome: core.TriggerEventLaunched, ChatID: &id,
		})
		require.NoError(t, err)
		return id
	}
	mine, foreign := seed(runTestUser, "mine"), seed("someone-else", "secret")

	reads := &launchReads{RepoWithChats: WithChats(repo)}
	getRun := NewGetRunTool(reads, store.NewWorkflowExtStore(repo.ORM()))
	read := func(target string) ToolResponse {
		t.Helper()
		rc := callerRC(caller, "tc-"+target)
		rc.Context = authz.WithLaunchLimit(rc.Context, func(context.Context) (authz.RunLimit, error) {
			return authz.RunLimit{Limited: true}, nil
		})
		return callRunTool(t, getRun, rc, GetRunToolName, GetRunParams{RunID: target})
	}

	refused := read(foreign)
	require.True(t, refused.IsError, refused.Content)
	assert.Contains(t, refused.Content, "not found")
	assert.NotContains(t, refused.Content, "secret")
	assert.Empty(t, reads.chats)

	shown := read(mine)
	assert.False(t, shown.IsError, shown.Content)
	assert.Equal(t, []string{mine}, reads.chats)
}
