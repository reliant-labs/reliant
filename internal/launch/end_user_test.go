// Copyright (c) 2026 Reliant Labs
package launch

import (
	"context"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// The two ways an end user's row goes: the deletion that holds it first
// (DeleteEndUser), and a delete of the row alone. Each is one transaction that
// calls pause before it commits.
var endUserDeletions = map[string]func(ctx context.Context, repo *db.TestDB, pause func()) error{
	"holding the row first": func(ctx context.Context, repo *db.TestDB, pause func()) error {
		return store.WithEngineEndUserLifecycle(ctx, repo.ORM(), "org-1", "eu-1", func(ctx context.Context) error {
			pause()
			_, err := store.DeleteEngineEndUserInOrg(ctx, repo.ORM(), "org-1", "eu-1")
			return err
		})
	},
	"the delete alone": func(ctx context.Context, repo *db.TestDB, pause func()) error {
		return repo.ORM().RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			if _, err := store.DeleteEngineEndUserInOrg(ctx, repo.ORM(), "org-1", "eu-1"); err != nil {
				return err
			}
			pause()
			return nil
		})
	},
}

type endUserStart struct {
	repo      *db.TestDB
	ctx       context.Context
	projectID string
	launcher  *Launcher
	starter   *fakeStarter
}

func newEndUserStart(t *testing.T) *endUserStart {
	t.Helper()
	repo, ctx, projectID, _ := launchFixture(t)
	_, err := store.NewEngineEndUserExtStore(repo.ORM()).InsertEngineEndUserIfAbsent(ctx,
		&core.EndUser{ID: "eu-1", OrgID: "org-1", ExternalID: "customer-1"})
	require.NoError(t, err)
	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, catalogpintest.Repo(t, repo), starter)
	return &endUserStart{repo: repo, ctx: ctx, projectID: projectID, launcher: launcher, starter: starter}
}

// launch starts a chat for the end user; onCreated runs inside the
// transaction that creates it.
func (e *endUserStart) launch(t *testing.T, chatID string, onCreated func()) (*Result, error) {
	endUser := "eu-1"
	spec := Spec{
		OwnerUserID: launchTestUserID, ProjectID: e.projectID, Workflow: "builtin://agent",
		Params: mockModelParams(t), Messages: userSeed("hello"), NewChatID: chatID, EndUserID: &endUser,
	}
	if onCreated != nil {
		spec.OnChatCreated = func(context.Context, *db.Chat) error { onCreated(); return nil }
	}
	return e.launcher.Launch(e.ctx, chatStartEvent(), spec)
}

func (e *endUserStart) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, e.repo.ORM().Bun().NewRaw(query, args...).Scan(context.Background(), &n))
	return n
}

// waitsForALock waits until a transaction in this database waits for another.
func (e *endUserStart) waitsForALock(t *testing.T, what string) {
	t.Helper()
	testkit.Eventually(t, what, func() bool {
		return e.count(t, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
	})
}

// gate pauses one transaction: it closes entered, then waits for open.
func gate(t *testing.T) (pause func(), entered chan struct{}, open func()) {
	t.Helper()
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	open = func() { once.Do(func() { close(resume) }) }
	t.Cleanup(open)
	return func() { close(entered); <-resume }, entered, open
}

// A start that overlaps the deletion of its end user falls wholly before it or
// wholly after it.
func TestAStartForAnEndUserAndTheirDeletionDoNotOverlap(t *testing.T) {
	testkit.Slow(t, "two transactions against one database, four times over")
	for name, deletion := range endUserDeletions {
		t.Run(name+"/the start is first", func(t *testing.T) {
			e := newEndUserStart(t)
			pause, entered, open := gate(t)
			started, deleted := make(chan error, 1), make(chan error, 1)
			go func() { _, err := e.launch(t, "first", pause); started <- err }()
			testkit.Receive(t, "the start is inside its transaction", entered)

			go func() { deleted <- deletion(e.ctx, e.repo, func() {}) }()
			e.waitsForALock(t, "the deletion waits for the start")
			open()

			require.NoError(t, testkit.Receive(t, "the start", started))
			require.NoError(t, testkit.Receive(t, "the deletion", deleted))
			require.Zero(t, e.count(t, `SELECT count(*) FROM engine_end_users`))
			chat, err := store.GetChat(e.ctx, e.repo.ORM(), "first")
			require.NoError(t, err)
			require.NotNil(t, chat.EndUserID)
			assert.Equal(t, "eu-1", *chat.EndUserID, "the chat stays an end user's")
			run, err := store.LoadWorkflow(e.ctx, e.repo.ORM(), "first")
			require.NoError(t, err)
			require.NotNil(t, run.EndUserID)
			assert.Equal(t, "eu-1", *run.EndUserID)
		})

		t.Run(name+"/the deletion is first", func(t *testing.T) {
			e := newEndUserStart(t)
			pause, entered, open := gate(t)
			started, deleted := make(chan error, 1), make(chan error, 1)
			go func() { deleted <- deletion(e.ctx, e.repo, pause) }()
			testkit.Receive(t, "the deletion is inside its transaction", entered)

			go func() { _, err := e.launch(t, "late", nil); started <- err }()
			e.waitsForALock(t, "the start waits for the deletion")
			open()

			require.NoError(t, testkit.Receive(t, "the deletion", deleted))
			e.requireRefused(t, testkit.Receive(t, "the start", started))
		})
	}
}

func (e *endUserStart) requireRefused(t *testing.T, err error) {
	t.Helper()
	var refused *ValidationError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, ValidationFailedPrecondition, refused.Kind)
	assert.Equal(t, "the end user this run is for was deleted; nothing was started", refused.Reason)
	for _, table := range []string{"chats", "workflows", "messages", "trigger_events"} {
		assert.Zero(t, e.count(t, "SELECT count(*) FROM "+table), table)
	}
	assert.Empty(t, e.starter.startedIDs())
}

// A new chat is not started for an end user already deleted: what a start_run
// call in one of their chats comes to (agentruns passes the chat's end user).
func TestNoNewChatIsStartedForADeletedEndUser(t *testing.T) {
	e := newEndUserStart(t)
	require.NoError(t, endUserDeletions["the delete alone"](e.ctx, e.repo, func() {}))

	_, err := e.launch(t, "after", nil)

	e.requireRefused(t, err)
}
