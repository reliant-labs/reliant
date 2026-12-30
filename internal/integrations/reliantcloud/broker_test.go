// Copyright (c) 2026 Reliant Labs

package reliantcloud_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

var (
	_ connauth.DelegatedBroker  = (*reliantcloud.Broker)(nil)
	_ connauth.OrgScopedBroker  = (*reliantcloud.Broker)(nil)
	_ connauth.PreferredBroker  = (*reliantcloud.Broker)(nil)
	_ connauth.CallScopedBroker = (*reliantcloud.Broker)(nil)
)

// minter is control-plane's MintForUser and ResolveOrgMembership, as the
// generated mock: every mint returns a fresh token, and clips to clip when
// set (what the owner holds in the org).
func minter(t *testing.T, clip []string) *accesstokenclient.MockService {
	t.Helper()
	m := &accesstokenclient.MockService{}
	n := 0
	m.MintForUserFunc = func(_ context.Context, req accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
		n++
		scopes := clip
		if scopes == nil {
			for _, s := range req.Scopes {
				scopes = append(scopes, string(s))
			}
		}
		return accesstokenclient.Minted{Plaintext: fmt.Sprintf("rlat_minted_%s_%s_%d", req.UserID, req.OrgID, n), ExpiresAt: req.ExpiresAt, Scopes: scopes}, nil
	}
	m.ResolveOrgMembershipFunc = func(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
		if orgID == "" {
			return accesstokenclient.OrgMembership{OrgID: "org-default-" + userID, Member: true}, nil
		}
		return accesstokenclient.OrgMembership{OrgID: orgID, Member: true}, nil
	}
	return m
}

// inCluster is how hosted reliant reaches its control plane
// (ControlPlaneConfig.url in dev-k8s, e2e and prod).
const inCluster = "http://admin-server.ns.svc.cluster.local:8090"

func brokerAt(t *testing.T, m *accesstokenclient.MockService, cpURL string) *reliantcloud.Broker {
	t.Helper()
	b, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{
		Tokens:          reliantcloud.NewBrokerMinter(m, "Reliant Cloud reads (test)", nil),
		Orgs:            m,
		ControlPlaneURL: cpURL,
	})
	require.NoError(t, err)
	return b
}

func broker(m *accesstokenclient.MockService) *reliantcloud.Broker {
	b, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{
		Tokens:          reliantcloud.NewBrokerMinter(m, "Reliant Cloud reads (test)", nil),
		Orgs:            m,
		ControlPlaneURL: inCluster,
	})
	if err != nil {
		panic(err)
	}
	return b
}

func authOf(t *testing.T, cred httpaction.Credential, rawURL string) (string, error) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, rawURL, nil)
	require.NoError(t, err)
	err = cred.Apply(req)
	return req.Header.Get("Authorization"), err
}

// The token is minted AS THE RUN'S OWNER, IN THE RUN'S ORG, asking for read
// scopes only, expiring within BrokerTokenTTL, and rotating its predecessor.
func TestBrokerMintsAShortLivedReadTokenAsTheOwnerInTheRunsOrg(t *testing.T) {
	m := minter(t, nil)
	before := time.Now()
	cred, err := broker(m).OrgCredential(context.Background(), "alice", "org-1")
	require.NoError(t, err)

	calls := m.MintForUserCalls()
	require.Len(t, calls, 1)
	req := calls[0].Req
	assert.Equal(t, "alice", req.UserID, "minted as the run's owner")
	assert.Equal(t, "org-1", req.OrgID, "in the run's org")
	assert.ElementsMatch(t, reliantcloud.BrokerScopes, req.Scopes)
	for _, s := range req.Scopes {
		assert.True(t, strings.HasSuffix(string(s), ":read"), "scope %s is not a read", s)
	}
	require.NotNil(t, req.ExpiresAt)
	assert.WithinDuration(t, before.Add(reliantcloud.BrokerTokenTTL), *req.ExpiresAt, 5*time.Second)
	assert.LessOrEqual(t, reliantcloud.BrokerTokenTTL, 15*time.Minute, "short-lived")
	assert.True(t, req.Rotate, "each mint replaces this process's previous token")
	assert.False(t, req.Ephemeral)

	assert.Equal(t, reliantcloud.BrokerConnectionID, cred.ConnectionID())
	assert.Equal(t, map[string]string{reliantcloud.OrgParam: "org-1"}, cred.Params())
	got, err := authOf(t, cred, inCluster+"/controlplane.v1.IssuesService/ListIssues")
	require.NoError(t, err)
	assert.Equal(t, "Bearer rlat_minted_alice_org-1_1", got)
}

