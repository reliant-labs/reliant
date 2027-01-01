// Copyright (c) 2026 Reliant Labs

package work_test

import (
	"context"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	handler "github.com/reliant-labs/reliant/internal/handlers/work"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/work"
)

// The rpcs over the real domain and Postgres: who the caller is, and what the
// wire carries.

const (
	org      = "org-acme"
	otherOrg = "org-globex"
	alice    = "alice"
)

type controlPlane struct{}

func (controlPlane) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return userID == alice && orgID == org, true, nil
}

func (controlPlane) ResolveEntitledOrgs(context.Context, string) ([]string, error) {
	return []string{org}, nil
}

func newService(t *testing.T) *handler.Service {
	t.Helper()
	svc, _ := newServiceOver(t, storetest.New(t))
	return svc
}

// newServiceOver is newService over env, with the domain it serves.
func newServiceOver(t *testing.T, env *storetest.Env) (*handler.Service, work.Service) {
	t.Helper()
	domain, err := work.New(work.Deps{DB: env.ORM, Gate: featuregate.NewEntitled(controlPlane{}, controlPlane{}), Membership: controlPlane{}})
	require.NoError(t, err)
	svc, err := handler.New(handler.Deps{Logger: slog.Default(), Config: &config.Config{}, Domain: domain})
	require.NoError(t, err)
	return svc, domain
}

// session is user signed in to the app: a person-class credential.
func session(user string) context.Context {
	return auth.WithCredential(auth.WithUser(context.Background(), user, "user", ""), auth.CredentialSession)
}

// accessToken is user calling with an rlat_ access token: an agent.
func accessToken(user, orgID string) context.Context {
	ctx := auth.WithCredential(auth.WithUser(context.Background(), user, "user", ""), auth.CredentialAccessToken)
	return auth.WithMachineToken(ctx, &fat.Principal{TokenID: "tok-" + user, OrgID: orgID, ActingUserID: user})
}

