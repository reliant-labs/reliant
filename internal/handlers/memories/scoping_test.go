package memories_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/handlers/memories"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// newWorld is viewertest's shared project and chat (an owner, a viewer of
// the shared chat in the same org, an outsider and an org admin) with the
// real memory store over the same database, served through the rpcs.
func newWorld(t *testing.T) (*viewertest.Fixture, *memories.Service) {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	mem, err := memory.New(memory.Deps{DB: repo.ORM()})
	require.NoError(t, err)
	svc := memories.NewTestMemories(t, memories.WithMemoriesDeps(memories.Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(), Memory: mem, Chats: store.NewChatExtStore(repo.ORM()), Threads: store.NewThreadExtStore(repo.ORM()),
	}))
	return f, svc
}

// The viewer matrix for MemoryService: a viewer of the shared chat reads its
// team memory as its agent would, and writes nothing from it.
func TestMemoryServiceViewerMatrix(t *testing.T) {
	f, svc := newWorld(t)
	viewertest.RunService(t, f, svc, "reliant.v1.MemoryService", nil)
}

func subjects(ms []*pb.Memory) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.GetSubject())
	}
	return out
}

func recall(t *testing.T, svc *memories.Service, ctx context.Context, chatID, query string) []string {
	t.Helper()
	res, err := svc.Recall(ctx, connect.NewRequest(&pb.RecallMemoriesRequest{Query: query, ChatId: chatID}))
	require.NoError(t, err)
	return subjects(res.Msg.GetMemories())
}

// Another person's personal fact is invisible through every rpc: listed,
// recalled, in the shared chat, or named by id. Not even an org admin reads
// it.
func TestAnotherPersonsPersonalFactIsInvisible(t *testing.T) {
	f, svc := newWorld(t)
	stored, err := svc.Remember(f.Owner, connect.NewRequest(&pb.RememberMemoryRequest{
		Subject: "Owner prefers terse reviews", Body: "Keep review comments to one line.",
		Kind: pb.MemoryKind_MEMORY_KIND_PREFERENCE,
	}))
	require.NoError(t, err)
	fact := stored.Msg.GetMemory()
	require.Equal(t, pb.MemoryScope_MEMORY_SCOPE_USER, fact.GetScope())
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_ACTIVE, fact.GetStatus())
	require.Equal(t, []string{"Owner prefers terse reviews"}, recall(t, svc, f.Owner, "", "terse reviews"))

	for who, ctx := range map[string]context.Context{"viewer": f.Viewer, "admin": f.Admin, "outsider": f.Outsider} {
		list, err := svc.ListMemories(ctx, connect.NewRequest(&pb.ListMemoriesRequest{}))
		require.NoError(t, err, who)
		require.Empty(t, list.Msg.GetMemories(), who)
		require.Empty(t, recall(t, svc, ctx, "", "terse reviews"), who)
		_, err = svc.Revise(ctx, connect.NewRequest(&pb.ReviseMemoryRequest{Id: fact.GetId(),
			Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_RETIRE}))
		require.Equal(t, connect.CodeNotFound, code(err), who)
	}
	require.Empty(t, recall(t, svc, f.Viewer, f.ChatID, "terse reviews"), "the viewer, in the owner's shared chat")
}

// The shared-chat rule: in a chat another person can see, personal memory is
// neither read nor written, even by its owner; in their private chat it is.
func TestPersonalMemoryStaysOutOfSharedChats(t *testing.T) {
	f, svc := newWorld(t)
	personal := func(chatID string) *connect.Request[pb.RememberMemoryRequest] {
		return connect.NewRequest(&pb.RememberMemoryRequest{
			Subject: "Owner's on-call week", Body: "Owner is on call the week of the 21st.",
			Kind: pb.MemoryKind_MEMORY_KIND_FACT, Scope: pb.MemoryScope_MEMORY_SCOPE_USER, ChatId: chatID,
		})
	}
	_, err := svc.Remember(f.Owner, personal(f.ChatID))
	require.Equal(t, connect.CodePermissionDenied, code(err), "personal memory written from the shared chat")
	_, err = svc.Remember(f.Owner, personal(f.PrivateChatID))
	require.NoError(t, err)

	require.Equal(t, []string{"Owner's on-call week"}, recall(t, svc, f.Owner, f.PrivateChatID, "call week"))
	require.Empty(t, recall(t, svc, f.Owner, f.ChatID, "call week"), "the owner's own fact, in a chat the org sees")

	// A viewer of the shared chat reads its team memory but writes nothing
	// from it: answered as an outsider is.
	_, err = svc.Remember(f.Viewer, connect.NewRequest(&pb.RememberMemoryRequest{
		Subject: "Deploys go out on Fridays", Body: "Deploys go out on Fridays.",
		Kind: pb.MemoryKind_MEMORY_KIND_FACT, Scope: pb.MemoryScope_MEMORY_SCOPE_ORG, ChatId: f.ChatID,
	}))
	require.Equal(t, connect.CodeNotFound, code(err))
}

// An org fact written with software's credential is only a proposal, and a
// person approves it; software cannot.
func TestSoftwareProposesAndAPersonApproves(t *testing.T) {
	f, svc := newWorld(t)
	cli := f.ContextAs(f.OwnerID, auth.CredentialAccessToken)
	stored, err := svc.Remember(cli, connect.NewRequest(&pb.RememberMemoryRequest{
		Subject: "Staging resets nightly", Body: "The staging database is reset every night.",
		Kind: pb.MemoryKind_MEMORY_KIND_FACT, Scope: pb.MemoryScope_MEMORY_SCOPE_ORG, ChatId: f.PrivateChatID,
	}))
	require.NoError(t, err)
	fact := stored.Msg.GetMemory()
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_CANDIDATE, fact.GetStatus())
	require.Equal(t, "api", fact.GetSources()[0].GetKind())

	approve := connect.NewRequest(&pb.ReviseMemoryRequest{Id: fact.GetId(),
		Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_APPROVE})
	_, err = svc.Revise(cli, approve)
	require.Equal(t, connect.CodePermissionDenied, code(err))
	approved, err := svc.Revise(f.Owner, approve)
	require.NoError(t, err)
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_ACTIVE, approved.Msg.GetMemory().GetStatus())
}
