package run_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	run "github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// startFixture is a StartRun whose key store answers claim, over a caller who
// owns project proj-1 and session chat-1, whose current run is run-1.
type startFixture struct {
	svc   *run.Service
	keys  *runstart.MockStore
	chats *run.MockChat
	views *run.MockChatViews
	repo  *run.MockRepository
}

func newStartFixture(t *testing.T, claim store.RunStartKeyClaim, startErr error, loadErr error) *startFixture {
	t.Helper()
	keys := &runstart.MockStore{
		ClaimRunStartKeyFunc: func(context.Context, store.RunStartKeyClaimArgs) (store.RunStartKeyClaim, error) {
			return claim, nil
		},
		CompleteRunStartKeyFunc: func(context.Context, string, string, string, string) (bool, error) { return true, nil },
		ReleaseRunStartKeyFunc:  func(context.Context, string, string, string) error { return nil },
	}
	chats := &run.MockChat{
		StartChatFunc: func(context.Context, *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error) {
			if startErr != nil {
				return nil, startErr
			}
			return connect.NewResponse(&pb.StartChatResponse{WorkflowId: "run-1"}), nil
		},
		SendMessageFunc: func(context.Context, *connect.Request[pb.SendMessageRequest]) (*connect.Response[pb.SendMessageResponse], error) {
			if startErr != nil {
				return nil, startErr
			}
			return connect.NewResponse(&pb.SendMessageResponse{WorkflowId: "run-1"}), nil
		},
	}
	runID := "run-1"
	views := &run.MockChatViews{GetChatFunc: func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "test-user", WorkflowID: &runID, RootStatus: core.Active()}, nil
	}}
	repo := &run.MockRepository{ListProjectsFunc: func(context.Context, db.ProjectFilters) ([]*db.Project, error) {
		return []*db.Project{{ID: "proj-1", UserID: "test-user"}}, nil
	}}
	svc := run.NewTestRun(t, run.WithRunDeps(run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{},
		RunLists: &run.MockRunLists{}, ChatRows: &run.MockChatRows{},
		Repo: repo,
		Workflows: &run.MockWorkflowLoader{LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
			if loadErr != nil {
				return nil, loadErr
			}
			return &db.Workflow{ID: id, ChatID: "chat-1", WorkflowName: "builtin://agent", Status: core.Active()}, nil
		}},
		ChatViews: views,
		Chats:     chats,
		StartKeys: runstart.New(runstart.Deps{Store: keys, NewGeneration: func() string { return "g-new" }}),
	}))
	return &startFixture{svc: svc, keys: keys, chats: chats, views: views, repo: repo}
}

func keyedStart(key string) *pb.StartRunRequest {
	return &pb.StartRunRequest{
		Workflow:       "builtin://agent",
		Messages:       []*pb.InputMessage{{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "nightly"}},
		IdempotencyKey: proto.String(key),
	}
}

func proceedUnder(generation string) store.RunStartKeyClaim {
	return store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: generation}
}

func TestStartRun_NoKeyTouchesNoKey(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	req := keyedStart("unused")
	req.IdempotencyKey = nil

	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, "run-1", resp.Msg.Run.Id)
	require.Empty(t, f.keys.ClaimRunStartKeyCalls())
	require.Empty(t, f.keys.CompleteRunStartKeyCalls())
	calls := f.chats.StartChatCalls()
	require.Len(t, calls, 1)
	require.Nil(t, calls[0].Req.Msg.ClientMessageId, "a start with no key promises nothing")
}

func TestStartRun_KeyedStartDelegatesWithTheDerivedIDAndBindsTheRun(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)

	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.NoError(t, err)
	require.Equal(t, "run-1", resp.Msg.Run.Id)

	claims := f.keys.ClaimRunStartKeyCalls()
	require.Len(t, claims, 1)
	require.Equal(t, "test-user", claims[0].A.UserID)
	require.Equal(t, "k1", claims[0].A.Key)

	starts := f.chats.StartChatCalls()
	require.Len(t, starts, 1)
	want := runstart.ClientMessageID("test-user", "k1", "g1")
	require.Equal(t, want, starts[0].Req.Msg.GetClientMessageId())

	completes := f.keys.CompleteRunStartKeyCalls()
	require.Len(t, completes, 1)
	require.Equal(t, []string{"test-user", "k1", "g1", "run-1"},
		[]string{completes[0].UserID, completes[0].Key, completes[0].Generation, completes[0].RunID})
	require.Empty(t, f.keys.ReleaseRunStartKeyCalls())
}

