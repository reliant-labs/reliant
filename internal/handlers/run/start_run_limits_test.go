package run_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	run "github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/runlimit"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// limitFixture is a StartRun whose run-start limits answer admit, over a
// caller who owns project proj-1 and session chat-1.
type limitFixture struct {
	svc    *run.Service
	limits *runlimit.MockStore
	keys   *runstart.MockStore
	chats  *run.MockChat
}

func newLimitFixture(t *testing.T, admit store.RunStartAdmission, wire bool, listErr error) *limitFixture {
	t.Helper()
	limits := &runlimit.MockStore{
		AdmitRunStartFunc: func(context.Context, store.RunStartAdmitArgs) (store.RunStartAdmission, error) {
			return admit, nil
		},
		BindRunStartFunc:    func(context.Context, string, string) error { return nil },
		ReleaseRunStartFunc: func(context.Context, string) error { return nil },
	}
	keys := &runstart.MockStore{
		ClaimRunStartKeyFunc: func(context.Context, store.RunStartKeyClaimArgs) (store.RunStartKeyClaim, error) {
			return store.RunStartKeyClaim{Outcome: store.RunStartKeyProceed, Generation: "g1"}, nil
		},
		CompleteRunStartKeyFunc: func(context.Context, string, string, string, string) (bool, error) { return true, nil },
		ReleaseRunStartKeyFunc:  func(context.Context, string, string, string) error { return nil },
	}
	chats := &run.MockChat{
		StartChatFunc: func(context.Context, *connect.Request[pb.StartChatRequest]) (*connect.Response[pb.StartChatResponse], error) {
			return connect.NewResponse(&pb.StartChatResponse{WorkflowId: "run-1"}), nil
		},
	}
	deps := run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{},
		RunLists: &run.MockRunLists{}, ChatRows: &run.MockChatRows{},
		Repo: &run.MockRepository{ListProjectsFunc: func(context.Context, db.ProjectFilters) ([]*db.Project, error) {
			if listErr != nil {
				return nil, listErr
			}
			return []*db.Project{{ID: "proj-1", UserID: "test-user"}}, nil
		}},
		Workflows: &run.MockWorkflowLoader{LoadWorkflowFunc: func(_ context.Context, id string) (*db.Workflow, error) {
			return &db.Workflow{ID: id, ChatID: "chat-1", WorkflowName: "builtin://agent", Status: core.Active()}, nil
		}},
		ChatViews: &run.MockChatViews{},
		Chats:     chats,
		StartKeys: runstart.New(runstart.Deps{Store: keys}),
	}
	if wire {
		deps.StartLimits = runlimit.New(runlimit.Deps{Store: limits, Limits: runlimit.Default, NewID: func() string { return "adm-1" }})
	}
	return &limitFixture{svc: run.NewTestRun(t, run.WithRunDeps(deps)), limits: limits, keys: keys, chats: chats}
}

// serviceAccountCtx is a request by service-account key tok-1, bound the way
// the API binds one.
func serviceAccountCtx() context.Context {
	return (&auth.Verified{
		Claims:    &auth.JWTClaims{Sub: "test-user", Credential: auth.CredentialAccessToken, ServiceAccount: true},
		Principal: &fat.Principal{TokenID: "tok-1", ActingUserID: "test-user", Scopes: fat.SetOf(fat.ScopeReliantAPI)},
	}).Bind(context.Background())
}

// personalTokenCtx is a person's own access token: a machine credential that
// is not a service account.
func personalTokenCtx() context.Context {
	return (&auth.Verified{
		Claims:    &auth.JWTClaims{Sub: "test-user", Credential: auth.CredentialAccessToken},
		Principal: &fat.Principal{TokenID: "tok-person", ActingUserID: "test-user", Scopes: fat.SetOf(fat.ScopeReliantAPI)},
	}).Bind(context.Background())
}

func headlessStart() *pb.StartRunRequest {
	return &pb.StartRunRequest{
		Workflow: "builtin://agent",
		Messages: []*pb.InputMessage{{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "go"}},
	}
}

var refusedByKeyRate = store.RunStartAdmission{Exceeded: store.RunStartLimitKeyRate, Limit: 20, RetryAt: time.Now().Add(time.Minute)}

