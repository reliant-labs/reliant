// Copyright (c) 2026 Reliant Labs

package app

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	natstest "github.com/nats-io/nats-server/v2/test"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/graphkit"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/types/known/timestamppb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	enginev1 "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	webhookdelivery "github.com/reliant-labs/reliant/internal/webhookout/delivery"
	"github.com/reliant-labs/reliant/internal/webhookout/signing"
)

// engineE2EWorkflow is a published workflow with no machine and no model: one
// approval, then the run is over.
const engineE2EWorkflow = `name: e2e-approve
entry: [confirm]
nodes:
  - id: confirm
    type: approval
    args:
      title: Ship it?
      timeout: 1h
`

// TestEngineSlice1EndToEnd proves Reliant Engine slice 1's exit criteria in
// one process, through real Connect requests carrying `Authorization: Bearer
// rlat_...` through the real auth interceptor:
//
//  1. an app key (a service account's key) publishes a workflow and starts a
//     no-machine run for end user U;
//  2. the run's events stream (run.started, approval.requested, ...,
//     run.completed) and a registered webhook endpoint receives
//     Standard-Webhooks-signed deliveries that verify with its secret;
//  3. the app key's Decide is refused (end_user_session_required) and U's
//     session token decides the approval;
//  4. the run completes, the node execution reported to control-plane carries
//     U's end-user id and the app's id, and GetUsage(END_USER) attributes the
//     cost to U;
//  5. end user V's session token cannot see U's run.
//
// REAL: Postgres (storetest), the app.Graph (every handler and provider the
// api-server builds, the user auth chain, the token authority and org/entitlement
// resolution over accesstokenclient, the run launcher), a Temporal dev server,
// an embedded NATS, the production Temporal worker (Graph.TemporalWorker: real
// DynamicWorkflow, real activities, the real engineNodeReporter and
// engineSwitch), the webhook relay, delivery workflow and delivery activities,
// the signing, and the run event log projection.
//
// FAKED: control-plane, as one HTTP server speaking its JSON wire for
// AccessTokenInternalService and EngineMeteringInternalService (engine_e2e_cp_test.go);
// the webhook delivery workflow runs on a test-registered worker on its own
// task queue (the production worker's delivery activities send through
// netguard.New, which refuses the loopback receiver by design) and its
// sender is an http.Client trusting the receiver's certificate, dialing it
// over netguardtest's Unix socket; the receiver's URL is a .invalid host
// (the endpoint URL check treats an unresolvable host as allowed, and the
// sender maps every dial to the receiver).
//
// NOT COVERED: LLM-calling nodes and tools (the workflow has none), a machine
// (daemon) run, the production worker's own webhook activity registration, a
// real control-plane (its token exchange, rates and wallet), REST/SSE.
func TestEngineSlice1EndToEnd(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server, NATS, Postgres, the full api graph and the production worker, and runs an Engine run end to end")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	// Process-wide state the graph installs; restored so later tests in this
	// package see none of it.
	t.Cleanup(func() {
		authz.SetProcessMembership(nil)
		orgpolicy.SetProcessResolver(nil)
		drivers.InitializeOrgMembership(nil)
	})

	cp := newEngineFakeCP(t)
	appKey := cp.mintAppKey()

	natsOpts := natstest.DefaultTestOptions
	natsOpts.Port = -1
	natsOpts.JetStream = true
	natsOpts.StoreDir = t.TempDir()
	natsSrv := natstest.RunServer(&natsOpts)
	t.Cleanup(natsSrv.Shutdown)
	require.True(t, natsSrv.ReadyForConnections(5*time.Second))

	const namespace = "reliant-engine-e2e"
	devOpts := testsuite.DevServerOptions{LogLevel: "never", ClientOptions: &client.Options{Namespace: namespace}}
	if path, err := exec.LookPath("temporal"); err == nil {
		devOpts.ExistingPath = path
	}
	startCtx, startCancel := context.WithTimeout(ctx, 2*time.Minute)
	dev, err := testsuite.StartDevServer(startCtx, devOpts)
	startCancel()
	require.NoError(t, err, "start Temporal dev server")
	t.Cleanup(func() { _ = dev.Stop() })
	host, portStr, err := net.SplitHostPort(dev.FrontendHostPort())
	require.NoError(t, err)
	port, err := strconv.Atoi(portStr)
	require.NoError(t, err)

	env := storetest.New(t)
	g := &Graph{
		Ctx: ctx, Cfg: &config.Config{}, Log: slog.Default(),
		ServerProcessConfig: &config.ServerProcessConfig{
			DataDir:      t.TempDir(),
			Analytics:    &configv1.AnalyticsConfig{Disabled: true},
			Tls:          &configv1.ServerTLSConfig{Disable: true},
			Network:      &configv1.NetworkConfig{},
			ControlPlane: &configv1.ControlPlaneConfig{Url: cp.URL(), InternalServiceSecret: "e2e-internal-secret"},
			Integrations: &configv1.IntegrationsConfig{VaultKey: "v1:c3VyZmFjZS12YXVsdC1rZXktMzItYnl0ZXMtbG9uZyE="},
			Temporal:     &configv1.TemporalConfig{Host: host, Port: int32(port), Namespace: namespace},
			Nats:         &configv1.NatsConfig{Url: natsSrv.ClientURL()},
		},
		ApiServerConfig: &config.ApiServerConfig{AuthMode: auth.ModeAPIKey, AuthApiKey: "e2e-shared-key", BindAddress: "127.0.0.1"},
		WorkerConfig:    &config.WorkerConfig{},
		DatabaseConfig: &config.DatabaseConfig{
			DatabaseDriver: "postgres", DatabaseUrl: env.DSN,
			DbMaxOpenConns: 8, DbMaxIdleConns: 2, DbSchemaWaitSeconds: 5,
		},
	}
	var prodWorks interface {
		Run(context.Context) error
		Drain(context.Context) error
		Ready(context.Context) error
	}
	require.NoError(t, graphkit.Catch(func() {
		g.APIListener()
		prodWorks = g.TemporalWorker()
	}), "the api graph and the production worker build over the real providers")
	t.Cleanup(func() {
		_ = g.TemporalClient().Close(context.Background())
		_ = g.NATSConn().Close(context.Background())
		_ = g.DBPools().Close(context.Background())
	})

	// The api-server.
	api := g.APIListener()
	require.NoError(t, api.Listen(ctx))
	apiDone := make(chan error, 1)
	go func() { apiDone <- api.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		<-apiDone
	})
	baseURL := "http://" + api.Addr().String()

	// The production worker.
	workerDone := make(chan error, 1)
	go func() { workerDone <- prodWorks.Run(ctx) }()
	t.Cleanup(func() {
		drainCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		_ = prodWorks.Drain(drainCtx)
		<-workerDone
	})
	testkit.Eventually(t, "the production worker polls", func() bool { return prodWorks.Ready(ctx) == nil }, testkit.Within(time.Minute))

	// The webhook receiver and its delivery worker.
	rx := newEngineWebhookReceiver(t)
	webhookClient, err := temporal.NewExternalClient(ctx, temporal.ExternalClientConfig{Host: host, Port: port, Namespace: namespace})
	require.NoError(t, err)
	t.Cleanup(webhookClient.Close)
	const webhookQueue = "e2e-webhook-deliveries"
	deliveries, err := webhookdelivery.NewActivities(webhookdelivery.ActivityDeps{
		Endpoints:  store.NewWebhookEndpointExtStore(env.ORM),
		Secrets:    store.NewWebhookEndpointSecretExtStore(env.ORM),
		Deliveries: store.NewWebhookDeliveryExtStore(env.ORM),
		Events:     store.NewRunEventLogExtStore(env.ORM),
		Vault:      g.Vault(),
		Sender:     rx.sender(),
		Now:        func() time.Time { return engineE2EClock },
	})
	require.NoError(t, err)
	hookWorker := worker.New(webhookClient, webhookQueue, temporaltest.WorkerOptions(worker.Options{}))
	hookWorker.RegisterWorkflowWithOptions(webhookdelivery.DeliveryWorkflow, workflow.RegisterOptions{Name: webhookdelivery.WorkflowName})
	hookWorker.RegisterActivityWithOptions(deliveries.Attempt, activity.RegisterOptions{Name: webhookdelivery.AttemptActivityName})
	hookWorker.RegisterActivityWithOptions(deliveries.Settle, activity.RegisterOptions{Name: webhookdelivery.SettleActivityName})
	require.NoError(t, hookWorker.Start())
	t.Cleanup(hookWorker.Stop)
	relay := webhookdelivery.NewRelay(store.NewWebhookOutboxExtStore(env.ORM), store.NewWebhookEndpointExtStore(env.ORM),
		store.NewWebhookDeliveryExtStore(env.ORM), webhookClient, webhookQueue)
	relay.Interval = 100 * time.Millisecond
	go func() { _ = relay.Run(ctx) }()

	app := newEngineClients(baseURL, appKey)

	// 1. The app key publishes a workflow, registers a webhook endpoint, and
	// starts a no-machine run for end user U.
	published, err := app.workflows.PublishWorkflow(ctx, connect.NewRequest(&enginev1.PublishWorkflowRequest{
		Name: "e2e-approve",
		Bundle: &enginev1.WorkflowBundle{Workflows: []*enginev1.WorkflowFile{
			{Path: "e2e-approve.yaml", Content: engineE2EWorkflow},
		}},
	}))
	require.NoError(t, err, "an app key publishes a workflow")
	require.Equal(t, int32(1), published.Msg.GetVersion().GetVersion())
	require.Empty(t, published.Msg.GetVersion().GetRequiresMachine(), "the workflow needs no machine")

	endpoint, err := app.webhooks.CreateWebhookEndpoint(ctx, connect.NewRequest(&enginev1.CreateWebhookEndpointRequest{
		Url: rx.URL,
	}))
	require.NoError(t, err, "an app key registers a webhook endpoint")
	secretKey, err := signing.DecodeSecret(endpoint.Msg.GetSecret())
	require.NoError(t, err, "the endpoint's secret is a Standard Webhooks secret, shown once")
	rx.secret = secretKey

	u, err := app.endUsers.UpsertEndUser(ctx, connect.NewRequest(&enginev1.UpsertEndUserRequest{ExternalId: "U"}))
	require.NoError(t, err)
	v, err := app.endUsers.UpsertEndUser(ctx, connect.NewRequest(&enginev1.UpsertEndUserRequest{ExternalId: "V"}))
	require.NoError(t, err)
	uID, vID := u.Msg.GetEndUser().GetId(), v.Msg.GetEndUser().GetId()
	require.NotEmpty(t, uID)
	require.NotEqual(t, uID, vID)

	started, err := app.runs.StartRun(ctx, connect.NewRequest(&enginev1.StartRunRequest{
		Workflow: "e2e-approve",
		EndUser:  "U",
		Compute:  &enginev1.Compute{Target: &enginev1.Compute_NoMachine{NoMachine: true}},
	}))
	require.NoError(t, err, "an app key starts a no-machine run for U")
	runID := started.Msg.GetRun().GetId()
	require.NotEmpty(t, runID)
	require.Equal(t, "U", started.Msg.GetRun().GetEndUser())

	// 2. The run's events stream.
	events := newEngineEventCollector(t, ctx, app.runs, runID)

	// 3. The run asks for an approval. The app key may not decide it; U's
	// session token may.
	var approvalID string
	testkit.Eventually(t, "the run waits on an approval", func() bool {
		pending, err := app.approvals.ListPending(ctx, connect.NewRequest(&enginev1.ListPendingRequest{RunId: &runID}))
		if err != nil || len(pending.Msg.GetItems()) == 0 {
			return false
		}
		approvalID = pending.Msg.GetItems()[0].GetApproval().GetApprovalId()
		return approvalID != ""
	}, testkit.Within(time.Minute))

	_, err = app.approvals.Decide(ctx, connect.NewRequest(&enginev1.DecideRequest{
		ApprovalId: approvalID, Decision: enginev1.Decision_DECISION_APPROVE,
	}))
	require.Error(t, err, "the app key never decides its own run's approval")
	require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "got %v", err)
	require.Equal(t, auth.ReasonEndUserSessionRequired, svcerr.MetaOf(err).Get(svcerr.ReasonHeader))

	uToken := app.sessionToken(t, ctx, "U")
	uClients := newEngineClients(baseURL, uToken)
	vToken := app.sessionToken(t, ctx, "V")
	vClients := newEngineClients(baseURL, vToken)

	decided, err := uClients.approvals.Decide(ctx, connect.NewRequest(&enginev1.DecideRequest{
		ApprovalId: approvalID, Decision: enginev1.Decision_DECISION_APPROVE,
	}))
	require.NoError(t, err, "U's session token decides U's approval")
	require.False(t, decided.Msg.GetReplayed())

	// V's token cannot decide U's approval either.
	_, err = vClients.approvals.Decide(ctx, connect.NewRequest(&enginev1.DecideRequest{
		ApprovalId: approvalID, Decision: enginev1.Decision_DECISION_DENY,
	}))
	require.Error(t, err, "V decides nothing of U's")

	// 4. The run completes.
	testkit.Eventually(t, "the run completes", func() bool {
		got, err := app.runs.GetRun(ctx, connect.NewRequest(&enginev1.GetRunRequest{RunId: runID}))
		return err == nil && got.Msg.GetRun().GetStatus() == enginev1.RunStatus_RUN_STATUS_COMPLETED
	}, testkit.Within(time.Minute))

	streamed := events.wait(t)
	types := make([]string, len(streamed))
	for i, e := range streamed {
		types[i] = e.GetType()
		require.Equal(t, runID, e.GetRunId())
		if i > 0 {
			require.Greater(t, e.GetSeq(), streamed[i-1].GetSeq(), "seqs only grow")
		}
	}
	require.Subset(t, types, []string{
		string(core.RunLogRunStarted), string(core.RunLogApprovalRequested), string(core.RunLogRunCompleted),
	}, "the stream carries the run's lifecycle")
	require.Less(t, indexOf(types, string(core.RunLogRunStarted)), indexOf(types, string(core.RunLogApprovalRequested)))
	require.Less(t, indexOf(types, string(core.RunLogApprovalRequested)), indexOf(types, string(core.RunLogRunCompleted)))
	require.Equal(t, string(core.RunLogRunCompleted), types[len(types)-1], "the stream ends on the terminal event")

	// 2 (cont.). Every streamed event reached the webhook, signed, in a body
	// that verifies with the endpoint's secret.
	wantSeqs := make([]int64, len(streamed))
	for i, e := range streamed {
		wantSeqs[i] = e.GetSeq()
	}
	testkit.Eventually(t, "every event is delivered to the webhook", func() bool { return rx.hasSeqs(wantSeqs) }, testkit.Within(time.Minute))
	for _, d := range rx.snapshot() {
		require.NoError(t, d.verifyErr, "delivery %s of %s verifies with the endpoint's secret", d.msgID, d.eventType)
		require.Equal(t, runID, d.runID)
	}
	testkit.Eventually(t, "the deliveries are logged as succeeded", func() bool {
		list, err := app.webhooks.ListWebhookDeliveries(ctx, connect.NewRequest(&enginev1.ListWebhookDeliveriesRequest{EndpointId: endpoint.Msg.GetEndpoint().GetId()}))
		if err != nil || len(list.Msg.GetDeliveries()) < len(wantSeqs) {
			return false
		}
		for _, d := range list.Msg.GetDeliveries() {
			if d.GetStatus() != enginev1.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_SUCCEEDED {
				return false
			}
		}
		return true
	}, testkit.Within(time.Minute))

	// 4 (cont.). The approval's node execution was reported to control-plane
	// with U and the app; the usage read attributes its cost to U.
	var reports []engineNodeReport
	testkit.Eventually(t, "the approval's node execution is reported", func() bool {
		reports = cp.Reports()
		return len(reports) > 0
	}, testkit.Within(time.Minute))
	require.Len(t, reports, 1, "an approval-only run reports exactly its approval")
	require.Equal(t, runID, reports[0].RunID, "the report names the Engine run")
	require.True(t, strings.HasSuffix(reports[0].NodeID, "/confirm"), "the node id ends in the node: %q", reports[0].NodeID)
	require.Equal(t, "approval", reports[0].NodeType)
	require.Equal(t, engineE2EOrg, reports[0].OrgID)
	require.Equal(t, uID, reports[0].EndUserID, "the node execution is attributed to end user U")
	require.Equal(t, engineE2EAppUser, reports[0].EngineAppID, "and to the app that started the run")

	window := func() (*timestamppb.Timestamp, *timestamppb.Timestamp) {
		return timestamppb.New(engineE2EClock.Add(-24 * time.Hour)), timestamppb.New(engineE2EClock.Add(24 * time.Hour))
	}
	start, end := window()
	usage, err := app.usage.GetUsage(ctx, connect.NewRequest(&enginev1.GetUsageRequest{
		GroupBy:   []enginev1.UsageGroupBy{enginev1.UsageGroupBy_USAGE_GROUP_BY_END_USER},
		StartTime: start, EndTime: end,
	}))
	require.NoError(t, err, "the app key reads usage")
	require.Len(t, usage.Msg.GetRows(), 1)
	row := usage.Msg.GetRows()[0]
	require.Equal(t, uID, row.GetEndUser(), "the cost is U's")
	require.Equal(t, int64(1), row.GetNodeExecutions())
	require.Equal(t, int64(engineE2ENodeCharge), row.GetTotalCostUsdNanos())
	require.Zero(t, usage.Msg.GetRows()[0].GetEngineAppId(), "only the requested dimension is set")

	byApp, err := app.usage.GetUsage(ctx, connect.NewRequest(&enginev1.GetUsageRequest{
		GroupBy:   []enginev1.UsageGroupBy{enginev1.UsageGroupBy_USAGE_GROUP_BY_ENGINE_APP},
		StartTime: start, EndTime: end,
	}))
	require.NoError(t, err)
	require.Len(t, byApp.Msg.GetRows(), 1)
	require.Equal(t, engineE2EAppUser, byApp.Msg.GetRows()[0].GetEngineAppId(), "the cost is the app's")

	// U's own session sees its run, completed.
	own, err := uClients.runs.GetRun(ctx, connect.NewRequest(&enginev1.GetRunRequest{RunId: runID}))
	require.NoError(t, err, "U's session token reads U's run")
	require.Equal(t, enginev1.RunStatus_RUN_STATUS_COMPLETED, own.Msg.GetRun().GetStatus())

	// 5. V's session token cannot see U's run.
	_, err = vClients.runs.GetRun(ctx, connect.NewRequest(&enginev1.GetRunRequest{RunId: runID}))
	require.Error(t, err)
	require.Equal(t, connect.CodeNotFound, svcerr.Code(err), "V cannot read U's run: %v", err)
	listed, err := vClients.runs.ListRuns(ctx, connect.NewRequest(&enginev1.ListRunsRequest{}))
	require.NoError(t, err)
	require.Empty(t, listed.Msg.GetRuns(), "V lists no runs")
	vStream, err := vClients.runs.StreamRunEvents(ctx, connect.NewRequest(&enginev1.StreamRunEventsRequest{RunId: runID}))
	if err == nil {
		for vStream.Receive() {
			t.Fatalf("V's stream of U's run delivered %v", vStream.Msg())
		}
		err = vStream.Err()
		_ = vStream.Close()
	}
	require.Error(t, err, "V cannot stream U's run")
	require.Contains(t, []connect.Code{connect.CodeNotFound, connect.CodePermissionDenied}, svcerr.Code(err), "got %v", err)
	vPending, err := vClients.approvals.ListPending(ctx, connect.NewRequest(&enginev1.ListPendingRequest{}))
	require.NoError(t, err)
	require.Empty(t, vPending.Msg.GetItems(), "V is waiting on nothing")

	require.Empty(t, cp.Unknown(), "the fake control plane was asked nothing it does not speak")
}