// A retry that re-takes a key under the generation it was bound with
// delegates with the same client_message_id, so the launcher's own dedupe
// answers with the chat a crashed attempt created.
func TestStartRun_RetryUnderTheSameGenerationDerivesTheSameID(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	for range 2 {
		_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
		require.NoError(t, err)
	}
	starts := f.chats.StartChatCalls()
	require.Len(t, starts, 2)
	require.Equal(t, starts[0].Req.Msg.GetClientMessageId(), starts[1].Req.Msg.GetClientMessageId())

	other := newStartFixture(t, proceedUnder("g2"), nil, nil)
	_, err := other.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.NoError(t, err)
	require.NotEqual(t, starts[0].Req.Msg.GetClientMessageId(), other.chats.StartChatCalls()[0].Req.Msg.GetClientMessageId(),
		"a rebound key is a new start")
}

func TestStartRun_MessageFreeRetryKeepsLaunchIdentity(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	f.chats.StartWorkflowFunc = func(context.Context, *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error) {
		return connect.NewResponse(&pb.StartChatResponse{WorkflowId: "run-1"}), nil
	}
	req := keyedStart("k1")
	req.Messages = nil
	for range 2 {
		_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(req))
		require.NoError(t, err)
	}
	starts := f.chats.StartWorkflowCalls()
	require.Len(t, starts, 2)
	for _, start := range starts {
		require.Equal(t, runstart.ClientMessageID("test-user", "k1", "g1"), start.Req.Msg.GetClientMessageId())
		require.Empty(t, start.Req.Msg.GetMessages())
	}
	require.Empty(t, f.chats.StartChatCalls())
}

func TestStartRun_InSessionDelegatesWithTheDerivedID(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	req := keyedStart("k1")
	req.SessionId = "chat-1"

	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, "run-1", resp.Msg.Run.Id)
	sends := f.chats.SendMessageCalls()
	require.Len(t, sends, 1)
	require.Equal(t, runstart.ClientMessageID("test-user", "k1", "g1"), sends[0].Req.Msg.GetClientMessageId())
	completes := f.keys.CompleteRunStartKeyCalls()
	require.Len(t, completes, 1)
	require.Equal(t, "run-1", completes[0].RunID)
}

func TestStartRun_ReplayReturnsTheBoundRunAndStartsNothing(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, store.RunStartKeyClaim{Outcome: store.RunStartKeyReplay, RunID: "run-7"}, nil, nil)

	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.NoError(t, err)
	require.Equal(t, "run-7", resp.Msg.Run.Id)
	require.Empty(t, f.chats.StartChatCalls())
	require.Empty(t, f.chats.SendMessageCalls())
	require.Empty(t, f.keys.CompleteRunStartKeyCalls())
}

func TestStartRun_ReusedKeyIsAlreadyExistsWithTheOriginalRun(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict, RunID: "run-7"}, nil, nil)

	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	ce := svcerr.ToConnect(err)
	require.Equal(t, connect.CodeAlreadyExists, ce.Code())
	require.Equal(t, errreason.IdempotencyKeyReused, ce.Meta().Get(svcerr.ReasonHeader))
	require.Equal(t, "run-7", ce.Meta().Get(errreason.OriginalRunIDHeader))
	require.Empty(t, f.chats.StartChatCalls())
}

func TestStartRun_InFlightKeyIsAborted(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, store.RunStartKeyClaim{Outcome: store.RunStartKeyInFlight}, nil, nil)

	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	ce := svcerr.ToConnect(err)
	require.Equal(t, connect.CodeAborted, ce.Code())
	require.Equal(t, errreason.IdempotencyKeyInFlight, ce.Meta().Get(svcerr.ReasonHeader))
	require.Empty(t, f.chats.StartChatCalls())
}

