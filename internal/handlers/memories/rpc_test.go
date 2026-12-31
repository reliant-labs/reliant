package memories_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/memories"
	"github.com/reliant-labs/reliant/internal/memory"
)

// noChats answers every chat as missing: these tests name no chat, or
// expect a refusal before one is read.
type noChats struct{}

func (noChats) GetChatRow(context.Context, string) (*core.ChatRow, error) {
	return nil, core.ErrChatNotFound
}

func mockDeps(t *testing.T, mock *memory.MockService) memories.Deps {
	t.Helper()
	return memories.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), Memory: mock, Chats: noChats{}, Threads: &memories.MockThreads{}}
}

func withMock(t *testing.T, mock *memory.MockService) *memories.Service {
	t.Helper()
	return memories.NewTestMemories(t, memories.WithMemoriesDeps(mockDeps(t, mock)))
}

// asPerson is a request from someone signed in to the app; asSoftware, from
// a credential an agent or script can hold (the CLI login).
func asPerson(user string) context.Context {
	return auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, user), auth.CredentialSession)
}

func asSoftware(user string) context.Context {
	return auth.WithCredential(context.WithValue(context.Background(), auth.UserIDContextKey, user), auth.CredentialAccessToken)
}

func code(err error) connect.Code { return svcerr.Code(err) }

// requireNoCalls fails if any request reached the memory store.
func requireNoCalls(t *testing.T, mock *memory.MockService) {
	t.Helper()
	for _, m := range []string{"Recall", "Remember", "Revise", "ListMemories", "ListReviewCandidates",
		"ResolveReview", "MarkReviewShown", "ScopeFor", "GetMemory", "DeleteMemory", "ForgetChat", "ListNamespaces",
		"GetSettings", "UpdateSettings", "GetOrgSettings", "UpdateOrgSettings"} {
		require.Zero(t, mock.CallCount(m), "%s reached the memory store", m)
	}
}

// Every rpc needs a signed-in caller, and never reaches the store without
// one.
func TestEveryRPCRequiresASignedInCaller(t *testing.T) {
	t.Parallel()
	mock := &memory.MockService{}
	svc := withMock(t, mock)
	ctx := context.Background()
	calls := map[string]func() error{
		"Recall": func() error {
			_, err := svc.Recall(ctx, connect.NewRequest(&pb.RecallMemoriesRequest{Query: "x"}))
			return err
		},
		"Remember": func() error {
			_, err := svc.Remember(ctx, connect.NewRequest(&pb.RememberMemoryRequest{Subject: "s", Body: "b",
				Kind: pb.MemoryKind_MEMORY_KIND_FACT}))
			return err
		},
		"Revise": func() error {
			_, err := svc.Revise(ctx, connect.NewRequest(&pb.ReviseMemoryRequest{Id: "m1",
				Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_RETIRE}))
			return err
		},
		"ListMemories": func() error {
			_, err := svc.ListMemories(ctx, connect.NewRequest(&pb.ListMemoriesRequest{}))
			return err
		},
		"ListReviewCandidates": func() error {
			_, err := svc.ListReviewCandidates(ctx, connect.NewRequest(&pb.ListReviewCandidatesRequest{LocalDate: "2026-12-21"}))
			return err
		},
		"ResolveReview": func() error {
			_, err := svc.ResolveReview(ctx, connect.NewRequest(&pb.ResolveReviewRequest{ItemKey: "memrev:unused:m1",
				Action: pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_KEEP}))
			return err
		},
		"MarkReviewShown": func() error {
			_, err := svc.MarkReviewShown(ctx, connect.NewRequest(&pb.MarkReviewShownRequest{LocalDate: "2026-12-21"}))
			return err
		},
		"GetMemory": func() error {
			_, err := svc.GetMemory(ctx, connect.NewRequest(&pb.GetMemoryRequest{Id: "m1"}))
			return err
		},
		"DeleteMemory": func() error {
			_, err := svc.DeleteMemory(ctx, connect.NewRequest(&pb.DeleteMemoryRequest{Id: "m1"}))
			return err
		},
		"ForgetChatMemories": func() error {
			_, err := svc.ForgetChatMemories(ctx, connect.NewRequest(&pb.ForgetChatMemoriesRequest{ChatId: "c1"}))
			return err
		},
		"ListMemoryNamespaces": func() error {
			_, err := svc.ListMemoryNamespaces(ctx, connect.NewRequest(&pb.ListMemoryNamespacesRequest{}))
			return err
		},
		"GetMemorySettings": func() error {
			_, err := svc.GetMemorySettings(ctx, connect.NewRequest(&pb.GetMemorySettingsRequest{}))
			return err
		},
		"UpdateMemorySettings": func() error {
			_, err := svc.UpdateMemorySettings(ctx, connect.NewRequest(&pb.UpdateMemorySettingsRequest{}))
			return err
		},
		"GetOrgMemorySettings": func() error {
			_, err := svc.GetOrgMemorySettings(ctx, connect.NewRequest(&pb.GetOrgMemorySettingsRequest{OrgId: "o1"}))
			return err
		},
		"UpdateOrgMemorySettings": func() error {
			_, err := svc.UpdateOrgMemorySettings(ctx, connect.NewRequest(&pb.UpdateOrgMemorySettingsRequest{OrgId: "o1"}))
			return err
		},
	}
	for name, call := range calls {
		require.Equal(t, connect.CodeUnauthenticated, code(call()), name)
	}
	requireNoCalls(t, mock)
}

