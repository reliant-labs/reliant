// Copyright (c) 2026 Reliant Labs
package threads

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// compact saves a summary in a new context window, as a compaction does.
func (r *turnRig) compact(ctx context.Context) error { return r.compactWith(ctx, r.svc) }

func (r *turnRig) compactWith(ctx context.Context, svc *Service) error {
	res, err := svc.SaveMessage(ctx, SaveMessageOpts{ChatID: r.chatID, Thread: r.thread, NewContextSequence: true,
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM), Content: "summary"})
	if err != nil {
		return err
	}
	_, err = rowreads.Of(r.repo).SetCompactionSummaryMessage(ctx, res.ContextWindowID, res.MessageID)
	return err
}

// context is the texts a turn would read.
func (r *turnRig) context() []string {
	r.t.Helper()
	msgs, err := r.svc.LoadCurrentMessages(context.Background(), r.thread)
	require.NoError(r.t, err)
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = r.text(m.ID)
	}
	return out
}

// beforeWrite is a store whose first n message writes run do first: the save has
// chosen its window by then.
type beforeWrite struct {
	Repository
	n  int
	do func(ctx context.Context) error
}

func (b *beforeWrite) SaveMessageAtomic(ctx context.Context, w db.AtomicMessageWrite) (*db.AtomicMessageResult, error) {
	if b.n > 0 {
		b.n--
		if err := b.do(ctx); err != nil {
			return nil, err
		}
	}
	return b.Repository.SaveMessageAtomic(ctx, w)
}

func (r *turnRig) before(n int, do func(ctx context.Context) error) *Service {
	return New(Deps{Repo: &beforeWrite{Repository: rowreads.WithRepo(r.repo), n: n, do: do}, Chats: nil, Signaler: nil, ToolCanceler: nil,
		Messages: store.NewMessageExtStore(r.repo.ORM()), Senders: store.NewThreadExtStore(r.repo.ORM())})
}

// personsMessage saves text as messagewrite saves a person's message.
func (r *turnRig) personsMessage(ctx context.Context, text string) (string, error) {
	msg, err := messagewrite.Over(r.repo).SaveMessageToThread(ctx, r.chatID, r.thread, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), text, nil, nil, nil)
	if err != nil {
		return "", err
	}
	return msg.ID, nil
}

func (r *turnRig) user(text string) SaveMessageOpts {
	return SaveMessageOpts{ChatID: r.chatID, Thread: r.thread, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: text}
}

// A message whose thread is compacted after it chose its window is saved in the
// new one, and what it reports is the new window's.
func TestSaveMessage_CompactedMeanwhile(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	before := r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "answer", TokenCount: 5000, Model: "claude-5.5-opus"})
	ctx := context.Background()

	res, err := r.before(2, r.compact).SaveMessage(ctx, r.user("late"))
	require.NoError(t, err)
	assert.Equal(t, []string{"summary", "late"}, r.context())
	latest, err := r.svc.GetLatestContextWindow(ctx, r.thread)
	require.NoError(t, err)
	assert.Equal(t, 2, latest.Sequence)
	assert.Equal(t, latest.ID, res.ContextWindowID)
	assert.NotEqual(t, before.ThreadTokenCount, res.ThreadTokenCount, "the old window's count")
	assert.Equal(t, before.Ordinal+3, res.Ordinal, "the tries that wrote nothing took no number")

	updates, err := store.ChatUpdatesSince(ctx, r.repo.ORM(), r.chatID, 0, 100)
	require.NoError(t, err)
	last := updates[len(updates)-1]
	assert.Equal(t, res.MessageID, last.EntityID)
	assert.Contains(t, string(last.Data), `"context_sequence":2`)

	_, err = r.before(maxWindowChoices, r.compact).SaveMessage(ctx, r.user("never"))
	require.ErrorContains(t, err, "new context window during each of 5 tries")
	assert.NotContains(t, r.texts(), "never")
}

// What a save reports of the thread is of the window it wrote to, as a snapshot
// taken next has it: the client would show the summarized context as still full.
func TestSaveMessage_CompactedMeanwhileReportsTheNewWindow(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "answer", TokenCount: 5000, Model: "claude-5.5-opus"})
	ctx := context.Background()
	res, err := r.before(1, r.compact).SaveMessage(ctx, r.user("late"))
	require.NoError(t, err)

	latest, err := r.svc.GetLatestContextWindow(ctx, r.thread)
	require.NoError(t, err)
	usage, err := rowreads.Of(r.repo).GetContextUsage(ctx, r.chatID, r.thread)
	require.NoError(t, err)
	count, err := rowreads.Of(r.repo).GetEffectiveMessageCount(ctx, r.chatID, r.thread)
	require.NoError(t, err)
	updates, err := store.ChatUpdatesSince(ctx, r.repo.ORM(), r.chatID, 0, 100)
	require.NoError(t, err)
	var sent struct {
		Sequence  int   `json:"context_sequence"`
		Tokens    int64 `json:"thread_token_count"`
		Threshold int64 `json:"compaction_threshold"`
	}
	require.NoError(t, json.Unmarshal([]byte(updates[len(updates)-1].Data), &sent))
	assert.Equal(t, latest.ID, res.ContextWindowID)
	assert.Equal(t, latest.Sequence, sent.Sequence, "window")
	assert.EqualValues(t, usage.ThreadTokenCount, sent.Tokens, "token count")
	assert.EqualValues(t, usage.CompactionThreshold, sent.Threshold, "compaction threshold")
	assert.EqualValues(t, count, res.MessageCount, "message count")
}

