// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/work"
)

// Every test here runs the domain over real Postgres, behind the real
// entitlement gate over a fake control plane.

const (
	acme    = "org-acme"
	globex  = "org-globex"
	initech = "org-initech" // a member's org with no `work` entitlement

	alice = "alice"
	bob   = "bob"
	carol = "carol" // globex only
	dave  = "dave"  // initech only
)

// controlPlane answers who belongs to which org and which orgs hold a feature.
type controlPlane struct {
	mu       sync.Mutex
	members  map[string][]string
	entitled []string
	down     error
}

func (c *controlPlane) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.down != nil {
		return false, false, c.down
	}
	return slices.Contains(c.members[userID], orgID), true, nil
}

func (c *controlPlane) ResolveEntitledOrgs(_ context.Context, feature string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if feature != string(featuregate.Work) {
		return nil, nil
	}
	return slices.Clone(c.entitled), nil
}

func (c *controlPlane) leaves(userID string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.members, userID)
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Strictly increasing, so "newest first" never ties.
	c.now = c.now.Add(time.Millisecond)
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type world struct {
	t     *testing.T
	env   *storetest.Env
	cp    *controlPlane
	clock *clock
	svc   work.Service
	ctx   context.Context
}

func newWorld(t *testing.T) *world {
	t.Helper()
	env := storetest.New(t)
	cp := &controlPlane{
		members:  map[string][]string{alice: {acme}, bob: {acme}, carol: {globex}, dave: {initech}},
		entitled: []string{acme, globex},
	}
	clk := &clock{now: time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)}
	svc, err := work.New(work.Deps{DB: env.ORM, Gate: featuregate.NewEntitled(cp, cp), Membership: cp, Now: clk.Now})
	require.NoError(t, err)
	return &world{t: t, env: env, cp: cp, clock: clk, svc: svc,
		// As a request carries them.
		ctx: authz.WithViewerReads(authz.WithMembership(context.Background(), cp))}
}

func person(userID, orgID string) work.Actor {
	return work.Actor{UserID: userID, OrgID: orgID, Kind: work.ActorPerson}
}

var (
	ann = person(alice, acme)
	ben = person(bob, acme)
	cat = person(carol, globex)
)

// chat makes userID's private chat in orgID with its root run, and returns
// its id, which is also the run's.
func (w *world) chat(userID, orgID, workflow string) string {
	w.t.Helper()
	id := uuid.NewString()
	now := w.clock.Now()
	require.NoError(w.t, store.CreateChat(w.ctx, w.env.ORM, &store.Chat{
		ID: id, Title: "private " + id, ProjectID: storetest.SeedProjectID, UserID: userID, OrgID: &orgID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := w.env.SQL.ExecContext(w.ctx, `INSERT INTO workflows (id, chat_id, workflow_name, thread, state, stop_reason, created_at)
		VALUES ($1, $1, $2, $1, 1, 0, $3)`, id, workflow, now)
	require.NoError(w.t, err)
	return id
}

// agent is a new run of workflow acting for userID, in its own chat.
func (w *world) agent(userID, orgID, workflow string) work.Actor {
	w.t.Helper()
	id := w.chat(userID, orgID, workflow)
	return work.Actor{UserID: userID, OrgID: orgID, Kind: work.ActorAgent, RunID: id, ChatID: id}
}

func (w *world) lanes(a work.Actor) map[work.Category]work.Lane {
	w.t.Helper()
	all, err := w.svc.ListLanes(w.ctx, a)
	require.NoError(w.t, err)
	out := map[work.Category]work.Lane{}
	for _, l := range all {
		if _, ok := out[l.Category]; !ok {
			out[l.Category] = l
		}
	}
	return out
}

// task creates a task as a person, in the lane of category.
func (w *world) task(a work.Actor, title string, category work.Category, opts ...func(*work.CreateTaskInput)) work.Task {
	w.t.Helper()
	in := work.CreateTaskInput{Title: title, LaneID: w.lanes(a)[category].ID}
	for _, o := range opts {
		o(&in)
	}
	got, err := w.svc.CreateTask(w.ctx, a, in)
	require.NoError(w.t, err)
	return got
}

func (w *world) get(a work.Actor, taskID string) work.TaskDetail {
	w.t.Helper()
	got, err := w.svc.GetTask(w.ctx, a, work.GetTaskInput{TaskID: taskID})
	require.NoError(w.t, err)
	return got
}

func (w *world) move(a work.Actor, taskID string, category work.Category) work.Task {
	w.t.Helper()
	got, err := w.svc.MoveTask(w.ctx, a, work.MoveTaskInput{
		TaskID: taskID, ExpectedVersion: w.get(a, taskID).Task.Version, LaneID: w.lanes(a)[category].ID,
	})
	require.NoError(w.t, err)
	return got
}

func (w *world) claim(a work.Actor, taskID, role string) work.ClaimResult {
	w.t.Helper()
	got, err := w.svc.Claim(w.ctx, a, work.ClaimInput{TaskID: taskID, Role: role})
	require.NoError(w.t, err)
	return got
}

func (w *world) finish(a work.Actor, c work.Claim, outcome work.ClaimOutcome, reason string) {
	w.t.Helper()
	_, err := w.svc.FinishClaim(w.ctx, a, work.FinishClaimInput{
		ClaimRef: work.ClaimRef{ClaimID: c.ID, Fence: c.Fence}, Outcome: outcome, Reason: reason,
	})
	require.NoError(w.t, err)
}

// fail takes role on the task with a new run and fails it.
func (w *world) fail(taskID, role, reason string) {
	w.t.Helper()
	run := w.agent(alice, acme, "builder")
	w.finish(run, w.claim(run, taskID, role).Claim, work.OutcomeFailed, reason)
}

func (w *world) wait(a work.Actor, in work.AddWaitInput) work.Wait {
	w.t.Helper()
	got, err := w.svc.AddWait(w.ctx, a, in)
	require.NoError(w.t, err)
	return got
}

func (w *world) events(a work.Actor, taskID string, typ work.EventType) []work.Event {
	w.t.Helper()
	got, err := w.svc.ListEvents(w.ctx, a, work.ListEventsInput{TaskID: taskID, Page: work.PageInput{PageSize: work.MaxPageSize}})
	require.NoError(w.t, err)
	var out []work.Event
	for _, e := range got.Events {
		if e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func encoded(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

func ptr[T any](v T) *T { return &v }