// The caller is the actor: a request never names whose memory it reads.
// A person writes as the app (their own act); software as the API.
func TestTheCallerIsTheActor(t *testing.T) {
	t.Parallel()
	mock := &memory.MockService{
		RecallFunc: func(context.Context, memory.RecallRequest) (*memory.RecallResult, error) {
			return &memory.RecallResult{}, nil
		},
		RememberFunc: func(_ context.Context, r memory.RememberRequest) (*memory.Memory, error) {
			return &memory.Memory{ID: "m1", Subject: r.Subject, Scope: memory.ScopeUser, Kind: r.Kind,
				Status: memory.StatusActive}, nil
		},
	}
	svc := withMock(t, mock)

	_, err := svc.Recall(asPerson("ada"), connect.NewRequest(&pb.RecallMemoriesRequest{Query: "deploy",
		Kinds: []pb.MemoryKind{pb.MemoryKind_MEMORY_KIND_DECISION}, Scopes: []pb.MemoryScope{pb.MemoryScope_MEMORY_SCOPE_PROJECT}}))
	require.NoError(t, err)
	recall := mock.RecallCalls()[0].Req
	require.Equal(t, "ada", recall.ActorUserID)
	require.Equal(t, []memory.Kind{memory.KindDecision}, recall.Kinds)
	require.Equal(t, []memory.Scope{memory.ScopeProject}, recall.Scopes)

	req := &pb.RememberMemoryRequest{Subject: "Timezone", Body: "UTC+1", Kind: pb.MemoryKind_MEMORY_KIND_PREFERENCE}
	resp, err := svc.Remember(asPerson("ada"), connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, pb.MemoryScope_MEMORY_SCOPE_USER, resp.Msg.GetMemory().GetScope())
	require.Equal(t, pb.MemoryKind_MEMORY_KIND_PREFERENCE, resp.Msg.GetMemory().GetKind())
	_, err = svc.Remember(asSoftware("ada"), connect.NewRequest(req))
	require.NoError(t, err)
	calls := mock.RememberCalls()
	require.Equal(t, "ada", calls[0].Req.ActorUserID)
	require.True(t, calls[0].Req.ByPerson)
	require.Equal(t, memory.SourceUserUI, calls[0].Req.Source)
	require.False(t, calls[1].Req.ByPerson, "a CLI login is not a person's own act")
	require.Equal(t, memory.SourceAPI, calls[1].Req.Source)
}

