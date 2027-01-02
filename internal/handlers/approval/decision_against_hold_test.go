// Copyright (c) 2027 Reliant Labs
package approval

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/holdsweep"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	workflowpkg "github.com/reliant-labs/reliant/internal/workflow"
)

// signalNames is a Temporal that records the signals it is sent.
type signalNames struct {
	client.Client
	mu    sync.Mutex
	names []string
}

func (c *signalNames) SignalWorkflow(_ context.Context, _, _ string, name string, _ interface{}) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.names = append(c.names, name)
	return nil
}

func (c *signalNames) decisions() (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, name := range c.names {
		if strings.HasPrefix(name, "signal.approval.") {
			n++
		}
	}
	return n
}

func (c *signalNames) paused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Contains(c.names, workflowpkg.SignalPause)
}

// stop is a point a test stops somebody at.
type stop struct{ reached, goOn chan struct{} }

func newStop() *stop { return &stop{reached: make(chan struct{}), goOn: make(chan struct{})} }

func (s *stop) here() {
	if s != nil {
		close(s.reached)
		<-s.goOn
	}
}

// stoppedSignaler stops a decision before it takes the chat's lock.
type stoppedSignaler struct {
	*workflowpkg.PauseService
	beforeLock *stop
}

func (s stoppedSignaler) SaveDecision(ctx context.Context, chatID string, save func(context.Context) error) error {
	s.beforeLock.here()
	return s.PauseService.SaveDecision(ctx, chatID, save)
}

// stoppedWrites stops a decision in its transaction, before it is written.
type stoppedWrites struct {
	ApprovalWriter
	inSave *stop
}

func (w stoppedWrites) DecideApproval(ctx context.Context, id string, status int32, denialReason, actionTaken, metadata *string, decidedBy string) error {
	w.inSave.here()
	return w.ApprovalWriter.DecideApproval(ctx, id, status, denialReason, actionTaken, metadata, decidedBy)
}

// holdParts is what the sweeper needs besides the database: a chat with no
// commands and no compaction. beforeHold stops it with the chat's lock in hand.
type holdParts struct {
	store.ChatHoldExtStore
	repo       *db.TestDB
	beforeHold *stop
}

func (p holdParts) HoldChatOfDeletedProject(ctx context.Context, chatID string) (bool, error) {
	p.beforeHold.here()
	return p.ChatHoldExtStore.HoldChatOfDeletedProject(ctx, chatID)
}

func (p holdParts) TryLockRunControl(ctx context.Context, chatID string) (func(), error) {
	return store.LockChatRunControl(ctx, p.repo.ORM(), chatID)
}

func (holdParts) CancelCompaction(context.Context, string) error { return nil }

func (holdParts) CancelChatToolCalls(context.Context, threads.CancelChatToolCallsOpts) (threads.CancelChatToolCallsResult, error) {
	return threads.CancelChatToolCallsResult{}, nil
}