func indexOf(s []string, v string) int {
	for i, x := range s {
		if x == v {
			return i
		}
	}
	return -1
}

// engineClients are the Engine services' Connect clients with one bearer
// token.
type engineClients struct {
	runs      enginev1connect.EngineRunServiceClient
	workflows enginev1connect.EngineWorkflowServiceClient
	endUsers  enginev1connect.EngineEndUserServiceClient
	approvals enginev1connect.EngineApprovalServiceClient
	webhooks  enginev1connect.EngineWebhookEndpointServiceClient
	usage     enginev1connect.EngineUsageServiceClient
}

type bearerTransport struct {
	base  http.RoundTripper
	token string
}

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func newEngineClients(baseURL, token string) *engineClients {
	hc := &http.Client{Transport: bearerTransport{base: h2c().Transport, token: token}}
	return &engineClients{
		runs:      enginev1connect.NewEngineRunServiceClient(hc, baseURL),
		workflows: enginev1connect.NewEngineWorkflowServiceClient(hc, baseURL),
		endUsers:  enginev1connect.NewEngineEndUserServiceClient(hc, baseURL),
		approvals: enginev1connect.NewEngineApprovalServiceClient(hc, baseURL),
		webhooks:  enginev1connect.NewEngineWebhookEndpointServiceClient(hc, baseURL),
		usage:     enginev1connect.NewEngineUsageServiceClient(hc, baseURL),
	}
}

