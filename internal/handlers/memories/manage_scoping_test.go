package memories_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

func remember(t *testing.T, svc interface {
	Remember(context.Context, *connect.Request[pb.RememberMemoryRequest]) (*connect.Response[pb.RememberMemoryResponse], error)
}, ctx context.Context, req *pb.RememberMemoryRequest) *pb.Memory {
	t.Helper()
	res, err := svc.Remember(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	return res.Msg.GetMemory()
}

// Another person's personal fact can be neither read nor erased by id, by
// anyone: not a viewer of the owner's shared chat, not an org admin, not an
// outsider. Its owner reads it, with the versions it replaced.
func TestGetAndDeleteByIDAreScoped(t *testing.T) {
	f, svc := newWorld(t)
	first := remember(t, svc, f.Owner, &pb.RememberMemoryRequest{Subject: "Owner's editor", Body: "Owner uses vim.",
		Kind: pb.MemoryKind_MEMORY_KIND_PREFERENCE})
	edited, err := svc.Revise(f.Owner, connect.NewRequest(&pb.ReviseMemoryRequest{Id: first.GetId(),
		Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_SUPERSEDE, NewBody: "Owner uses helix."}))
	require.NoError(t, err)
	fact := edited.Msg.GetMemory()

	for who, ctx := range map[string]context.Context{"viewer": f.Viewer, "admin": f.Admin, "outsider": f.Outsider} {
		for _, id := range []string{fact.GetId(), first.GetId()} {
			_, err := svc.GetMemory(ctx, connect.NewRequest(&pb.GetMemoryRequest{Id: id}))
			require.Equal(t, connect.CodeNotFound, code(err), who)
			_, err = svc.DeleteMemory(ctx, connect.NewRequest(&pb.DeleteMemoryRequest{Id: id}))
			require.Equal(t, connect.CodeNotFound, code(err), who)
		}
	}

	got, err := svc.GetMemory(f.Owner, connect.NewRequest(&pb.GetMemoryRequest{Id: fact.GetId()}))
	require.NoError(t, err)
	require.Equal(t, "Owner uses helix.", got.Msg.GetMemory().GetBody())
	require.Len(t, got.Msg.GetHistory(), 1, "a supersede keeps the old version")
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_SUPERSEDED, got.Msg.GetHistory()[0].GetStatus())

	// Erasing is a person's act, even for the fact's own author.
	_, err = svc.DeleteMemory(f.ContextAs(f.OwnerID, auth.CredentialAccessToken),
		connect.NewRequest(&pb.DeleteMemoryRequest{Id: fact.GetId()}))
	require.Equal(t, connect.CodePermissionDenied, code(err))

	del, err := svc.DeleteMemory(f.Owner, connect.NewRequest(&pb.DeleteMemoryRequest{Id: fact.GetId()}))
	require.NoError(t, err)
	require.EqualValues(t, 2, del.Msg.GetDeleted(), "both versions go")
	_, err = svc.GetMemory(f.Owner, connect.NewRequest(&pb.GetMemoryRequest{Id: first.GetId()}))
	require.Equal(t, connect.CodeNotFound, code(err))
}

// A project fact of a shared project is only its author's to erase: no one
// else's delete reaches it.
func TestOnlyTheAuthorDeletes(t *testing.T) {
	f, svc := newWorld(t)
	fact := remember(t, svc, f.Owner, &pb.RememberMemoryRequest{Subject: "Integration tests", Body: "Run them with -tags integration.",
		Kind: pb.MemoryKind_MEMORY_KIND_FACT, Scope: pb.MemoryScope_MEMORY_SCOPE_PROJECT, ProjectId: f.ProjectID})

	for who, ctx := range map[string]context.Context{"viewer": f.Viewer, "admin": f.Admin, "outsider": f.Outsider} {
		_, err := svc.DeleteMemory(ctx, connect.NewRequest(&pb.DeleteMemoryRequest{Id: fact.GetId()}))
		require.Contains(t, []connect.Code{connect.CodeNotFound, connect.CodePermissionDenied}, code(err), who)
	}
	got, err := svc.GetMemory(f.Owner, connect.NewRequest(&pb.GetMemoryRequest{Id: fact.GetId()}))
	require.NoError(t, err)
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_ACTIVE, got.Msg.GetMemory().GetStatus())
}

