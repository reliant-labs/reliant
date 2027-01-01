package engine_approval_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/config"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	engine_approval "github.com/reliant-labs/reliant/internal/handlers/engine_approval"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

const (
	acme = "acme"
	svcA = "svc-acme"
)

type fixture struct {
	svc       *engine_approval.Service
	approvals *engine_approval.MockApprovals
	questions *engine_approval.MockQuestions
	pending   *engine_approval.MockPending
	authority *tokenauthority.Memory
	key       tokenauthority.Minted
	enabled   bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{authority: tokenauthority.NewMemory(), enabled: true}
	var err error
	f.key, err = tokenauthority.MintMemoryServiceAccountKey(f.authority, acme, svcA, fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)
	decided := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.approvals = &engine_approval.MockApprovals{DecideAsEndUserFunc: func(context.Context, string, bool, string, string) (time.Time, bool, error) {
		return decided, false, nil
	}}
	f.questions = &engine_approval.MockQuestions{AnswerAsEndUserFunc: func(context.Context, string, string) (time.Time, bool, error) {
		return decided, true, nil
	}}
	f.pending = &engine_approval.MockPending{ListEnginePendingFunc: func(context.Context, store.EnginePendingFilters) ([]store.EnginePendingItem, bool, error) {
		return []store.EnginePendingItem{
			{Kind: store.EnginePendingApproval, ID: "ap-1", RunID: "run-1", EndUser: "cust-a", Title: "Refund?", ApprovalType: 2, ApprovalDecider: "org_member", CreatedAt: decided},
			{Kind: store.EnginePendingQuestion, ID: "q-1", RunID: "run-1", EndUser: "cust-a", StepID: "ask", QuestionMetadata: ptr(`{"type":"ask_user","questions":[{"question":"Which?"}]}`), CreatedAt: decided.Add(time.Second)},
		}, true, nil
	}}
	gate := &engine_approval.MockEngineGate{RequireEngineFunc: func(_ context.Context, org string) error {
		if !f.enabled || org != acme {
			return svcerr.WithReason(svcerr.PermissionDenied("off"), errreason.EngineNotEnabled)
		}
		return nil
	}}
	orgs := &engine_approval.MockOrgResolver{ActingOrgFunc: func(context.Context, string, string) (string, error) { return acme, nil }}
	f.svc = engine_approval.NewTestEngineApproval(t, engine_approval.WithEngineApprovalDeps(engine_approval.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Approvals: f.approvals, Questions: f.questions, Pending: f.pending, Gate: gate, Orgs: orgs,
	}))
	return f
}

// as is the context the API's interceptor leaves for the app key ("") or
// an end-user session token bound to endUserID.
func (f *fixture) as(t *testing.T, endUserID string) context.Context {
	t.Helper()
	plaintext := f.key.Plaintext
	if endUserID != "" {
		s, err := f.authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
			SubjectTokenID: f.key.TokenID, OrgID: acme, EndUserID: endUserID,
			Scopes: []fat.Scope{fat.ScopeRunsRead, fat.ScopeApprovalsDecide, fat.ScopeQuestionsAnswer},
		})
		require.NoError(t, err)
		plaintext = s.Plaintext
	}
	claims, p, err := auth.ClaimsForAccessToken(context.Background(), f.authority, plaintext)
	require.NoError(t, err)
	return auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(context.Background())
}

func ptr(s string) *string { return &s }

func reason(err error) string {
	r, _ := svcerr.ReasonOf(err)
	return r
}

// Engine ships dark (D14): every rpc refuses an org without Reliant Engine
// before it reads or decides anything.
func TestEveryRPCRefusesWithoutEngine(t *testing.T) {
	f := newFixture(t)
	f.enabled = false
	ctx := f.as(t, "eu-a")
	_, err := f.svc.ListPending(ctx, connect.NewRequest(&pb.ListPendingRequest{}))
	require.Equal(t, errreason.EngineNotEnabled, reason(err), "%v", err)
	_, err = f.svc.Decide(ctx, connect.NewRequest(&pb.DecideRequest{ApprovalId: "ap-1", Decision: pb.Decision_DECISION_APPROVE}))
	require.Equal(t, errreason.EngineNotEnabled, reason(err), "%v", err)
	_, err = f.svc.Answer(ctx, connect.NewRequest(&pb.AnswerRequest{QuestionId: "q-1", Response: &structpb.Struct{}}))
	require.Equal(t, errreason.EngineNotEnabled, reason(err), "%v", err)
	require.Empty(t, f.pending.ListEnginePendingCalls())
	require.Empty(t, f.approvals.DecideAsEndUserCalls())
	require.Empty(t, f.questions.AnswerAsEndUserCalls())
}