// sessionToken mints an end-user session token for the app's end user ext.
func (c *engineClients) sessionToken(t *testing.T, ctx context.Context, ext string) string {
	t.Helper()
	resp, err := c.endUsers.CreateSessionToken(ctx, connect.NewRequest(&enginev1.CreateSessionTokenRequest{
		EndUser: &enginev1.CreateSessionTokenRequest_ExternalId{ExternalId: ext},
		Scopes:  []string{string(fat.ScopeRunsRead), string(fat.ScopeApprovalsDecide)},
	}))
	require.NoError(t, err, "the app key mints end user %s's session token", ext)
	require.True(t, fat.HasFormat(resp.Msg.GetToken()))
	return resp.Msg.GetToken()
}

// engineEventCollector follows a run's StreamRunEvents from its start until
// the stream ends.
type engineEventCollector struct {
	mu     sync.Mutex
	events []*enginev1.RunEvent
	done   chan error
}

func newEngineEventCollector(t *testing.T, ctx context.Context, runs enginev1connect.EngineRunServiceClient, runID string) *engineEventCollector {
	t.Helper()
	c := &engineEventCollector{done: make(chan error, 1)}
	stream, err := runs.StreamRunEvents(ctx, connect.NewRequest(&enginev1.StreamRunEventsRequest{RunId: runID}))
	require.NoError(t, err, "an app key streams its run's events")
	go func() {
		defer stream.Close()
		for stream.Receive() {
			if e := stream.Msg().GetEvent(); e != nil {
				c.mu.Lock()
				c.events = append(c.events, e)
				c.mu.Unlock()
			}
		}
		c.done <- stream.Err()
	}()
	return c
}

