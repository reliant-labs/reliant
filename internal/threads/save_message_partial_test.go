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
	return r.attempt(2, text, partialKey)
}

// attempt saves the finished reply of the activity's nth attempt.
func (r *turnRig) attempt(n int32, text, partialKey string, calls ...ToolCall) *SaveMessageResult {
	r.t.Helper()
	return r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: text, ToolCalls: calls,
		MessageID: r.id, ActivityID: ptr.Of(turnReplyKey), AttemptNumber: n, ReplaceOnRetry: true, PartialActivityID: partialKey})
}

// forkAt starts a thread at message id.
func (r *turnRig) forkAt(id string) {
	r.t.Helper()
	_, err := rowreads.Of(r.repo).CreateThread(context.Background(), &db.Thread{ID: "fork-" + id, ChatID: r.chatID, ParentThreadID: &r.thread, ForkAtMessageID: &id})
	require.NoError(r.t, err)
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
// takes its place. No tool ran for the first one: that needs the report.
func TestSaveMessage_RetryReplacesAFinishedReply(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	r.attempt(1, "attempt 1", turnPartialKey, toolCall("call-"+r.chatID))
	r.attempt(2, "attempt 2", turnPartialKey)
	assert.Equal(t, []string{"question", "attempt 2"}, r.texts())
}

// Attempt 1's finished reply has to stay. The run goes on with what a later
// attempt answers, so that is saved after it, in one row however often it is
// written.
func TestSaveMessage_RetryStandsAfterAFinishedReplyThatStays(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		keep func(r *turnRig, id, call string)
		want []string
	}{
		"forked": {func(r *turnRig, id, _ string) { r.forkAt(id) }, []string{"question", "attempt 1"}},
		// Branching a chat at a call that has no result yet gives it one.
		"its call has a result": {func(r *turnRig, _, call string) {
			r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
				ToolResults: []ToolResult{{ToolCallID: call, Name: "bash", Content: "interrupted", IsError: true}}})
		}, []string{"question", "attempt 1", "result"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			call := "call-" + r.chatID
			first := r.attempt(1, "attempt 1", turnPartialKey, toolCall(call))
			c.keep(r, first.MessageID, call)

			second := r.attempt(2, "attempt 2", turnPartialKey, toolCall("second-"+r.chatID))
			assert.False(t, second.WasExisting)
			assert.NotEqual(t, first.MessageID, second.MessageID)
			assert.Equal(t, append(c.want, "attempt 2"), r.texts())
			assert.Equal(t, len(c.want)+1, second.MessageCount, "a row of its own counts")

			again := r.attempt(2, "attempt 2", turnPartialKey, toolCall("second-"+r.chatID))
			assert.Equal(t, second.MessageID, again.MessageID)
			assert.Equal(t, append(c.want, "attempt 2"), r.texts(), "a repeated write adds nothing")

			third := r.attempt(3, "attempt 3", turnPartialKey)
			assert.Equal(t, second.MessageID, third.MessageID, "attempt 3 takes attempt 2's place")
			assert.Equal(t, len(c.want)+1, third.MessageCount, "a replaced row counts once")
			assert.Equal(t, append(c.want, "attempt 3"), r.texts())

			// That row has to stay as well now.
			r.forkAt(third.MessageID)
			assert.Equal(t, third.MessageID, r.attempt(3, "attempt 3", turnPartialKey).MessageID, "a repeated write")
			assert.NotEqual(t, third.MessageID, r.attempt(4, "attempt 4", turnPartialKey).MessageID)
			assert.Equal(t, append(c.want, "attempt 3", "attempt 4"), r.texts())
		})
	}
}

// A fork at a later user message inherits the earlier reply too. Retrying
// that reply must neither change its content nor move it past the fork cut.
func TestSaveMessage_RetryKeepsAForksInheritedPrefix(t *testing.T) {
	t.Parallel()
	for _, partial := range []bool{false, true} {
		t.Run(map[bool]string{false: "finished", true: "partial"}[partial], func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			if partial {
				r.partial("attempt 1")
			} else {
				r.attempt(1, "attempt 1", turnPartialKey)
			}
			later := r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "follow up"})
			ctx := context.Background()
			boundary, err := store.FindMessage(ctx, r.repo.ORM(), later.MessageID)
			require.NoError(t, err)
			_, cw := r.forkThread("fork-"+r.chatID, r.chatID, r.thread, boundary.Ordinal, boundary.ContextWindowID)
			original, err := store.FindMessage(ctx, r.repo.ORM(), r.id)
			require.NoError(t, err)

			second := r.attempt(2, "attempt 2", turnPartialKey)
			assert.NotEqual(t, r.id, second.MessageID)
			assert.Equal(t, []string{"question", "attempt 1", "follow up", "attempt 2"}, r.texts())
			saved, err := store.FindMessage(ctx, r.repo.ORM(), r.id)
			require.NoError(t, err)
			assert.Equal(t, original.Seq, saved.Seq)
			inherited, err := r.svc.ResolveMessagesFromCW(ctx, cw.ID)
			require.NoError(t, err)
			var texts []string
			for _, m := range inherited {
				texts = append(texts, r.text(m.ID))
			}
			assert.Equal(t, []string{"question", "attempt 1", "follow up"}, texts)
		})
	}
}