// Within its life the token is reused per (owner, org); another org, or
// another owner, is its own mint.
func TestBrokerCachesPerOwnerAndOrg(t *testing.T) {
	m := minter(t, nil)
	b := broker(m)
	ctx := context.Background()
	for range 3 {
		_, err := b.OrgCredential(ctx, "alice", "org-1")
		require.NoError(t, err)
	}
	_, err := b.OrgCredential(ctx, "alice", "org-2")
	require.NoError(t, err)
	_, err = b.OrgCredential(ctx, "bob", "org-1")
	require.NoError(t, err)
	assert.Len(t, m.MintForUserCalls(), 3)
}

// A run of no org reads the owner's default org, which control-plane names.
func TestBrokerUsesTheOwnersDefaultOrgForARunOfNone(t *testing.T) {
	m := minter(t, nil)
	cred, err := broker(m).Credential(context.Background(), "alice")
	require.NoError(t, err)
	require.Len(t, m.MintForUserCalls(), 1)
	assert.Equal(t, "org-default-alice", m.MintForUserCalls()[0].Req.OrgID)
	assert.Equal(t, "org-default-alice", cred.Params()[reliantcloud.OrgParam])
}

// Refusals: an owner who is not a member of the run's org, or who holds no
// read permission there, gets a final FailedPrecondition saying so, and no
// credential; control-plane being down is Unavailable.
func TestBrokerRefusesAnOwnerWithoutAccess(t *testing.T) {
	cases := map[string]struct {
		mintErr  error
		clip     []string
		noOrg    bool
		wantCode string
		wantText string
	}{
		"not a member of the org": {
			mintErr:  &accesstokenclient.RPCError{Code: "permission_denied", Message: "user alice is not a member of organization \"org-9\""},
			wantCode: httpaction.CodeFailedPrecondition, wantText: "no access to Reliant Cloud",
		},
		"holds nothing the reads need": {
			mintErr:  &accesstokenclient.RPCError{Code: "permission_denied", Message: "nothing survives the clip"},
			wantCode: httpaction.CodeFailedPrecondition, wantText: "no access to Reliant Cloud",
		},
		"no reported scopes": {
			clip:     []string{},
			wantCode: httpaction.CodeFailedPrecondition, wantText: "no access to Reliant Cloud",
		},
		"only unrelated scopes": {
			clip:     []string{"vuln:read", "deploy:write"},
			wantCode: httpaction.CodeFailedPrecondition, wantText: "no access to Reliant Cloud",
		},
		"belongs to no org": {
			noOrg:    true,
			wantCode: httpaction.CodeFailedPrecondition, wantText: "belongs to no Reliant Cloud organization",
		},
		"control-plane down": {
			mintErr:  errors.New("dial tcp: connection refused"),
			wantCode: httpaction.CodeUnavailable, wantText: "try again",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := minter(t, tc.clip)
			if tc.mintErr != nil {
				m.MintForUserFunc = func(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
					return accesstokenclient.Minted{}, tc.mintErr
				}
			}
			org := "org-9"
			if tc.noOrg {
				org = ""
				m.ResolveOrgMembershipFunc = func(context.Context, string, string) (accesstokenclient.OrgMembership, error) {
					return accesstokenclient.OrgMembership{}, nil
				}
			}
			cred, err := broker(m).OrgCredential(context.Background(), "alice", org)
			assert.Nil(t, cred)
			var ce *httpaction.CredentialError
			require.ErrorAs(t, err, &ce)
			assert.Equal(t, tc.wantCode, ce.Code)
			assert.Contains(t, ce.Message, tc.wantText)
			assert.NotContains(t, ce.Message, "dial tcp", "a control-plane cause is logged, not shown")
		})
	}
}

func TestBrokerRefusesARunWithoutAnOwner(t *testing.T) {
	m := minter(t, nil)
	_, err := broker(m).OrgCredential(context.Background(), "", "org-1")
	var ce *httpaction.CredentialError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, httpaction.CodeFailedPrecondition, ce.Code)
	assert.Empty(t, m.MintForUserCalls(), "nothing is minted for nobody")
}

// The token goes to THIS deployment's control plane, the URL reliant is
// configured to reach it by (dev's loopback platform-api, an env's in-cluster
// admin-server), and is applied to that scheme and host alone: never the
// public production origin, never anywhere else. It is scrubbed from anything
// returned and never printed.
func TestBrokerCredentialGoesOnlyToTheConfiguredControlPlane(t *testing.T) {
	for _, cp := range []string{"http://127.0.0.1:8090", inCluster, "https://admin.staging.example.com"} {
		t.Run(cp, func(t *testing.T) {
			cred, err := brokerAt(t, minter(t, nil), cp).OrgCredential(context.Background(), "alice", "org-1")
			require.NoError(t, err)
			target, ok := cred.(reliantcloud.ControlPlaneTarget)
			require.True(t, ok, "the read executor sends the call to the credential's origin")
			assert.Equal(t, cp, target.Origin().String())

			got, err := authOf(t, cred, cp+"/controlplane.v1.IssuesService/ListIssues")
			require.NoError(t, err)
			assert.Equal(t, "Bearer rlat_minted_alice_org-1_1", got)

			for _, bad := range []string{
				"https://admin.reliantapi.com/x",
				"https://evil.example.com/x",
				strings.Replace(cp, "://", "://evil.", 1) + "/x",
				strings.Replace(strings.Replace(cp, "https://", "http://", 1), "http://", "https://", 1) + "/x",
			} {
				if strings.HasPrefix(bad, cp) {
					continue
				}
				got, err := authOf(t, cred, bad)
				require.Error(t, err, bad)
				assert.Empty(t, got, "%s: the token was not applied", bad)
			}
			assert.Equal(t, "body [redacted] end", cred.Scrub("body rlat_minted_alice_org-1_1 end"))
			assert.NotContains(t, fmt.Sprintf("%v %+v %#v", cred, cred, cred), "rlat_", "a credential never prints its token")
		})
	}
}