// A decision and a hold that come at the same moment: the first to have the
// chat's lock is settled before the second looks. A decision is either saved
// before the hold, and then the run gets it, or refused, and its card stays
// open.
func TestApprove_AgainstAHoldAtTheSameMoment(t *testing.T) {
	type race struct {
		*testing.T
		repo    *db.TestDB
		card    *db.Approval
		svc     *Service
		sent    *signalNames
		approve func() <-chan error
		sweep   func() <-chan error
	}
	setUp := func(t *testing.T, beforeLock, inSave, beforeHold *stop) race {
		t.Helper()
		sent := &signalNames{}
		var pause *workflowpkg.PauseService
		svc, repo, card := pendingCard(t, func(repo *db.TestDB) Signaler {
			pause = workflowpkg.NewPauseService(workflowpkg.PauseServiceDeps{Temporal: sent, Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
			return stoppedSignaler{PauseService: pause, beforeLock: beforeLock}
		}, chatRows)
		svc.deps.ApprovalWrites = stoppedWrites{ApprovalWriter: svc.deps.ApprovalWrites, inSave: inSave}
		_, err := repo.ORM().Exec(context.Background(), `UPDATE chats SET workflow_id = $1 WHERE id = $2`, card.TemporalWorkflowID, card.ChatID)
		require.NoError(t, err)

		locks, err := dblock.New(dblock.Deps{Sessions: repo.DB()})
		require.NoError(t, err)
		parts := holdParts{ChatHoldExtStore: store.NewChatHoldExtStore(repo.ORM()), repo: repo, beforeHold: beforeHold}
		sweeper, err := holdsweep.New(holdsweep.Deps{
			Mode: holdsweep.On, Store: parts, Chats: store.NewChatExtStore(repo.ORM()), Runs: pause, ChatLocks: parts,
			ToolCalls: parts, Compactions: parts, Locks: locks, Overdue: func(int) {},
		})
		require.NoError(t, err)
		start := func(do func() error) func() <-chan error {
			return func() <-chan error {
				done := make(chan error, 1)
				go func() { done <- do() }()
				return done
			}
		}
		return race{
			T: t, repo: repo, card: card, svc: svc, sent: sent,
			approve: start(func() error {
				_, err := svc.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
				return err
			}),
			sweep: start(func() error { return sweeper.Pass(context.Background()) }),
		}
	}
	deleteProject := func(r race) {
		r.Helper()
		_, err := r.repo.ORM().Exec(context.Background(), `UPDATE projects SET delete_after = now() + interval '7 days' WHERE id = (SELECT project_id FROM chats WHERE id = $1)`, r.card.ChatID)
		require.NoError(r, err)
	}
	waitForWaiter := func(r race) {
		r.Helper()
		testkit.Eventually(r.T, "the second to wait for the chat's lock", func() bool {
			var waiting int
			err := r.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event = 'advisory'`).Scan(context.Background(), &waiting)
			return err == nil && waiting > 0
		})
	}
	requireHeldAndPaused := func(r race) {
		r.Helper()
		holds, err := store.ListChatHolds(context.Background(), r.repo.ORM(), r.card.ChatID)
		require.NoError(r, err)
		require.Len(r, holds, 1)
		require.False(r, holds[0].Ended)
		require.True(r, r.sent.paused())
	}

	t.Run("the decision first", func(t *testing.T) {
		inSave := newStop()
		r := setUp(t, nil, inSave, nil)
		decided := r.approve()
		<-inSave.reached
		deleteProject(r)
		held := r.sweep()
		waitForWaiter(r)
		close(inSave.goOn)
		require.NoError(t, <-decided)
		require.NoError(t, <-held)

		requireApproved(t, r.repo, r.card.ID)
		requireHeldAndPaused(r)
		// Its signal and the hold are not ordered. Refused, it stays owed, and the
		// reconciler sends what was saved before the hold.
		_, err := r.repo.ORM().Exec(context.Background(), `UPDATE approvals SET decision_delivery_due_at = now() - interval '1 second' WHERE decision_delivery_due_at IS NOT NULL`)
		require.NoError(t, err)
		_, err = r.svc.DeliverOwedDecisions(context.Background())
		require.NoError(t, err)
		assert.Equal(t, 1, r.sent.decisions())
	})

	t.Run("the hold first", func(t *testing.T) {
		beforeLock, beforeHold := newStop(), newStop()
		r := setUp(t, beforeLock, nil, beforeHold)
		// The decision found its chat while the project was still there.
		decided := r.approve()
		<-beforeLock.reached
		deleteProject(r)
		held := r.sweep()
		<-beforeHold.reached
		close(beforeLock.goOn)
		waitForWaiter(r)
		close(beforeHold.goOn)
		require.NoError(t, <-held)
		err := <-decided
		require.Error(t, err)
		assert.True(t, chathold.Held(err), "%v", err)

		got, err := store.GetApproval(context.Background(), r.repo.ORM(), r.card.ID)
		require.NoError(t, err)
		assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), got.Status, "the card stays open")
		requireHeldAndPaused(r)
		assert.Zero(t, r.sent.decisions())
	})
}
