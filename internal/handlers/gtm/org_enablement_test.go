package gtm_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/featuregate"
	gtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
	"github.com/reliant-labs/reliant/internal/orgs"
)

const switchOrg = "org-switch"

// switchRoles is control-plane's answer: user -> role in switchOrg.
type switchRoles map[string]string

func (r switchRoles) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return orgID == switchOrg && r[userID] != "", true, nil
}

func (r switchRoles) RoleFresh(_ context.Context, userID, orgID string) (string, bool, error) {
	if orgID != switchOrg {
		return "", true, nil
	}
	return r[userID], true, nil
}

func switchAs(user string, c auth.Credential) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, user)
	return auth.WithCredential(authz.WithMembership(ctx, switchRoles{"ada": orgs.RoleAdmin, "mia": orgs.RoleMember}), c)
}

// memFeatures is an org switch store in memory.
func memFeatures() *gtm.MockOrgFeatures {
	rows := map[string]orgfeatures.OptIn{}
	return &gtm.MockOrgFeatures{
		GetFunc: func(_ context.Context, f featuregate.Feature, orgID string) (orgfeatures.OptIn, error) {
			if o, ok := rows[orgID]; ok {
				return o, nil
			}
			return orgfeatures.OptIn{OrgID: orgID, Feature: f}, nil
		},
		SetFunc: func(_ context.Context, in orgfeatures.SetInput) (orgfeatures.OptIn, error) {
			o := orgfeatures.OptIn{OrgID: in.OrgID, Feature: in.Feature, Enabled: in.Enabled, UpdatedBy: in.UserID, UpdatedAt: time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)}
			rows[in.OrgID] = o
			return o, nil
		},
	}
}

func switchService(t *testing.T, cfg *configv1.GtmConfig, f gtm.OrgFeatures) *gtm.Service {
	t.Helper()
	return gtm.NewTestGtm(t, gtm.WithGtmDeps(gtm.Deps{Logger: testkit.Logger(t), Config: config.Defaults(), OrgFeatures: f, Gtm: cfg}))
}

// An admin turns GTM on with GTM_ALL_ORGS, and any member reads it back.
func TestGtmOrgSwitchAdminTurnsOn(t *testing.T) {
	t.Parallel()
	f := memFeatures()
	svc := switchService(t, &configv1.GtmConfig{AllOrgs: true}, f)

	before, err := svc.GetGtmOrgEnablement(switchAs("mia", auth.CredentialSession), connect.NewRequest(&pb.GetGtmOrgEnablementRequest{OrgId: switchOrg}))
	require.NoError(t, err)
	assert.True(t, before.Msg.GetEnablement().GetSelfServe())
	assert.False(t, before.Msg.GetEnablement().GetEnabled())
	assert.Nil(t, before.Msg.GetEnablement().GetUpdatedAt(), "never set: no time")

	set, err := svc.SetGtmOrgEnabled(switchAs("ada", auth.CredentialSession), connect.NewRequest(&pb.SetGtmOrgEnabledRequest{OrgId: switchOrg, Enabled: true}))
	require.NoError(t, err)
	assert.True(t, set.Msg.GetEnablement().GetEnabled())
	assert.Equal(t, "ada", set.Msg.GetEnablement().GetUpdatedBy())
	require.Len(t, f.SetCalls(), 1)
	assert.Equal(t, featuregate.GTM, f.SetCalls()[0].In.Feature)

	after, err := svc.GetGtmOrgEnablement(switchAs("mia", auth.CredentialSession), connect.NewRequest(&pb.GetGtmOrgEnablementRequest{OrgId: switchOrg}))
	require.NoError(t, err)
	assert.True(t, after.Msg.GetEnablement().GetEnabled())
}

// Only an owner or admin, as a person, on a deployment with GTM_ALL_ORGS,
// flips it; a non-member cannot even read it.
func TestGtmOrgSwitchRefusals(t *testing.T) {
	t.Parallel()
	on := &configv1.GtmConfig{AllOrgs: true}
	for name, tc := range map[string]struct {
		cfg    *configv1.GtmConfig
		f      gtm.OrgFeatures
		ctx    context.Context
		reason string
		code   connect.Code
	}{
		"a member":                {cfg: on, f: memFeatures(), ctx: switchAs("mia", auth.CredentialSession), code: connect.CodePermissionDenied, reason: orgs.ReasonOrgAdminRequired},
		"an admin's access token": {cfg: on, f: memFeatures(), ctx: switchAs("ada", auth.CredentialAccessToken), code: connect.CodePermissionDenied, reason: orgs.ReasonHumanOnly},
		"a non-member":            {cfg: on, f: memFeatures(), ctx: switchAs("eve", auth.CredentialSession), code: connect.CodePermissionDenied},
		"no GTM_ALL_ORGS":         {cfg: &configv1.GtmConfig{}, f: memFeatures(), ctx: switchAs("ada", auth.CredentialSession), code: connect.CodeFailedPrecondition},
		"no switch wired":         {cfg: on, ctx: switchAs("ada", auth.CredentialSession), code: connect.CodeUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc := switchService(t, tc.cfg, tc.f)
			_, err := svc.SetGtmOrgEnabled(tc.ctx, connect.NewRequest(&pb.SetGtmOrgEnabledRequest{OrgId: switchOrg, Enabled: true}))
			require.Error(t, err)
			assert.Equal(t, tc.code, connect.CodeOf(svcerr.ToConnect(err)), err.Error())
			if tc.reason != "" {
				reason, _ := svcerr.ReasonOf(err)
				assert.Equal(t, tc.reason, reason)
			}
			if m, ok := tc.f.(*gtm.MockOrgFeatures); ok {
				assert.Empty(t, m.SetCalls(), "a refusal writes nothing")
			}
		})
	}

	_, err := switchService(t, on, memFeatures()).GetGtmOrgEnablement(switchAs("eve", auth.CredentialSession), connect.NewRequest(&pb.GetGtmOrgEnablementRequest{OrgId: switchOrg}))
	require.Error(t, err)
	assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(svcerr.ToConnect(err)))
}

// An org the deployment lists has GTM whatever the switch says, and the
// answer says so.
func TestGtmOrgSwitchOnByDeployment(t *testing.T) {
	t.Parallel()
	svc := switchService(t, &configv1.GtmConfig{AllowedOrgIds: []string{" " + switchOrg}}, memFeatures())
	got, err := svc.GetGtmOrgEnablement(switchAs("mia", auth.CredentialSession), connect.NewRequest(&pb.GetGtmOrgEnablementRequest{OrgId: switchOrg}))
	require.NoError(t, err)
	assert.True(t, got.Msg.GetEnablement().GetOnByDeployment())
	assert.False(t, got.Msg.GetEnablement().GetSelfServe())
}