// wait is every event of the run, once its stream has ended on the terminal
// event.
func (c *engineEventCollector) wait(t *testing.T) []*enginev1.RunEvent {
	t.Helper()
	err := testkit.Receive(t, "the event stream ends on the run's terminal event", c.done, testkit.Within(time.Minute))
	require.NoError(t, err)
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*enginev1.RunEvent(nil), c.events...)
}

// engineWebhookReceiver is the customer's endpoint: an HTTPS server that
// verifies each delivery's Standard Webhooks signature and records it.
type engineWebhookReceiver struct {
	URL    string
	secret []byte
	pool   *x509.CertPool
	addr   string

	mu         sync.Mutex
	deliveries []engineDelivery
}

type engineDelivery struct {
	msgID, eventType, runID string
	seq                     int64
	verifyErr               error
}

func newEngineWebhookReceiver(t *testing.T) *engineWebhookReceiver {
	t.Helper()
	rx := &engineWebhookReceiver{}
	srv := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		rx.mu.Lock()
		defer rx.mu.Unlock()
		d := engineDelivery{msgID: r.Header.Get(signing.HeaderID)}
		d.verifyErr = signing.Verify(rx.secret, r.Header, body, engineE2EClock, 5*time.Minute)
		if env, err := decodeEngineEnvelope(body); err == nil {
			d.eventType, d.runID, d.seq = env.Type, env.Data.RunID, env.Data.Seq
		}
		rx.deliveries = append(rx.deliveries, d)
		w.WriteHeader(http.StatusNoContent)
	}))
	rx.pool = x509.NewCertPool()
	rx.pool.AddCert(srv.Certificate())
	rx.addr = srv.Listener.Addr().String()
	// An unresolvable host passes the endpoint URL check (a name that cannot
	// be dialed cannot reach a private address); the sender maps it to srv.
	rx.URL = "https://hooks.e2e.invalid:" + portOf(rx.addr) + "/hook"
	return rx
}

