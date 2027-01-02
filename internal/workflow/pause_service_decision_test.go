// Copyright (c) 2027 Reliant Labs
package workflow

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// More decisions at once than the pool has connections, from callers without a
// deadline: others still get a connection meanwhile, every decision is saved,
// and the pool is free afterwards.
func TestSaveDecision_ABurstLeavesConnectionsToOthers(t *testing.T) {
	t.Parallel()
	const pool, burst = 25, 50
	repo := db.NewTestRepo(t)
	repo.DB().SetMaxOpenConns(pool)
	ps := NewPauseService(PauseServiceDeps{Workflows: store.NewWorkflowExtStore(repo.ORM())})

	saving, goOn := make(chan struct{}, burst), make(chan struct{})
	ended := make(chan error, burst)
	for i := range burst {
		go func() {
			ended <- ps.SaveDecision(context.Background(), fmt.Sprintf("chat-%d", i), func(ctx context.Context) error {
				return repo.ORM().RunTx(ctx, orm.Serializable, func(ctx context.Context) error {
					var one int
					if err := repo.ORM().Bun().NewRaw(`SELECT 1`).Scan(ctx, &one); err != nil {
						return err
					}
					saving <- struct{}{}
					<-goOn
					return nil
				})
			})
		}()
	}
	for range decisionsAtOnce {
		testkit.Receive(t, "as many decisions as are saved at once", (<-chan struct{})(saving))
	}
	assert.LessOrEqual(t, repo.DB().Stats().InUse, 2*decisionsAtOnce)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var one int
	require.NoError(t, repo.DB().QueryRowContext(ctx, `SELECT 1`).Scan(&one), "an unrelated query")
	assert.Empty(t, saving, "the others wait")

	close(goOn)
	for range burst {
		require.NoError(t, testkit.Receive(t, "a decision to end", (<-chan error)(ended)))
	}
	testkit.Eventually(t, "the pool to be free", func() bool { return repo.DB().Stats().InUse == 0 })
}

// slowLock is a chat's lock that somebody else has.
type slowLock struct {
	*mockPauseRepo
	deadline time.Time
}

func (l *slowLock) LockChatForDecision(ctx context.Context, _ string) (func(), error) {
	l.deadline, _ = ctx.Deadline()
	return func() {}, nil
}

// The time for a decision covers its waits and its save, and nothing after.
func TestSaveDecision_EndsByItself(t *testing.T) {
	t.Parallel()
	lock := &slowLock{mockPauseRepo: newMockPauseRepo()}
	ps := NewPauseService(PauseServiceDeps{Store: lock, Workflows: lock})
	before := time.Now()
	var saveBy time.Time
	var during context.Context
	require.NoError(t, ps.SaveDecision(context.Background(), "chat-1", func(ctx context.Context) error {
		saveBy, _ = ctx.Deadline()
		during = ctx
		return ctx.Err()
	}))
	assert.WithinDuration(t, before.Add(decisionTimeout), lock.deadline, 5*time.Second)
	assert.Equal(t, lock.deadline, saveBy, "one time for both")
	require.Error(t, during.Err(), "over with the save")

	// Every place is taken: the caller is told to try again, and the chat's lock
	// is not even asked for.
	for range decisionsAtOnce {
		ps.decisions <- struct{}{}
	}
	lock.deadline = time.Time{}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	err := ps.SaveDecision(ctx, "chat-1", func(context.Context) error { t.Error("saved"); return nil })
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
	assert.Zero(t, lock.deadline)
	<-ps.decisions
	require.NoError(t, ps.SaveDecision(context.Background(), "chat-1", func(context.Context) error { return nil }))
}
