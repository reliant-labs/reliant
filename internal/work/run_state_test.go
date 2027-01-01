// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/work"
)

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	_, err := w.env.SQL.ExecContext(w.ctx, query, args...)
	require.NoError(w.t, err)
}

// ask leaves a pending question on thread of chatID, asked by that run.
func (w *world) ask(chatID, runID string, async bool) string {
	w.t.Helper()
	id := uuid.NewString()
	w.exec(`INSERT INTO questions (id, chat_id, workflow_id, thread_id, async) VALUES ($1, $2, $3, $3, $4)`, id, chatID, runID, async)
	return id
}

// approval leaves a pending approval on the chat's main thread, whose id is
// the chat's.
func (w *world) approval(chatID, entity, metadata string) string {
	w.t.Helper()
	id := uuid.NewString()
	w.exec(`INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1, $1, $2, now()) ON CONFLICT DO NOTHING`, chatID, core.ThreadOriginMain)
	w.exec(`INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, metadata, created_at, thread_id)
		VALUES ($1, $2, 1, $3, 1, 'ok?', $4, now(), $2)`, id, chatID, entity, metadata)
	return id
}

// runState is the claim's run state on a task, the same on all three reads.
func (w *world) runState(viewer work.Actor, taskID string) work.ClaimRunState {
	w.t.Helper()
	detail := w.get(viewer, taskID)
	require.Len(w.t, detail.Task.ActiveClaims, 1)
	require.NotEmpty(w.t, detail.Claims)
	listed, err := w.svc.ListClaims(w.ctx, viewer, work.ListClaimsInput{TaskID: taskID})
	require.NoError(w.t, err)
	require.Len(w.t, listed.Claims, 1)
	state := detail.Task.ActiveClaims[0].RunState
	assert.Equal(w.t, state, detail.Claims[0].RunState, "GetTask's claims")
	assert.Equal(w.t, state, listed.Claims[0].RunState, "ListClaims")
	return state
}

func TestClaimsSayWhatTheirRunIsDoing(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	task := w.task(ann, "build it", work.CategoryReady)
	run := w.agent(alice, acme, "builder")
	w.claim(run, task.ID, work.RoleBuild)
	setRun := func(state, reason int) {
		w.exec(`UPDATE workflows SET state = $1, stop_reason = $2 WHERE id = $3`, state, reason, run.RunID)
	}
	resolve := func(table, id string) { w.exec(`UPDATE `+table+` SET status = 2 WHERE id = $1`, id) }

	assert.Equal(t, work.ClaimRunWorking, w.runState(ann, task.ID), "queued to run")
	setRun(2, 0)
	assert.Equal(t, work.ClaimRunWorking, w.runState(ann, task.ID))

	question := w.ask(run.ChatID, run.RunID, false)
	assert.Equal(t, work.ClaimRunChatWaitingForInput, w.runState(ann, task.ID), "a question")
	resolve("questions", question)
	assert.Equal(t, work.ClaimRunWorking, w.runState(ann, task.ID), "answered")

	approval := w.approval(run.ChatID, uuid.NewString(), "")
	assert.Equal(t, work.ClaimRunChatWaitingForInput, w.runState(ann, task.ID), "an approval")
	resolve("approvals", approval)

	// What blocks nothing.
	w.ask(run.ChatID, run.RunID, true)
	w.approval(run.ChatID, "connection_grant_request:github", "")
	w.approval(run.ChatID, "secret_request:TOKEN", "")
	w.approval(run.ChatID, uuid.NewString(), `{"kind":"pipeline_capability_grant"}`)
	assert.Equal(t, work.ClaimRunWorking, w.runState(ann, task.ID), "nothing waits on an async question or a card")

	// Another thread of the chat that waits is the chat waiting, until that
	// thread's run ends and nothing can answer it.
	sub := uuid.NewString()
	w.exec(`INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, state, stop_reason, created_at)
		VALUES ($1, $2, $2, 'helper', $1, 2, 0, now())`, sub, run.ChatID)
	w.ask(run.ChatID, sub, false)
	assert.Equal(t, work.ClaimRunChatWaitingForInput, w.runState(ann, task.ID), "a sub-agent's question")
	w.exec(`UPDATE workflows SET state = 3, stop_reason = 1 WHERE id = $1`, sub)
	assert.Equal(t, work.ClaimRunWorking, w.runState(ann, task.ID), "its run ended")

	for name, reason := range map[string]int{"completed": 1, "failed": 2, "paused": 3, "cancelled": 4} {
		setRun(3, reason)
		assert.Equal(t, work.ClaimRunStopped, w.runState(ann, task.ID), name)
	}
	setRun(3, 0)
	assert.Empty(t, w.runState(ann, task.ID), "stopped for no recorded reason")
	w.exec(`DELETE FROM workflows WHERE id = $1`, run.RunID)
	assert.Empty(t, w.runState(ann, task.ID), "no run record")
}

