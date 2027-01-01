package wait

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
)

type waitFixture struct {
	*viewertest.Fixture
	svc     *Service
	refetch *chatupdates.MockService
}

func newWaitFixture(t *testing.T) *waitFixture {
	t.Helper()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	orm := repo.ORM()
	refetch := &chatupdates.MockService{EmitChatRefetchFunc: func(context.Context, string, core.RefetchType) error { return nil }}
	svc := NewTestWait(t, WithWaitDeps(Deps{
		Logger: testkit.Logger(t), Config: config.Defaults(),
		Waits: store.NewWaitExtStore(orm), ChatRows: store.NewChatExtStore(orm), Refetch: refetch,
	}))
	return &waitFixture{Fixture: f, svc: svc, refetch: refetch}
}

// seedWait stores an open wait in chatID, owned by the fixture's owner.
func (f *waitFixture) seedWait(t *testing.T, chatID string) *core.Wait {
	t.Helper()
	leaves := []*reliantv1.WaitCondition{{Kind: &reliantv1.WaitCondition_TimeAt{
		TimeAt: &reliantv1.TimeAtCondition{At: timestamppb.New(time.Now().Add(time.Hour))},
	}}}
	conds, err := conditions.MarshalConditions(leaves)
	require.NoError(t, err)
	states, err := conditions.MarshalStates([]conditions.LeafState{{
		Index: 0, Evidence: map[string]string{"merge_commit": "3f9c2ab"}, LastError: "secret-ish failure",
	}})
	require.NoError(t, err)
	next := time.Now().Add(time.Minute)
	w, _, err := store.InsertWait(context.Background(), f.Repo.ORM(), &core.Wait{
		ID: "w_" + uuid.NewString(), OrgID: viewertest.OrgID, UserID: f.OwnerID, ChatID: chatID, ThreadID: "thread-" + chatID,
		ToolCallID: "call-" + uuid.NewString(), Title: "Time passes", Mode: core.WaitModeAny, Conditions: conds, LeafState: states,
		Deadline: time.Now().Add(2 * time.Hour), State: core.WaitOpen, NextCheckAt: &next,
	}, nil)
	require.NoError(t, err)
	// A check that failed: what only the owner is shown.
	ok, err := store.RecordWaitCheck(context.Background(), f.Repo.ORM(), w.ID, core.WaitCheck{
		LeafState: states, NextCheckAt: next, LastError: "github said no", Degraded: "github_reconnect_needed",
	})
	require.NoError(t, err)
	require.True(t, ok)
	return w
}

