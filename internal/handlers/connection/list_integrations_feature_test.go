package connection_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/featuregate"
	connection "github.com/reliant-labs/reliant/internal/handlers/connection"
)

// An integration gated behind a feature (IntegrationManifest.feature) is
// listed only to a caller entitled to it: in the org the request names, else
// in any org of theirs. No gate, a refusal or an error hides it.
func TestListIntegrations_FeatureGated(t *testing.T) {
	t.Parallel()

	list := func() []connections.Integration {
		return []connections.Integration{{ID: "github", DisplayName: "GitHub"}, {ID: "ads", DisplayName: "Ads", Feature: "gtm"}}
	}
	gate := &featuregate.MockGate{
		AllowedFunc: func(_ context.Context, f featuregate.Feature, _, orgID string) (bool, error) {
			if orgID == "org-broken" {
				return true, errors.New("membership outage")
			}
			return f == featuregate.GTM && orgID == "org-gtm", nil
		},
		AllowedForUserFunc: func(_ context.Context, f featuregate.Feature, _ string) (bool, error) {
			return f == featuregate.GTM, nil
		},
	}
	withGate := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Chats: &connection.StubChats{}, Connections: &connection.StubConnections{ListIntegrationsFunc: list, OrgIntegrationPoliciesFunc: func(context.Context, string, string, []string) (map[string]connections.IntegrationPolicy, error) {
			return nil, nil
		}},
		Gate: gate,
	}))
	noGate := connection.NewTestConnection(t, connection.WithConnectionDeps(connection.Deps{
		Logger: slog.Default(), Config: &config.Config{},
		Chats: &connection.StubChats{}, Connections: &connection.StubConnections{ListIntegrationsFunc: list},
	}))

	ids := func(resp *connect.Response[pb.ListIntegrationsResponse]) []string {
		var out []string
		for _, i := range resp.Msg.GetIntegrations() {
			out = append(out, i.GetId())
		}
		return out
	}
	want := func(expected ...string) func(*testing.T, *connect.Response[pb.ListIntegrationsResponse]) {
		return func(t *testing.T, resp *connect.Response[pb.ListIntegrationsResponse]) {
			got := ids(resp)
			if len(got) != len(expected) {
				t.Fatalf("integrations = %v, want %v", got, expected)
			}
			for i := range got {
				if got[i] != expected[i] {
					t.Fatalf("integrations = %v, want %v", got, expected)
				}
			}
		}
	}
	org := func(id string) *string { return &id }

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListIntegrationsRequest, pb.ListIntegrationsResponse]{
		{Name: "entitled in some org", Req: connect.NewRequest(&pb.ListIntegrationsRequest{}), Ctx: connection.AuthedContext(t), Check: want("github", "ads")},
		{Name: "entitled in the named org", Req: connect.NewRequest(&pb.ListIntegrationsRequest{OrgId: org("org-gtm")}), Ctx: connection.AuthedContext(t), Check: want("github", "ads")},
		{Name: "not entitled in the named org", Req: connect.NewRequest(&pb.ListIntegrationsRequest{OrgId: org("org-other")}), Ctx: connection.AuthedContext(t), Check: want("github")},
		{Name: "an error hides it", Req: connect.NewRequest(&pb.ListIntegrationsRequest{OrgId: org("org-broken")}), Ctx: connection.AuthedContext(t), Check: want("github")},
	}, withGate.ListIntegrations)

	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListIntegrationsRequest, pb.ListIntegrationsResponse]{
		{Name: "no gate hides it", Req: connect.NewRequest(&pb.ListIntegrationsRequest{}), Ctx: connection.AuthedContext(t), Check: want("github")},
	}, noGate.ListIntegrations)
}