func rpc[Req, Resp any](t *testing.T, ctx context.Context, call func(context.Context, *connect.Request[Req]) (*connect.Response[Resp], error), req *Req) *Resp {
	t.Helper()
	got, err := call(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	return got.Msg
}

func TestWorkRPC_APersonsBoard(t *testing.T) {
	s := newService(t)
	ctx := session(alice)
	assert.True(t, rpc(t, ctx, s.GetWorkAccess, &pb.GetWorkAccessRequest{OrgId: org}).GetEnabled())

	lanes := rpc(t, ctx, s.ListWorkLanes, &pb.ListWorkLanesRequest{OrgId: org}).GetLanes()
	require.Len(t, lanes, 7)
	assert.Equal(t, pb.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE, lanes[0].GetCategory())
	ready := lanes[1].GetId()

	tag := rpc(t, ctx, s.CreateWorkTag, &pb.CreateWorkTagRequest{OrgId: org, Name: "billing", Color: "teal"}).GetTag()
	goal := rpc(t, ctx, s.CreateWorkGoal, &pb.CreateWorkGoalRequest{OrgId: org, Title: "Launch", DueOn: "2026-09-30"}).GetGoal()
	task := rpc(t, ctx, s.CreateWorkTask, &pb.CreateWorkTaskRequest{
		OrgId: org, Title: "Ship it", LaneId: ready, Priority: pb.WorkPriority_WORK_PRIORITY_HIGH, GoalId: goal.GetId(),
		TagIds: []string{tag.GetId()}, Assignee: &pb.WorkAssignee{Kind: pb.WorkAssigneeKind_WORK_ASSIGNEE_KIND_AGENT, Id: "builder"},
	}).GetTask()
	assert.Equal(t, int64(1), task.GetNumber())
	assert.Equal(t, pb.WorkPriority_WORK_PRIORITY_HIGH, task.GetPriority())
	assert.Equal(t, pb.WorkActorKind_WORK_ACTOR_KIND_PERSON, task.GetCreatedBy().GetKind())
	assert.Equal(t, pb.WorkSource_WORK_SOURCE_RELIANT, task.GetSource())

	// An absent field is left alone; a present, empty list or assignee clears.
	updated := rpc(t, ctx, s.UpdateWorkTask, &pb.UpdateWorkTaskRequest{
		OrgId: org, TaskId: task.GetId(), ExpectedVersion: task.GetVersion(), Title: new("Ship it today"),
	}).GetTask()
	assert.Equal(t, []string{tag.GetId()}, updated.GetTagIds())
	assert.NotNil(t, updated.GetAssignee())
	assert.Equal(t, goal.GetId(), updated.GetGoalId())
	cleared := rpc(t, ctx, s.UpdateWorkTask, &pb.UpdateWorkTaskRequest{
		OrgId: org, TaskId: task.GetId(), ExpectedVersion: updated.GetVersion(),
		TagIds: &pb.WorkIdList{}, Assignee: &pb.WorkAssignee{}, GoalId: new(""),
	}).GetTask()
	assert.Empty(t, cleared.GetTagIds())
	assert.Nil(t, cleared.GetAssignee())
	assert.Empty(t, cleared.GetGoalId())

	byNumber := rpc(t, ctx, s.GetWorkTask, &pb.GetWorkTaskRequest{OrgId: org, Ref: &pb.GetWorkTaskRequest_Number{Number: 1}})
	assert.Equal(t, task.GetId(), byNumber.GetTask().GetId())

	listed := rpc(t, ctx, s.ListWorkTasks, &pb.ListWorkTasksRequest{
		OrgId: org, Categories: []pb.WorkLaneCategory{pb.WorkLaneCategory_WORK_LANE_CATEGORY_READY}, Waiting: new(false),
	})
	assert.Equal(t, int32(1), listed.GetTotalCount())

	wait := rpc(t, ctx, s.AddWorkWait, &pb.AddWorkWaitRequest{
		OrgId: org, TaskId: task.GetId(), Kind: pb.WorkWaitKind_WORK_WAIT_KIND_PERSON, OnUserId: alice, Note: "region?",
	}).GetWait()
	mine := rpc(t, ctx, s.ListWorkWaits, &pb.ListWorkWaitsRequest{OrgId: org, Scope: pb.WorkWaitScope_WORK_WAIT_SCOPE_MINE})
	assert.Equal(t, int32(1), mine.GetTaskCount())
	assert.Equal(t, "Ship it today", mine.GetWaits()[0].GetTask().GetTitle())
	answered := rpc(t, ctx, s.AnswerWorkWait, &pb.AnswerWorkWaitRequest{OrgId: org, WaitId: wait.GetId(), Body: "eu"})
	assert.NotNil(t, answered.GetWait().GetClearedAt())
	assert.Equal(t, "eu", answered.GetComment().GetBody())

	claimed := rpc(t, ctx, s.ClaimNextWorkTask, &pb.ClaimNextWorkTaskRequest{OrgId: org, Role: "build"})
	assert.Equal(t, task.GetId(), claimed.GetTask().GetId())
	assert.Equal(t, pb.WorkClaimHolderKind_WORK_CLAIM_HOLDER_KIND_PERSON, claimed.GetClaim().GetHolderKind())
	none := rpc(t, ctx, s.ClaimNextWorkTask, &pb.ClaimNextWorkTaskRequest{OrgId: org, Role: "build"})
	assert.Nil(t, none.GetClaim())
	assert.Nil(t, none.GetTask())
	done := rpc(t, ctx, s.FinishWorkClaim, &pb.FinishWorkClaimRequest{
		OrgId: org, ClaimId: claimed.GetClaim().GetId(), Outcome: pb.WorkClaimOutcome_WORK_CLAIM_OUTCOME_DONE,
	})
	assert.Equal(t, pb.WorkClaimState_WORK_CLAIM_STATE_DONE, done.GetClaim().GetState())

	link := rpc(t, ctx, s.AddWorkLink, &pb.AddWorkLinkRequest{
		OrgId: org, TaskId: task.GetId(), Kind: pb.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST, Ref: "acme/app#2",
	}).GetLink()
	assert.Equal(t, pb.WorkLinkStatus_WORK_LINK_STATUS_UNSPECIFIED, link.GetStatus())

	events := rpc(t, ctx, s.ListWorkEvents, &pb.ListWorkEventsRequest{OrgId: org, TaskId: new(task.GetId())}).GetEvents()
	require.NotEmpty(t, events)
	assert.Equal(t, "task.linked", events[0].GetType())
	assert.Equal(t, "acme/app#2", events[0].GetData().GetFields()["ref"].GetStringValue())

	rpc(t, ctx, s.RemoveWorkLink, &pb.RemoveWorkLinkRequest{OrgId: org, LinkId: link.GetId()})
	rpc(t, ctx, s.DeleteWorkTag, &pb.DeleteWorkTagRequest{OrgId: org, TagId: tag.GetId()})
}

func TestWorkRPC_AnAccessTokenIsAnAgent(t *testing.T) {
	s := newService(t)
	agent, person := accessToken(alice, org), session(alice)
	lanes := rpc(t, person, s.ListWorkLanes, &pb.ListWorkLanesRequest{OrgId: org}).GetLanes()
	ready := lanes[1].GetId()

	task := rpc(t, agent, s.CreateWorkTask, &pb.CreateWorkTaskRequest{OrgId: org, Title: "proposal", LaneId: ready}).GetTask()
	assert.Equal(t, pb.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE, task.GetCategory())
	assert.Equal(t, pb.WorkActorKind_WORK_ACTOR_KIND_AGENT, task.GetCreatedBy().GetKind())

	refused := func(err error) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
	}
	_, err := s.MoveWorkTask(agent, connect.NewRequest(&pb.MoveWorkTaskRequest{
		OrgId: org, TaskId: task.GetId(), ExpectedVersion: task.GetVersion(), LaneId: ready,
	}))
	refused(err)
	_, err = s.CreateWorkLane(agent, connect.NewRequest(&pb.CreateWorkLaneRequest{
		OrgId: org, Name: "mine", Category: pb.WorkLaneCategory_WORK_LANE_CATEGORY_READY,
	}))
	refused(err)
	// It holds no run, so it cannot hold a claim.
	_, err = s.ClaimWorkTask(agent, connect.NewRequest(&pb.ClaimWorkTaskRequest{OrgId: org, TaskId: task.GetId(), Role: "build"}))
	refused(err)
}