func TestStartRun_AFailedStartReleasesTheKey(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	f.repo.ListProjectsFunc = func(context.Context, db.ProjectFilters) ([]*db.Project, error) {
		return nil, svcerr.FailedPrecondition("no project")
	}

	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	releases := f.keys.ReleaseRunStartKeyCalls()
	require.Len(t, releases, 1)
	require.Equal(t, "g1", releases[0].Generation)
	require.Empty(t, f.keys.CompleteRunStartKeyCalls())
}

func TestStartRun_DelegatedRefusalReleasesOnlyDefinitiveValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		err     error
		release bool
	}{
		{"invalid input", svcerr.InvalidArgument("missing user message"), true},
		{"launch validation", &launch.ValidationError{Kind: launch.ValidationFailedPrecondition, Reason: "invalid workflow"}, true},
		{"uncertain precondition", svcerr.FailedPrecondition("acceptance unknown"), false},
		{"uncertain internal", svcerr.Internal("read-back failed"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newStartFixture(t, proceedUnder("g1"), tc.err, nil)
			req := keyedStart("k1")
			req.SessionId = "chat-1"
			_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(req))
			require.Error(t, err)
			require.Equal(t, tc.release, len(f.keys.ReleaseRunStartKeyCalls()) == 1)
			require.Empty(t, f.keys.CompleteRunStartKeyCalls())
		})
	}
}

// A run that started but could not be read back stays bound: a retry
// replays it rather than starting a second.
func TestStartRun_AStartedRunNotReadBackStaysBound(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, errors.New("connection reset"))

	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.Equal(t, connect.CodeInternal, svcerr.Code(err))
	completes := f.keys.CompleteRunStartKeyCalls()
	require.Len(t, completes, 1)
	require.Equal(t, "run-1", completes[0].RunID)
	require.Empty(t, f.keys.ReleaseRunStartKeyCalls())
}

// A server built without the keys refuses a keyed start rather than start it
// with no promise behind the key.
func TestStartRun_KeyWithoutKeysIsUnimplemented(t *testing.T) {
	t.Parallel()
	chats := &run.MockChat{}
	svc := run.NewTestRun(t, run.WithRunDeps(run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{}, Repo: &run.MockRepository{}, RunLists: &run.MockRunLists{},
		Workflows: &run.MockWorkflowLoader{}, ChatRows: &run.MockChatRows{}, ChatViews: &run.MockChatViews{}, Chats: chats,
	}))

	_, err := svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.Equal(t, connect.CodeUnimplemented, svcerr.Code(err))
	require.Empty(t, chats.StartChatCalls())
}

// A delegated failure may be after Temporal accepted the start. Retain the
// binding and recover with the identical derived message ID on the next lease.
func TestStartRun_PostAcceptErrorRetainsGeneration(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), errors.New("read-back failed after acceptance"), nil)
	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.Error(t, err)
	require.Empty(t, f.keys.ReleaseRunStartKeyCalls())
	first := f.chats.StartChatCalls()[0].Req.Msg.GetClientMessageId()
	f.chats.StartChatFunc = func(_ context.Context, req *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error) {
		require.Equal(t, first, req.Msg.GetClientMessageId())
		return connect.NewResponse(&pb.StartChatResponse{WorkflowId: "run-1"}), nil
	}
	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.NoError(t, err)
	require.Equal(t, "run-1", resp.Msg.Run.Id)
	require.Equal(t, "run-1", f.keys.CompleteRunStartKeyCalls()[0].RunID)
}