// A save that finds the compaction's transaction open waits for it, and must
// not go by what it read before the wait.
func TestSaveMessage_WaitsForACompaction(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		replaces, windowOnly, person bool
	}{
		"a new message":                               {},
		"a new message, summary not written yet":      {windowOnly: true},
		"a replaced partial":                          {replaces: true},
		"a replaced partial, summary not yet written": {replaces: true, windowOnly: true},
		"a person's message (messagewrite)":           {person: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			opts := r.user("late")
			if tc.replaces {
				r.partial("half")
				opts = SaveMessageOpts{ChatID: r.chatID, Thread: r.thread, Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "late",
					MessageID: r.id, ActivityID: ptr.Of(turnReplyKey), AttemptNumber: 2, ReplaceOnRetry: true, PartialActivityID: turnPartialKey}
			}
			saved := make(chan error, 1)
			save := func(context.Context) error {
				go func() {
					var err error
					if tc.person {
						_, err = r.personsMessage(context.Background(), "late")
					} else {
						_, err = r.svc.SaveMessage(context.Background(), opts)
					}
					saved <- err
				}()
				r.waitForLock()
				return nil
			}
			require.NoError(t, r.once(func(tx context.Context) error {
				if tc.windowOnly {
					return r.compactWith(tx, r.before(1, save))
				}
				if err := r.compact(tx); err != nil {
					return err
				}
				return save(tx)
			}))
			require.NoError(t, <-saved)
			assert.Equal(t, []string{"summary", "late"}, r.context())
			assert.Equal(t, []string{"question", "summary", "late"}, r.texts(), "saved once")
		})
	}
}

// A rewrite keeps the files its row holds, though the chat would no longer take
// them by id, also when it chooses its window again.
func TestSaveMessage_ARewriteCompactedMeanwhileKeepsItsFiles(t *testing.T) {
	t.Parallel()
	for name, waits := range map[string]bool{"compacted before the write": false, "waits for the compaction": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newTestHelper(t)
			defer h.Close()
			ctx := context.Background()
			endUser, chat, thread, file := h.endUsersFile()
			h.chatID = chat
			r := &turnRig{testHelper: h, thread: thread}
			first := h.saved(attempt(chat, thread, "key", 1, userSave("look", file)))
			h.unbindEndUser(endUser)

			var res *SaveMessageResult
			var err error
			again := attempt(chat, thread, "key", 2, userSave("look again", file))
			if waits {
				saved := make(chan struct{})
				require.NoError(t, r.once(func(tx context.Context) error {
					if err := r.compact(tx); err != nil {
						return err
					}
					go func() {
						defer close(saved)
						res, err = r.svc.SaveMessage(ctx, again)
					}()
					r.waitForLock()
					return nil
				}))
				<-saved
			} else {
				res, err = r.before(1, r.compact).SaveMessage(ctx, again)
			}
			require.NoError(t, err)

			assert.Equal(t, first.MessageID, res.MessageID)
			assert.False(t, res.WasExisting, "the row was written again")
			assert.NotEqual(t, first.ContextWindowID, res.ContextWindowID)
			assert.Equal(t, []string{"summary", "look again"}, r.context())
			assert.Equal(t, []string{"summary", "look again"}, r.texts(), "one row")
			requireBlock(t, h.blocks(res.MessageID), blockImage, file)
		})
	}
}

// A SERIALIZABLE transaction cannot see a window opened after it began. The
// save fails in it with a serialization error, and it starts over.
func TestSaveMessage_CompactedDuringASerializableTransaction(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	attempts := 0
	require.NoError(t, r.repo.RunTx(context.Background(), orm.Serializable, func(tx context.Context) error {
		attempts++
		if _, err := r.svc.GetLatestContextWindow(tx, r.thread); err != nil {
			return err
		}
		if attempts == 1 {
			if err := r.compact(context.Background()); err != nil {
				return err
			}
		}
		_, err := r.svc.SaveMessage(tx, r.user("late"))
		return err
	}))
	assert.Equal(t, 2, attempts)
	assert.Equal(t, []string{"summary", "late"}, r.context())
}