// A wait is read as its chat is: the owner whole, a viewer of the shared chat
// without each check's evidence and errors, anyone else not at all, exactly
// as for a wait that does not exist.
func TestGetAndListWaitsFollowTheChat(t *testing.T) {
	f := newWaitFixture(t)
	w := f.seedWait(t, f.ChatID)
	private := f.seedWait(t, f.PrivateChatID)

	get := func(ctx context.Context, id string) (*reliantv1.Wait, error) {
		resp, err := f.svc.GetWait(ctx, connect.NewRequest(&reliantv1.GetWaitRequest{WaitId: id}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetWait(), nil
	}

	owned, err := get(f.Owner, w.ID)
	require.NoError(t, err)
	assert.Equal(t, "github said no", owned.GetLastError())
	assert.Equal(t, "github_reconnect_needed", owned.GetDegraded())
	assert.Equal(t, "3f9c2ab", owned.GetLeafStatus()[0].GetEvidence()["merge_commit"])
	assert.Equal(t, reliantv1.WaitState_WAIT_STATE_OPEN, owned.GetState())
	require.Len(t, owned.GetConditions(), 1)

	viewed, err := get(f.Viewer, w.ID)
	require.NoError(t, err)
	assert.Equal(t, w.ID, viewed.GetId())
	assert.Empty(t, viewed.GetLastError(), "a viewer never sees a check's error")
	assert.Empty(t, viewed.GetDegraded(), "nor the owner's GitHub to reconnect")
	assert.Empty(t, viewed.GetLeafStatus()[0].GetEvidence())
	assert.Empty(t, viewed.GetLeafStatus()[0].GetLastError())
	require.Len(t, viewed.GetConditions(), 1, "the conditions are the tool call's input, in the transcript")

	for name, tc := range map[string]struct {
		ctx context.Context
		id  string
	}{
		"outsider, shared chat":   {f.Outsider, w.ID},
		"viewer, unshared chat":   {f.Viewer, private.ID},
		"outsider, unshared chat": {f.Outsider, private.ID},
		"owner, no such wait":     {f.Owner, "w_missing"},
	} {
		_, err := get(tc.ctx, tc.id)
		assert.Equal(t, connect.CodeNotFound, svcerr.Code(err), name)
	}

	list := func(ctx context.Context, req *reliantv1.ListWaitsRequest) ([]*reliantv1.Wait, error) {
		resp, err := f.svc.ListWaits(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetWaits(), nil
	}
	mine, err := list(f.Owner, &reliantv1.ListWaitsRequest{})
	require.NoError(t, err)
	assert.Len(t, mine, 2, "the owner's own waits, across their chats")
	theirs, err := list(f.Viewer, &reliantv1.ListWaitsRequest{})
	require.NoError(t, err)
	assert.Empty(t, theirs, "no chat: only the caller's own waits, never a shared chat's")
	_, err = list(f.Outsider, &reliantv1.ListWaitsRequest{ChatId: &f.ChatID})
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	_, err = list(f.Viewer, &reliantv1.ListWaitsRequest{ChatId: &f.PrivateChatID})
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
}

// Why a wait failed is the error of the owner's own check, so only the owner
// reads it, by GetWait and by ListWaits, before and after the result is
// delivered. A viewer and a reply member see that it failed.
func TestFailureReasonIsTheOwners(t *testing.T) {
	f := newWaitFixture(t)
	ctx := context.Background()
	require.NoError(t, store.UpsertChatMember(ctx, f.Repo.ORM(), &store.ChatMember{
		ChatID: f.PrivateChatID, UserID: f.ViewerID, Role: string(core.ChatMemberReply), GrantedBy: f.OwnerID,
	}))
	const reason = "conditions[0] could not be read 5 times in a row: github said no"
	for name, chatID := range map[string]string{"viewer": f.ChatID, "reply member": f.PrivateChatID} {
		t.Run(name, func(t *testing.T) {
			w := f.seedWait(t, chatID)
			resolved, err := store.ResolveWait(ctx, f.Repo.ORM(), w.ID, core.WaitOutcomeFailed, json.RawMessage(`{"reason":"`+reason+`","met":[]}`))
			require.NoError(t, err)
			require.NotNil(t, resolved)

			check := func(state reliantv1.WaitState) {
				t.Helper()
				for _, reader := range []struct {
					who  string
					ctx  context.Context
					want string
				}{{"owner", f.Owner, reason}, {name, f.Viewer, ""}} {
					got, err := f.svc.GetWait(reader.ctx, connect.NewRequest(&reliantv1.GetWaitRequest{WaitId: w.ID}))
					require.NoError(t, err)
					list, err := f.svc.ListWaits(reader.ctx, connect.NewRequest(&reliantv1.ListWaitsRequest{
						ChatId: &chatID, States: []reliantv1.WaitState{state},
					}))
					require.NoError(t, err)
					require.Len(t, list.Msg.GetWaits(), 1)
					for rpc, wait := range map[string]*reliantv1.Wait{"GetWait": got.Msg.GetWait(), "ListWaits": list.Msg.GetWaits()[0]} {
						assert.Equal(t, state, wait.GetState(), "%s, %s", reader.who, rpc)
						assert.Equal(t, reliantv1.WaitOutcome_WAIT_OUTCOME_FAILED, wait.GetOutcome(), "%s, %s", reader.who, rpc)
						assert.Equal(t, reader.want, wait.GetOutcomeReason(), "%s, %s", reader.who, rpc)
					}
				}
			}
			check(reliantv1.WaitState_WAIT_STATE_RESOLVED)
			ok, err := store.MarkWaitDelivered(ctx, f.Repo.ORM(), w.ID, "")
			require.NoError(t, err)
			require.True(t, ok)
			check(reliantv1.WaitState_WAIT_STATE_DELIVERED)
		})
	}
}

// Only the chat's owner and its reply or manage members cancel a wait. A
// viewer, who can read it, is refused with PermissionDenied; anyone else is
// told there is no such wait. A cancel announces the chat's waits changed, and
// answers a member the wait as GetWait does: without the owner's evidence and
// errors.
func TestCancelWaitIsTheOwnersAndMembers(t *testing.T) {
	f := newWaitFixture(t)
	cancel := func(ctx context.Context, id string) (*reliantv1.Wait, error) {
		resp, err := f.svc.CancelWait(ctx, connect.NewRequest(&reliantv1.CancelWaitRequest{WaitId: id, Reason: "not needed"}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetWait(), nil
	}

	shared := f.seedWait(t, f.ChatID)
	_, err := cancel(f.Viewer, shared.ID)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a viewer reads, never cancels")
	_, err = cancel(f.Outsider, shared.ID)
	assert.Equal(t, connect.CodeNotFound, svcerr.Code(err))
	assert.Empty(t, f.refetch.EmitChatRefetchCalls(), "a refusal announces nothing")

	got, err := cancel(f.Owner, shared.ID)
	require.NoError(t, err)
	assert.Equal(t, reliantv1.WaitState_WAIT_STATE_CANCELLED, got.GetState())
	assert.Equal(t, reliantv1.WaitOutcome_WAIT_OUTCOME_CANCELLED, got.GetOutcome())
	assert.Equal(t, core.WaitCancelledByUser, got.GetCancelledBy())
	assert.Equal(t, "not needed", got.GetOutcomeReason())
	assert.Equal(t, "github said no", got.GetLastError(), "the owner reads their own wait whole")
	calls := f.refetch.EmitChatRefetchCalls()
	require.Len(t, calls, 1)
	assert.Equal(t, f.ChatID, calls[0].ChatID)
	assert.Equal(t, core.RefetchWaits, calls[0].RefetchType)

	_, err = cancel(f.Owner, shared.ID)
	assert.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err), "a wait no longer open")

	// A reply member of an unshared chat cancels its waits; a view member
	// reads them only.
	private := f.seedWait(t, f.PrivateChatID)
	grant := func(role core.ChatMemberRole) {
		require.NoError(t, store.UpsertChatMember(context.Background(), f.Repo.ORM(), &store.ChatMember{
			ChatID: f.PrivateChatID, UserID: f.ViewerID, Role: string(role), GrantedBy: f.OwnerID,
		}))
	}
	grant(core.ChatMemberView)
	_, err = cancel(f.Viewer, private.ID)
	assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a view member reads, never cancels")
	grant(core.ChatMemberReply)
	got, err = cancel(f.Viewer, private.ID)
	require.NoError(t, err, "a reply member cancels")
	assert.Equal(t, reliantv1.WaitState_WAIT_STATE_CANCELLED, got.GetState())
	assert.Empty(t, got.GetLastError(), "cancelling shows a member no more than reading does")
	assert.Empty(t, got.GetDegraded())
	require.Len(t, got.GetLeafStatus(), 1)
	assert.Empty(t, got.GetLeafStatus()[0].GetEvidence())
	assert.Empty(t, got.GetLeafStatus()[0].GetLastError())
}

// Archiving a chat cancels its open waits, by "chat_archived", so none
// resumes a chat the user put away; another chat's wait is untouched.
func TestArchivingAChatCancelsItsWaits(t *testing.T) {
	f := newWaitFixture(t)
	archived := f.seedWait(t, f.PrivateChatID)
	other := f.seedWait(t, f.ChatID)
	require.NoError(t, rowreads.WithRepo(f.Repo).UpdateChatState(context.Background(), f.PrivateChatID, db.ChatStateArchived, "user_archived"))

	ctx := context.Background()
	got, err := store.GetWait(ctx, f.Repo.ORM(), archived.ID)
	require.NoError(t, err)
	assert.Equal(t, core.WaitCancelled, got.State)
	assert.Equal(t, core.WaitOutcomeCancelled, got.Outcome)
	resp, err := f.svc.GetWait(f.Owner, connect.NewRequest(&reliantv1.GetWaitRequest{WaitId: archived.ID}))
	require.NoError(t, err)
	assert.Equal(t, core.WaitCancelledByChatArchived, resp.Msg.GetWait().GetCancelledBy())

	untouched, err := store.GetWait(ctx, f.Repo.ORM(), other.ID)
	require.NoError(t, err)
	assert.Equal(t, core.WaitOpen, untouched.State)
}