func portOf(addr string) string {
	_, p, _ := net.SplitHostPort(addr)
	return p
}

// sender is delivery's Sender: an HTTPS client that trusts the receiver's
// certificate and dials the receiver whatever the URL's host is.
func (rx *engineWebhookReceiver) sender() webhookdelivery.Sender {
	hc := &http.Client{
		Timeout: 15 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return netguardtest.Dial(ctx, "tcp", rx.addr)
			},
			TLSClientConfig: &tls.Config{RootCAs: rx.pool, ServerName: "example.com", MinVersion: tls.VersionTLS12},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return senderFunc(func(ctx context.Context, url string, header http.Header, body []byte) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		for k, vs := range header {
			for _, v := range vs {
				req.Header.Add(k, v)
			}
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return 0, err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, nil
	})
}

type senderFunc func(ctx context.Context, url string, header http.Header, body []byte) (int, error)

func (f senderFunc) Post(ctx context.Context, url string, header http.Header, body []byte) (int, error) {
	return f(ctx, url, header, body)
}

func (rx *engineWebhookReceiver) snapshot() []engineDelivery {
	rx.mu.Lock()
	defer rx.mu.Unlock()
	return append([]engineDelivery(nil), rx.deliveries...)
}

func (rx *engineWebhookReceiver) hasSeqs(seqs []int64) bool {
	got := map[int64]bool{}
	for _, d := range rx.snapshot() {
		got[d.seq] = true
	}
	for _, s := range seqs {
		if !got[s] {
			return false
		}
	}
	return true
}

func decodeEngineEnvelope(body []byte) (webhookdelivery.Envelope, error) {
	var env webhookdelivery.Envelope
	err := json.Unmarshal(body, &env)
	return env, err
}
