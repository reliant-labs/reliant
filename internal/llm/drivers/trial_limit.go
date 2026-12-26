// Copyright (c) 2025 Reliant Labs
package drivers

import (
	"context"
	"slices"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// This file applies the free sandbox trial's AI limits to what resolution
// offers. While the trial's credit is the only Reliant credit an org has, the
// LLM gateway serves the org's managed key a few cheaper models only, and no
// image, video or voice. Control-plane reports that beside the org's policy
// (orgpolicy.Policy.TrialAICredit).
//
// The gateway enforces it. Here it only keeps reliant from choosing, and the
// picker from offering, what would be refused. So it is no part of the org's
// policy: it applies whatever PointProviders is set to, and an answer that
// cannot be read is "no limit", never a failed run. Only the managed driver is
// narrowed: the person's and the org's own provider accounts are not.
//
// The limit follows who pays. A managed key bills the org it was minted in,
// else the person's default org, whichever org the chat belongs to.

const (
	// trialModelDisabledReason is what the picker shows for a managed model
	// the trial does not include.
	trialModelDisabledReason = "Not included in the free trial's AI credit. Add credit to use it"
	// trialVoiceUnavailableReason is why voice is not offered.
	trialVoiceUnavailableReason = "Voice is not included in the free trial's AI credit. Add credit to use it"
	// trialStandInTag answers for a tag whose managed pick is excluded: the
	// flagship order reaches the best model the trial includes.
	trialStandInTag = models.TagFlagship
)

// trialCreditOf is orgID's trial limit, nil when it has none or its policy
// cannot be read.
func trialCreditOf(ctx context.Context, orgID string) *accesstokenclient.TrialAICredit {
	if orgID == "" {
		return nil
	}
	pol, err := orgpolicy.For(ctx, orgID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read whether the org is on the free trial's AI credit; offering every model, which the gateway still limits",
			"org_id", orgID, "error", err)
		return nil
	}
	return pol.TrialAICredit
}

// defaultOrgTrialCredit is the trial limit of the person's default org, which
// pays for what names no org: the managed key minted for no org, and voice.
func defaultOrgTrialCredit(ctx context.Context, members OrgMembership, userID string) *accesstokenclient.TrialAICredit {
	if members == nil {
		return nil
	}
	orgID, err := members.DefaultOrg(ctx, userID)
	if err != nil {
		logging.WarnContext(ctx, "Could not read the default org; offering every model, which the gateway still limits",
			"user_id", userID, "error", err)
		return nil
	}
	return trialCreditOf(ctx, orgID)
}

// withTrialLimit is available with the managed models its trial does not
// include disabled, and listed in TrialExcluded. It is unchanged, and no
// policy is read, unless the managed driver here spends only the person's
// managed key.
func withTrialLimit(ctx context.Context, members OrgMembership, userID string, available models.AvailableDrivers) models.AvailableDrivers {
	accounts := available.Accounts[models.ManagedDriverID]
	if len(accounts) == 0 || slices.ContainsFunc(accounts, func(a models.AccountConfig) bool { return a.Funding != models.FundingOrgWallet }) {
		return available
	}
	var credit *accesstokenclient.TrialAICredit
	if orgID := accounts[0].AttributedOrgID; orgID != "" {
		credit = trialCreditOf(ctx, orgID)
	} else {
		credit = defaultOrgTrialCredit(ctx, members, userID)
	}
	if credit == nil {
		return available
	}
	reg, err := models.GetRegistry()
	if err != nil {
		return available
	}
	// A tag that would have picked an excluded chat model takes the stand-in
	// tier's pick; an excluded image or video model has no stand-in.
	excluded, standIn := make(map[string]bool), make(map[string]string)
	for _, def := range reg.ListModelsByProvider(orgpolicy.ManagedDriverID) {
		chat := def.Capabilities.CanOutput(models.ModalityText)
		if chat && slices.Contains(credit.IncludedModels, ManagedAPIModel(def.ID)) {
			continue
		}
		excluded[def.ID] = true
		if chat {
			standIn[def.ID] = trialStandInTag
		}
	}
	base := available.Availability
	available.TrialExcluded = excluded
	available.Availability = func(driver, modelID string) models.ModelAvailability {
		var a models.ModelAvailability
		if base != nil {
			a = base(driver, modelID)
		}
		if !a.Disabled && driver == orgpolicy.ManagedDriverID && excluded[modelID] {
			return models.ModelAvailability{Disabled: true, Reason: trialModelDisabledReason, StandInTag: standIn[modelID]}
		}
		return a
	}
	return available
}

// TrialExcludedModel is the model selector names when the trial's limit is why
// it cannot be served: an explicit model the trial does not include, asked for
// on the managed driver or on whichever serves it. For a resolution that has
// already failed, which is what tells that no other account serves it.
func TrialExcludedModel(available models.AvailableDrivers, selector models.ModelSelector) (string, bool) {
	modelID, driver := ParseModelIDWithDriver(selector.ID)
	if !available.TrialExcluded[modelID] || (driver != "" && driver != orgpolicy.ManagedDriverID) {
		return "", false
	}
	return modelID, true
}

// TrialExcludedMessage says why modelID was not run and what to do about it.
func TrialExcludedMessage(modelID string) string {
	name := modelID
	if reg, err := models.GetRegistry(); err == nil {
		if def, ok := reg.GetDefinition(modelID); ok && def.Name != "" {
			name = def.Name
		}
	}
	return name + " is not included in the free trial's AI credit. Add credit to use it, or pick an included model such as Claude Sonnet"
}

// TrialWithheldTools are the media tools not to offer a run over available:
// those whose managed models the trial excludes and which no other account
// there serves. Nil where there is no trial limit.
func TrialWithheldTools(available models.AvailableDrivers) []string {
	var withheld []string
	for _, media := range []struct {
		modality models.Modality
		tool     string
	}{{models.ModalityImage, tools.ToolGenerateImage}, {models.ModalityVideo, tools.ToolGenerateVideo}} {
		if trialBlocksMedia(available, media.modality) {
			withheld = append(withheld, media.tool)
		}
	}
	return withheld
}

// trialBlocksMedia reports that the trial's limit is why nothing in available
// generates modality.
func trialBlocksMedia(available models.AvailableDrivers, modality models.Modality) bool {
	if available.TrialExcluded == nil {
		return false
	}
	reg, err := models.GetRegistry()
	if err != nil {
		return false
	}
	_, err = reg.WithAvailability(available.Availability).Resolve(
		models.ModelSelector{Tags: []string{mediaBaseTag(modality)}, RequireOutputModality: modality},
		configuredProviderIDs(available))
	return err != nil
}

// VoiceUnavailableReason is why userID is not offered voice, "" when they are.
// Only the managed credit pays for voice, and the person's default org pays.
func VoiceUnavailableReason(ctx context.Context, userID string) string {
	if defaultOrgTrialCredit(ctx, currentOrgMembership(), userID) == nil {
		return ""
	}
	return trialVoiceUnavailableReason
}
