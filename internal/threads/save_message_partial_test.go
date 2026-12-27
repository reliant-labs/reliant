package threads

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// text is the text of message id's blocks.
func (h *testHelper) text(id string) string {
	h.t.Helper()
	blocks, err := rowreads.Of(h.repo).ListContentBlocks(context.Background(), id)
	require.NoError(h.t, err)
	var out string
	for _, b := range blocks {
		if b.BlockType == reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT {
			out += ptr.From(b.Content)
		}
	}
	return out
}

const (
	turnPartialKey = "wf-run-7|partial"
	turnReplyKey   = "wf-run-7-save"
)

// turnRig is a thread with one user message, whose turn streams under id.
type turnRig struct {
	*testHelper
	thread, id string
}

func newTurnRig(t *testing.T) *turnRig {
	h := newTestHelper(t)
	t.Cleanup(h.Close)
	thread, _ := h.createThread("turn-"+h.chatID, h.chatID)
	r := &turnRig{testHelper: h, thread: thread.ID, id: "reply-" + h.chatID}
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "question"})
	return r
}

func (r *turnRig) save(opts SaveMessageOpts) *SaveMessageResult {
	r.t.Helper()
	opts.ChatID, opts.Thread = r.chatID, r.thread
	res, err := r.svc.SaveMessage(context.Background(), opts)
	require.NoError(r.t, err)
	return res
}

func (r *turnRig) partial(text string, calls ...ToolCall) *SaveMessageResult {
	r.t.Helper()
	return r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: text, ToolCalls: calls,
		MessageID: r.id, ActivityID: ptr.Of(turnPartialKey), DisplayStyle: int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)})
}

func (r *turnRig) reply(text, partialKey string) *SaveMessageResult {
	r.t.Helper()
	return r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: text,
		MessageID: r.id, ActivityID: ptr.Of(turnReplyKey), AttemptNumber: 2, ReplaceOnRetry: true, PartialActivityID: partialKey})
}

// texts is the thread's messages in order; a tool message reads "result".
func (r *turnRig) texts() []string {
	r.t.Helper()
	msgs, err := rowreads.Of(r.repo).ListMessages(context.Background(), r.chatID, db.MessageListOptions{Thread: &r.thread})
	require.NoError(r.t, err)
	var out []string
	for _, m := range msgs {
		text := r.text(m.ID)
		if m.Role == reliantv1.MessageRole_MESSAGE_ROLE_TOOL {
			text = "result"
		}
		out = append(out, text)
	}
	return out
}

func toolCall(id string) ToolCall {
	return ToolCall{ID: id, Name: "bash", Input: "{}", Type: "function", Finished: true}
}

// The complete reply takes the place of its own activity's partial: one row,
// under the id the client streamed, with what pointed at it still pointing.
func TestSaveMessage_ReplyReplacesItsOwnPartial(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	ctx := context.Background()

	r.partial("half", toolCall("cut-"+r.chatID))
	mail := &core.AgentMessage{ID: "mail-" + r.chatID, ChatID: r.chatID, FromThreadID: r.thread, ToThreadID: r.thread,
		Kind: core.AgentMessageKindMessage, Body: "b", Status: core.AgentMessageStatusQueued, CreatedAt: time.Now().UTC()}
	require.NoError(t, store.EnqueueAgentMessage(ctx, r.repo.ORM(), mail))
	_, err := store.MarkAgentMessagesDelivered(ctx, r.repo.ORM(), []string{mail.ID}, time.Now().UTC(), r.id)
	require.NoError(t, err)
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "one more thing"})

	res := r.reply("the whole reply", turnPartialKey)

	assert.Equal(t, r.id, res.MessageID)
	assert.False(t, res.WasExisting)
	assert.Equal(t, []string{"question", "one more thing", "the whole reply"}, r.texts(),
		"the reply read the later message, so it stands after it")
	saved, err := store.FindMessage(ctx, r.repo.ORM(), r.id)
	require.NoError(t, err)
	assert.Equal(t, turnReplyKey, ptr.From(saved.ActivityID))
	assert.Nil(t, saved.DisplayStyle, "the partial was hidden; the reply is not")
	blocks, err := rowreads.Of(r.repo).ListContentBlocks(ctx, r.id)
	require.NoError(t, err)
	assert.Len(t, blocks, 1, "the partial's tool call is gone with it")
	delivered, err := store.GetAgentMessage(ctx, r.repo.ORM(), mail.ID)
	require.NoError(t, err)
	assert.Equal(t, r.id, ptr.From(delivered.DeliveredMessageID))

	// A second partial, or another reply, does not undo it.
	assert.True(t, r.partial("late half").WasExisting)
	assert.Equal(t, "the whole reply", r.text(r.id))
}

