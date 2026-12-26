// Copyright (c) 2026 Reliant Labs
package drivers

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// The free sandbox trial's limit on the managed key (trial_limit.go).

const (
	trialOrg       = "org-trial"
	paidOrg        = "org-paid"
	trialUser      = "trial-user"
	trialSonnet    = "claude-5.5-sonnet"
	trialHaiku     = "claude-4.5-haiku"
	trialExcluded  = "claude-5.5-opus"
	trialOwnGPTKey = "own-openai"
)

// trialPolicies answers trialOrg with the trial's limit and every other org
// with none. down fails every call, as an outage does.
type trialPolicies struct {
	down  bool
	asked []string
}

func (p *trialPolicies) ResolveOrgPolicy(_ context.Context, orgID string) (accesstokenclient.OrgPolicy, error) {
	p.asked = append(p.asked, orgID)
	if p.down {
		return accesstokenclient.OrgPolicy{}, errors.New("control plane unreachable")
	}
	if orgID != trialOrg {
		return accesstokenclient.OrgPolicy{}, nil
	}
	return accesstokenclient.OrgPolicy{TrialAICredit: &accesstokenclient.TrialAICredit{
		IncludedModels: []string{
			"claude-sonnet-5-5", "claude-haiku-4-5", "gemini-3-flash-preview",
			"gemini-3.7-flash", "gemini-3.8-flash",
		},
		MaxParallelRequests: 3,
	}}, nil
}

func trialCtx(src *trialPolicies) context.Context {
	return orgpolicy.WithResolver(context.Background(), orgpolicy.New(src))
}

func managedRow(attributedOrg string) core.AccountWithSecrets {
	a := core.AccountWithSecrets{
		ProviderAccount: core.ProviderAccount{ID: "managed", UserID: trialUser, OwnerKind: core.AccountOwnerUser,
			Provider: "reliant", AuthKind: core.AuthKindManaged, IdentityKey: core.ManagedIdentityKey},
		Secrets: core.AccountSecrets{Secret: policyManagedKey},
	}
	if attributedOrg != "" {
		a.AttributedOrgID, a.AttributionSource = attributedOrg, core.AttributionManaged
	}
	return a
}

// trialAvail is what resolution offers a person holding rows, with defaultOrg
// as the org their unattributed managed key bills.
func trialAvail(t *testing.T, ctx context.Context, defaultOrg string, scope Scope, rows ...core.AccountWithSecrets) models.AvailableDrivers {
	t.Helper()
	members := &fakeMembers{ok: true, defOrg: defaultOrg, answer: map[string]accesstokenclient.OrgMembership{
		trialOrg: {OrgID: trialOrg, Member: true}, paidOrg: {OrgID: paidOrg, Member: true},
	}}
	avail, err := buildAvailableDriversFor(ctx, &orgFakeRepo{user: trialUser, mine: rows}, members, scope, noReportClients)
	require.NoError(t, err)
	return avail
}

func resolveOn(t *testing.T, avail models.AvailableDrivers, selector models.ModelSelector) (*models.ResolvedModel, error) {
	t.Helper()
	return models.MustGetRegistry().WithAvailability(avail.Availability).Resolve(selector, configuredProviderIDs(avail))
}

func requireResolves(t *testing.T, avail models.AvailableDrivers, selector models.ModelSelector, model, driver string) {
	t.Helper()
	got, err := resolveOn(t, avail, selector)
	require.NoError(t, err)
	assert.Equal(t, model+"@"+driver, got.Definition.ID+"@"+got.Provider.Driver)
}

func tag(name string) models.ModelSelector { return models.ModelSelector{Tags: []string{name}} }

