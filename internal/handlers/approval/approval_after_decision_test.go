// Copyright (c) 2026 Reliant Labs
package approval

import (
	"context"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	workflowpkg "github.com/reliant-labs/reliant/internal/workflow"
)

// pendingCard is a pending workflow step card and the service that decides it.
func pendingCard(t *testing.T, signals func(*db.TestDB) Signaler, chats func(*db.TestDB) Chats) (*Service, *db.TestDB, *db.Approval) {
	t.Helper()
	repo := db.NewTestRepo(t)
	chatID, workflowID := createApprovalTestData(t, repo)
	card := &db.Approval{
		ID: uuid.NewString(), ChatID: chatID, EntityID: uuid.NewString(), Title: "Deploy?", TemporalWorkflowID: workflowID,
		ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_WORKFLOW_STEP),
		Status:       int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), CreatedAt: time.Now().UTC(),
	}
	require.NoError(t, store.CreateApprovalIfAbsent(context.Background(), repo.ORM(), card))
	return NewTestApproval(t, WithApprovalDeps(Deps{
		Logger: slog.Default(), Config: &config.Config{}, Connections: nil,
		Repo: rowreads.WithRepo(repo), ApprovalWrites: approvalwrite.NewFromRepo(repo, db.ChatActivity(repo)),
		Approvals: store.NewApprovalExtStore(repo.ORM()), Deliveries: store.NewApprovalDecisionDeliveryExtStore(repo.ORM()), Chats: chats(repo), Signals: signals(repo),
	})), repo, card
}

func chatRows(repo *db.TestDB) Chats { return store.NewChatExtStore(repo.ORM()) }

func requireApproved(t *testing.T, repo *db.TestDB, id string) {
	t.Helper()
	got, err := store.GetApproval(context.Background(), repo.ORM(), id)
	require.NoError(t, err)
	require.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), got.Status)
}

// hangUpOnceDecided cancels the request at the first read after the decision
// is saved.
type hangUpOnceDecided struct {
	Chats
	repo   *db.TestDB
	card   *string
	hangUp context.CancelFunc
}

func (c *hangUpOnceDecided) GetChatRow(ctx context.Context, id string) (*core.ChatRow, error) {
	card, err := store.GetApproval(context.Background(), c.repo.ORM(), *c.card)
	if err != nil {
		return nil, err
	}
	if card.Status != int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING) {
		c.hangUp()
	}
	return c.Chats.GetChatRow(ctx, id)
}

// A client that hangs up once its decision is saved does not keep it from the
// run that waits for it.
func TestApprove_AClientHangingUpDoesNotStopTheSignal(t *testing.T) {
	ctx, hangUp := context.WithCancel(approvalTestCtx())
	defer hangUp()
	var signalled int
	var ended error
	signals := &MockSignaler{SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }, SignalWithRecoveryFunc: func(ctx context.Context, _, _ string, _ interface{}, _ map[string]interface{}) error {
		signalled++
		ended = ctx.Err()
		return ended
	}}
	var id string
	svc, repo, card := pendingCard(t, func(*db.TestDB) Signaler { return signals },
		func(repo *db.TestDB) Chats {
			return &hangUpOnceDecided{Chats: chatRows(repo), repo: repo, card: &id, hangUp: hangUp}
		})
	id = card.ID

	_, err := svc.Approve(ctx, connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.NoError(t, err)
	require.Error(t, ctx.Err(), "the client hung up")
	assert.Equal(t, 1, signalled)
	assert.NoError(t, ended, "the signal is sent all the same")
	requireApproved(t, repo, card.ID)
}

// A signal that does not get through in time leaves the decision saved and the
// press successful, before the web app gives up on the call.
func TestApprove_ALateSignalDoesNotFailThePress(t *testing.T) {
	require.Less(t, afterDecisionTimeout, 10*time.Second, "the web app's time for a call")
	defer func(d time.Duration) { afterDecisionTimeout = d }(afterDecisionTimeout)
	afterDecisionTimeout = 200 * time.Millisecond

	signals := &MockSignaler{SaveDecisionFunc: func(ctx context.Context, _ string, save func(context.Context) error) error { return save(ctx) }, SignalWithRecoveryFunc: func(ctx context.Context, _, _ string, _ interface{}, _ map[string]interface{}) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Second):
			t.Error("nothing ended the wait for the signal")
			return nil
		}
	}}
	svc, repo, card := pendingCard(t, func(*db.TestDB) Signaler { return signals }, chatRows)

	_, err := svc.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.NoError(t, err)
	requireApproved(t, repo, card.ID)
}

// awayFrontend is a Temporal server that is away for its first signals.
type awayFrontend struct {
	workflowservice.UnimplementedWorkflowServiceServer
	away, asked atomic.Int32
	got         atomic.Pointer[workflowservice.SignalWorkflowExecutionRequest]
}

func (*awayFrontend) GetSystemInfo(context.Context, *workflowservice.GetSystemInfoRequest) (*workflowservice.GetSystemInfoResponse, error) {
	return &workflowservice.GetSystemInfoResponse{Capabilities: &workflowservice.GetSystemInfoResponse_Capabilities{}}, nil
}

func (f *awayFrontend) SignalWorkflowExecution(_ context.Context, req *workflowservice.SignalWorkflowExecutionRequest) (*workflowservice.SignalWorkflowExecutionResponse, error) {
	if f.asked.Add(1) <= f.away.Load() {
		return nil, status.Error(codes.Unavailable, "away")
	}
	f.got.Store(req)
	return &workflowservice.SignalWorkflowExecutionResponse{}, nil
}

// A Temporal server that is away for a moment gets the signal once it is back:
// the client tries again by itself, which is why nothing here does.
func TestApprove_ABriefTemporalOutageDoesNotLoseTheSignal(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	frontend := &awayFrontend{}
	frontend.away.Store(2)
	srv := grpc.NewServer()
	workflowservice.RegisterWorkflowServiceServer(srv, frontend)
	go func() { _ = srv.Serve(ln) }()
	defer srv.Stop()
	temporalClient, err := client.NewLazyClient(client.Options{HostPort: ln.Addr().String()})
	require.NoError(t, err)
	defer temporalClient.Close()

	svc, repo, card := pendingCard(t, func(repo *db.TestDB) Signaler {
		return workflowpkg.NewPauseService(workflowpkg.PauseServiceDeps{Temporal: temporalClient, Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM())})
	}, chatRows)

	_, err = svc.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: card.ID}))
	require.NoError(t, err)
	require.NotNil(t, frontend.got.Load(), "the signal got through")
	assert.Equal(t, "signal.approval."+card.ID, frontend.got.Load().GetSignalName())
	assert.Equal(t, card.TemporalWorkflowID, frontend.got.Load().GetWorkflowExecution().GetWorkflowId())
	assert.Equal(t, int32(3), frontend.asked.Load())
	requireApproved(t, repo, card.ID)
}