// An org proposal is approved by a person who may: its owner or an org
// admin. A member who is neither, and software, cannot.
func TestAViewerCannotApprove(t *testing.T) {
	f, svc := newWorld(t)
	proposal := remember(t, svc, f.ContextAs(f.OwnerID, auth.CredentialAccessToken), &pb.RememberMemoryRequest{
		Subject: "Release train", Body: "Releases go out every Tuesday.",
		Kind: pb.MemoryKind_MEMORY_KIND_FACT, Scope: pb.MemoryScope_MEMORY_SCOPE_ORG, ChatId: f.PrivateChatID,
	})
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_CANDIDATE, proposal.GetStatus())
	approve := func(ctx context.Context) error {
		_, err := svc.Revise(ctx, connect.NewRequest(&pb.ReviseMemoryRequest{Id: proposal.GetId(),
			Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_APPROVE}))
		return err
	}
	require.Equal(t, connect.CodeNotFound, code(approve(f.Viewer)), "a member who is not an admin cannot see, nor approve, a proposal")
	require.Equal(t, connect.CodeNotFound, code(approve(f.Outsider)))
	require.Equal(t, connect.CodePermissionDenied, code(approve(f.ContextAs(f.AdminID, auth.CredentialAccessToken))))
	require.NoError(t, approve(f.Admin))

	got, err := svc.GetMemory(f.Owner, connect.NewRequest(&pb.GetMemoryRequest{Id: proposal.GetId()}))
	require.NoError(t, err)
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_ACTIVE, got.Msg.GetMemory().GetStatus())
	require.Equal(t, f.AdminID, got.Msg.GetMemory().GetApprovedBy())
}

// "Forget everything learned from this chat" retires what the chat taught,
// keeping history; it is acting in the chat, so a viewer of it gets what an
// outsider gets.
func TestForgetChatRetiresWhatItTaught(t *testing.T) {
	f, svc := newWorld(t)
	taught := remember(t, svc, f.Owner, &pb.RememberMemoryRequest{Subject: "Deploy window", Body: "Deploy before 3pm.",
		Kind: pb.MemoryKind_MEMORY_KIND_DECISION, Scope: pb.MemoryScope_MEMORY_SCOPE_PROJECT, ChatId: f.PrivateChatID})
	other := remember(t, svc, f.Owner, &pb.RememberMemoryRequest{Subject: "Coffee", Body: "Owner drinks tea.",
		Kind: pb.MemoryKind_MEMORY_KIND_PREFERENCE})

	for who, ctx := range map[string]context.Context{"viewer": f.Viewer, "outsider": f.Outsider} {
		_, err := svc.ForgetChatMemories(ctx, connect.NewRequest(&pb.ForgetChatMemoriesRequest{ChatId: f.ChatID}))
		require.Equal(t, connect.CodeNotFound, code(err), who)
	}
	_, err := svc.ForgetChatMemories(f.ContextAs(f.OwnerID, auth.CredentialAccessToken),
		connect.NewRequest(&pb.ForgetChatMemoriesRequest{ChatId: f.PrivateChatID}))
	require.Equal(t, connect.CodePermissionDenied, code(err))

	res, err := svc.ForgetChatMemories(f.Owner, connect.NewRequest(&pb.ForgetChatMemoriesRequest{ChatId: f.PrivateChatID}))
	require.NoError(t, err)
	require.Equal(t, []string{taught.GetId()}, res.Msg.GetRetiredIds())

	got, err := svc.GetMemory(f.Owner, connect.NewRequest(&pb.GetMemoryRequest{Id: taught.GetId()}))
	require.NoError(t, err, "retired, not erased")
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_RETIRED, got.Msg.GetMemory().GetStatus())
	got, err = svc.GetMemory(f.Owner, connect.NewRequest(&pb.GetMemoryRequest{Id: other.GetId()}))
	require.NoError(t, err)
	require.Equal(t, pb.MemoryStatus_MEMORY_STATUS_ACTIVE, got.Msg.GetMemory().GetStatus())
}