func TestStartRun_ServiceAccountUnderItsLimitsStartsAndBindsTheRun(t *testing.T) {
	t.Parallel()
	f := newLimitFixture(t, store.RunStartAdmission{Admitted: true}, true, nil)

	resp, err := f.svc.StartRun(serviceAccountCtx(), connect.NewRequest(headlessStart()))
	require.NoError(t, err)
	require.Equal(t, "run-1", resp.Msg.Run.Id)

	admits := f.limits.AdmitRunStartCalls()
	require.Len(t, admits, 1)
	require.Equal(t, "tok-1", admits[0].A.TokenID)
	binds := f.limits.BindRunStartCalls()
	require.Len(t, binds, 1)
	require.Equal(t, "adm-1", binds[0].ID)
	require.Equal(t, "run-1", binds[0].RunID)
	require.Empty(t, f.limits.ReleaseRunStartCalls())
}

func TestStartRun_ServiceAccountOverALimitIsRateLimitedAndStartsNothing(t *testing.T) {
	t.Parallel()
	f := newLimitFixture(t, refusedByKeyRate, true, nil)

	_, err := f.svc.StartRun(serviceAccountCtx(), connect.NewRequest(headlessStart()))
	ce := svcerr.ToConnect(err)
	require.NotNil(t, ce)
	require.Equal(t, connect.CodeResourceExhausted, ce.Code())
	require.Equal(t, errreason.RateLimited, ce.Meta().Get(svcerr.ReasonHeader))
	require.NotEmpty(t, ce.Meta().Get(errreason.RetryAfterHeader))
	require.Empty(t, f.chats.StartChatCalls(), "a refused start delegates nothing")
	require.Empty(t, f.limits.BindRunStartCalls())
}

// A refused keyed start failed before it delegated, so its idempotency key is
// released: the retry after Retry-After starts the run.
func TestStartRun_ARateLimitedKeyedStartReleasesItsKey(t *testing.T) {
	t.Parallel()
	f := newLimitFixture(t, refusedByKeyRate, true, nil)

	_, err := f.svc.StartRun(serviceAccountCtx(), connect.NewRequest(keyedStart("k1")))
	require.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(svcerr.ToConnect(err)))
	require.Len(t, f.keys.ReleaseRunStartKeyCalls(), 1)
	require.Empty(t, f.chats.StartChatCalls())
}

// A start that fails before it delegates gives its admission back.
func TestStartRun_AFailureBeforeDelegatingReleasesTheAdmission(t *testing.T) {
	t.Parallel()
	f := newLimitFixture(t, store.RunStartAdmission{Admitted: true}, true, errors.New("db down"))

	_, err := f.svc.StartRun(serviceAccountCtx(), connect.NewRequest(headlessStart()))
	require.Error(t, err)
	release := f.limits.ReleaseRunStartCalls()
	require.Len(t, release, 1)
	require.Equal(t, "adm-1", release[0].ID)
}

func TestStartRun_PeopleAreNeverLimited(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]context.Context{
		"session":        run.AuthedContext(t),
		"personal token": personalTokenCtx(),
	} {
		// Every limit refuses: a person's start must not even ask.
		f := newLimitFixture(t, refusedByKeyRate, true, nil)
		resp, err := f.svc.StartRun(ctx, connect.NewRequest(headlessStart()))
		require.NoError(t, err, name)
		require.Equal(t, "run-1", resp.Msg.Run.Id, name)
		require.Empty(t, f.limits.AdmitRunStartCalls(), name)
	}
}

// A server with no limiter refuses a service account rather than start it
// unlimited, and starts a person's run as before.
func TestStartRun_NoLimiterRefusesOnlyServiceAccounts(t *testing.T) {
	t.Parallel()
	f := newLimitFixture(t, store.RunStartAdmission{Admitted: true}, false, nil)

	_, err := f.svc.StartRun(serviceAccountCtx(), connect.NewRequest(headlessStart()))
	require.Equal(t, connect.CodeUnimplemented, connect.CodeOf(svcerr.ToConnect(err)))
	require.Empty(t, f.chats.StartChatCalls())

	_, err = f.svc.StartRun(run.AuthedContext(t), connect.NewRequest(headlessStart()))
	require.NoError(t, err)
}
