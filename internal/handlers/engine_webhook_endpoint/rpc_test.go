package engine_webhook_endpoint_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/durationpb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	engine_webhook_endpoint "github.com/reliant-labs/reliant/internal/handlers/engine_webhook_endpoint"
	"github.com/reliant-labs/reliant/internal/webhookout"
	"github.com/reliant-labs/reliant/pkg/config"
)

// orgsFunc is ActingOrgs from a function.
type orgsFunc func(ctx context.Context, userID, requested string) (string, error)

func (f orgsFunc) ActingOrg(ctx context.Context, userID, requested string) (string, error) {
	return f(ctx, userID, requested)
}

// keyOrg is the org resolution of a key acting in org-a: an empty or matching
// org_id is org-a, any other is refused.
var keyOrg = orgsFunc(func(_ context.Context, _, requested string) (string, error) {
	if requested != "" && requested != "org-a" {
		return "", svcerr.PermissionDenied("this credential acts in organization org-a only")
	}
	return "org-a", nil
})

func newService(t *testing.T, w *webhookout.MockService) *engine_webhook_endpoint.Service {
	t.Helper()
	svc, err := engine_webhook_endpoint.New(engine_webhook_endpoint.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: config.Defaults(), Webhooks: w, Orgs: keyOrg,
	})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func userCtx() context.Context { return auth.WithUser(context.Background(), "svc-a", "user", "") }

var (
	created  = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	endpoint = &core.WebhookEndpoint{
		ID: "whe_1", OrgID: "org-a", URL: "https://hooks.example.com/", EventTypes: []core.RunLogEventType{core.RunLogRunCompleted},
		Enabled: false, DisabledReason: core.WebhookDisabledFailing, DisabledAt: &created, CreatedAt: created, UpdatedAt: created,
	}
)