// Only the exact key of its own partial lets a reply replace a row. Everything
// else under the id counts as a finished message.
func TestSaveMessage_ReplyKeepsAnyOtherRow(t *testing.T) {
	t.Parallel()
	for name, partialKey := range map[string]string{
		"a caller that names no partial": "",
		"another run's partial":          "wf-otherrun-7|partial",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			r.partial("first")
			res := r.reply("second", partialKey)
			assert.True(t, res.WasExisting)
			assert.Equal(t, []string{"question", "first"}, r.texts())
		})
	}
}

// A partial whose tool calls have results stays, and the reply is not lost: it
// is saved after those results under an id of its own, once.
func TestSaveMessage_ReplyStandsBesideAnAnsweredPartial(t *testing.T) {
	t.Parallel()
	answer := map[string]func(r *turnRig, call string){
		"a result message": func(r *turnRig, call string) {
			r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
				ToolResults: []ToolResult{{ToolCallID: call, Name: "bash", Content: "done"}}})
		},
		"a result row": func(r *turnRig, call string) {
			now := time.Now().UTC()
			ctx := context.Background()
			require.NoError(r.t, store.UpsertToolCall(ctx, r.repo.ORM(), &core.ToolCall{ID: call, ChatID: r.chatID, ThreadID: &r.thread,
				MessageID: &r.id, ToolName: "bash", Status: core.ToolCallStatusCancelled, RequestedAt: now, CompletedAt: &now, CreatedAt: now, UpdatedAt: now}))
			require.NoError(r.t, store.UpsertToolCallResult(ctx, r.repo.ORM(), r.chatID, &db.ToolCallResult{ToolCallID: call, Content: "stopped", IsError: true, CreatedAt: now, UpdatedAt: now}))
		},
	}
	want := map[string][]string{
		"a result message": {"question", "half", "result", "the whole reply"},
		"a result row":     {"question", "half", "the whole reply"},
	}
	for name, give := range answer {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			call := "call-" + r.chatID
			r.partial("half", toolCall(call))
			give(r, call)

			first := r.reply("the whole reply", turnPartialKey)
			assert.NotEqual(t, r.id, first.MessageID)
			assert.Equal(t, want[name], r.texts())

			again := r.reply("the whole reply", turnPartialKey)
			assert.Equal(t, first.MessageID, again.MessageID)
			assert.Equal(t, want[name], r.texts(), "a retry of the save adds nothing")
		})
	}
}

// Attempt 1 stored a finished reply and its report was lost; attempt 2's reply
// takes its place. Tools run only after an attempt reports, so none can have
// run for the first one. If one has all the same, the row stays.
func TestSaveMessage_RetryReplacesAFinishedReply(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	call := "call-" + r.chatID
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "attempt 1", ToolCalls: []ToolCall{toolCall(call)},
		MessageID: r.id, ActivityID: ptr.Of(turnReplyKey), AttemptNumber: 1, ReplaceOnRetry: true, PartialActivityID: turnPartialKey})
	r.reply("attempt 2", turnPartialKey)
	assert.Equal(t, []string{"question", "attempt 2"}, r.texts())

	r = newTurnRig(t)
	call = "call-" + r.chatID
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "attempt 1", ToolCalls: []ToolCall{toolCall(call)},
		MessageID: r.id, ActivityID: ptr.Of(turnReplyKey), AttemptNumber: 1, ReplaceOnRetry: true, PartialActivityID: turnPartialKey})
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
		ToolResults: []ToolResult{{ToolCallID: call, Name: "bash", Content: "done"}}})
	assert.True(t, r.reply("attempt 2", turnPartialKey).WasExisting)
	assert.Equal(t, []string{"question", "attempt 1", "result"}, r.texts())
}

// A thread forked at the row keeps it: the fork inherited that content.
func TestSaveMessage_ReplyStandsBesideAForkedPartial(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	r.partial("half")
	_, err := r.repo.ORM().Exec(context.Background(), `UPDATE threads SET fork_at_message_id = $1 WHERE id = $2`, r.id, r.thread)
	require.NoError(t, err)
	assert.NotEqual(t, r.id, r.reply("the whole reply", turnPartialKey).MessageID)
	assert.Equal(t, []string{"question", "half", "the whole reply"}, r.texts())
}
