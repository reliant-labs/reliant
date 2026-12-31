// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

func listRuns(t *testing.T, repo *db.TestDB, callerID string, params ListRunsParams) map[string]RunSummary {
	t.Helper()
	resp := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc-list"), ListRunsToolName, params)
	require.False(t, resp.IsError, resp.Content)
	var meta ListRunsResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	out := map[string]RunSummary{}
	for _, run := range meta.Runs {
		out[run.RunID] = run
	}
	return out
}

func parseRunTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339, s)
	require.NoError(t, err, s)
	return at
}

// last_active_at is when the run was last active. chats.last_active is not:
// only a rename or a state change writes it, so the brief called a chat in
// use five minutes earlier idle since the day it was created.
func TestListRuns_ALongLivedChatInUseIsRecentlyActive(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	ctx := context.Background()

	longLived := uuid.NewString()
	seedRun(t, repo, runSeed{id: longLived, user: runTestUser, title: "long-lived", status: db.Completed()})
	created := time.Now().UTC().Add(-34 * 24 * time.Hour).Truncate(time.Second)
	execSQL(t, repo, `UPDATE chats SET created_at = ?, last_active = ? WHERE id = ?`, created, created, longLived)
	execSQL(t, repo, `UPDATE workflows SET created_at = ?, completed_at = ? WHERE id = ?`, created, created.Add(time.Minute), longLived)
	seedMessage(t, repo, ctx, longLived, longLived, reliantv1.MessageRole_MESSAGE_ROLE_USER, "still at it")

	run := listRuns(t, repo, callerID, ListRunsParams{})[longLived]
	require.NotEmpty(t, run.RunID)
	assert.WithinDuration(t, time.Now(), parseRunTime(t, run.LastActiveAt), 2*time.Minute, "its newest message, not its creation")
	assert.Equal(t, created.Format(time.RFC3339), run.CreatedAt)
	assert.Equal(t, created.Add(time.Minute).Format(time.RFC3339), run.EndedAt)
}

// A failed run says why, as recorded on it, cut on a character boundary, and
// when it ended: a run started before the brief's window that failed inside
// it reads as ended inside it.
func TestListRuns_AFailedRunCarriesItsFailureAndWhenItEnded(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	failed, running := uuid.NewString(), uuid.NewString()
	seedRun(t, repo, runSeed{id: failed, user: runTestUser, title: "nightly", status: db.Failed()})
	seedRun(t, repo, runSeed{id: running, user: runTestUser, title: "live", status: db.Active()})
	started := time.Now().UTC().Add(-10 * 24 * time.Hour).Truncate(time.Second)
	ended := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	detail := "step deploy: " + strings.Repeat("ü", 700)
	execSQL(t, repo, `UPDATE chats SET created_at = ? WHERE id = ?`, started, failed)
	execSQL(t, repo, `UPDATE workflows SET completed_at = ?, failure_detail = ? WHERE id = ?`, ended, detail, failed)

	runs := listRuns(t, repo, callerID, ListRunsParams{State: "failed"})
	run := runs[failed]
	require.NotEmpty(t, run.RunID, "the failed run is listed")
	assert.Equal(t, started.Format(time.RFC3339), run.CreatedAt)
	assert.Equal(t, ended.Format(time.RFC3339), run.EndedAt)
	assert.Equal(t, listRunsFailureRunes, utf8.RuneCountInString(run.Failure), "cut to 600 characters")
	assert.True(t, utf8.ValidString(run.Failure), "cut on a character boundary")
	assert.True(t, strings.HasPrefix(run.Failure, "step deploy: ü"))

	live := listRuns(t, repo, callerID, ListRunsParams{State: "running"})[running]
	require.NotEmpty(t, live.RunID)
	assert.Empty(t, live.EndedAt, "a live run has not ended")
	assert.Empty(t, live.Failure)
}

