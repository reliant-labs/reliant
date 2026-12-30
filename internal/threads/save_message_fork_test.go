package threads

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// later saves a person's message after the turn's reply.
func (r *turnRig) later() string {
	r.t.Helper()
	return r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "one more thing"}).MessageID
}

// forkOf forks at message id into chat, as the product does.
func (r *turnRig) forkOf(ctx context.Context, chat, id string) (string, error) {
	msg, err := rowreads.Of(r.repo).GetMessage(ctx, id)
	if err != nil {
		return "", err
	}
	fork, _, err := r.svc.ForkThread(ctx, ForkThreadOpts{ChatID: chat, ParentThreadID: msg.ThreadID,
		ForkAtContextWindowID: msg.ContextWindowID, ForkAtMessageID: &id})
	if err != nil {
		return "", err
	}
	return fork.ID, nil
}

func (r *turnRig) mustFork(id string) string {
	r.t.Helper()
	fork, err := r.forkOf(context.Background(), r.chatID, id)
	require.NoError(r.t, err)
	return fork
}

// transcript is what a person reads in thread, inherited messages included.
func (r *turnRig) transcript(thread string) []string {
	r.t.Helper()
	msgs, err := r.svc.LoadDisplayMessages(context.Background(), thread)
	require.NoError(r.t, err)
	var out []string
	for _, m := range msgs {
		out = append(out, r.text(m.ID))
	}
	return out
}

// retry saves attempt 2's reply on ctx, which can carry a transaction.
func (r *turnRig) retry(ctx context.Context) error {
	_, err := r.svc.SaveMessage(ctx, SaveMessageOpts{ChatID: r.chatID, Thread: r.thread, Content: "attempt 2",
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), MessageID: r.id, ActivityID: ptr.Of(turnReplyKey),
		AttemptNumber: 2, ReplaceOnRetry: true, PartialActivityID: turnPartialKey})
	return err
}

// once runs fn in a transaction that is not retried, so a deadlock is seen.
func (r *turnRig) once(fn func(tx context.Context) error) error {
	return r.repo.RunTx(context.Background(), orm.ReadCommitted.WithMaxAttempts(1), fn)
}

// waitForLock returns once a statement of this test's database waits for a lock.
func (r *turnRig) waitForLock() {
	r.t.Helper()
	r.waitForLocks(1)
}

// waitForLocks returns once n statements of this test's database wait for a lock.
func (r *turnRig) waitForLocks(n int) {
	r.t.Helper()
	testkit.Eventually(r.t, "a statement waits for a lock", func() bool {
		var waiting int
		err := r.repo.ORM().QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
		return err == nil && waiting >= n
	})
}

// A thread can inherit the reply through another fork or from an earlier context
// window too. The reply stays then, and the retry's stands after it.
func TestSaveMessage_RetryLeavesAnInheritedReply(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fork func(r *turnRig) string
		want []string // the thread after the retry
	}{
		"a fork of the fork": {fork: func(r *turnRig) string {
			fork := r.mustFork(r.later())
			own, err := r.svc.SaveMessage(context.Background(), SaveMessageOpts{ChatID: r.chatID, Thread: fork,
				Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "in the fork"})
			require.NoError(r.t, err)
			return r.mustFork(own.MessageID)
		}, want: []string{"question", "attempt 1", "one more thing", "attempt 2"}},
		"across a compaction": {fork: func(r *turnRig) string {
			summary := r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "summary", NewContextSequence: true})
			_, err := store.SetCompactionSummaryMessage(context.Background(), r.repo.ORM(), summary.ContextWindowID, summary.MessageID)
			require.NoError(r.t, err)
			return r.mustFork(r.later())
		}, want: []string{"question", "attempt 1", "summary", "one more thing", "attempt 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			r.attempt(1, "attempt 1", turnPartialKey)
			fork := c.fork(r)
			inherited := r.transcript(fork)
			require.Contains(t, inherited, c.want[1], "the fork shows the reply")

			r.attempt(2, "attempt 2", turnPartialKey)
			assert.Equal(t, inherited, r.transcript(fork), "the fork reads as before")
			assert.Equal(t, c.want, r.transcript(r.thread))
		})
	}
}

// A thread forked before the reply never had it, so the reply is replaced.
func TestSaveMessage_RetryReplacesAReplyNoForkInherited(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	fork := r.mustFork(r.later())
	r.attempt(1, "attempt 1", turnPartialKey)
	r.attempt(2, "attempt 2", turnPartialKey)
	assert.Equal(t, []string{"question", "one more thing", "attempt 2"}, r.texts())
	assert.Equal(t, []string{"question", "one more thing"}, r.transcript(fork))
}

// A fork and the retry at the same moment, in the same chat and as a branch
// into another one. Whichever comes second waits, and neither fails.
func TestSaveMessage_RetryAndForkAtOnce(t *testing.T) {
	t.Parallel()
	for name, branch := range map[string]bool{"in the chat": false, "into another chat": true} {
		setup := func(t *testing.T) (r *turnRig, chat, later string) {
			t.Parallel()
			r = newTurnRig(t)
			r.attempt(1, "attempt 1", turnPartialKey)
			chat, later = r.chatID, r.later()
			if branch {
				chat = r.createChat("branch-" + r.chatID)
			}
			return r, chat, later
		}
		t.Run("the fork first, "+name, func(t *testing.T) {
			r, chat, later := setup(t)
			var fork string
			retried := make(chan error, 1)
			require.NoError(t, r.once(func(tx context.Context) (err error) {
				if fork, err = r.forkOf(tx, chat, later); err != nil {
					return err
				}
				go func() { retried <- r.once(r.retry) }()
				r.waitForLock()
				return nil
			}))
			require.NoError(t, testkit.Receive(t, "the retry", retried))
			assert.Equal(t, []string{"question", "attempt 1", "one more thing"}, r.transcript(fork))
			assert.Equal(t, []string{"question", "attempt 1", "one more thing", "attempt 2"}, r.texts())
		})
		t.Run("the retry first, "+name, func(t *testing.T) {
			r, chat, later := setup(t)
			var fork string
			forked := make(chan error, 1)
			require.NoError(t, r.once(func(tx context.Context) error {
				if err := r.retry(tx); err != nil {
					return err
				}
				go func() {
					forked <- r.once(func(tx context.Context) (err error) { fork, err = r.forkOf(tx, chat, later); return err })
				}()
				r.waitForLock()
				return nil
			}))
			require.NoError(t, testkit.Receive(t, "the fork", forked))
			assert.Equal(t, []string{"question", "one more thing", "attempt 2"}, r.texts())
			assert.Equal(t, []string{"question", "one more thing"}, r.transcript(fork), "what the thread now holds up to there")
		})
	}
}

// A message writer locks the chat's counters and then messages. A fork in the
// same chat takes them in that order too, or the two deadlock.
func TestForkThread_LocksTheCounterBeforeTheMessage(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	r.attempt(1, "attempt 1", turnPartialKey)
	later := r.later()
	forked := make(chan error, 1)
	require.NoError(t, r.once(func(tx context.Context) error {
		if _, _, err := store.AllocateMessageOrder(tx, r.repo.ORM(), r.thread, r.chatID); err != nil {
			return err
		}
		go func() {
			forked <- r.once(func(tx context.Context) error { _, err := r.forkOf(tx, r.chatID, later); return err })
		}()
		r.waitForLock()
		return r.retry(tx)
	}))
	require.NoError(t, testkit.Receive(t, "the fork", forked))
}
