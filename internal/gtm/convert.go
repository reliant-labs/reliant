// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Converters between the domain types and the internal/store rows. The
// handler's proto converters live in internal/handlers/gtm.

// evidenceOf and tailorAnswersOf decode a row's JSON lists; what names the
// row in an error.
func evidenceOf(raw json.RawMessage, what string) ([]Evidence, error) {
	var ev []Evidence
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &ev); err != nil {
			return nil, fmt.Errorf("%s evidence: %w", what, err)
		}
	}
	return ev, nil
}

func tailorAnswersOf(raw json.RawMessage, what string) ([]TailorAnswer, error) {
	var answers []TailorAnswer
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &answers); err != nil {
			return nil, fmt.Errorf("%s tailor answers: %w", what, err)
		}
	}
	return answers, nil
}

func evidenceJSON(ev []Evidence) (json.RawMessage, error) {
	if ev == nil {
		ev = []Evidence{}
	}
	b, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("evidence: %w", err)
	}
	return b, nil
}

func tailorAnswersJSON(as []TailorAnswer) (json.RawMessage, error) {
	if as == nil {
		as = []TailorAnswer{}
	}
	b, err := json.Marshal(as)
	if err != nil {
		return nil, fmt.Errorf("tailor answers: %w", err)
	}
	return b, nil
}

func campaignFromRow(r *store.GtmCampaign) Campaign {
	return Campaign{
		ID:                r.ID,
		OrgID:             r.OrgID,
		Name:              r.Name,
		Goal:              r.Goal,
		PeriodStart:       r.PeriodStart,
		PeriodEnd:         r.PeriodEnd,
		Status:            CampaignStatus(r.Status),
		StrategyID:        deref(r.StrategyID),
		PlannedChannelIDs: slices.Clone(r.PlannedChannelIds),
		PlannedFormats:    formatsOf(r.PlannedFormats),
		Revision:          r.Revision,
		CreatedAt:         r.CreatedAt,
		UpdatedAt:         r.UpdatedAt,
		DirectionMD:       r.DirectionMd,

		DirectionUpdatedBy:     r.DirectionUpdatedBy,
		DirectionUpdatedByKind: ActorKindName(r.DirectionUpdatedByKind),
		DirectionUpdatedAt:     r.DirectionUpdatedAt,
		UTMCampaign:            r.UtmCampaign,
	}
}

func campaignsFromRows(rows []*store.GtmCampaign) []Campaign {
	out := make([]Campaign, 0, len(rows))
	for _, r := range rows {
		out = append(out, campaignFromRow(r))
	}
	return out
}

func itemFromRow(r *store.GtmItem) Item {
	return Item{
		ID:                  r.ID,
		OrgID:               r.OrgID,
		IdempotencyKey:      r.IdempotencyKey,
		CampaignID:          deref(r.CampaignID),
		Format:              ItemFormat(r.Format),
		ChannelID:           deref(r.ChannelID),
		Title:               r.Title,
		BodyMD:              r.BodyMd,
		Status:              ItemStatus(r.Status),
		ScheduledAt:         r.ScheduledAt,
		EmailTo:             slices.Clone(r.EmailTo),
		EmailSubject:        r.EmailSubject,
		GmailMessageID:      r.GmailMessageID,
		SentAt:              r.SentAt,
		SentBy:              r.SentBy,
		ApprovalHash:        r.ApprovalHash,
		PublishedURL:        deref(r.PublishedURL),
		SentFrom:            r.SentFrom,
		SentNote:            r.SentNote,
		SentVia:             SendMethod(r.SentVia),
		GmailThreadID:       r.GmailThreadID,
		NeedsResponse:       r.NeedsResponse,
		LastInboundAt:       r.LastInboundAt,
		ResponseDismissedAt: r.ResponseDismissedAt,
		ResponseDismissedBy: r.ResponseDismissedBy,
		Revision:            r.Revision,
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
		ContactID:           deref(r.ContactID),
		FollowUpOfItemID:    deref(r.FollowUpOfItemID),
		FollowUpAfterDays:   followUpDays(r),
		InThread:            inThread(r),
		PublishPRURL:        deref(r.PublishPrURL),
		UTMTagging:          utmTaggingOf(r),
		EventID:             deref(r.EventID),
		ReviewerUserID:      deref(r.ReviewerUserID),
		ReviewerEnforced:    r.ReviewerEnforced,
		CreatedChatID:       r.CreatedChatID,
		CreatedWorkflowID:   r.CreatedWorkflowID,
		UnfinishedMarkers:   UnfinishedMarkers(r.Title, r.EmailSubject, r.BodyMd),
	}
}