// Attempt 2 lost its heartbeat but still runs, and reaches its save after
// attempt 3 saved and reported. The run went on with attempt 3's message, so
// attempt 2 neither writes over it nor after it.
func TestSaveMessage_LateAttemptLeavesANewerOnesMessage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		before func(r *turnRig)
		calls  bool
		want   []string
	}{
		"text":            {want: []string{"question", "attempt 3"}},
		"its calls ran":   {calls: true, want: []string{"question", "attempt 3", "result"}},
		"after a partial": {before: func(r *turnRig) { r.partial("half") }, want: []string{"question", "attempt 3"}},
		"beside attempt 1's reply": {before: func(r *turnRig) { r.forkAt(r.attempt(1, "attempt 1", turnPartialKey).MessageID) },
			want: []string{"question", "attempt 1", "attempt 3"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newTurnRig(t)
			if c.before != nil {
				c.before(r)
			}
			call := "call-" + r.chatID
			var calls []ToolCall
			if c.calls {
				calls = []ToolCall{toolCall(call)}
			}
			newer := r.attempt(3, "attempt 3", turnPartialKey, calls...)
			if c.calls {
				r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL),
					ToolResults: []ToolResult{{ToolCallID: call, Name: "bash", Content: "done"}}})
			}

			late := r.attempt(2, "attempt 2", turnPartialKey, toolCall("late-"+r.chatID))
			assert.True(t, late.WasExisting)
			assert.Equal(t, newer.MessageID, late.MessageID)
			assert.Equal(t, c.want, r.texts())
		})
	}
}

// Attempt 3 was cut off and the run goes on from its partial, so the late
// attempt 2 does not take that partial's place.
func TestSaveMessage_LateAttemptLeavesANewerPartial(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "half of attempt 3",
		MessageID: r.id, ActivityID: ptr.Of(turnPartialKey), AttemptNumber: 3})
	assert.True(t, r.attempt(2, "attempt 2", turnPartialKey).WasExisting)
	assert.Equal(t, []string{"question", "half of attempt 3"}, r.texts())
	r.attempt(4, "attempt 4", turnPartialKey)
	assert.Equal(t, []string{"question", "attempt 4"}, r.texts())
}

// A retried save of the same message finds the row that has to stay, also when
// the row holds more than the text: a note for an attachment the chat cannot
// use, or a character the database cannot store.
func TestSaveMessage_RetryFindsTheSameMessageThatStays(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	again := func(attempt int32) *SaveMessageResult {
		return r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), Content: "look at this\x00", Attachments: []string{"missing"},
			ActivityID: ptr.Of("wf-run-9"), AttemptNumber: attempt, ReplaceOnRetry: true})
	}
	first := again(1)
	r.forkAt(first.MessageID)
	assert.Equal(t, first.MessageID, again(2).MessageID)
	assert.Len(t, r.texts(), 2)
}

// A second row of tool results would answer the same calls twice, so the one
// that has to stay answers the save.
func TestSaveMessage_RetryKeepsToolResultsThatStay(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	call := "call-" + r.chatID
	r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT), Content: "run it", ToolCalls: []ToolCall{toolCall(call)}})
	results := func(attempt int32, content string) *SaveMessageResult {
		return r.save(SaveMessageOpts{Role: int32(reliantv1.MessageRole_MESSAGE_ROLE_TOOL), ActivityID: ptr.Of("wf-run-8-save"), AttemptNumber: attempt,
			ReplaceOnRetry: true, ToolResults: []ToolResult{{ToolCallID: call, Name: "bash", Content: content}}})
	}
	first := results(1, "done")
	r.forkAt(first.MessageID)
	assert.Equal(t, first.MessageID, results(2, "interrupted").MessageID)
	assert.Equal(t, []string{"question", "run it", "result"}, r.texts())
}

// A thread forked at the row keeps it: the fork inherited that content.
func TestSaveMessage_ReplyStandsBesideAForkedPartial(t *testing.T) {
	t.Parallel()
	r := newTurnRig(t)
	r.partial("half")
	r.forkAt(r.id)
	assert.NotEqual(t, r.id, r.reply("the whole reply", turnPartialKey).MessageID)
	assert.Equal(t, []string{"question", "half", "the whole reply"}, r.texts())
}
