// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// Where a call resolves under the free sandbox trial's limit
// (drivers/trial_limit.go).

const trialCallOrg = "org-trial"

type managedKeyStore struct{ twoKeyStore }

func (managedKeyStore) ListProviderAccountsWithSecrets(context.Context, string) ([]core.AccountWithSecrets, error) {
	return []core.AccountWithSecrets{{
		ProviderAccount: core.ProviderAccount{ID: "managed", UserID: "u1", OwnerKind: core.AccountOwnerUser,
			Provider: "reliant", AuthKind: core.AuthKindManaged, IdentityKey: core.ManagedIdentityKey,
			AttributedOrgID: trialCallOrg, AttributionSource: core.AttributionManaged},
		Secrets: core.AccountSecrets{Secret: accesstoken.Prefix + strings.Repeat("x", accesstoken.TokenLen-len(accesstoken.Prefix))},
	}}, nil
}

type trialPolicy struct{}

func (trialPolicy) ResolveOrgPolicy(context.Context, string) (accesstokenclient.OrgPolicy, error) {
	return accesstokenclient.OrgPolicy{TrialAICredit: &accesstokenclient.TrialAICredit{
		IncludedModels: []string{"claude-sonnet-5-5"}, MaxParallelRequests: 3,
	}}, nil
}

type memberOfTrialOrg struct{}

func (memberOfTrialOrg) Membership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, bool, error) {
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: true, MemberSince: time.Unix(0, 0)}, true, nil
}
func (memberOfTrialOrg) DefaultOrg(context.Context, string) (string, error) { return trialCallOrg, nil }

func TestTrialLimit_WhereACallResolves(t *testing.T) {
	orig := lookupAvailableDrivers
	lookupAvailableDrivers = func(ctx context.Context, scope drivers.Scope) (models.AvailableDrivers, error) {
		return drivers.BuildAvailableDrivers(ctx, managedKeyStore{}, scope)
	}
	drivers.InitializeOrgMembership(memberOfTrialOrg{})
	t.Cleanup(func() {
		lookupAvailableDrivers = orig
		drivers.InitializeOrgMembership(nil)
	})
	withProvidersEnforcement(t, orgpolicy.EnforcementOff)
	ctx := orgpolicy.WithResolver(context.Background(), orgpolicy.New(trialPolicy{}))
	env := newRoutingEnv(t)
	call := func(selector models.ModelSelector) llmCallSpec {
		return llmCallSpec{UserID: "u1", OrgID: trialCallOrg, Attended: true, SessionID: "s", ThreadID: "t1",
			Selector: selector, Routing: env.routing}
	}

	res, err := resolveLLMCall(ctx, nil, call(models.ModelSelector{Tags: []string{models.TagFlagship}}))
	require.NoError(t, err)
	assert.Equal(t, "claude-5.5-sonnet@reliant", res.ModelID)
	assert.Equal(t, []string{tools.ToolGenerateImage, tools.ToolGenerateVideo}, res.WithheldTools)

	_, err = resolveLLMCall(ctx, nil, call(models.ModelSelector{ID: "claude-5.5-opus"}))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not included in the free trial's AI credit. Add credit")

	// A withheld tool is not offered, though preloaded or granted earlier,
	// and load_tool neither lists nor grants it.
	offered := (&CallLLMActivity{}).getAvailableTools(context.Background(), entitlementChat(), "", "", nil, toolRequest{
		Preloaded:  []string{tools.ToolFetch, tools.ToolGenerateImage},
		Loadable:   []string{tools.LoadableWildcard},
		Grants:     []string{tools.ToolGenerateVideo},
		Permission: tools.PermissionMutating,
		Thread:     "t1",
		Withheld:   res.WithheldTools,
	}).Capabilities
	assert.True(t, offered.Offers(tools.ToolFetch))
	for _, name := range res.WithheldTools {
		assert.False(t, offered.Offers(name), name)
		assert.False(t, offered.CanLoad(name), name)
		assert.NotContains(t, offered.Deferred(), name)
	}
}