// utmTaggingOf reads an item's utm_tagging; a row the previous release
// wrote holds the column default, AUTO.
func utmTaggingOf(r *store.GtmItem) UTMTagging {
	if r.UtmTagging == "" {
		return UTMTaggingAuto
	}
	return UTMTagging(r.UtmTagging)
}

func itemsFromRows(rows []*store.GtmItem) []Item {
	out := make([]Item, 0, len(rows))
	for _, r := range rows {
		out = append(out, itemFromRow(r))
	}
	return out
}

func positioningFromRow(r *store.GtmPositioning) Positioning {
	return Positioning{
		OrgID:         r.OrgID,
		PositioningMD: r.PositioningMd,
		Audiences:     slices.Clone(r.Audiences),
		UpdatedBy:     r.UpdatedBy,
		Revision:      r.Revision,
		UpdatedAt:     r.UpdatedAt,
		BusinessType:  BusinessType(r.BusinessType),
		BusinessModels: func() []BusinessModel {
			out := make([]BusinessModel, 0, len(r.BusinessModels))
			for _, m := range r.BusinessModels {
				out = append(out, BusinessModel(m))
			}
			return out
		}(),
		UpdatedByKind: WrittenBy(r.UpdatedByKind),
	}
}

func positioningRevisionFromRow(r *store.GtmPositioningRevision) PositioningRevision {
	out := PositioningRevision{
		Revision:       r.Revision,
		PositioningMD:  r.PositioningMd,
		Audiences:      slices.Clone(r.Audiences),
		BusinessType:   BusinessType(r.BusinessType),
		BusinessModels: make([]BusinessModel, 0, len(r.BusinessModels)),
		ActorKind:      WrittenBy(r.ActorKind),
		ActorUserID:    r.ActorUserID,
		CreatedAt:      r.CreatedAt,

		ConfirmedByPerson: r.ConfirmedByPerson,
	}
	for _, m := range r.BusinessModels {
		out.BusinessModels = append(out.BusinessModels, BusinessModel(m))
	}
	if r.RestoredFromRevision != nil {
		out.RestoredFromRevision = *r.RestoredFromRevision
	}
	return out
}

func claimFromRow(r *store.GtmClaim) Claim {
	return Claim{
		ID:                 r.ID,
		OrgID:              r.OrgID,
		Text:               r.Text,
		TextNorm:           deref(r.TextNorm),
		Category:           ClaimCategory(r.Category),
		Status:             ClaimStatus(r.Status),
		SourceURL:          r.SourceURL,
		SourceKind:         ClaimSourceKind(r.SourceKind),
		VerifiedAt:         r.VerifiedAt,
		VerifiedBy:         r.VerifiedBy,
		ExpiresOrRecheckAt: r.ExpiresOrRecheckAt,
		Notes:              r.Notes,
		Excerpt:            r.Excerpt,
		CreatedByKind:      WrittenBy(r.CreatedByKind),
		VerifiedByKind:     WrittenBy(r.VerifiedByKind),
		VerificationMethod: VerificationMethod(r.VerificationMethod),
		Revision:           r.Revision,
		CreatedAt:          r.CreatedAt,
		UpdatedAt:          r.UpdatedAt,
	}
}

func claimsFromRows(rows []*store.GtmClaim) []Claim {
	out := make([]Claim, 0, len(rows))
	for _, r := range rows {
		out = append(out, claimFromRow(r))
	}
	return out
}

func formatsOf(names []string) []ItemFormat {
	out := make([]ItemFormat, 0, len(names))
	for _, n := range names {
		out = append(out, ItemFormat(n))
	}
	return out
}

func formatNames(fs []ItemFormat) []string {
	out := make([]string, 0, len(fs))
	for _, f := range fs {
		out = append(out, string(f))
	}
	return out
}

// dateLayout is a strategy period's calendar date.
const dateLayout = "2006-01-02"

func dateString(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(dateLayout)
}

// parseDate is "" (nil) or a YYYY-MM-DD calendar date.
func parseDate(field, s string) (*time.Time, error) {
	if s == "" {
		return nil, nil
	}
	t, err := time.Parse(dateLayout, s)
	if err != nil {
		return nil, invalid(field, "a date, YYYY-MM-DD")
	}
	return &t, nil
}

