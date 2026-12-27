// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// askedFor makes a compaction the one a person asked for, which runs beside the
// chat's own run and has a row of its own.
func (w *wireThread) askedFor(rtx *RuntimeContext) {
	rtx.WorkflowID = core.CompactionWorkflowID(w.chat.ID)
	require.NoError(w.t, store.StartCompactionWorkflow(context.Background(), w.h.Repo().ORM(), &db.Workflow{
		ID: rtx.WorkflowID, ChatID: w.chat.ID, WorkflowName: core.CompactWorkflowName, Status: db.Pending(), Thread: w.thread, CreatedAt: time.Now()}))
	w.compactionIs(db.Active())
}

func (w *wireThread) compactionIs(status db.WorkflowStatus) {
	require.NoError(w.t, store.UpdateWorkflowStatus(context.Background(), w.h.Repo().ORM(), core.CompactionWorkflowID(w.chat.ID), status))
}

// context is what the thread's next turn would read.
func (w *wireThread) context() []message.Message {
	w.t.Helper()
	history, err := w.callLLM().loadConversationHistory(context.Background(), RuntimeContext{ChatID: w.chat.ID}, w.thread)
	require.NoError(w.t, err)
	return history
}

// A message saved while the summary was written is not in it, so the summary is
// dropped: the message and everything before it stay in the context. A
// compaction that is a step of the chat's run is ordered by that run, and keeps
// its summary.
func TestCompaction_AMessageMeanwhile(t *testing.T) {
	t.Parallel()
	for name, asked := range map[string]bool{"asked for by a person": true, "a step of the chat's run": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWireThread(t, map[bool]string{true: "meanwhile", false: "meanwhile-own"}[asked])
			w.turn(w.turnInput())
			w.toolTurn("toolu_1", "file-a")
			w.reply(wireReply{text: "the summary"})
			w.onRequest = func(int) { w.user("one more thing") }
			var edit []func(*RuntimeContext)
			if asked {
				edit = append(edit, w.askedFor)
			}
			before := w.context()
			out, err := w.compact(edit...)
			require.NoError(t, err)
			if !asked {
				assert.Empty(t, out.GetSkippedReason())
				assert.Equal(t, 1, w.windows())
				return
			}
			assert.Equal(t, errThreadMovedOn.Error(), out.GetSkippedReason())
			assert.Zero(t, w.windows())
			after := w.context()
			require.Len(t, after, len(before)+1)
			assert.Equal(t, before, after[:len(before)])
			assert.Contains(t, after[len(before)].Content().Text, "one more thing")

			// Asked again, it covers the message.
			w.onRequest = nil
			w.reply(wireReply{text: "the summary"})
			out, err = w.compact(w.askedFor)
			require.NoError(t, err)
			assert.Empty(t, out.GetSkippedReason())
			assert.Equal(t, 1, w.windows())
		})
	}
}

// A turn's retry can outlive its run and finish while the summary is written.
// Its reply takes the place of the partial the summary was made from, so the
// thread has as many messages as before, and the summary is dropped all the same.
func TestCompaction_APartialReplacedMeanwhile(t *testing.T) {
	t.Parallel()
	w := newWireThread(t, "replaced")
	w.turn(w.turnInput())
	reply := threads.SaveMessageOpts{
		Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), MessageID: "reply-of-the-turn",
		Content: "half an ans", ActivityID: ptr.Of("turn-partial"), AttemptNumber: 1,
	}
	w.save(reply)
	before := w.context()
	w.reply(wireReply{text: "the summary"})
	w.onRequest = func(int) {
		reply.Content, reply.ActivityID, reply.AttemptNumber = "the whole answer", ptr.Of("turn-reply"), 2
		reply.ReplaceOnRetry, reply.PartialActivityID = true, "turn-partial"
		w.save(reply)
	}

	out, err := w.compact(w.askedFor)
	require.NoError(t, err)
	assert.Equal(t, errThreadMovedOn.Error(), out.GetSkippedReason())
	assert.Zero(t, w.windows())
	after := w.context()
	require.Len(t, after, len(before), "the reply took the partial's place")
	assert.Equal(t, "the whole answer", after[len(after)-1].Content().Text)
}

// A compaction can be stopped while the model writes the summary, which reaches
// the activity only later. The summary is dropped: the context stays as it was.
// A server of the release before records the stop as a pause.
func TestCompaction_StoppedMeanwhile(t *testing.T) {
	t.Parallel()
	for id, stopped := range map[string]db.WorkflowStatus{"cancelled": db.Cancelled(), "paused": db.Paused()} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			w := newWireThread(t, "stopped-"+id)
			w.turn(w.turnInput())
			w.toolTurn("toolu_1", "file-a")
			before := w.context()
			w.reply(wireReply{text: "the summary"})
			w.onRequest = func(int) { w.compactionIs(stopped) }

			out, err := w.compact(w.askedFor)
			require.NoError(t, err)
			assert.Equal(t, errCompactionStopped.Error(), out.GetSkippedReason())
			assert.Zero(t, w.windows())
			assert.Equal(t, before, w.context())
		})
	}
}

// Whatever stops a compaction, the next turn reads what it would have read.
func TestCompaction_ChangesNothingUnlessItSucceeds(t *testing.T) {
	t.Parallel()
	broken := errors.New("the database went away")
	for id, tc := range map[string]struct {
		reply wireReply
		store func(CompactStore) CompactStore
		stop  bool
		fails string
	}{
		"provider-error": {reply: wireReply{status: http.StatusBadRequest, body: `{"type":"error","error":{"type":"invalid_request_error","message":"no"}}`}, fails: "failed to generate"},
		"empty-summary":  {reply: wireReply{empty: true}, fails: "failed to generate"},
		"too-long":       {reply: wireOverflow},
		"cancelled":      {stop: true, fails: "cancel"},
		"link-fails": {reply: wireReply{text: "the summary"}, fails: broken.Error(),
			store: func(s CompactStore) CompactStore { return &unlinkable{CompactStore: s, err: broken} }},
	} {
		t.Run(id, func(t *testing.T) {
			t.Parallel()
			w := newWireThread(t, "unchanged-"+id)
			w.turn(w.turnInput())
			w.toolTurn("toolu_1", "file-a")
			before := w.context()
			w.reply(tc.reply)
			if tc.stop {
				w.stop = make(chan struct{})
				w.onRequest = func(int) { close(w.stop); time.Sleep(50 * time.Millisecond) }
			}

			var repo CompactStore = catalogpintest.Repo(t, w.h.Repo())
			if tc.store != nil {
				repo = tc.store(repo)
			}
			out, err := w.compactOver(repo, w.askedFor)
			if tc.fails != "" {
				require.ErrorContains(t, err, tc.fails)
			} else {
				require.NoError(t, err)
				assert.NotEmpty(t, out.GetSkippedReason())
			}
			assert.Equal(t, before, w.context())
			assert.Zero(t, w.windows())
		})
	}
}

// unlinkable is a store in which a summary cannot be made its window's.
type unlinkable struct {
	CompactStore
	err error
}

func (u *unlinkable) SetCompactionSummaryMessage(context.Context, string, string) (*db.ContextWindow, error) {
	return nil, u.err
}