func TestCreateWebhookEndpoint_ActsInTheKeysOrgAndReturnsTheSecretOnce(t *testing.T) {
	t.Parallel()
	w := &webhookout.MockService{}
	var got webhookout.Caller
	var in webhookout.EndpointInput
	w.CreateEndpointFunc = func(_ context.Context, c webhookout.Caller, i webhookout.EndpointInput) (*core.WebhookEndpoint, string, error) {
		got, in = c, i
		return endpoint, "whsec_abc", nil
	}
	svc := newService(t, w)
	resp, err := svc.CreateWebhookEndpoint(userCtx(), connect.NewRequest(&pb.CreateWebhookEndpointRequest{
		Url: "https://hooks.example.com/", EventTypes: []string{"run.completed"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got != (webhookout.Caller{UserID: "svc-a", OrgID: "org-a"}) || in.URL != "https://hooks.example.com/" || len(in.EventTypes) != 1 {
		t.Fatalf("caller %+v, input %+v", got, in)
	}
	ep := resp.Msg.GetEndpoint()
	if resp.Msg.GetSecret() != "whsec_abc" || ep.GetId() != "whe_1" || ep.GetEnabled() ||
		ep.GetDisabledReason() != pb.WebhookEndpointDisabledReason_WEBHOOK_ENDPOINT_DISABLED_REASON_FAILING ||
		ep.GetEventTypes()[0] != "run.completed" || ep.GetDisableTime() == nil {
		t.Fatalf("response = %v", resp.Msg)
	}

	// A key naming another org is refused before webhookout is asked.
	_, err = svc.CreateWebhookEndpoint(userCtx(), connect.NewRequest(&pb.CreateWebhookEndpointRequest{OrgId: "org-b", Url: "https://x.example/"}))
	if svcerr.Code(err) != connect.CodePermissionDenied || w.CallCount("CreateEndpoint") != 1 {
		t.Fatalf("another org = %v (%d calls)", err, w.CallCount("CreateEndpoint"))
	}
}

// Unset fields are left alone; a set, empty event-type filter is "every type".
func TestUpdateWebhookEndpoint_MapsOnlyTheSetFields(t *testing.T) {
	t.Parallel()
	w := &webhookout.MockService{}
	var patch webhookout.EndpointPatch
	w.UpdateEndpointFunc = func(_ context.Context, _ webhookout.Caller, id string, p webhookout.EndpointPatch) (*core.WebhookEndpoint, error) {
		patch = p
		return endpoint, nil
	}
	svc := newService(t, w)
	on := true
	if _, err := svc.UpdateWebhookEndpoint(userCtx(), connect.NewRequest(&pb.UpdateWebhookEndpointRequest{
		EndpointId: "whe_1", Enabled: &on, EventTypes: &pb.EventTypeFilter{},
	})); err != nil {
		t.Fatal(err)
	}
	if patch.URL != nil || patch.Description != nil || patch.Enabled == nil || !*patch.Enabled || patch.EventTypes == nil || len(*patch.EventTypes) != 0 {
		t.Fatalf("patch = %+v", patch)
	}
}

func TestRotateAndDeliveries(t *testing.T) {
	t.Parallel()
	w := &webhookout.MockService{}
	var overlap *time.Duration
	w.RotateSecretFunc = func(_ context.Context, _ webhookout.Caller, _ string, o *time.Duration) (string, time.Time, error) {
		overlap = o
		return "whsec_new", created.Add(time.Hour), nil
	}
	code := 503
	w.ListDeliveriesFunc = func(_ context.Context, _ webhookout.Caller, _ string, f webhookout.DeliveryFilter) (*webhookout.DeliveryPage, error) {
		if f.Status != core.WebhookDeliveryFailed || f.PageSize != 5 {
			t.Errorf("filter = %+v", f)
		}
		return &webhookout.DeliveryPage{NextPageToken: "next", Deliveries: []webhookout.Delivery{{
			WebhookDelivery: &core.WebhookDelivery{ID: "whd-1", EndpointID: "whe_1", RunID: "run-1", Seq: 4, EventType: core.RunLogRunFailed, Status: core.WebhookDeliveryFailed, Attempts: 2, CreatedAt: created},
			MessageID:       "msg_x",
			Attempts:        []core.WebhookDeliveryAttempt{{Attempt: 2, AttemptedAt: created, StatusCode: &code, LatencyMs: 40, Error: "the endpoint answered 503"}, {Attempt: 1, AttemptedAt: created}},
		}}}, nil
	}
	svc := newService(t, w)

	rot, err := svc.RotateWebhookEndpointSecret(userCtx(), connect.NewRequest(&pb.RotateWebhookEndpointSecretRequest{
		EndpointId: "whe_1", Overlap: durationpb.New(0),
	}))
	if err != nil || rot.Msg.GetSecret() != "whsec_new" || overlap == nil || *overlap != 0 {
		t.Fatalf("rotate = %v, %v; overlap %v", rot, err, overlap)
	}
	if _, err := svc.RotateWebhookEndpointSecret(userCtx(), connect.NewRequest(&pb.RotateWebhookEndpointSecretRequest{EndpointId: "whe_1"})); err != nil || overlap != nil {
		t.Fatalf("an unset overlap = %v, passed %v; want nil (the default)", err, overlap)
	}

	list, err := svc.ListWebhookDeliveries(userCtx(), connect.NewRequest(&pb.ListWebhookDeliveriesRequest{
		EndpointId: "whe_1", Status: pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_FAILED, PageSize: 5,
	}))
	if err != nil {
		t.Fatal(err)
	}
	d := list.Msg.GetDeliveries()[0]
	if list.Msg.GetNextPageToken() != "next" || d.GetMessageId() != "msg_x" || d.GetStatus() != pb.WebhookDeliveryStatus_WEBHOOK_DELIVERY_STATUS_FAILED ||
		d.GetAttemptCount() != 2 || len(d.GetAttempts()) != 2 || d.GetAttempts()[0].GetStatusCode() != 503 || d.GetAttempts()[1].StatusCode != nil {
		t.Fatalf("deliveries = %v", list.Msg)
	}
}

func TestErrorsCrossTheBoundary(t *testing.T) {
	t.Parallel()
	w := &webhookout.MockService{}
	w.RedeliverFunc = func(context.Context, webhookout.Caller, string) (*core.WebhookDelivery, error) {
		return nil, svcerr.NotFound("webhook delivery")
	}
	w.DeleteEndpointFunc = func(context.Context, webhookout.Caller, string) error { return nil }
	svc := newService(t, w)
	if _, err := svc.RedeliverWebhookDelivery(userCtx(), connect.NewRequest(&pb.RedeliverWebhookDeliveryRequest{DeliveryId: "whd-x"})); svcerr.Code(err) != connect.CodeNotFound {
		t.Fatalf("redeliver = %v, want NotFound", err)
	}
	if _, err := svc.DeleteWebhookEndpoint(userCtx(), connect.NewRequest(&pb.DeleteWebhookEndpointRequest{EndpointId: "whe_1"})); err != nil {
		t.Fatal(err)
	}
}
