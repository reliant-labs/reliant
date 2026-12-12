// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	obsv1 "github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/observability/v1/controlplanev1connect"
	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/analytics"
)

// analyticsMinter is control-plane's MintForUser: it records each request
// and mints a token naming the user and org.
type analyticsMinter struct {
	mu   sync.Mutex
	reqs []accesstokenclient.MintRequest
}

func (m *analyticsMinter) MintForUser(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, req)
	return accesstokenclient.Minted{Plaintext: "rlat_MINTED_" + req.UserID + "_" + req.OrgID, Scopes: []string{"obs:read", "deploy:read"}}, nil
}

func (m *analyticsMinter) calls() []accesstokenclient.MintRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]accesstokenclient.MintRequest(nil), m.reqs...)
}

// analyticsCP is the control plane's QueryPanel over HTTP: it records each
// bearer and answers a funnel.
type analyticsCP struct {
	controlplanev1connect.UnimplementedObservabilityServiceHandler
	mu      sync.Mutex
	bearers []string
}

func (c *analyticsCP) QueryPanel(_ context.Context, req *connect.Request[obsv1.QueryPanelRequest]) (*connect.Response[obsv1.QueryPanelResponse], error) {
	c.mu.Lock()
	c.bearers = append(c.bearers, strings.TrimPrefix(req.Header().Get("Authorization"), "Bearer "))
	c.mu.Unlock()
	resp := &obsv1.QueryPanelResponse{Kind: "funnel"}
	for i, e := range req.Msg.GetPanel().GetFunnel().GetSteps() {
		resp.FunnelSteps = append(resp.FunnelSteps, &obsv1.FunnelStepResult{Event: e, Count: int64(100 - 40*i), RateFromFirst: float64(100-40*i) / 100})
	}
	return connect.NewResponse(resp), nil
}

func (c *analyticsCP) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.bearers...)
}

func newAnalyticsCP(t *testing.T) (*analyticsCP, string) {
	t.Helper()
	cp := &analyticsCP{}
	mux := http.NewServeMux()
	mux.Handle(controlplanev1connect.NewObservabilityServiceHandler(cp))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return cp, srv.URL
}

func funnelQuery() gtmsvc.AnalyticsQuery {
	now := time.Now().UTC().Truncate(time.Hour)
	return gtmsvc.AnalyticsQuery{Template: gtmsvc.AnalyticsFunnel, Events: []string{"signup", "chat.created"}, From: now.Add(-24 * time.Hour), To: now, Limit: 10}
}

// The worker's analytics read mints a token for the caller (user, org) with
// obs:read and deploy:read through the token authority, sends it, and
// reuses it; no standing token is configured.
func TestGtmAnalytics_MintsPerCaller(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	cp, url := newAnalyticsCP(t)
	minter := &analyticsMinter{}
	reader := gtmAnalytics(&configv1.ControlPlaneConfig{Url: url, InternalServiceSecret: "s3cret"}, &configv1.GtmConfig{}, minter, discard)
	require.NotNil(t, reader)

	ctx := context.Background()
	_, err := reader.Query(ctx, gtmTestUser, gtmTestOrg, funnelQuery())
	require.NoError(t, err)
	_, err = reader.Query(ctx, gtmTestUser, gtmTestOrg, funnelQuery())
	require.NoError(t, err)
	_, err = reader.Query(ctx, gtmOtherUser, gtmTestOrg, funnelQuery())
	require.NoError(t, err)

	reqs := minter.calls()
	require.Len(t, reqs, 2, "one mint per caller, reused")
	for i, user := range []string{gtmTestUser, gtmOtherUser} {
		assert.Equal(t, user, reqs[i].UserID)
		assert.Equal(t, gtmTestOrg, reqs[i].OrgID)
		assert.Equal(t, []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead}, reqs[i].Scopes)
		assert.True(t, reqs[i].Rotate)
		assert.True(t, strings.HasPrefix(reqs[i].Name, "Reliant GTM analytics ("), reqs[i].Name)
	}
	assert.Equal(t, []string{
		"rlat_MINTED_" + gtmTestUser + "_" + gtmTestOrg,
		"rlat_MINTED_" + gtmTestUser + "_" + gtmTestOrg,
		"rlat_MINTED_" + gtmOtherUser + "_" + gtmTestOrg,
	}, cp.seen())
}

// GTM_ANALYTICS_TOKEN, deprecated, still overrides minting when set.
func TestGtmAnalytics_DeprecatedTokenOverrides(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	cp, url := newAnalyticsCP(t)
	minter := &analyticsMinter{}
	reader := gtmAnalytics(&configv1.ControlPlaneConfig{Url: url, InternalServiceSecret: "s3cret"}, &configv1.GtmConfig{AnalyticsToken: "rlat_standing"}, minter, discard)
	require.NotNil(t, reader)
	_, err := reader.Query(context.Background(), gtmTestUser, gtmTestOrg, funnelQuery())
	require.NoError(t, err)
	assert.Empty(t, minter.calls())
	assert.Equal(t, []string{"rlat_standing"}, cp.seen())
}

// Without the internal-service secret, or without a token authority, there
// is no way to mint: the read fails closed with the "not configured" error,
// naming what is missing, and never calls the control plane.
func TestGtmAnalytics_FailsClosedWithoutMinting(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	for name, tc := range map[string]struct {
		secret string
		minter *analyticsMinter
		names  string
	}{
		"no internal service secret": {minter: &analyticsMinter{}, names: "INTERNAL_SERVICE_SECRET"},
		"no token authority":         {secret: "s3cret", names: "token authority"},
	} {
		t.Run(name, func(t *testing.T) {
			cp, url := newAnalyticsCP(t)
			minter := tc.minter
			var m analytics.Minter
			if minter != nil {
				m = minter
			}
			reader := gtmAnalytics(&configv1.ControlPlaneConfig{Url: url, InternalServiceSecret: tc.secret}, &configv1.GtmConfig{}, m, discard)
			require.NotNil(t, reader)
			_, err := reader.Query(context.Background(), gtmTestUser, gtmTestOrg, funnelQuery())
			require.Error(t, err)
			assert.True(t, errors.Is(err, gtmsvc.ErrAnalyticsUnavailable), "err = %v", err)
			assert.Contains(t, err.Error(), "product analytics is not configured")
			assert.Contains(t, err.Error(), tc.names)
			assert.Empty(t, cp.seen())
			if minter != nil {
				assert.Empty(t, minter.calls())
			}
		})
	}
}
