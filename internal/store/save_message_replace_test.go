package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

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
