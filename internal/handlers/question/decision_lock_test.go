// Copyright (c) 2027 Reliant Labs
package question

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/endusers"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	workflowpkg "github.com/reliant-labs/reliant/internal/workflow"
)

// lockWatch is the production signaler, and counts the answers that came to
// take the chat's lock. Nobody may hold a lock by then: a caller that held this
// one would wait for itself. The lock refuses by itself inside a transaction.
type lockWatch struct {
	*workflowpkg.PauseService
	t     *testing.T
	repo  *db.TestDB
	saves int
}

func (w *lockWatch) SaveDecision(ctx context.Context, chatID string, save func(context.Context) error) error {
	w.saves++
	var held int
	require.NoError(w.t, w.repo.ORM().Bun().NewRaw(`
SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted
  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(ctx, &held))
	require.Zero(w.t, held, "an answer takes the chat's lock with none held")
	return w.PauseService.SaveDecision(ctx, chatID, save)
}

// takesSignals is a Temporal that takes every signal.
type takesSignals struct{ client.Client }

func (takesSignals) SignalWorkflow(context.Context, string, string, string, interface{}) error {
	return nil
}

func newLockFixture(t *testing.T) (*asyncAnswerFixture, *lockWatch) {
	t.Helper()
	f, _ := newWaitingAnswerFixture(t)
	watch := &lockWatch{t: t, repo: f.repo, PauseService: workflowpkg.NewPauseService(workflowpkg.PauseServiceDeps{
		Temporal: takesSignals{}, Store: rowreads.WithRepo(f.repo), Workflows: store.NewWorkflowExtStore(f.repo.ORM()),
	})}
	f.svc.deps.Signals = watch
	return f, watch
}

// Every way to save an answer takes the chat's lock once, and never waits for
// itself.
func TestEveryAnswer_TakesTheChatsLockOnce(t *testing.T) {
	t.Run("to a run that waits", func(t *testing.T) {
		f, watch := newLockFixture(t)
		f.askWaiting(t, "q")
		require.NoError(t, f.answer(t, "q", styleAnswer))
		require.Equal(t, 1, watch.saves)
	})
	t.Run("only recorded", func(t *testing.T) {
		f, watch := newLockFixture(t)
		f.askNode(t, "q", "k", true)
		require.NoError(t, f.answer(t, "q", fixAnswer))
		require.Equal(t, 1, watch.saves)
	})
	t.Run("continues a run", func(t *testing.T) {
		f, watch := newLockFixture(t)
		f.askNodeContinue(t, "q", "k")
		// The send takes the chat's lock itself.
		f.messages.onMain = func(ctx context.Context, _ *reliantv1.SendMessageRequest) error {
			release, err := store.LockChatRunControl(ctx, f.repo.ORM(), f.chatID)
			if err == nil {
				release()
			}
			return err
		}
		require.NoError(t, f.answer(t, "q", fixAnswer))
		require.Equal(t, 1, watch.saves)
		require.Len(t, f.messages.mainSends, 1)
		require.False(t, f.owed(t, "q"))
	})
	t.Run("a message to the thread that asked", func(t *testing.T) {
		f, watch := newLockFixture(t)
		f.askAsync(t, "q", f.mainID)
		require.NoError(t, f.answer(t, "q", sqliteAnswer))
		require.Zero(t, watch.saves, "the send of the message takes the lock")
		require.Len(t, f.messages.mainSends, 1)
	})
	t.Run("an app's end user", func(t *testing.T) {
		f, watch := newLockFixture(t)
		f.askWaiting(t, "q")
		user, err := endusers.New(endusers.Deps{Store: store.NewEngineEndUserExtStore(f.repo.ORM())}).Resolve(context.Background(), "acme", "customer")
		require.NoError(t, err)
		_, err = f.repo.ORM().Exec(context.Background(), `UPDATE chats SET user_id = 'svc-acme', org_id = 'acme', end_user_id = $1 WHERE id = $2`, user.ID, f.chatID)
		require.NoError(t, err)
		_, _, err = f.svc.AnswerAsEndUser(endUserSession(t, "svc-acme", user.ID), "q", styleAnswer)
		require.NoError(t, err)
		require.Equal(t, 1, watch.saves)
	})
}
