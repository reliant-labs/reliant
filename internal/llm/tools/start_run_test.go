// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// startRunCall issues start_run from callerID with the given tool call id.
func startRunCall(t *testing.T, repo *db.TestDB, starter RunStarter, callerID, toolCallID string, params StartRunParams) ToolResponse {
	t.Helper()
	return callRunTool(t, NewStartRunTool(WithChats(repo), store.NewTriggerEventExtStore(repo.ORM()), starter), callerRC(callerID, toolCallID), StartRunToolName, params)
}

func startedChatID(t *testing.T, resp ToolResponse) string {
	t.Helper()
	var meta StartRunResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta), "response: %+v", resp)
	require.NotEmpty(t, meta.ChatID)
	return meta.ChatID
}

// recordAgentStart writes the launch event an agent-started run leaves behind,
// for a run (child) started from parent. This is exactly what the launcher
// records, so it builds lineage chains for the depth guard to walk.
func recordAgentStart(t *testing.T, repo *db.TestDB, parent, child string) {
	t.Helper()
	created, err := rowreads.Of(repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: uuid.NewString(), UserID: runTestUser, Kind: core.TriggerEventKindAgentStartRun,
		DedupeKey: parent + ":" + uuid.NewString(), OccurredAt: time.Now().UTC(),
		Payload: map[string]any{"parent_chat_id": parent},
		Outcome: core.TriggerEventLaunched, ChatID: &child,
	})
	require.NoError(t, err)
	require.True(t, created)
}

func TestStartRun_LaunchesAsTheCallersOwnerWithLineage(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_1", StartRunParams{
		Workflow: "builtin://agent", Message: "audit the repo", Title: "audit",
		Inputs: map[string]any{"depth": 2}, Presets: map[string]string{"model": "fast"},
	})
	require.False(t, resp.IsError, resp.Content)

	calls := starter.calls()
	require.Len(t, calls, 1)
	req := calls[0]
	assert.Equal(t, runTestUser, req.OwnerUserID, "the owner comes from the calling chat, never a parameter")
	assert.Equal(t, "test-project", req.ProjectID, "project defaults to the caller's own")
	assert.Equal(t, "builtin://agent", req.Workflow)
	assert.Equal(t, "audit the repo", req.Message)
	assert.Equal(t, "audit", req.Title)
	assert.Equal(t, callerID, req.ParentChatID, "lineage: the starting chat is recorded as the parent")
	assert.Equal(t, callerID+":toolu_1", req.DedupeKey, "the dedupe key is the calling chat plus the tool call id")
	assert.EqualValues(t, 2, req.Inputs["depth"])
	assert.Equal(t, map[string]string{"model": "fast"}, req.Presets)
	assert.Equal(t, startedChatID(t, resp), startedChatID(t, resp))
}

// The new run executes on the daemon the calling chat is bound to.
func TestStartRun_InheritsTheCallersDaemon(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	chat, err := store.GetChat(context.Background(), repo.ORM(), callerID)
	require.NoError(t, err)
	daemon := "daemon-42"
	chat.ActiveDaemonID = &daemon
	require.NoError(t, rowreads.Of(repo).UpdateChat(context.Background(), chat))
	require.NoError(t, store.UpdateChatActiveDaemon(context.Background(), repo.ORM(), callerID, &daemon))

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_d", StartRunParams{Workflow: "builtin://agent", Message: "go"})
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, starter.calls(), 1)
	assert.Equal(t, "daemon-42", starter.calls()[0].DaemonID)
}

// A run started from a no-machine chat has no machine either: start_run must
// not become the door through which a no-machine run reaches a daemon.
func TestStartRun_InheritsTheCallersNoMachine(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	// no_machine is set only at launch; there is no write path to flip it.
	_, err := repo.DB().Exec(`UPDATE chats SET no_machine = true WHERE id = $1`, callerID)
	require.NoError(t, err)

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_nm", StartRunParams{Workflow: "builtin://agent", Message: "go"})
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, starter.calls(), 1)
	assert.True(t, starter.calls()[0].NoMachine)
	assert.Empty(t, starter.calls()[0].DaemonID)
}

