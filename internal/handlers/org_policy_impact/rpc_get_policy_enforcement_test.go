package org_policy_impact_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

const (
	levelOff     = pb.PolicyEnforcementLevel_POLICY_ENFORCEMENT_LEVEL_OFF
	levelAudit   = pb.PolicyEnforcementLevel_POLICY_ENFORCEMENT_LEVEL_AUDIT
	levelEnforce = pb.PolicyEnforcementLevel_POLICY_ENFORCEMENT_LEVEL_ENFORCE
)

// setSwitches installs every point's platform switch for the test: audit,
// except those named.
func setSwitches(t *testing.T, named map[orgpolicy.Point]orgpolicy.Enforcement) {
	t.Helper()
	for _, p := range []orgpolicy.Point{
		orgpolicy.PointProviders, orgpolicy.PointIntegrations, orgpolicy.PointMCP, orgpolicy.PointApprovals, orgpolicy.PointMachines,
	} {
		prev := orgpolicy.EnforcementOf(p)
		t.Cleanup(func() { orgpolicy.SetProcessEnforcement(p, prev) })
		e, ok := named[p]
		if !ok {
			e = orgpolicy.EnforcementAudit
		}
		orgpolicy.SetProcessEnforcement(p, e)
	}
}

func levels(t *testing.T, ctx context.Context) map[string]pb.PolicyEnforcementLevel {
	t.Helper()
	resp, err := newService(t, &calls{}).GetPolicyEnforcement(ctx, connect.NewRequest(&pb.GetPolicyEnforcementRequest{}))
	require.NoError(t, err)
	out := map[string]pb.PolicyEnforcementLevel{}
	for _, s := range resp.Msg.GetSections() {
		out[s.GetSection()] = s.GetLevel()
	}
	return out
}

// A member who is not an admin learns what each section's switch is, and the
// providers switch answers for the three sections applied where a run picks
// its model and account.
func TestGetPolicyEnforcement_IsThePlatformsSwitches(t *testing.T) {
	setSwitches(t, map[orgpolicy.Point]orgpolicy.Enforcement{
		orgpolicy.PointProviders: orgpolicy.EnforcementEnforce, orgpolicy.PointMCP: orgpolicy.EnforcementOff,
	})
	ctx := as("mia", auth.CredentialSession)
	assert.Equal(t, map[string]pb.PolicyEnforcementLevel{
		"models": levelEnforce, "providers": levelEnforce, "automations": levelEnforce,
		"integrations": levelAudit, "mcp": levelOff, "approvals": levelAudit, "machines": levelAudit,
	}, levels(t, ctx))

	// A switch turned on later needs no change here.
	orgpolicy.SetProcessEnforcement(orgpolicy.PointIntegrations, orgpolicy.EnforcementEnforce)
	assert.Equal(t, levelEnforce, levels(t, ctx)["integrations"])
}

// Every section of the policy document is answered for, except spend, which
// only the gateway applies: a section added to the document must be added here
// or named as the gateway's.
func TestGetPolicyEnforcement_CoversTheDocument(t *testing.T) {
	setSwitches(t, nil)
	got := levels(t, as("mia", auth.CredentialSession))
	fields := (&controlplanev1.OrgPolicy{}).ProtoReflect().Descriptor().Fields()
	want := 0
	for i := range fields.Len() {
		name := string(fields.Get(i).Name())
		if name == "spend" {
			assert.NotContains(t, got, name)
			continue
		}
		want++
		assert.Contains(t, got, name)
	}
	assert.Len(t, got, want)
}

func TestGetPolicyEnforcement_NeedsACaller(t *testing.T) {
	_, err := newService(t, &calls{}).GetPolicyEnforcement(context.Background(), connect.NewRequest(&pb.GetPolicyEnforcementRequest{}))
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}