// Approving, rejecting and every review decision are a person's: software
// is refused before the store is asked.
func TestSoftwareCannotDecide(t *testing.T) {
	t.Parallel()
	mock := &memory.MockService{}
	svc := withMock(t, mock)
	ctx := asSoftware("ada")
	for _, action := range []pb.ReviseMemoryAction{pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_APPROVE,
		pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_REJECT} {
		_, err := svc.Revise(ctx, connect.NewRequest(&pb.ReviseMemoryRequest{Id: "m1", Action: action}))
		require.Equal(t, connect.CodePermissionDenied, code(err), action)
		require.Equal(t, auth.ReasonPersonRequired, svcerr.ToConnect(err).Meta().Get(svcerr.ReasonHeader))
	}
	_, err := svc.ResolveReview(ctx, connect.NewRequest(&pb.ResolveReviewRequest{ItemKey: "memrev:proposal:m1",
		Action: pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_APPROVE}))
	require.Equal(t, connect.CodePermissionDenied, code(err))
	// Erasing memory and changing a switch are a person's too.
	_, err = svc.DeleteMemory(ctx, connect.NewRequest(&pb.DeleteMemoryRequest{Id: "m1"}))
	require.Equal(t, connect.CodePermissionDenied, code(err))
	off := pb.MemoryMode_MEMORY_MODE_OFF
	_, err = svc.UpdateMemorySettings(ctx, connect.NewRequest(&pb.UpdateMemorySettingsRequest{Mode: &off}))
	require.Equal(t, connect.CodePermissionDenied, code(err))
	_, err = svc.UpdateOrgMemorySettings(ctx, connect.NewRequest(&pb.UpdateOrgMemorySettingsRequest{OrgId: "o1"}))
	require.Equal(t, connect.CodePermissionDenied, code(err))
	requireNoCalls(t, mock)
}

// Requests the wire rules cannot judge are refused by the handler.
func TestHandlerValidation(t *testing.T) {
	t.Parallel()
	mock := &memory.MockService{}
	svc := withMock(t, mock)
	ctx := asPerson("ada")
	cases := map[string]func() error{
		"thread without chat": func() error {
			_, err := svc.Recall(ctx, connect.NewRequest(&pb.RecallMemoriesRequest{ThreadId: "t1"}))
			return err
		},
		"unknown kind": func() error {
			_, err := svc.Recall(ctx, connect.NewRequest(&pb.RecallMemoriesRequest{Kinds: []pb.MemoryKind{99}}))
			return err
		},
		"unspecified scope filter": func() error {
			_, err := svc.ListMemories(ctx, connect.NewRequest(&pb.ListMemoriesRequest{Scopes: []pb.MemoryScope{0}}))
			return err
		},
		"no action": func() error {
			_, err := svc.Revise(ctx, connect.NewRequest(&pb.ReviseMemoryRequest{Id: "m1"}))
			return err
		},
		"no such day": func() error {
			_, err := svc.ListReviewCandidates(ctx, connect.NewRequest(&pb.ListReviewCandidatesRequest{LocalDate: "2026-02-30"}))
			return err
		},
		"no date": func() error {
			_, err := svc.MarkReviewShown(ctx, connect.NewRequest(&pb.MarkReviewShownRequest{}))
			return err
		},
		"no item": func() error {
			_, err := svc.ResolveReview(ctx, connect.NewRequest(&pb.ResolveReviewRequest{
				Action: pb.MemoryReviewAction_MEMORY_REVIEW_ACTION_KEEP}))
			return err
		},
	}
	for name, call := range cases {
		require.Equal(t, connect.CodeInvalidArgument, code(call()), name)
	}
	requireNoCalls(t, mock)
}

// The wire rules (buf.validate) refuse a malformed request before the
// handler, as the API's validation interceptor does.
func TestWireValidation(t *testing.T) {
	t.Parallel()
	mock := &memory.MockService{}
	_, client := memories.NewTestMemoriesServer(t, memories.WithRequestValidation(),
		memories.WithMemoriesDeps(mockDeps(t, mock)))
	ctx := context.Background()

	_, err := client.Remember(ctx, connect.NewRequest(&pb.RememberMemoryRequest{Body: "no subject",
		Kind: pb.MemoryKind_MEMORY_KIND_FACT}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = client.Remember(ctx, connect.NewRequest(&pb.RememberMemoryRequest{Subject: "s", Body: "no kind"}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = client.Recall(ctx, connect.NewRequest(&pb.RecallMemoriesRequest{Limit: 50}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = client.ListReviewCandidates(ctx, connect.NewRequest(&pb.ListReviewCandidatesRequest{LocalDate: "tomorrow"}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	_, err = client.Revise(ctx, connect.NewRequest(&pb.ReviseMemoryRequest{
		Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_RETIRE}))
	require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
	requireNoCalls(t, mock)
}