// machine_id names another of the user's machines: the starter gets it to
// check and place the run on, beside the caller's own.
func TestStartRun_MachineIDIsPassedToTheStarter(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	daemon := "cicd"
	require.NoError(t, store.UpdateChatActiveDaemon(context.Background(), repo.ORM(), callerID, &daemon))

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_m", StartRunParams{Workflow: "builtin://agent", Message: "go", MachineID: " ovh-build-1 "})
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, starter.calls(), 1)
	assert.Equal(t, "ovh-build-1", starter.calls()[0].MachineID)
	assert.Equal(t, "cicd", starter.calls()[0].DaemonID, "the caller's machine is still reported; the starter decides")
}

// A no-machine run cannot reach a machine by naming one.
func TestStartRun_NoMachineCallerCannotNameAMachine(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	_, err := repo.DB().Exec(`UPDATE chats SET no_machine = true WHERE id = $1`, callerID)
	require.NoError(t, err)

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_nm2", StartRunParams{Workflow: "builtin://agent", Message: "go", MachineID: "ovh-build-1"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "omit machine_id")
	assert.Empty(t, starter.calls())
}

func TestStartRun_ExplicitProjectOverridesTheDefault(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_p", StartRunParams{
		Workflow: "builtin://agent", Message: "go", ProjectID: "other-project",
	})
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, starter.calls(), 1)
	assert.Equal(t, "other-project", starter.calls()[0].ProjectID)
}

// A retried ExecuteTools activity re-issues the same tool call. The second
// attempt must attach to the run the first one started, not start another.
func TestStartRun_SameToolCallIsIdempotent(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	starter := &fakeRunStarter{repo: repo}
	params := StartRunParams{Workflow: "builtin://agent", Message: "do it once"}

	first := startRunCall(t, repo, starter, callerID, "toolu_retry", params)
	require.False(t, first.IsError, first.Content)
	firstChat := startedChatID(t, first)

	second := startRunCall(t, repo, starter, callerID, "toolu_retry", params)
	require.False(t, second.IsError, second.Content)
	assert.Equal(t, firstChat, startedChatID(t, second), "the retry attaches to the run already started")
	assert.Contains(t, second.Content, "already done")
	assert.Len(t, starter.calls(), 1, "the launcher must be called exactly once for one tool call")

	// A DIFFERENT tool call is new work.
	third := startRunCall(t, repo, starter, callerID, "toolu_other", params)
	require.False(t, third.IsError, third.Content)
	assert.NotEqual(t, firstChat, startedChatID(t, third))
	assert.Len(t, starter.calls(), 2)
}

// The same tool call id in a different chat is a different call: ids are minted
// by the model and are only unique within one conversation.
func TestStartRun_ToolCallIDsAreScopedToTheCallingChat(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerA := newCaller(t, repo)
	callerB := newCaller(t, repo)

	starter := &fakeRunStarter{repo: repo}
	params := StartRunParams{Workflow: "builtin://agent", Message: "go"}
	a := startRunCall(t, repo, starter, callerA, "toolu_same", params)
	b := startRunCall(t, repo, starter, callerB, "toolu_same", params)
	require.False(t, a.IsError, a.Content)
	require.False(t, b.IsError, b.Content)
	assert.NotEqual(t, startedChatID(t, a), startedChatID(t, b))
	assert.Len(t, starter.calls(), 2)
}