// Who cannot read the run's chat learns nothing of its run: not that it is
// working, waiting or stopped.
func TestClaimRunStateIsHiddenFromWhoCannotReadTheChat(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	task := w.task(ann, "build it", work.CategoryReady)
	run := w.agent(alice, acme, "builder")
	w.claim(run, task.ID, work.RoleBuild)
	w.ask(run.ChatID, run.RunID, false)

	for _, state := range []struct {
		state, reason int
		owner         work.ClaimRunState
	}{{2, 0, work.ClaimRunChatWaitingForInput}, {3, 3, work.ClaimRunStopped}} {
		w.exec(`UPDATE workflows SET state = $1, stop_reason = $2 WHERE id = $3`, state.state, state.reason, run.RunID)
		require.Equal(t, state.owner, w.runState(ann, task.ID))

		assert.Empty(t, w.runState(ben, task.ID), "a colleague who cannot read the chat")
		listed, err := w.svc.ListTasks(w.ctx, ben, work.ListTasksInput{})
		require.NoError(t, err)
		require.Len(t, listed.Tasks, 1)
		require.Len(t, listed.Tasks[0].ActiveClaims, 1)
		theirs := listed.Tasks[0].ActiveClaims[0]
		assert.True(t, theirs.Private)
		assert.Empty(t, theirs.RunState)
	}
}

// A person's claim and an ended claim have no run to speak of.
func TestClaimRunStateOnlyForActiveRunClaims(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	task := w.task(ann, "by hand", work.CategoryReady)
	w.claim(ann, task.ID, work.RoleBuild)
	assert.Empty(t, w.runState(ann, task.ID))

	run := w.agent(alice, acme, "reviewer")
	w.finish(run, w.claim(run, task.ID, work.RoleReview).Claim, work.OutcomeReleased, "")
	for _, c := range w.get(ann, task.ID).Claims {
		assert.Empty(t, c.RunState, c.Role)
	}
}

// queryRecorder keeps the statements run while it is on.
type queryRecorder struct {
	mu      sync.Mutex
	on      bool
	queries []string
}

func (r *queryRecorder) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (r *queryRecorder) AfterQuery(_ context.Context, e *bun.QueryEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.on {
		r.queries = append(r.queries, e.Query)
	}
}

// during is the statements fn ran that read runs' states.
func (r *queryRecorder) during(fn func()) (stateReads []string) {
	r.mu.Lock()
	r.on, r.queries = true, nil
	r.mu.Unlock()
	fn()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.on = false
	for _, q := range r.queries {
		if strings.Contains(q, "pending_input_gates") {
			stateReads = append(stateReads, q)
		}
	}
	return stateReads
}

// A page of tasks reads its runs' states in one query, whatever their number,
// and none when no run's claim may be read. That one read probes the asked
// chats' pending rows by index, never every chat's, for a full page too.
func TestClaimRunStatesAreReadOncePerPage(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	recorder := &queryRecorder{}
	w.env.ORM.BunDB().AddQueryHook(recorder)
	list := func(viewer work.Actor) []string {
		return recorder.during(func() {
			_, err := w.svc.ListTasks(w.ctx, viewer, work.ListTasksInput{})
			require.NoError(t, err)
		})
	}

	w.claim(ann, w.task(ann, "by hand", work.CategoryReady).ID, work.RoleBuild)
	assert.Empty(t, list(ann), "no run claims")

	var runs []string
	for range 12 {
		run := w.agent(alice, acme, "builder")
		w.claim(run, w.task(ann, "built", work.CategoryReady).ID, work.RoleBuild)
		runs = append(runs, run.RunID)
	}
	assert.Len(t, list(ann), 1, "one read for twelve runs")
	assert.Empty(t, list(ben), "nothing of a chat they cannot read")

	// Many other chats waiting, and many answered questions.
	w.exec(`INSERT INTO questions (id, chat_id, workflow_id, thread_id, status)
		SELECT 'q-' || n, 'chat-' || n, 'run-' || n, 'run-' || n, CASE WHEN n % 2 = 0 THEN 1 ELSE 2 END
		FROM generate_series(1, 5000) n`)
	w.exec(`INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, created_at)
		SELECT 'a-' || n, 'chat-' || n, 1, 'e-' || n, CASE WHEN n % 2 = 0 THEN 1 ELSE 2 END, 't', now()
		FROM generate_series(1, 5000) n`)
	w.exec(`INSERT INTO workflows (id, chat_id, workflow_name, thread, state, stop_reason, created_at)
		SELECT 'run-' || n, 'chat-' || n, 'builder', 'run-' || n, 2, 0, now() FROM generate_series(1, 5000) n`)
	w.exec(`ANALYZE questions`)
	w.exec(`ANALYZE approvals`)
	w.exec(`ANALYZE workflows`)

	// As many runs as a page of tasks may hold.
	for n := 1; len(runs) < work.MaxPageSize; n++ {
		runs = append(runs, fmt.Sprintf("run-%d", n))
	}
	statement := recorder.during(func() {
		got, err := store.ListRunInputStates(w.ctx, w.env.ORM, runs)
		require.NoError(t, err)
		require.Len(t, got, len(runs))
	})
	require.Len(t, statement, 1)
	found, err := w.env.SQL.QueryContext(w.ctx, "EXPLAIN "+statement[0])
	require.NoError(t, err)
	defer found.Close()
	var plan []string
	for found.Next() {
		var line string
		require.NoError(t, found.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, found.Err())
	text := strings.Join(plan, "\n")
	t.Log("\n" + text)
	// Only the asked chats' pending rows, never one hashed read of all.
	assert.Regexp(t, `idx_questions_pending on questions.*\n\s+Index Cond: \(chat_id = w\.chat_id\)`, text)
	assert.Regexp(t, `idx_approvals_pending on approvals.*\n\s+Index Cond: \(chat_id = w\.chat_id\)`, text)
	assert.NotContains(t, text, "hashed")
}
