// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

// fakeTriggerConnections is the ConnectionService read behind `trigger get`'s
// Connection line.
type fakeTriggerConnections struct {
	reliantv1connect.UnimplementedConnectionServiceHandler
	conns []*reliantv1.Connection
}

func (f *fakeTriggerConnections) GetConnection(_ context.Context, r *connect.Request[reliantv1.GetConnectionRequest]) (*connect.Response[reliantv1.GetConnectionResponse], error) {
	for _, c := range f.conns {
		if c.GetId() != r.Msg.GetId() {
			continue
		}
		// An org's connection is read only as the org's.
		if c.GetOwnerKind() == reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_ORG && c.GetOrgId() != r.Msg.GetOwnerOrgId() {
			break
		}
		return connect.NewResponse(&reliantv1.GetConnectionResponse{Connection: c}), nil
	}
	return nil, connect.NewError(connect.CodeNotFound, assertNotFound{})
}

// oneTriggerService serves GetTrigger/ListTriggers for one trigger.
type oneTriggerService struct {
	reliantv1connect.UnimplementedTriggerServiceHandler
	trigger *reliantv1.Trigger
}

func (f *oneTriggerService) GetTrigger(_ context.Context, r *connect.Request[reliantv1.GetTriggerRequest]) (*connect.Response[reliantv1.GetTriggerResponse], error) {
	if r.Msg.GetId() != f.trigger.GetId() {
		return nil, connect.NewError(connect.CodeNotFound, assertNotFound{})
	}
	return connect.NewResponse(&reliantv1.GetTriggerResponse{Trigger: f.trigger}), nil
}

func (f *oneTriggerService) ListTriggers(context.Context, *connect.Request[reliantv1.ListTriggersRequest]) (*connect.Response[reliantv1.ListTriggersResponse], error) {
	return connect.NewResponse(&reliantv1.ListTriggersResponse{Triggers: []*reliantv1.Trigger{f.trigger}}), nil
}

func newTriggerConnectionServer(t *testing.T, trigger *reliantv1.Trigger) {
	t.Helper()
	cliconntest.Isolate(t)
	fake := &fakeTriggerConnections{conns: []*reliantv1.Connection{
		{Id: "conn-gh", IntegrationId: "github", Name: "work", AccountLabel: "octocat", IsDefault: true,
			Status: reliantv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE, OwnerKind: reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_USER},
		{Id: "conn-slack", IntegrationId: "slack", Name: "acme-slack", AccountLabel: "acme",
			Status: reliantv1.ConnectionStatus_CONNECTION_STATUS_NEEDS_REAUTH, StatusReason: "invalid_grant"},
		{Id: "conn-org", IntegrationId: "slack", Name: "acme bot", AccountLabel: "acme-bot",
			Status: reliantv1.ConnectionStatus_CONNECTION_STATUS_ACTIVE, OwnerKind: reliantv1.ConnectionOwnerKind_CONNECTION_OWNER_KIND_ORG, OrgId: "org-1"},
	}}
	mux := http.NewServeMux()
	p, h := reliantv1connect.NewConnectionServiceHandler(fake)
	mux.Handle(p, h)
	p, h = reliantv1connect.NewTriggerServiceHandler(&oneTriggerService{trigger: trigger})
	mux.Handle(p, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
}

// `trigger get` names the connection an integration activation acts
// through, read from the server: the account, its name and id, and an org
// connection read as the org's.
func TestTriggerGetNamesTheConnection(t *testing.T) {
	connID := "conn-gh"
	trig := &reliantv1.Trigger{Id: "trg-1", Name: "pr-review · opened", ProjectId: "p", Enabled: true, ConnectionId: &connID,
		ActingIdentity: reliantv1.ActingIdentity_ACTING_IDENTITY_APP,
		Source:         &reliantv1.Trigger_Integration{Integration: &reliantv1.IntegrationSource{Integration: "github"}}}
	newTriggerConnectionServer(t, trig)

	stdout, stderr, err := execute(t, "trigger", "get", "trg-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `Connection: +github · octocat \("work"\) conn-gh\n`, stdout)
	assert.Regexp(t, `Acting as: +app \(the Reliant GitHub App's bot\)`, stdout)

	orgConn, org := "conn-org", "org-1"
	trig.ConnectionId, trig.OrgId = &orgConn, &org
	stdout, stderr, err = execute(t, "trigger", "get", "trg-1")
	require.NoError(t, err, stderr)
	assert.Contains(t, stdout, `slack · acme-bot ("acme bot") conn-org, the organization's`)

	gone := "conn-deleted"
	trig.ConnectionId = &gone
	stdout, stderr, err = execute(t, "trigger", "get", "trg-1")
	require.NoError(t, err, stderr)
	assert.Regexp(t, `Connection: +conn-deleted\n`, stdout, "a connection that does not read degrades to its id")
}

func TestTriggerConnectionLabelWithoutARow(t *testing.T) {
	gh := &reliantv1.Trigger_Integration{Integration: &reliantv1.IntegrationSource{Integration: "github"}}
	assert.Empty(t, triggerConnectionLabel(&reliantv1.Trigger{}, nil), "a schedule has no connection")
	assert.Equal(t, "none bound: github events reach it through the owner's own access",
		triggerConnectionLabel(&reliantv1.Trigger{Source: gh}, nil))
	app := "controlplane:github-app:42"
	assert.Equal(t, "the organization's GitHub App installation 42 (controlplane:github-app:42)",
		triggerConnectionLabel(&reliantv1.Trigger{Source: gh, ConnectionId: &app}, nil))
}

func TestPausedReasonLabel(t *testing.T) {
	assert.Empty(t, pausedReasonLabel(&reliantv1.Trigger{Enabled: true, PausedReason: "no_org_account"}))
	assert.Empty(t, pausedReasonLabel(&reliantv1.Trigger{}), "a person's pause has no reason")
	assert.Contains(t, pausedReasonLabel(&reliantv1.Trigger{PausedReason: "no_org_account"}), "two firings in a row")
	assert.Equal(t, "org_move", pausedReasonLabel(&reliantv1.Trigger{PausedReason: "org_move"}), "an unknown reason is shown as sent")
}