// Depth: a run a human started is depth 0, so it may start a run (depth 1),
// which may start another (2), which may start another (3). A run at depth 3
// may not start a fourth.
func TestStartRun_DepthCapStopsTheChain(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// human -> d1 -> d2 -> d3
	human := newCaller(t, repo)
	chain := []string{human}
	for i := 0; i < MaxAgentStartRunDepth; i++ {
		child := uuid.NewString()
		seedRun(t, repo, runSeed{id: child, user: runTestUser, status: db.Completed()})
		recordAgentStart(t, repo, chain[len(chain)-1], child)
		chain = append(chain, child)
	}

	for depth, chatID := range chain {
		starter := &fakeRunStarter{}
		resp := startRunCall(t, repo, starter, chatID, "toolu_depth", StartRunParams{Workflow: "builtin://agent", Message: "go"})
		if depth < MaxAgentStartRunDepth {
			assert.False(t, resp.IsError, "a run at depth %d may start a run: %s", depth, resp.Content)
			assert.Len(t, starter.calls(), 1, "depth %d", depth)
			continue
		}
		require.True(t, resp.IsError, "a run at depth %d must not start another", depth)
		assert.Contains(t, resp.Content, "3 level")
		assert.Empty(t, starter.calls(), "the launcher must not be reached past the depth cap")
	}
}

// A corrupt lineage that loops must report "too deep", not hang.
func TestStartRun_CyclicLineageTerminates(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	a := newCaller(t, repo)
	b := uuid.NewString()
	seedRun(t, repo, runSeed{id: b, user: runTestUser, status: db.Completed()})
	recordAgentStart(t, repo, a, b)
	// b's lineage names a as its parent, and a's names b: a loop.
	_, err := rowreads.Of(repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: uuid.NewString(), UserID: runTestUser, Kind: core.TriggerEventKindAgentStartRun,
		DedupeKey: "loop:" + uuid.NewString(), OccurredAt: time.Now().UTC(),
		Payload: map[string]any{"parent_chat_id": b}, Outcome: core.TriggerEventLaunched, ChatID: &a,
	})
	require.NoError(t, err)

	done := make(chan ToolResponse, 1)
	go func() {
		done <- startRunCall(t, repo, &fakeRunStarter{}, a, "toolu_loop", StartRunParams{Workflow: "builtin://agent", Message: "go"})
	}()
	select {
	case resp := <-done:
		assert.True(t, resp.IsError, "a looping lineage is refused")
	case <-time.After(10 * time.Second):
		t.Fatal("agentStartRunDepth did not terminate on a cyclic lineage")
	}
}

// Concurrency: at most MaxConcurrentAgentStartedRuns agent-started runs may be
// live (pending, running or paused) at once per user. Finished runs do not
// count.
func TestStartRun_ConcurrencyCapCountsOnlyLiveAgentStartedRuns(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	caller := newCaller(t, repo)

	live := []db.WorkflowStatus{db.Active(), db.Paused(), db.Pending()}
	for i := 0; i < MaxConcurrentAgentStartedRuns; i++ {
		child := uuid.NewString()
		seedRun(t, repo, runSeed{id: child, user: runTestUser, status: live[i%len(live)]})
		recordAgentStart(t, repo, caller, child)
	}

	// Finished runs, and a live run the HUMAN started, do not count.
	for _, finished := range []db.WorkflowStatus{db.Completed(), db.Failed(), db.Cancelled()} {
		child := uuid.NewString()
		seedRun(t, repo, runSeed{id: child, user: runTestUser, status: finished})
		recordAgentStart(t, repo, caller, child)
	}
	seedRun(t, repo, runSeed{id: uuid.NewString(), user: runTestUser, status: db.Active()})

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, caller, "toolu_cap", StartRunParams{Workflow: "builtin://agent", Message: "one too many"})
	require.True(t, resp.IsError, "the 11th live agent-started run must be refused: %s", resp.Content)
	assert.Contains(t, resp.Content, "limit is 10")
	assert.Empty(t, starter.calls(), "the launcher must not be reached past the concurrency cap")
}