// The three reads the pages use carry what a claim's run is doing.
func TestWorkRPC_AClaimCarriesItsRunState(t *testing.T) {
	env := storetest.New(t)
	s, domain := newServiceOver(t, env)
	// With the membership the server's middleware puts on a request, which
	// reading an org's chat needs.
	person := authz.WithMembership(session(alice), controlPlane{})
	ready := rpc(t, person, s.ListWorkLanes, &pb.ListWorkLanesRequest{OrgId: org}).GetLanes()[1].GetId()
	task := rpc(t, person, s.CreateWorkTask, &pb.CreateWorkTaskRequest{OrgId: org, Title: "build", LaneId: ready}).GetTask()

	chatID, now, orgID := uuid.NewString(), time.Now().UTC(), org
	require.NoError(t, store.CreateChat(person, env.ORM, &store.Chat{
		ID: chatID, Title: "build", ProjectID: storetest.SeedProjectID, UserID: alice, OrgID: &orgID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := env.SQL.ExecContext(person, `INSERT INTO workflows (id, chat_id, workflow_name, thread, state, stop_reason, created_at)
		VALUES ($1, $1, 'builder', $1, 3, 3, $2)`, chatID, now)
	require.NoError(t, err)
	_, err = domain.Claim(person, work.Actor{UserID: alice, OrgID: org, Kind: work.ActorAgent, RunID: chatID, ChatID: chatID},
		work.ClaimInput{TaskID: task.GetId(), Role: work.RoleBuild})
	require.NoError(t, err)

	const stopped = pb.WorkClaimRunState_WORK_CLAIM_RUN_STATE_STOPPED
	got := rpc(t, person, s.GetWorkTask, &pb.GetWorkTaskRequest{OrgId: org, Ref: &pb.GetWorkTaskRequest_TaskId{TaskId: task.GetId()}})
	require.Len(t, got.GetClaims(), 1)
	assert.Equal(t, stopped, got.GetClaims()[0].GetRunState())
	require.Len(t, got.GetTask().GetActiveClaims(), 1)
	assert.Equal(t, stopped, got.GetTask().GetActiveClaims()[0].GetRunState())
	listed := rpc(t, person, s.ListWorkTasks, &pb.ListWorkTasksRequest{OrgId: org})
	assert.Equal(t, stopped, listed.GetTasks()[0].GetActiveClaims()[0].GetRunState())
	claims := rpc(t, person, s.ListWorkClaims, &pb.ListWorkClaimsRequest{OrgId: org})
	require.Len(t, claims.GetClaims(), 1)
	assert.Equal(t, stopped, claims.GetClaims()[0].GetRunState())
}

func TestWorkRPC_ErrorsCarryTheirCodes(t *testing.T) {
	s := newService(t)
	ctx := session(alice)
	task := rpc(t, ctx, s.CreateWorkTask, &pb.CreateWorkTaskRequest{OrgId: org, Title: "one"}).GetTask()
	code := func(err error) connect.Code {
		t.Helper()
		require.Error(t, err)
		return connect.CodeOf(err)
	}
	_, err := s.UpdateWorkTask(ctx, connect.NewRequest(&pb.UpdateWorkTaskRequest{
		OrgId: org, TaskId: task.GetId(), ExpectedVersion: task.GetVersion() + 1, Title: new("x"),
	}))
	assert.Equal(t, connect.CodeAborted, code(err))
	assert.Contains(t, err.Error(), "read it again")
	_, err = s.UpdateWorkTask(ctx, connect.NewRequest(&pb.UpdateWorkTaskRequest{
		OrgId: org, TaskId: task.GetId(), ExpectedVersion: task.GetVersion(), Priority: new(pb.WorkPriority_WORK_PRIORITY_UNSPECIFIED),
	}))
	assert.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = s.CreateWorkTask(ctx, connect.NewRequest(&pb.CreateWorkTaskRequest{OrgId: org, Title: "x", Priority: 99}))
	assert.Equal(t, connect.CodeInvalidArgument, code(err))
	assert.Contains(t, err.Error(), "priority", "the field is named")
	_, err = s.ListWorkWaits(ctx, connect.NewRequest(&pb.ListWorkWaitsRequest{OrgId: org, Scope: 99}))
	assert.Equal(t, connect.CodeInvalidArgument, code(err))
	_, err = s.ListWorkTasks(ctx, connect.NewRequest(&pb.ListWorkTasksRequest{OrgId: org, PageToken: "nope"}))
	assert.Equal(t, connect.CodeInvalidArgument, code(err))
}

// Every rpc but GetWorkAccess is NotFound to a caller outside the feature, and
// Unauthenticated to nobody.
func TestWorkRPC_EveryRPCAsksTheGate(t *testing.T) {
	s := newService(t)
	value := reflect.ValueOf(s)
	methods := pb.File_reliant_v1_work_proto.Services().ByName("WorkService").Methods()
	require.Positive(t, methods.Len())
	for i := range methods.Len() {
		name := string(methods.Get(i).Name())
		method := value.MethodByName(name)
		require.True(t, method.IsValid(), name)
		invoke := func(ctx context.Context, orgID string) (any, error) {
			req := reflect.New(method.Type().In(1).Elem())
			msg := req.Elem().FieldByName("Msg")
			msg.Set(reflect.New(msg.Type().Elem()))
			msg.Elem().FieldByName("OrgId").SetString(orgID)
			out := method.Call([]reflect.Value{reflect.ValueOf(ctx), req})
			err, _ := out[1].Interface().(error)
			return out[0].Interface(), err
		}
		_, err := invoke(context.Background(), org)
		assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), name)

		for who, c := range map[string]struct {
			ctx context.Context
			org string
		}{
			"an org without it": {session(alice), otherOrg},
			"not a member":      {session("mallory"), org},
			"no org":            {session(alice), ""},
		} {
			got, err := invoke(c.ctx, c.org)
			if name == "GetWorkAccess" {
				require.NoError(t, err, "%s: %s", name, who)
				assert.False(t, got.(*connect.Response[pb.GetWorkAccessResponse]).Msg.GetEnabled(), who)
				continue
			}
			require.Error(t, err, "%s: %s", name, who)
			assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%s: %s: %v", name, who, err)
		}
	}
}