// trigger_id and workflow narrow the list to one automation's or workflow's
// runs, still only the caller's own: another user's trigger lists nothing.
func TestListRuns_FiltersByTriggerAndWorkflow(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	ctx := context.Background()
	at := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	trigger := func(id, user string) {
		config, err := json.Marshal(core.ScheduleConfig{Cron: []string{"0 9 * * 1-5"}, Timezone: "UTC", Overlap: core.ScheduleOverlapSkip})
		require.NoError(t, err)
		require.NoError(t, store.InsertTrigger(ctx, repo.ORM(), &core.Trigger{
			ID: id, UserID: user, ProjectID: "test-project", Name: "Automation " + id,
			Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "builtin://daily-brief",
			DaemonID: "daemon-trg", Config: config, Filter: "true", ActingIdentity: core.ActingIdentityApp,
			CreatedAt: at, UpdatedAt: at,
		}))
	}
	launched := func(chatID, user, triggerID string) {
		created, err := rowreads.Of(repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
			ID: uuid.NewString(), UserID: user, Kind: core.TriggerEventKindSchedule, DedupeKey: chatID,
			TriggerID: &triggerID, OccurredAt: at, Outcome: core.TriggerEventLaunched, ChatID: &chatID, CreatedAt: at,
		})
		require.NoError(t, err)
		require.True(t, created)
	}
	trigger("trg-mine", runTestUser)
	trigger("trg-theirs", "someone-else")

	fired, other, theirs := uuid.NewString(), uuid.NewString(), uuid.NewString()
	seedRun(t, repo, runSeed{id: fired, user: runTestUser, status: db.Failed()})
	launched(fired, runTestUser, "trg-mine")
	seedRun(t, repo, runSeed{id: other, user: runTestUser, status: db.Completed()})
	seedRun(t, repo, runSeed{id: theirs, user: "someone-else", status: db.Failed()})
	launched(theirs, "someone-else", "trg-theirs")
	execSQL(t, repo, `UPDATE chats SET workflow_name = 'builtin://daily-brief' WHERE id = ?`, fired)
	execSQL(t, repo, `UPDATE workflows SET workflow_name = 'builtin://daily-brief' WHERE id = ?`, fired)

	byTrigger := listRuns(t, repo, callerID, ListRunsParams{TriggerID: "trg-mine"})
	require.Len(t, byTrigger, 1)
	run := byTrigger[fired]
	assert.Equal(t, "trg-mine", run.TriggerID)
	assert.Equal(t, "Automation trg-mine", run.TriggerName)

	assert.Empty(t, listRuns(t, repo, callerID, ListRunsParams{TriggerID: "trg-theirs"}), "another user's automation lists nothing")
	assert.Len(t, listRuns(t, repo, callerID, ListRunsParams{TriggerID: "trg-mine", State: "completed"}), 0, "filters combine")

	byWorkflow := listRuns(t, repo, callerID, ListRunsParams{Workflow: "builtin://daily-brief"})
	assert.Equal(t, []string{fired}, keysOf(byWorkflow))
	assert.Empty(t, listRuns(t, repo, callerID, ListRunsParams{Workflow: "builtin://nope"}))

	plain := listRuns(t, repo, callerID, ListRunsParams{})[other]
	assert.Empty(t, plain.TriggerID, "a run no automation started names none")
	assert.Empty(t, plain.TriggerName)
}

// An automation archives each run it finishes successfully, so its successes
// are listed only when archived runs are asked for, and only for a workflow or
// an automation: an account's whole archive is never walked.
func TestListRuns_ArchivedRunsAreListedWhenAskedFor(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	archived, live, other, theirs := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	for id, user := range map[string]string{archived: runTestUser, live: runTestUser, other: runTestUser, theirs: "someone-else"} {
		seedRun(t, repo, runSeed{id: id, user: user, status: db.Completed()})
		workflow := "builtin://daily-brief"
		if id == other {
			workflow = "builtin://agent"
		}
		execSQL(t, repo, `UPDATE workflows SET workflow_name = ? WHERE id = ?`, workflow, id)
		if id != live {
			execSQL(t, repo, `UPDATE chats SET state = 3 WHERE id = ?`, id)
		}
	}

	brief := ListRunsParams{Workflow: "builtin://daily-brief"}
	assert.Equal(t, []string{live}, keysOf(listRuns(t, repo, callerID, brief)), "off by default")
	brief.IncludeArchived = true
	assert.ElementsMatch(t, []string{archived, live}, keysOf(listRuns(t, repo, callerID, brief)), "the caller's own runs of that workflow")

	resp := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc-all"), ListRunsToolName, ListRunsParams{IncludeArchived: true})
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "needs workflow or trigger_id")
}

func keysOf(m map[string]RunSummary) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