func TestStartRun_LocalRecoveryFailureRetainsUncertainBinding(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), errors.New("read-back failed after acceptance"), nil)
	var hash string
	released := false
	attempt := 0
	f.keys.ClaimRunStartKeyFunc = func(_ context.Context, a store.RunStartKeyClaimArgs) (store.RunStartKeyClaim, error) {
		attempt++
		if attempt == 1 {
			hash = a.RequestHash
			return proceedUnder("g1"), nil
		}
		if a.RequestHash != hash && !released {
			return store.RunStartKeyClaim{Outcome: store.RunStartKeyConflict}, nil
		}
		// The lease expired: this attempt inherits the original uncertainty.
		return store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: "g1", Recovering: !released}, nil
	}
	f.keys.ReleaseRunStartKeyFunc = func(context.Context, string, string, string) error {
		released = true
		return nil
	}
	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.Error(t, err)
	f.repo.ListProjectsFunc = func(context.Context, db.ProjectFilters) ([]*db.Project, error) {
		return nil, errors.New("transient project lookup failure")
	}
	_, err = f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.Error(t, err)
	require.Empty(t, f.keys.ReleaseRunStartKeyCalls())
	other := keyedStart("k1")
	other.Mode = "plan"
	_, err = f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(other))
	require.Equal(t, connect.CodeAlreadyExists, svcerr.Code(err))
	require.Len(t, f.chats.StartChatCalls(), 1)
}

func TestStartRun_FailedCompleteRecoversOriginalRun(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	f.keys.CompleteRunStartKeyFunc = func(context.Context, string, string, string, string) (bool, error) {
		return false, errors.New("connection lost")
	}
	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.NoError(t, err)
	require.Empty(t, f.keys.ReleaseRunStartKeyCalls())
	f.keys.CompleteRunStartKeyFunc = func(context.Context, string, string, string, string) (bool, error) {
		return true, nil
	}
	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("k1")))
	require.NoError(t, err)
	require.Equal(t, "run-1", resp.Msg.Run.Id)
	starts := f.chats.StartChatCalls()
	require.Equal(t, starts[0].Req.Msg.GetClientMessageId(), starts[1].Req.Msg.GetClientMessageId())
}

// A seedless start (Reliant Engine's StartRun carries no message) keeps its
// start identity too: a retry after a lost completion delegates with the same
// client_message_id, so the launcher dedupes it to the original chat.
func TestStartRun_NoMessagesFailedCompleteKeepsStartIdentity(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	f.keys.CompleteRunStartKeyFunc = func(context.Context, string, string, string, string) (bool, error) {
		return false, errors.New("connection lost")
	}
	f.chats.StartWorkflowFunc = func(context.Context, *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error) {
		return connect.NewResponse(&pb.StartChatResponse{WorkflowId: "run-1"}), nil
	}
	request := keyedStart("empty-start")
	request.Messages = nil
	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(request))
	require.NoError(t, err)
	f.keys.CompleteRunStartKeyFunc = func(context.Context, string, string, string, string) (bool, error) { return true, nil }
	_, err = f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(request))
	require.NoError(t, err)
	require.Empty(t, f.chats.StartChatCalls())
	starts := f.chats.StartWorkflowCalls()
	require.Len(t, starts, 2)
	require.Empty(t, starts[0].Req.Msg.Messages)
	require.NotEmpty(t, starts[0].Req.Msg.GetClientMessageId())
	require.Equal(t, starts[0].Req.Msg.GetClientMessageId(), starts[1].Req.Msg.GetClientMessageId())
}

func TestStartRun_SessionAdvancesAfterSend(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)
	current := "run-A"
	f.views.GetChatFunc = func(_ context.Context, id string) (*db.Chat, error) {
		return &db.Chat{ID: id, UserID: "test-user", WorkflowID: proto.String(current), RootStatus: core.Active()}, nil
	}
	f.chats.SendMessageFunc = func(context.Context, *connect.Request[pb.SendMessageRequest]) (*connect.Response[pb.SendMessageResponse], error) {
		current = "run-B"
		return connect.NewResponse(&pb.SendMessageResponse{WorkflowId: "run-A"}), nil
	}
	req := keyedStart("k1")
	req.SessionId = "chat-1"
	resp, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(req))
	require.NoError(t, err)
	require.Equal(t, "run-A", resp.Msg.Run.Id)
	require.Equal(t, "run-A", f.keys.CompleteRunStartKeyCalls()[0].RunID)
	require.Len(t, f.views.GetChatCalls(), 1, "no mutable session read-back after delegation")
}

func TestStartRun_EmptyKeyIsInvalid(t *testing.T) {
	t.Parallel()
	f := newStartFixture(t, proceedUnder("g1"), nil, nil)

	_, err := f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(keyedStart("")))
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
	require.Empty(t, f.keys.ClaimRunStartKeyCalls())
}