func TestTrialLimit_AppliesWhateverTheProvidersPointSays(t *testing.T) {
	for name, sw := range map[string]orgpolicy.Enforcement{
		"off":     orgpolicy.EnforcementOff,
		"audit":   orgpolicy.EnforcementAudit,
		"enforce": orgpolicy.EnforcementEnforce,
	} {
		t.Run(name, func(t *testing.T) {
			withProvidersSwitch(t, sw)
			avail := trialAvail(t, trialCtx(&trialPolicies{}), trialOrg, PersonalScope(trialUser), managedRow(""))

			assert.True(t, avail.TrialExcluded[trialExcluded])
			assert.False(t, avail.TrialExcluded[trialSonnet])
			assert.False(t, avail.TrialExcluded[trialHaiku])
			assert.True(t, avail.Availability("reliant", trialExcluded).Disabled)
			assert.Equal(t, trialModelDisabledReason, avail.Availability("reliant", trialExcluded).Reason)
			assert.False(t, avail.Availability("reliant", trialSonnet).Disabled)
			assert.Empty(t, avail.PolicyRefused, "it is no rule of the org's policy")

			// A tag whose first choice is excluded takes the flagship order's
			// best included model, not its own next, weaker entry.
			requireResolves(t, avail, tag(models.TagFlagship), trialSonnet, "reliant")
			requireResolves(t, avail, tag("powerful"), trialSonnet, "reliant")
			requireResolves(t, avail, models.ModelSelector{ID: trialHaiku}, trialHaiku, "reliant")

			_, err := resolveOn(t, avail, models.ModelSelector{ID: trialExcluded})
			require.Error(t, err, "an explicit excluded model is never swapped")
			excluded, ok := TrialExcludedModel(avail, models.ModelSelector{ID: trialExcluded})
			require.True(t, ok)
			assert.Contains(t, TrialExcludedMessage(excluded), "not included in the free trial's AI credit. Add credit")
			_, ok = TrialExcludedModel(avail, models.ModelSelector{ID: trialSonnet})
			assert.False(t, ok)
		})
	}
}

func TestTrialLimit_NoLimitChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		sw         orgpolicy.Enforcement
		defaultOrg string
		down       bool
	}{
		"no trial field, point off":     {orgpolicy.EnforcementOff, paidOrg, false},
		"no trial field, point enforce": {orgpolicy.EnforcementEnforce, paidOrg, false},
		"unreadable policy, point off":  {orgpolicy.EnforcementOff, trialOrg, true},
		"unreadable policy, audit":      {orgpolicy.EnforcementAudit, trialOrg, true},
		"no default org":                {orgpolicy.EnforcementOff, "", false},
	} {
		t.Run(name, func(t *testing.T) {
			withProvidersSwitch(t, tc.sw)
			avail := trialAvail(t, trialCtx(&trialPolicies{down: tc.down}), tc.defaultOrg, PersonalScope(trialUser), managedRow(""))

			assert.Nil(t, avail.TrialExcluded)
			assert.False(t, avail.Availability != nil && avail.Availability("reliant", trialExcluded).Disabled)
			requireResolves(t, avail, models.ModelSelector{ID: trialExcluded}, trialExcluded, "reliant")
			assert.Empty(t, TrialWithheldTools(avail))
		})
	}
}

func TestTrialLimit_LeavesOtherAccountsAlone(t *testing.T) {
	withProvidersSwitch(t, orgpolicy.EnforcementOff)
	own := personalKey(trialOwnGPTKey, trialUser, "openai")
	avail := trialAvail(t, trialCtx(&trialPolicies{}), trialOrg, PersonalScope(trialUser), managedRow(""), own)

	assert.True(t, avail.Availability("reliant", trialExcluded).Disabled)
	gpt, err := resolveOn(t, avail, models.ModelSelector{Tags: []string{models.TagFlagship}, Providers: []string{"openai"}})
	require.NoError(t, err)
	assert.Equal(t, "openai", gpt.Provider.Driver)
	assert.False(t, avail.Availability("openai", gpt.Definition.ID).Disabled)

	claude := trialAvail(t, trialCtx(&trialPolicies{}), trialOrg, PersonalScope(trialUser),
		managedRow(""), personalKey("own-anthropic", trialUser, "anthropic"))
	requireResolves(t, claude, models.ModelSelector{ID: trialExcluded}, trialExcluded, "anthropic")

	t.Run("and reads no policy where there is no managed key", func(t *testing.T) {
		src := &trialPolicies{}
		assert.Nil(t, trialAvail(t, trialCtx(src), trialOrg, PersonalScope(trialUser), own).TrialExcluded)
		assert.Empty(t, src.asked)
	})
}