func TestStartRun_FreeingASlotAllowsAnotherStart(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	caller := newCaller(t, repo)

	var children []string
	for i := 0; i < MaxConcurrentAgentStartedRuns; i++ {
		child := uuid.NewString()
		seedRun(t, repo, runSeed{id: child, user: runTestUser, status: db.Active()})
		recordAgentStart(t, repo, caller, child)
		children = append(children, child)
	}
	params := StartRunParams{Workflow: "builtin://agent", Message: "go"}
	require.True(t, startRunCall(t, repo, &fakeRunStarter{}, caller, "toolu_full", params).IsError)

	require.NoError(t, rowreads.StatusesOf(repo).UpdateWorkflowStatus(context.Background(), children[0], db.Completed()))
	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, caller, "toolu_freed", params)
	require.False(t, resp.IsError, resp.Content)
	assert.Len(t, starter.calls(), 1)
}

// A retry of a start that already happened must be answered from the event
// row even when the user is AT the cap: refusing it would hide the very run it
// is trying to report.
func TestStartRun_RetryIsAnsweredEvenAtTheCap(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	caller := newCaller(t, repo)

	starter := &fakeRunStarter{repo: repo}
	params := StartRunParams{Workflow: "builtin://agent", Message: "go"}
	first := startRunCall(t, repo, starter, caller, "toolu_first", params)
	require.False(t, first.IsError, first.Content)
	for i := 1; i < MaxConcurrentAgentStartedRuns; i++ {
		child := uuid.NewString()
		seedRun(t, repo, runSeed{id: child, user: runTestUser, status: db.Active()})
		recordAgentStart(t, repo, caller, child)
	}
	require.True(t, startRunCall(t, repo, &fakeRunStarter{}, caller, "toolu_new", params).IsError, "at the cap, new work is refused")

	retry := startRunCall(t, repo, starter, caller, "toolu_first", params)
	require.False(t, retry.IsError, retry.Content)
	assert.Equal(t, startedChatID(t, first), startedChatID(t, retry))
}