// strategyFromRow reads a legacy DRAFT row as PROPOSED.
func strategyFromRow(r *store.GtmStrategy) (Strategy, error) {
	what := "strategy " + r.ID
	ev, err := evidenceOf(r.Evidence, what)
	if err != nil {
		return Strategy{}, err
	}
	answers, err := tailorAnswersOf(r.TailorAnswers, what)
	if err != nil {
		return Strategy{}, err
	}
	return Strategy{
		ID:                  r.ID,
		OrgID:               r.OrgID,
		Name:                r.Name,
		GoalMD:              r.GoalMd,
		TargetMetric:        r.TargetMetric,
		PeriodStart:         dateString(r.PeriodStart),
		PeriodEnd:           dateString(r.PeriodEnd),
		Status:              strategyStatus(StrategyStatus(r.Status)),
		Category:            StrategyCategory(deref(r.Category)),
		LibraryKey:          deref(r.LibraryKey),
		BodyMD:              r.BodyMd,
		Evidence:            ev,
		Source:              StrategySource(r.Source),
		SourceChatID:        r.SourceChatID,
		TailorAnswers:       answers,
		SuggestedWorkflowMD: r.SuggestedWorkflowMd,
		Revision:            r.Revision,
		CreatedBy:           r.CreatedBy,
		UpdatedBy:           r.UpdatedBy,
		CreatedAt:           r.CreatedAt,
		UpdatedAt:           r.UpdatedAt,
	}, nil
}

func channelFromRow(r *store.GtmChannel) Channel {
	return Channel{
		ID:                   r.ID,
		OrgID:                r.OrgID,
		Key:                  r.Key,
		Name:                 r.Name,
		Mode:                 ChannelMode(r.Mode),
		IntegrationKind:      deref(r.IntegrationKind),
		ConnectionID:         deref(r.ConnectionID),
		ManualInstructionsMD: r.ManualInstructionsMd,
		ChannelTypes:         channelTypesOf(r),
		Status:               ChannelStatus(r.Status),
		FromAddress:          deref(r.FromAddress),
		ComposeNetwork:       ComposeNetworkOf(r.Key),
		UTMSource:            r.UtmSource,
		UTMMedium:            r.UtmMedium,
		LinkTagging:          linkTaggingOf(r),
		Source:               ChannelSource(r.Source),
		CreatedBy:            r.CreatedBy,
		Revision:             r.Revision,
		CreatedAt:            r.CreatedAt,
		UpdatedAt:            r.UpdatedAt,
	}
}

func assetFromRow(r *store.GtmAsset) Asset {
	a := Asset{
		ID:          r.ID,
		OrgID:       r.OrgID,
		ItemID:      deref(r.ItemID),
		CampaignID:  deref(r.CampaignID),
		ObjectKey:   r.ObjectKey,
		Filename:    r.Filename,
		ContentType: r.ContentType,
		SHA256:      deref(r.Sha256),
		Status:      AssetStatus(r.Status),
		UploadedBy:  r.UploadedBy,
		Source:      AssetSource(r.Source),
		CreatedAt:   r.CreatedAt,
	}
	if r.SizeBytes != nil {
		a.SizeBytes = *r.SizeBytes
	}
	return a
}

func assetsFromRows(rows []*store.GtmAsset) []Asset {
	out := make([]Asset, 0, len(rows))
	for _, r := range rows {
		out = append(out, assetFromRow(r))
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

func publicationFromRow(r *store.GtmPublication) Publication {
	return Publication{
		ID:                   r.ID,
		ItemID:               r.ItemID,
		ChannelID:            r.ChannelID,
		IntegrationKind:      r.IntegrationKind,
		ExternalAccountLabel: r.ExternalAccountLabel,
		ItemRevision:         r.ItemRevision,
		ApprovalHash:         r.ApprovalHash,
		Status:               PublicationStatus(r.Status),
		ExternalPostID:       r.ExternalPostID,
		PostURL:              deref(r.PostURL),
		ApprovedBy:           r.ApprovedBy,
		ResolvedBy:           r.ResolvedBy,
		Source:               PublicationSource(r.Source),
		FailureCode:          r.FailureCode,
		HeldAt:               r.HeldAt,
		PublishedAt:          r.PublishedAt,
		CreatedAt:            r.CreatedAt,
		PublishAt:            r.PublishAt,
	}
}
