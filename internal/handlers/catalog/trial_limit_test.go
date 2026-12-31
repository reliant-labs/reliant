// Copyright (c) 2026 Reliant Labs
package catalog

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	llmdrivers "github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

type trialOrgPolicy struct{}

func (trialOrgPolicy) ResolveOrgPolicy(context.Context, string) (accesstokenclient.OrgPolicy, error) {
	return accesstokenclient.OrgPolicy{TrialAICredit: &accesstokenclient.TrialAICredit{
		IncludedModels: []string{"claude-sonnet-5-5"}, MaxParallelRequests: 3,
	}}, nil
}

type trialMember struct{}

func (trialMember) Membership(_ context.Context, _, orgID string) (accesstokenclient.OrgMembership, bool, error) {
	return accesstokenclient.OrgMembership{OrgID: orgID, Member: true}, true, nil
}
func (trialMember) DefaultOrg(context.Context, string) (string, error) { return "org-trial", nil }

// The free trial's limit reaches the picker: what is not included is listed
// apart with its reason, and voice says why it is not offered.
func TestListModels_FreeTrialLimit(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	llmdrivers.InitializeAPIKeyProvider(db.TestAccounts(t, repo), rowreads.WithRepo(repo))
	db.SeedProviderAccount(t, repo, "trial-user", "reliant", accesstoken.Prefix+strings.Repeat("x", accesstoken.TokenLen-len(accesstoken.Prefix)))
	llmdrivers.InitializeOrgMembership(trialMember{})
	t.Cleanup(func() { llmdrivers.InitializeOrgMembership(nil) })

	svc := NewTestCatalog(t, WithCatalogDeps(Deps{Logger: testkit.Logger(t), Config: &config.Config{}, Orgs: &memberOf{}, LocalModels: localPickerDaemons{}}))
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "trial-user")
	ctx = orgpolicy.WithResolver(ctx, orgpolicy.New(trialOrgPolicy{}))

	resp, err := svc.ListModels(ctx, connect.NewRequest(&reliantv1.ListModelsRequest{}))
	require.NoError(t, err)

	ids := func(list []*reliantv1.ModelInfo) (out []string) {
		for _, m := range list {
			if m.DriverId == "reliant" {
				out = append(out, m.Id)
			}
		}
		return out
	}
	assert.Equal(t, []string{"claude-5.5-sonnet@reliant"}, ids(resp.Msg.Models))
	assert.Contains(t, ids(resp.Msg.UnavailableModels), "claude-5.5-opus@reliant")
	for _, m := range resp.Msg.UnavailableModels {
		assert.Contains(t, m.UnavailableReason, "Add credit", m.Id)
	}
	assert.Contains(t, resp.Msg.VoiceUnavailableReason, "Add credit")
	for _, tier := range resp.Msg.Tiers {
		assert.NotContains(t, ids(resp.Msg.UnavailableModels), tier.ModelId, "tag %s", tier.Tag)
	}
}