// An end-user session lists only its own end user's items, whatever
// end_user it names; the app key lists its org's, narrowed as it asks.
func TestListPendingIsPinnedToTheEndUser(t *testing.T) {
	f := newFixture(t)
	resp, err := f.svc.ListPending(f.as(t, "eu-a"), connect.NewRequest(&pb.ListPendingRequest{EndUser: ptr("cust-b"), PageSize: 2}))
	require.NoError(t, err)
	calls := f.pending.ListEnginePendingCalls()
	require.Len(t, calls, 1)
	got := calls[0].F
	require.Equal(t, svcA, got.UserID)
	require.Equal(t, acme, got.OrgID)
	require.NotNil(t, got.EndUserID)
	require.Equal(t, "eu-a", *got.EndUserID, "pinned to the binding")
	require.Equal(t, 2, got.Limit)

	items := resp.Msg.GetItems()
	require.Len(t, items, 2)
	a := items[0].GetApproval()
	require.Equal(t, "ap-1", a.GetApprovalId())
	require.Equal(t, pb.ApprovalKind_APPROVAL_KIND_WORKFLOW_STEP, a.GetKind())
	require.Equal(t, pb.Decider_DECIDER_ORG_MEMBER, a.GetDecider())
	q := items[1].GetQuestion()
	require.Equal(t, "q-1", q.GetQuestionId())
	require.Equal(t, "ask", q.GetNodeId())
	require.Equal(t, "ask_user", q.GetDetails().GetFields()["type"].GetStringValue())
	require.NotEmpty(t, resp.Msg.GetNextPageToken())

	// The next page resumes after the last item.
	_, err = f.svc.ListPending(f.as(t, ""), connect.NewRequest(&pb.ListPendingRequest{EndUser: ptr("cust-b"), PageToken: resp.Msg.GetNextPageToken()}))
	require.NoError(t, err)
	got = f.pending.ListEnginePendingCalls()[1].F
	require.Nil(t, got.EndUserID, "the app key is not pinned")
	require.Equal(t, "cust-b", *got.EndUser)
	require.Equal(t, "q-1", got.After.ID)

	_, err = f.svc.ListPending(f.as(t, ""), connect.NewRequest(&pb.ListPendingRequest{PageToken: "junk"}))
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err))
}

// Decide and Answer go through the shared seams with the caller's own
// context (the binding the seams decide on) and the request as given; the
// seams' refusals (the app key's, here) reach the caller unchanged.
func TestDecideAndAnswerDelegateToTheSeams(t *testing.T) {
	f := newFixture(t)
	ctx := f.as(t, "eu-a")
	resp, err := f.svc.Decide(ctx, connect.NewRequest(&pb.DecideRequest{
		ApprovalId: "ap-1", Decision: pb.Decision_DECISION_DENY, Comment: ptr("no"), IdempotencyKey: ptr("k-1"),
	}))
	require.NoError(t, err)
	require.Equal(t, pb.Decision_DECISION_DENY, resp.Msg.GetDecision().GetDecision())
	require.Equal(t, "no", resp.Msg.GetDecision().GetComment())
	require.False(t, resp.Msg.GetReplayed())
	call := f.approvals.DecideAsEndUserCalls()[0]
	require.Equal(t, engine_approval.MockApprovalsDecideAsEndUserCall{Ctx: call.Ctx, ApprovalID: "ap-1", Approve: false, Comment: "no", IdempotencyKey: "k-1"}, call)
	bound, ok := auth.EndUserID(call.Ctx)
	require.True(t, ok)
	require.Equal(t, "eu-a", bound)

	answer, err := f.svc.Answer(ctx, connect.NewRequest(&pb.AnswerRequest{
		QuestionId: "q-1", Response: &structpb.Struct{Fields: map[string]*structpb.Value{"reply": structpb.NewStringValue("yes")}},
	}))
	require.NoError(t, err)
	require.True(t, answer.Msg.GetReplayed())
	require.JSONEq(t, `{"reply":"yes"}`, f.questions.AnswerAsEndUserCalls()[0].Response)

	refused := svcerr.WithReason(svcerr.PermissionDenied("no"), auth.ReasonEndUserSessionRequired)
	f.approvals.DecideAsEndUserFunc = func(context.Context, string, bool, string, string) (time.Time, bool, error) {
		return time.Time{}, false, refused
	}
	_, err = f.svc.Decide(f.as(t, ""), connect.NewRequest(&pb.DecideRequest{ApprovalId: "ap-1", Decision: pb.Decision_DECISION_APPROVE}))
	require.True(t, errors.Is(err, refused) || reason(err) == auth.ReasonEndUserSessionRequired, "%v", err)
}

// The request's bounds are enforced before any seam is reached.
func TestDecideAndAnswerValidate(t *testing.T) {
	f := newFixture(t)
	ctx := f.as(t, "eu-a")
	for name, req := range map[string]*pb.DecideRequest{
		"no approval":    {Decision: pb.Decision_DECISION_APPROVE},
		"no decision":    {ApprovalId: "ap-1"},
		"long comment":   {ApprovalId: "ap-1", Decision: pb.Decision_DECISION_APPROVE, Comment: ptr(string(make([]byte, 2001)))},
		"undefined enum": {ApprovalId: "ap-1", Decision: pb.Decision(9)},
	} {
		_, err := f.svc.Decide(ctx, connect.NewRequest(req))
		require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), name)
	}
	_, err := f.svc.Answer(ctx, connect.NewRequest(&pb.AnswerRequest{QuestionId: "q-1"}))
	require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "no response")
	require.Empty(t, f.approvals.DecideAsEndUserCalls())
	require.Empty(t, f.questions.AnswerAsEndUserCalls())
}
