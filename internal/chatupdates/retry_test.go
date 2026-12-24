// Copyright (c) 2025 Reliant Labs
package chatupdates_test

import (
	"context"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// abortOnce is a Store whose first append of each kind lands and then reports
// the transaction aborted (25P02), as a statement whose failure the body
// swallowed would leave it. Later appends pass through.
type abortOnce struct {
	inner chatupdates.Store

	mu    sync.Mutex
	chats int
	users int
}

func (s *abortOnce) AppendChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID, data string) (core.ChatUpdate, error) {
	u, err := s.inner.AppendChatUpdate(ctx, chatID, updateType, entityID, data)
	if err != nil {
		return u, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chats++; s.chats == 1 {
		return core.ChatUpdate{}, &pgconn.PgError{Code: "25P02", Message: "injected: current transaction is aborted"}
	}
	return u, nil
}

func (s *abortOnce) AppendUserUpdate(ctx context.Context, update *core.UserUpdate, callerChoseID bool) error {
	if err := s.inner.AppendUserUpdate(ctx, update, callerChoseID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.users++; s.users == 1 {
		return &pgconn.PgError{Code: "25P02", Message: "injected: current transaction is aborted"}
	}
	return nil
}

// An append whose transaction aborts with 25P02 runs again on a fresh
// transaction: forge's RunTx retries only 40001/40P01 by itself, so each
// append's policy names store.RetryTxAborted. The aborted attempt's row and
// its publish roll back with it; only the retry's are seen.
func TestAppends_RetryATransactionAbortedUnderThem(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	o := f.repo.ORM()
	stores := struct {
		store.ChatUpdateExtStore
		store.UserUpdateExtStore
	}{store.NewChatUpdateExtStore(o), store.NewUserUpdateExtStore(o)}
	inj := &abortOnce{inner: stores}
	// Messages is unread by an append.
	svc := chatupdates.New(chatupdates.Deps{Store: inj, Log: stores, Messages: &chatupdates.MockMessages{}, Tx: f.repo, Publisher: f.pub})

	require.NoError(t, svc.EmitChatRefetch(ctx, f.chatID, core.RefetchPlanTasks), "a 25P02 must be retried, not returned")
	assert.Equal(t, 2, inj.chats, "chat append attempts")
	assert.Len(t, f.chatRows(t), 1, "the aborted attempt's chat update rolled back")

	require.NoError(t, svc.EmitUserRefetch(ctx, f.userID, core.RefetchPlanTasks, core.RefetchOpts{}), "a 25P02 must be retried, not returned")
	assert.Equal(t, 2, inj.users, "user append attempts")
	rows, err := store.UserUpdatesSince(ctx, o, f.userID, 0, 100)
	require.NoError(t, err)
	assert.Len(t, rows, 1, "the aborted attempt's user update rolled back")

	chats, users := f.pub.counts()
	assert.Equal(t, 1, chats, "chat publishes")
	assert.Equal(t, 1, users, "user publishes")
}
