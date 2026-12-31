// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/planningtest"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// dependencyBoards runs the dependency tools against plans in pgtest's
// Postgres.
type dependencyBoards struct {
	t    *testing.T
	repo *db.TestDB
}

// dependencyBoard is a chat's plan: its thread's context and its task ids.
type dependencyBoard struct {
	ctx    *rctx.ToolContext
	planID string
	tasks  []string
}

func newDependencyBoards(t *testing.T) *dependencyBoards {
	t.Helper()
	testkit.Slow(t, "DB-backed: builds plans in pgtest's Postgres")
	repo, cleanup := setupTestDB(t)
	t.Cleanup(cleanup)
	return &dependencyBoards{t: t, repo: repo}
}

func (b *dependencyBoards) chat(userID, orgID string) string {
	b.t.Helper()
	id := uuid.New().String()
	now := time.Now()
	require.NoError(b.t, rowreads.Of(b.repo).CreateChat(context.Background(), &db.Chat{
		ID: id, Title: "Test Chat", ProjectID: "test-project", UserID: userID, OrgID: &orgID, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	return id
}

// plan makes a plan for ctx's thread with a task per title.
func (b *dependencyBoards) plan(ctx *rctx.ToolContext, titles ...string) dependencyBoard {
	b.t.Helper()
	tasks := make([]TaskInput, len(titles))
	for i, title := range titles {
		tasks[i] = TaskInput{Title: title}
	}
	_, err := (&CreatePlanTool{repo: b.repo, plans: planningtest.New(b.t, b.repo)}).Execute(ctx, CreatePlanParams{
		Title: "Plan", Description: "d", Complexity: "simple", Tasks: tasks,
	})
	require.NoError(b.t, err)
	plan, err := planningtest.New(b.t, b.repo).GetPlanByThreadID(context.Background(), ctx.Thread)
	require.NoError(b.t, err)
	rows, err := planningtest.New(b.t, b.repo).ListTasksByPlan(context.Background(), plan.ID)
	require.NoError(b.t, err)
	board := dependencyBoard{ctx: ctx, planID: plan.ID}
	for _, row := range rows {
		board.tasks = append(board.tasks, row.ID)
	}
	return board
}

func (b *dependencyBoards) board(userID, orgID string, titles ...string) dependencyBoard {
	b.t.Helper()
	chat := b.chat(userID, orgID)
	ensureThread(b.t, b.repo, chat, chat)
	return b.plan(createTestContext(b.t, chat), titles...)
}

func (b *dependencyBoards) add(ctx *rctx.ToolContext, from, to string) string {
	b.t.Helper()
	resp, err := (&AddDependencyTool{repo: rowreads.WithRepo(b.repo), plans: planningtest.New(b.t, b.repo)}).Execute(ctx,
		AddDependencyParams{FromTask: from, ToTask: to, Type: "blocks"})
	require.NoError(b.t, err)
	return resp.Content
}

func (b *dependencyBoards) remove(ctx *rctx.ToolContext, from, to string) string {
	b.t.Helper()
	resp, err := (&RemoveDependencyTool{repo: rowreads.WithRepo(b.repo), plans: planningtest.New(b.t, b.repo)}).Execute(ctx,
		RemoveDependencyParams{FromTask: from, ToTask: to, Type: "blocks"})
	require.NoError(b.t, err)
	return resp.Content
}

// links is the plan's dependencies as "from>to".
func (b *dependencyBoards) links(board dependencyBoard) []string {
	b.t.Helper()
	deps, err := planningtest.New(b.t, b.repo).ListDependenciesByPlan(context.Background(), board.planID)
	require.NoError(b.t, err)
	links := []string{}
	for _, dep := range deps {
		links = append(links, dep.FromTaskID+">"+dep.ToTaskID)
	}
	return links
}

func link(from, to string) string { return from + ">" + to }

// Task ids resolve on the thread's chain of plans: any other id is answered as
// one that names no task.
func TestDependencies_ResolveOnTheThreadsChain(t *testing.T) {
	t.Parallel()
	b := newDependencyBoards(t)

	own := b.board("test-user", "org-one", "Mine A", "Mine B")
	others := []struct {
		name  string
		board dependencyBoard
	}{
		{"a second chat", b.board("test-user", "org-one", "Hidden A", "Hidden B")},
		{"a third chat", b.board("user-two", "org-one", "Hidden C", "Hidden D")},
		{"a chat in a second organization", b.board("user-three", "org-two", "Hidden E", "Hidden F")},
	}
	unknown := uuid.New().String()

	for _, tc := range others {
		other := tc.board
		t.Run(tc.name, func(t *testing.T) {
			require.Contains(t, b.add(other.ctx, other.tasks[0], other.tasks[1]), "Dependency created")
			before := b.links(other)
			foreign, mine := other.tasks[0], own.tasks[0]

			// Remove first: an add that got through would put back what a
			// remove that got through had taken.
			for _, call := range []struct {
				what string
				run  func(*rctx.ToolContext, string, string) string
			}{{"remove", b.remove}, {"add", b.add}} {
				for _, refs := range []struct{ name, from, to string }{
					{"both", foreign, other.tasks[1]},
					{"from", foreign, mine},
					{"to", mine, foreign},
					{"itself", foreign, foreign},
				} {
					where := call.what + " " + refs.name
					got := call.run(own.ctx, refs.from, refs.to)
					// The same call with ids that name no task.
					missingFrom, missingTo := refs.from, refs.to
					if refs.name == "both" {
						missingTo = unknown
					}
					missingFrom = strings.ReplaceAll(missingFrom, foreign, unknown)
					missingTo = strings.ReplaceAll(missingTo, foreign, unknown)
					missing := call.run(own.ctx, missingFrom, missingTo)

					assert.Contains(t, got, "not found", where)
					assert.Equal(t, strings.ReplaceAll(missing, unknown, foreign), got, where)
					assert.NotContains(t, got, "Hidden", where)
				}
				assert.Equal(t, before, b.links(other), "after %s, the other plan is as it was", call.what)
			}
			assert.Empty(t, b.links(own))
		})
	}
}

func TestDependencies_OwnTasksByIDAndByPosition(t *testing.T) {
	t.Parallel()
	b := newDependencyBoards(t)
	own := b.board("test-user", "org-one", "A", "B", "C")
	a, bee, c := own.tasks[0], own.tasks[1], own.tasks[2]

	assert.Contains(t, b.add(own.ctx, a, bee), "Dependency created")
	assert.Contains(t, b.add(own.ctx, "2", "3"), "Dependency created")
	assert.ElementsMatch(t, []string{link(a, bee), link(bee, c)}, b.links(own))

	assert.Contains(t, b.remove(own.ctx, a, bee), "Dependency removed")
	assert.Contains(t, b.remove(own.ctx, "2", "3"), "Dependency removed")
	assert.Empty(t, b.links(own))
}

// A sub-agent reads the board it was spawned from, and its shape is the owning
// thread's to change. A plan of its own is its own.
func TestDependencies_SubAgentChangesOnlyItsOwnPlan(t *testing.T) {
	t.Parallel()
	b := newDependencyBoards(t)
	board := b.board("test-user", "org-one", "Parent A", "Parent B", "Parent C")
	chatID := board.ctx.ChatID
	a, bee, c := board.tasks[0], board.tasks[1], board.tasks[2]
	require.Contains(t, b.add(board.ctx, a, bee), "Dependency created")

	child := createTestContextForThread(t, chatID, spawnChildThread(t, b.repo, chatID, board.ctx.Thread))
	for _, refs := range [][2]string{{bee, c}, {"2", "3"}} {
		assert.Contains(t, b.add(child, refs[0], refs[1]), "read-only here")
	}
	for _, refs := range [][2]string{{a, bee}, {"1", "2"}} {
		assert.Contains(t, b.remove(child, refs[0], refs[1]), "read-only here")
	}
	assert.Equal(t, []string{link(a, bee)}, b.links(board))

	mine := b.plan(child, "Child A", "Child B")
	assert.Contains(t, b.add(child, "1", "2"), "Dependency created")
	assert.Equal(t, []string{link(mine.tasks[0], mine.tasks[1])}, b.links(mine))

	// Only an ancestor's plan is read-only. A plan of a sibling, or of a
	// thread further down, is not on this thread's chain at all.
	sibling := createTestContextForThread(t, chatID, spawnChildThread(t, b.repo, chatID, board.ctx.Thread))
	for _, ctx := range []*rctx.ToolContext{sibling, board.ctx} {
		for _, got := range []string{b.remove(ctx, mine.tasks[0], mine.tasks[1]), b.add(ctx, mine.tasks[1], mine.tasks[0])} {
			assert.Contains(t, got, "not found")
			assert.NotContains(t, got, "Child")
		}
	}
	assert.Equal(t, []string{link(mine.tasks[0], mine.tasks[1])}, b.links(mine))

	assert.Contains(t, b.remove(child, mine.tasks[0], mine.tasks[1]), "Dependency removed")
	assert.Empty(t, b.links(mine))
}

func TestDependencies_NeedAThread(t *testing.T) {
	t.Parallel()
	b := newDependencyBoards(t)
	own := b.board("test-user", "org-one", "A", "B")
	require.Contains(t, b.add(own.ctx, "1", "2"), "Dependency created")

	none := createTestContextForThread(t, own.ctx.ChatID, "")
	assert.Contains(t, b.add(none, own.tasks[1], own.tasks[0]), "No thread context")
	assert.Contains(t, b.remove(none, own.tasks[0], own.tasks[1]), "No thread context")
	assert.Equal(t, []string{link(own.tasks[0], own.tasks[1])}, b.links(own))
}