// The namespace switcher lists every built-in, then custom namespaces the
// caller can see, counting only what the caller may read.
func TestListNamespacesCountsWhatTheCallerSees(t *testing.T) {
	f, svc := newWorld(t)
	remember(t, svc, f.Owner, &pb.RememberMemoryRequest{Subject: "Tone", Body: "Terse cold emails.",
		Kind: pb.MemoryKind_MEMORY_KIND_PREFERENCE, Namespace: memory.NamespaceGTM})
	remember(t, svc, f.Owner, &pb.RememberMemoryRequest{Subject: "Launch", Body: "Launch notes live in Notion.",
		Kind: pb.MemoryKind_MEMORY_KIND_POINTER, Namespace: "launch"})

	counts := func(ctx context.Context) map[string]int32 {
		res, err := svc.ListMemoryNamespaces(ctx, connect.NewRequest(&pb.ListMemoryNamespacesRequest{}))
		require.NoError(t, err)
		out := map[string]int32{}
		for _, n := range res.Msg.GetNamespaces() {
			out[n.GetName()] = n.GetCount()
		}
		return out
	}
	owner := counts(f.Owner)
	require.EqualValues(t, 1, owner[memory.NamespaceGTM])
	require.EqualValues(t, 1, owner["launch"])
	require.EqualValues(t, 0, owner[memory.NamespaceGeneral])
	viewer := counts(f.Viewer)
	require.EqualValues(t, 0, viewer[memory.NamespaceGTM], "the owner's personal fact is not counted for the viewer")
	_, custom := viewer["launch"]
	require.False(t, custom, "a custom namespace the caller sees nothing in is not listed")
}

// The person's own switch: on by default; off reads nothing and can be
// turned back on; software cannot change it.
func TestMemorySettings(t *testing.T) {
	f, svc := newWorld(t)
	got, err := svc.GetMemorySettings(f.Owner, connect.NewRequest(&pb.GetMemorySettingsRequest{}))
	require.NoError(t, err)
	require.Equal(t, pb.MemoryMode_MEMORY_MODE_ON, got.Msg.GetSettings().GetMode(), "on by default")

	off := pb.MemoryMode_MEMORY_MODE_OFF
	_, err = svc.UpdateMemorySettings(f.ContextAs(f.OwnerID, auth.CredentialAccessToken),
		connect.NewRequest(&pb.UpdateMemorySettingsRequest{Mode: &off}))
	require.Equal(t, connect.CodePermissionDenied, code(err))
	set, err := svc.UpdateMemorySettings(f.Owner, connect.NewRequest(&pb.UpdateMemorySettingsRequest{Mode: &off}))
	require.NoError(t, err)
	require.Equal(t, off, set.Msg.GetSettings().GetMode())
	require.True(t, set.Msg.GetSettings().GetReviewEnabled(), "an unset field keeps its value")

	on := pb.MemoryMode_MEMORY_MODE_ON
	set, err = svc.UpdateMemorySettings(f.Owner, connect.NewRequest(&pb.UpdateMemorySettingsRequest{Mode: &on}))
	require.NoError(t, err)
	require.Equal(t, on, set.Msg.GetSettings().GetMode())

	// Another person's switch is never touched.
	viewer, err := svc.GetMemorySettings(f.Viewer, connect.NewRequest(&pb.GetMemorySettingsRequest{}))
	require.NoError(t, err)
	require.Equal(t, on, viewer.Msg.GetSettings().GetMode())
}

// The org's "Share learned project facts" setting: members read it (on by
// default), only an admin as a person changes it, an outsider sees nothing.
func TestOrgMemorySettingsAdminOnly(t *testing.T) {
	f, svc := newWorld(t)
	get := func(ctx context.Context) (*pb.OrgMemorySettings, error) {
		res, err := svc.GetOrgMemorySettings(ctx, connect.NewRequest(&pb.GetOrgMemorySettingsRequest{OrgId: viewertest.OrgID}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetSettings(), nil
	}
	st, err := get(f.Viewer)
	require.NoError(t, err)
	require.True(t, st.GetShareLearnedFacts(), "on by default")
	require.False(t, st.GetCanEdit())
	st, err = get(f.Admin)
	require.NoError(t, err)
	require.True(t, st.GetCanEdit())
	_, err = get(f.Outsider)
	require.Equal(t, connect.CodeNotFound, code(err))

	update := func(ctx context.Context) error {
		_, err := svc.UpdateOrgMemorySettings(ctx, connect.NewRequest(&pb.UpdateOrgMemorySettingsRequest{OrgId: viewertest.OrgID}))
		return err
	}
	require.Equal(t, connect.CodePermissionDenied, code(update(f.Viewer)))
	require.Equal(t, connect.CodePermissionDenied, code(update(f.ContextAs(f.AdminID, auth.CredentialAccessToken))))
	require.Equal(t, connect.CodeNotFound, code(update(f.Outsider)))
	require.NoError(t, update(f.Admin))
	st, err = get(f.Viewer)
	require.NoError(t, err)
	require.False(t, st.GetShareLearnedFacts())
	require.Equal(t, f.AdminID, st.GetUpdatedBy())
}
