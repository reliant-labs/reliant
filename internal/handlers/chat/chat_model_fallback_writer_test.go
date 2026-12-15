package chat

import (
	"context"
	"errors"
	"testing"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/stretchr/testify/require"
)

func TestPostModelFallbackNoticesWritesInOrderDespiteError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var notices []string
	writer := &MockMessageWriter{SaveMessageToThreadFunc: func(gotCtx context.Context, chatID, thread string, role int32, content string, workflowID *string, attachments []string, style *int32) (*core.Message, error) {
		require.Same(t, ctx, gotCtx)
		require.Equal(t, "chat", chatID)
		require.Equal(t, "thread", thread)
		require.Equal(t, int32(pb.MessageRole_MESSAGE_ROLE_SYSTEM), role)
		require.Equal(t, "workflow", *workflowID)
		require.Nil(t, attachments)
		require.Equal(t, int32(pb.DisplayStyle_DISPLAY_STYLE_WARNING), *style)
		notices = append(notices, content)
		if len(notices) == 1 {
			return nil, errors.New("write failed")
		}
		return nil, nil
	}}
	svc := &Service{deps: Deps{Writer: writer}}
	svc.postModelFallbackNotices(ctx, "chat", "workflow", "thread", []launch.ModelSubstitution{{Notice: "first"}, {Notice: "second"}})
	require.Equal(t, []string{"first", "second"}, notices)
}