func TestStartRun_ValidatesInputAndSurfacesLauncherFailure(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	caller := newCaller(t, repo)

	assert.True(t, startRunCall(t, repo, &fakeRunStarter{}, caller, "t1", StartRunParams{Message: "x"}).IsError, "workflow required")
	assert.True(t, startRunCall(t, repo, &fakeRunStarter{}, caller, "t2", StartRunParams{Workflow: "w"}).IsError, "message required")

	failing := &fakeRunStarter{err: assertErr("workflow \"nope\" not found")}
	resp := startRunCall(t, repo, failing, caller, "t3", StartRunParams{Workflow: "nope", Message: "x"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "not found")

	resp = startRunCall(t, repo, nil, caller, "t4", StartRunParams{Workflow: "w", Message: "x"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "not available")
}

type assertErr string

func (e assertErr) Error() string { return string(e) }

// The new run launches in the calling chat's org: an agent spends its own
// chat's org's money, never another's.
func TestStartRun_InheritsTheCallersOrg(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	_, err := repo.DB().Exec(`UPDATE chats SET org_id = 'acme' WHERE id = $1`, callerID)
	require.NoError(t, err)

	starter := &fakeRunStarter{}
	resp := startRunCall(t, repo, starter, callerID, "toolu_org", StartRunParams{Workflow: "builtin://agent", Message: "go"})
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, starter.calls(), 1)
	assert.Equal(t, "acme", starter.calls()[0].OrgID)
}

// A named start happens once per chat: a later call with the key, saying
// anything else, returns the first run, even with the caps reached. Other
// chats and the unnamed starts are unaffected.
func TestStartRun_DedupeKeyStartsOncePerChat(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	caller := newCaller(t, repo)

	starter := &fakeRunStarter{repo: repo}
	params := StartRunParams{Workflow: "builtin://agent", Message: "fix the flake", DedupeKey: "fix:flake-12"}
	first := startRunCall(t, repo, starter, caller, "toolu_1", params)
	require.False(t, first.IsError, first.Content)
	firstChat := startedChatID(t, first)
	assert.NotContains(t, first.Metadata, "already_started")

	for i := 1; i < MaxConcurrentAgentStartedRuns; i++ {
		child := uuid.NewString()
		seedRun(t, repo, runSeed{id: child, user: runTestUser, status: db.Active()})
		recordAgentStart(t, repo, caller, child)
	}
	again := startRunCall(t, repo, starter, caller, "toolu_2", StartRunParams{Workflow: "builtin://other", Message: "something else", DedupeKey: " fix:flake-12 "})
	require.False(t, again.IsError, again.Content)
	assert.Equal(t, firstChat, startedChatID(t, again))
	assert.Contains(t, again.Metadata, `"already_started":true`)
	assert.Len(t, starter.calls(), 1)

	other := newCaller(t, repo)
	elsewhere := startRunCall(t, repo, &fakeRunStarter{repo: repo}, other, "toolu_1", params)
	// The other chat's owner is at the cap too; its own key is not the first's.
	require.True(t, elsewhere.IsError, "another chat's key is its own start: %s", elsewhere.Content)
}

// A key is bounded, and can never read as a tool call's identity.
func TestStartRun_DedupeKeyIsBoundedAndItsOwnSpace(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	caller := newCaller(t, repo)

	starter := &fakeRunStarter{repo: repo}
	long := startRunCall(t, repo, starter, caller, "toolu_1", StartRunParams{Workflow: "builtin://agent", Message: "go", DedupeKey: strings.Repeat("k", maxStartRunDedupeKeyLen+1)})
	assert.True(t, long.IsError)
	assert.Empty(t, starter.calls())

	atLimit := startRunCall(t, repo, starter, caller, "toolu_1", StartRunParams{Workflow: "builtin://agent", Message: "go", DedupeKey: strings.Repeat("é", maxStartRunDedupeKeyLen)})
	require.False(t, atLimit.IsError, atLimit.Content)

	// A key spelled like a call id does not attach to that call's run.
	unnamed := startRunCall(t, repo, starter, caller, "toolu_2", StartRunParams{Workflow: "builtin://agent", Message: "go"})
	named := startRunCall(t, repo, starter, caller, "toolu_3", StartRunParams{Workflow: "builtin://agent", Message: "go", DedupeKey: "toolu_2"})
	require.False(t, unnamed.IsError, unnamed.Content)
	require.False(t, named.IsError, named.Content)
	assert.NotEqual(t, startedChatID(t, unnamed), startedChatID(t, named))
}

// Once the chat of the run a key started is deleted for good, a repeat of the
// key starts nothing, says so, and repeats nothing of the deleted chat. The
// original key stays for old replicas; its stored, scoped form is a distinct
// caller key, not a way to attach to the deleted run.
func TestStartRun_RepeatAfterItsRunsChatIsDeleted(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	caller := newCaller(t, repo)

	starter := &fakeRunStarter{repo: repo}
	params := StartRunParams{Workflow: "builtin://agent", Message: "fix the flake", DedupeKey: "fix the login of Ada"}
	first := startRunCall(t, repo, starter, caller, "toolu_1", params)
	require.False(t, first.IsError, first.Content)
	require.NoError(t, store.RemoveChat(ctx, repo.ORM(), startedChatID(t, first)))

	again := startRunCall(t, repo, starter, caller, "toolu_2", params)
	require.True(t, again.IsError, again.Content)
	assert.Equal(t, "Could not start the run: "+ErrStartedRunDeleted.Error(), again.Content)
	assert.Len(t, starter.calls(), 1)

	var storedKey string
	require.NoError(t, repo.DB().QueryRow(`SELECT dedupe_key FROM trigger_events WHERE kind = 'agent.start_run' AND chat_id IS NULL`).Scan(&storedKey))
	assert.True(t, strings.HasSuffix(storedKey, ":"+params.DedupeKey), "original key must remain recognizable by old replicas")
	params.DedupeKey = storedKey
	other := startRunCall(t, repo, starter, caller, "toolu_3", params)
	require.False(t, other.IsError, other.Content)
	assert.NotContains(t, other.Metadata, "already_started")
	assert.Len(t, starter.calls(), 2)
}
