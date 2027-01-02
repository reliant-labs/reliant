// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/work"
)

// grantStore is a token authority that holds no entitlements, as the
// self-hosted stores do. Its Authority is nil: the gate calls none of it.
type grantStore struct{ tokenauthority.Authority }

// grantingStore is control-plane's: it answers which orgs hold a feature, the
// same way for every feature asked, and records what was asked.
type grantingStore struct {
	tokenauthority.Authority
	orgs  []string
	err   error
	asked []string
}

func (s *grantingStore) ResolveEntitledOrgs(_ context.Context, feature string) ([]string, error) {
	s.asked = append(s.asked, feature)
	return s.orgs, s.err
}

// workMembers makes gtmTestUser a member of gtmTestOrg, their default org, and
// nobody else of anything. down is a control plane that cannot answer.
type workMembers struct{ down bool }

func (m workMembers) ResolveOrgMembership(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, error) {
	if m.down {
		return accesstokenclient.OrgMembership{}, errors.New("control plane is down")
	}
	if orgID == "" {
		orgID = gtmTestOrg
	}
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: userID == gtmTestUser && orgID == gtmTestOrg}, nil
}

// Tasks are reached two ways: the rpcs through NewWorkDomain's gate, the
// agent's tools through NewFeatureGate's. Both give one answer in every case,
// the off switch included: every live member of every org, unless
// RELIANT_WORK_ALL_ORGS is off, and then only the orgs control-plane granted.
// Nothing about Tasks changes another feature.
func TestWorkGateRpcsAndToolsAgree(t *testing.T) {
	ctx := context.Background()
	env := storetest.New(t)
	on := &configv1.WorkConfig{AllOrgs: true}
	off := &configv1.WorkConfig{}
	granted := func() *grantingStore { return &grantingStore{orgs: []string{gtmTestOrg}} }

	for name, tc := range map[string]struct {
		cfg       *configv1.WorkConfig
		authority tokenauthority.Authority
		members   *workMembers
		open      bool
	}{
		"on: no grant needed":                   {cfg: on, authority: &grantingStore{}, members: &workMembers{}, open: true},
		"on: no token authority":                {cfg: on, members: &workMembers{}, open: true},
		"on: a store with no entitlements":      {cfg: on, authority: grantStore{}, members: &workMembers{}, open: true},
		"on: no organizations":                  {cfg: on, authority: granted()},
		"on: a membership outage":               {cfg: on, authority: granted(), members: &workMembers{down: true}},
		"off: granted to nobody":                {cfg: off, authority: &grantingStore{}, members: &workMembers{}},
		"off: granted to another org":           {cfg: off, authority: &grantingStore{orgs: []string{"org-other"}}, members: &workMembers{}},
		"off: granted to this org":              {cfg: off, authority: granted(), members: &workMembers{}, open: true},
		"off: the entitlement ask fails":        {cfg: off, authority: &grantingStore{orgs: []string{gtmTestOrg}, err: errors.New("down")}, members: &workMembers{}},
		"off: no token authority":               {cfg: off, members: &workMembers{}},
		"off: a store with no entitlements":     {cfg: off, authority: grantStore{}, members: &workMembers{}},
		"off: granted, but no organizations":    {cfg: off, authority: granted()},
		"no setting is off, as a zero proto is": {authority: &grantingStore{}, members: &workMembers{}},
	} {
		t.Run(name, func(t *testing.T) {
			var resolver *orgs.Resolver
			if tc.members != nil {
				resolver = orgs.New(tc.members)
			}
			domain, err := NewWorkDomain(WorkDomainDeps{DB: env.ORM, Work: tc.cfg, Authority: tc.authority, Membership: resolver})
			require.NoError(t, err)
			tools, err := NewFeatureGate(FeatureGateDeps{Gtm: &configv1.GtmConfig{}, Work: tc.cfg, Authority: tc.authority, Membership: resolver})
			require.NoError(t, err)

			for who, want := range map[string]bool{gtmTestUser: tc.open, gtmOtherUser: false} {
				rpc, err := domain.GetAccess(ctx, work.Actor{UserID: who, OrgID: gtmTestOrg, Kind: work.ActorPerson})
				require.NoError(t, err)
				assert.Equal(t, want, rpc, "the rpcs, %s", who)

				// An outage is an error from the gate and "no" from the domain.
				tool, _ := tools.Allowed(ctx, featuregate.Work, who, gtmTestOrg)
				assert.Equal(t, want, tool, "the tools, %s", who)
				listed, _ := tools.AllowedForUser(ctx, featuregate.Work, who)
				assert.Equal(t, want, listed, "the tool list, %s", who)
			}
			for _, f := range []featuregate.Feature{featuregate.GTM, featuregate.Wait, featuregate.Engine} {
				got, err := tools.Allowed(ctx, f, gtmTestUser, gtmTestOrg)
				require.NoError(t, err, f)
				assert.False(t, got, "Tasks' setting turns on nothing else: %s", f)
			}
			if s, ok := tc.authority.(*grantingStore); ok {
				if tc.cfg.GetAllOrgs() {
					assert.Empty(t, s.asked, "with Tasks on for every org, no grant is read")
				}
				for _, asked := range s.asked {
					assert.Equal(t, string(featuregate.Work), asked, "only work is asked of control-plane")
				}
			}
		})
	}
}

// Every org has Tasks unless the deployment says otherwise.
func TestWorkAllOrgsDefaultsOn(t *testing.T) {
	assert.True(t, config.DefaultsServerProcessConfig().GetWork().GetAllOrgs())
}