// A compaction waits for a save under way, and then sees its message.
func TestSaveMessage_ACompactionWaitsForIt(t *testing.T) {
	t.Parallel()
	for name, person := range map[string]bool{"threads": false, "a person's message (messagewrite)": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			compacted := make(chan error, 1)
			require.NoError(t, r.once(func(tx context.Context) error {
				var id string
				if person {
					var err error
					if id, err = r.personsMessage(tx, "just before"); err != nil {
						return err
					}
				} else if res, err := r.svc.SaveMessage(tx, r.user("just before")); err != nil {
					return err
				} else {
					id = res.MessageID
				}
				go func() {
					compacted <- r.once(func(tx context.Context) error {
						if err := r.compact(tx); err != nil {
							return err
						}
						_, err := rowreads.Of(r.repo).GetMessage(tx, id)
						return err
					})
				}()
				r.waitForLock()
				return nil
			}))
			require.NoError(t, <-compacted, "the compaction finds the message")
		})
	}
}

// A drain takes the thread's unread call lines and then saves messages, in one
// transaction. It takes the counters in the order a compaction does, or the two
// deadlock.
func TestSaveMessage_ACompactionWaitsForADrain(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	ctx := context.Background()
	_, err := r.repo.ORM().Exec(ctx, `UPDATE threads SET unread_transcript_seq = 0 WHERE id = $1`, r.thread)
	require.NoError(t, err)
	compacted := make(chan error, 1)
	require.NoError(t, r.once(func(tx context.Context) error {
		if _, err := store.TakeUnreadTranscript(tx, r.repo.ORM(), r.chatID, r.thread, 10); err != nil {
			return err
		}
		go func() { compacted <- r.once(r.compact) }()
		r.waitForLock()
		_, err := r.svc.SaveMessage(tx, r.user("said in the call"))
		return err
	}))
	require.NoError(t, <-compacted)
	assert.Equal(t, []string{"question", "said in the call", "summary"}, r.texts())
}

// A transaction that saves more than once keeps its share of the counter: its
// next save does not queue behind a compaction that waits for the first, nor
// behind another save that holds a share too.
func TestSaveMessage_ACompactionWaitsForEverySaveOfATransaction(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	compacted, other := make(chan error, 1), make(chan error, 1)
	require.NoError(t, r.once(func(tx context.Context) error {
		if _, err := r.svc.SaveMessage(tx, r.user("one")); err != nil {
			return err
		}
		go func() {
			other <- r.once(func(tx context.Context) error {
				_, err := r.svc.SaveMessage(tx, r.user("other"))
				return err
			})
		}()
		r.waitForLocks(1)
		go func() { compacted <- r.once(r.compact) }()
		r.waitForLocks(2)
		_, err := r.svc.SaveMessage(tx, r.user("two"))
		return err
	}))
	require.NoError(t, <-other)
	require.NoError(t, <-compacted)
	assert.Equal(t, []string{"question", "one", "two", "other", "summary"}, r.texts())
}

// A message already stored stays in its window when it is saved again after a
// compaction.
func TestSaveMessage_ARepeatStaysInItsWindow(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	opts := r.user("once")
	opts.ActivityID = ptr.Of("wf-run-9-save")
	first, err := r.svc.SaveMessage(context.Background(), opts)
	require.NoError(t, err)
	require.NoError(t, r.compact(context.Background()))

	again, err := r.svc.SaveMessage(context.Background(), opts)
	require.NoError(t, err)
	assert.True(t, again.WasExisting)
	assert.Equal(t, first.ContextWindowID, again.ContextWindowID)
	assert.Equal(t, []string{"summary"}, r.context())
}

// Two saves at the same time without a compaction both succeed at the first
// attempt. A compaction of an earlier release can have taken a window number
// and opened no window; saves go on in the window there is.
func TestSaveMessage_NoCompaction(t *testing.T) {
	t.Parallel()
	for name, numberTaken := range map[string]bool{"two at once": false, "a window number taken, no window": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			window, err := r.svc.GetLatestContextWindow(context.Background(), r.thread)
			require.NoError(t, err)
			if numberTaken {
				_, err := rowreads.WithRepo(r.repo).AllocateContextWindowSequence(context.Background(), r.thread)
				require.NoError(t, err)
			}
			other := make(chan error, 1)
			require.NoError(t, r.once(func(tx context.Context) error {
				if _, err := r.svc.SaveMessage(tx, r.user("one")); err != nil {
					return err
				}
				go func() {
					other <- r.once(func(tx context.Context) error {
						_, err := r.svc.SaveMessage(tx, r.user("two"))
						return err
					})
				}()
				r.waitForLock()
				return nil
			}))
			require.NoError(t, <-other)
			assert.Equal(t, []string{"question", "one", "two"}, r.context())
			latest, err := r.svc.GetLatestContextWindow(context.Background(), r.thread)
			require.NoError(t, err)
			assert.Equal(t, window.ID, latest.ID)
		})
	}
}
