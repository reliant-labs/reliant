// forge:deps — consumer-declared interfaces for this package's Deps.
// The interfaces below are this package's own declarations of what it
// needs from its Deps; mock_gen.go mocks them.
package memories

import (
	"context"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/memory"
)

// ChatRows reads a chat's own row, for the check that the caller may act in
// the chat a write names. store.ChatExtStore satisfies it.
type ChatRows interface {
	GetChatRow(ctx context.Context, id string) (*core.ChatRow, error)
}

// Threads checks that a thread belongs to a chat. store.ThreadExtStore
// satisfies it.
type Threads interface {
	RequireThreadInChat(ctx context.Context, chatID, threadID string) error
}

// Memory is the part of memory.Service that this package uses through Deps.Memory:
// declared here, by its consumer, so the package knows only what it uses
// (forge fix narrow-deps). Add a method when the package calls one.
type Memory interface {
	DeleteMemory(ctx context.Context, req memory.DeleteRequest) (int, error)
	ForgetChat(ctx context.Context, req memory.ForgetChatRequest) (*memory.ForgetChatResult, error)
	GetMemory(ctx context.Context, actorUserID string, id string) (*memory.FactDetail, error)
	GetOrgSettings(ctx context.Context, actorUserID string, orgID string) (*memory.OrgSettings, error)
	GetSettings(ctx context.Context, actorUserID string) (memory.UserSettings, error)
	ListMemories(ctx context.Context, req memory.ListRequest) (*memory.ListResult, error)
	ListNamespaces(ctx context.Context, actorUserID string) ([]memory.NamespaceCount, error)
	ListReviewCandidates(ctx context.Context, req memory.ReviewRequest) (*memory.ReviewSet, error)
	MarkReviewShown(ctx context.Context, actorUserID string, localDate memory.Date) error
	Recall(ctx context.Context, req memory.RecallRequest) (*memory.RecallResult, error)
	Remember(ctx context.Context, req memory.RememberRequest) (*memory.Memory, error)
	ResolveReview(ctx context.Context, req memory.ResolveReviewRequest) (*memory.ResolveReviewResult, error)
	Revise(ctx context.Context, req memory.ReviseRequest) (*memory.Memory, error)
	UpdateOrgSettings(ctx context.Context, actorUserID string, orgID string, shareLearned bool) (*memory.OrgSettings, error)
	UpdateSettings(ctx context.Context, actorUserID string, u memory.SettingsUpdate) (memory.UserSettings, error)
}