// The limit follows the org that pays for the key, not the chat's org.
func TestTrialLimit_FollowsTheOrgThatPays(t *testing.T) {
	withProvidersSwitch(t, orgpolicy.EnforcementOff)

	attributed := trialAvail(t, trialCtx(&trialPolicies{}), paidOrg,
		Scope{UserID: trialUser, OrgID: trialOrg, Attended: true}, managedRow(trialOrg))
	assert.True(t, attributed.TrialExcluded[trialExcluded], "a key minted in the trial org")

	paid := trialAvail(t, trialCtx(&trialPolicies{}), trialOrg,
		Scope{UserID: trialUser, OrgID: paidOrg, Attended: true}, managedRow(paidOrg))
	assert.Nil(t, paid.TrialExcluded, "a key another org pays for")

	orgless := trialAvail(t, trialCtx(&trialPolicies{}), trialOrg,
		Scope{UserID: trialUser, OrgID: paidOrg, Attended: true}, managedRow(""))
	assert.True(t, orgless.TrialExcluded[trialExcluded], "the unattributed key bills the default org")
}

func TestTrialLimit_Media(t *testing.T) {
	withProvidersSwitch(t, orgpolicy.EnforcementOff)
	both := []string{tools.ToolGenerateImage, tools.ToolGenerateVideo}
	with := func(rows ...core.AccountWithSecrets) models.AvailableDrivers {
		return trialAvail(t, trialCtx(&trialPolicies{}), trialOrg, PersonalScope(trialUser),
			append([]core.AccountWithSecrets{managedRow("")}, rows...)...)
	}

	managed := with()
	assert.Equal(t, both, TrialWithheldTools(managed))
	_, _, err := resolveMediaFrom(context.Background(), trialUser, PersonalScope(trialUser), RunFunding{}, managed,
		models.ModelSelector{Tags: []string{mediaImageTag}}, models.ModalityImage, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Image generation is not included in the free trial's AI credit")

	assert.False(t, slices.Contains(TrialWithheldTools(with(personalKey("k", trialUser, "openai"))), tools.ToolGenerateImage),
		"the person's own key makes images")
	assert.Empty(t, TrialWithheldTools(with(personalKey("k", trialUser, "gemini"))), "and Google's makes both")
}

func TestTrialLimit_VoiceAndTheExplicitPickMessage(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	InitializeAPIKeyProvider(db.TestAccounts(t, repo), rowreads.WithRepo(repo))
	previousClients, previousMembers := AccountAvailabilityClient, currentOrgMembership()
	AccountAvailabilityClient = noReportClients
	t.Cleanup(func() {
		AccountAvailabilityClient = previousClients
		InitializeOrgMembership(previousMembers)
	})
	db.SeedProviderAccount(t, repo, trialUser, "reliant", policyManagedKey)
	withProvidersSwitch(t, orgpolicy.EnforcementOff)
	ctx := trialCtx(&trialPolicies{})

	InitializeOrgMembership(&fakeMembers{ok: true, defOrg: trialOrg})
	assert.Equal(t, trialVoiceUnavailableReason, VoiceUnavailableReason(ctx, trialUser))
	err := ValidateModelSelector(ctx, PersonalScope(trialUser), models.ModelSelector{ID: trialExcluded})
	require.Error(t, err)
	assert.Equal(t, TrialExcludedMessage(trialExcluded), err.Error())

	InitializeOrgMembership(&fakeMembers{ok: true, defOrg: paidOrg})
	assert.Empty(t, VoiceUnavailableReason(ctx, trialUser))
	assert.NoError(t, ValidateModelSelector(ctx, PersonalScope(trialUser), models.ModelSelector{ID: trialExcluded}))
}
