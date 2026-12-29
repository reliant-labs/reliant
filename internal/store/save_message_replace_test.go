package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A fork may be committed while a retry is trying to replace an earlier
// message. Both kinds of fork boundary must serialize with the replacement.
func TestSaveMessageAtomic_ReplacementWaitsForALaterFork(t *testing.T) {
	for _, kind := range []string{"thread", "context window"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newMsgFixture(t, "chat-replace-fork")
			ctx := context.Background()
			first := atomicWrite(f, "first", 1)
			first.ActivityID = sp("first-key")
			_, err := store.SaveMessageAtomic(ctx, f.env.ORM, first)
			require.NoError(t, err)
			_, err = store.SaveMessageAtomic(ctx, f.env.ORM, atomicWrite(f, "later", 1))
			require.NoError(t, err)
			reply := atomicWrite(f, "first", 1)
			reply.Replace = &store.MessageReplacement{ActivityID: "first-key"}
			replaced := make(chan error, 1)
			err = f.env.ORM.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
				var err error
				if kind == "thread" {
					_, err = f.env.ORM.Exec(txCtx, `INSERT INTO threads (id, chat_id, parent_thread_id, fork_at_message_id, created_at, origin) VALUES ('fork', $1, $2, 'later', $3, $4)`, f.chat, f.main, t0, core.ThreadOriginFork)
				} else {
					_, err = f.env.ORM.Exec(txCtx, `INSERT INTO context_windows (id, thread_id, sequence, parent_context_window_id, fork_at_message_id, created_at) VALUES ('fork', $1, 2, $2, 'later', $3)`, f.main, first.ContextWindowID, t0)
				}
				if err != nil {
					return err
				}
				go func() {
					_, err := store.SaveMessageAtomic(ctx, f.env.ORM, reply)
					replaced <- err
				}()
				select {
				case err := <-replaced:
					return errors.Join(errors.New("replacement did not wait for the fork"), err)
				case <-time.After(300 * time.Millisecond):
					return nil
				}
			})
			require.NoError(t, err)
			select {
			case err := <-replaced:
				require.ErrorIs(t, err, store.ErrMessageNotReplaceable)
			case <-time.After(5 * time.Second):
				t.Fatal("replacement did not finish after the fork committed")
			}
		})
	}
}

// A tool result being saved while the message that made the call is replaced:
// the replacement waits for it, sees it, and leaves the message alone.
func TestSaveMessageAtomic_ReplacementWaitsForAToolResult(t *testing.T) {
	t.Parallel()
	f := newMsgFixture(t, "chat-replace-race")
	ctx := context.Background()

	partial := atomicWrite(f, "partial", 1)
	partial.ActivityID = sp("partial-key")
	partial.Blocks = []core.MessageContentBlock{{ID: "partial-call", MessageID: "partial",
		BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL, ToolName: sp("bash"), ToolCallID: sp("race-call")}}
	if _, err := store.SaveMessageAtomic(ctx, f.env.ORM, partial); err != nil {
		t.Fatal(err)
	}
	result := atomicWrite(f, "result", 1)
	result.Role = reliantv1.MessageRole_MESSAGE_ROLE_TOOL
	result.Blocks = []core.MessageContentBlock{{ID: "result-block", MessageID: "result", Content: sp("done"),
		BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT, ToolCallID: sp("race-call")}}
	reply := atomicWrite(f, "partial", 1)
	reply.ActivityID = sp("reply-key")
	reply.Replace = &store.MessageReplacement{ActivityID: "partial-key"}

	replaced := make(chan error, 1)
	err := f.env.ORM.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		if _, err := store.SaveMessageAtomic(txCtx, f.env.ORM, result); err != nil {
			return err
		}
		go func() {
			_, err := store.SaveMessageAtomic(ctx, f.env.ORM, reply)
			replaced <- err
		}()
		select {
		case err := <-replaced:
			return errors.Join(errors.New("the replacement did not wait for the result"), err)
		case <-time.After(300 * time.Millisecond):
			return nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-replaced; !errors.Is(err, store.ErrMessageNotReplaceable) {
		t.Fatalf("replacing an answered message = %v, want ErrMessageNotReplaceable", err)
	}
	kept, err := store.FindMessage(ctx, f.env.ORM, "partial")
	if err != nil || kept == nil || kept.ActivityID == nil || *kept.ActivityID != "partial-key" {
		t.Fatalf("the answered message changed: %+v, %v", kept, err)
	}
}
