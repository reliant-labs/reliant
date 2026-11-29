package chat

import (
	"context"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Existing implementations must not need the separate bulk-read roles.
var _ Messages = (interface {
	FindMessage(context.Context, string) (*core.Message, error)
	LatestTurnInThread(context.Context, string) (*core.Message, error)
	ClaimUserActivation(context.Context, string, string, string) (bool, error)
})(nil)

var _ ToolBlocks = (interface {
	FindToolBlock(context.Context, string, reliantv1.ContentBlockType) (*core.MessageContentBlock, error)
	ListToolBlocks(context.Context, string, reliantv1.ContentBlockType) ([]*core.MessageContentBlock, error)
})(nil)