// A control-plane URL a bearer token may not cross (plain http to a public
// host, userinfo, nothing at all) builds no broker, and the deployment
// reports it unavailable: the reads then resolve as on a self-hosted one.
func TestBrokerRefusesAControlPlaneURLATokenMayNotCross(t *testing.T) {
	for _, cp := range []string{"http://admin.example.com", "https://u:p@admin.example.com", "", "ftp://127.0.0.1"} {
		_, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{Tokens: reliantcloud.NewBrokerMinter(minter(t, nil), "n", nil), ControlPlaneURL: cp})
		assert.Error(t, err, cp)
		ok, why := reliantcloud.BrokerAvailable(cp, "secret")
		assert.False(t, ok, cp)
		assert.NotEmpty(t, why, cp)
	}
	ok, why := reliantcloud.BrokerAvailable(inCluster, "")
	assert.False(t, ok)
	assert.Contains(t, why, "INTERNAL_SERVICE_SECRET")
	ok, _ = reliantcloud.BrokerAvailable(inCluster, "secret")
	assert.True(t, ok)
	ok, _ = reliantcloud.BrokerAvailable("http://127.0.0.1:8090", "secret")
	assert.True(t, ok, "dev's loopback control plane")
}

// vuln:read is on a token of its own: the ordinary credential, the one a call
// with no vulnerability read gets (ForgeReader's included), asks for exactly
// the three read scopes, and each kind is cached apart from the other.
func TestBrokerAsksForVulnReadOnlyForACallThatNeedsIt(t *testing.T) {
	m := minter(t, nil)
	b, err := reliantcloud.NewBroker(reliantcloud.BrokerDeps{
		Tokens: reliantcloud.NewBrokerMinter(m, "reads", nil), VulnTokens: reliantcloud.NewVulnMinter(m, "vuln", nil),
		Orgs: m, ControlPlaneURL: inCluster,
	})
	require.NoError(t, err)
	ctx := context.Background()
	bearer := func(cred httpaction.Credential, err error) string {
		t.Helper()
		require.NoError(t, err)
		got, err := authOf(t, cred, inCluster+"/x")
		require.NoError(t, err)
		return got
	}

	for range 2 {
		assert.Equal(t, "Bearer rlat_minted_alice_org-1_1", bearer(b.OrgCredential(ctx, "alice", "org-1")))
		assert.Equal(t, "Bearer rlat_minted_alice_org-1_2", bearer(b.CallCredential(ctx, "alice", "org-1", []string{"vuln:read"})))
		for _, required := range [][]string{nil, {"obs:read"}, {"deploy:read"}, {"tests:read"}} {
			assert.Equal(t, "Bearer rlat_minted_alice_org-1_1", bearer(b.CallCredential(ctx, "alice", "org-1", required)), "%v", required)
		}
	}

	calls := m.MintForUserCalls()
	require.Len(t, calls, 2, "one mint of each kind")
	assert.Equal(t, []fat.Scope{fat.ScopeObsRead, fat.ScopeDeployRead, fat.ScopeTestsRead}, calls[0].Req.Scopes)
	assert.Equal(t, []fat.Scope{fat.ScopeVulnRead}, calls[1].Req.Scopes)
	assert.NotEqual(t, calls[0].Req.Name, calls[1].Req.Name)

	// No token carries both, and a broker given no source for vuln:read
	// refuses rather than falling back to the reads' token.
	for name, refused := range map[string]func() (httpaction.Credential, error){
		"both kinds at once": func() (httpaction.Credential, error) {
			return b.CallCredential(ctx, "alice", "org-1", []string{"obs:read", "vuln:read"})
		},
		"no vuln source": func() (httpaction.Credential, error) {
			return broker(m).CallCredential(ctx, "alice", "org-1", []string{"vuln:read"})
		},
	} {
		cred, err := refused()
		assert.Nil(t, cred, name)
		var ce *httpaction.CredentialError
		require.ErrorAs(t, err, &ce, name)
	}
	assert.Len(t, m.MintForUserCalls(), 2, "nothing is minted for a refusal")
}
