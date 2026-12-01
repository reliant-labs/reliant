// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// The approvals settings: auto-approve rules, the kill switch, the
// suppression list and the audit. The domain refuses every one to an agent
// (a non-person credential): PermissionDenied for a caller GTM admits,
// NotFound for anyone else. One rpc per file (rpc_<name>.go); the
// conversions they share are here.

func autoRuleSettingsIn(m *pb.GtmAutoRuleSettings) gtmsvc.AutoRuleSettings {
	return gtmsvc.AutoRuleSettings{
		Name: m.GetName(), Enabled: m.GetEnabled(), AllCampaigns: m.GetAllCampaigns(), CampaignIDs: m.GetCampaignIds(),
		Formats: formatsIn(m.GetFormats()), AllowAnyRecipient: m.GetAllowAnyRecipient(), AllowedDomains: m.GetAllowedDomains(),
		AllowedAddresses: m.GetAllowedAddresses(), HourlyCap: m.GetHourlyCap(), DailyCap: m.GetDailyCap(),
		ConnectionID: m.GetConnectionId(), SenderAddress: m.GetSenderAddress(), SendFromReview: m.GetSendFromReview(),
		FromAddress: m.GetFromAddress(),
	}
}

func autoRuleOut(r gtmsvc.AutoRule) *pb.GtmAutoRule {
	out := &pb.GtmAutoRule{
		Id: r.ID, OrgId: r.OrgID, Name: r.Name, Kind: enumOut[pb.GtmAutoRuleKind](r.Kind, pb.GtmAutoRuleKind_value),
		Enabled: r.Enabled, AllCampaigns: r.AllCampaigns, CampaignIds: r.CampaignIDs, Formats: formatsOut(r.Formats),
		AllowAnyRecipient: r.AllowAnyRecipient, AllowedDomains: r.AllowedDomains, AllowedAddresses: r.AllowedAddresses,
		HourlyCap: r.HourlyCap, DailyCap: r.DailyCap, ConnectionId: r.ConnectionID, SenderAddress: r.SenderAddress,
		SendFromReview: r.SendFromReview, CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, Revision: r.Revision,
		CreatedAt: timeOut(r.CreatedAt), UpdatedAt: timeOut(r.UpdatedAt), FromAddress: r.FromAddress,
		PausedReason: r.PausedReason, PausedItemId: r.PausedItemID,
	}
	if !r.PausedAt.IsZero() {
		out.PausedAt = timeOut(r.PausedAt)
	}
	return out
}

func approvalSettingsOut(s gtmsvc.ApprovalSettings) *pb.GetApprovalSettingsResponse {
	out := &pb.GetApprovalSettingsResponse{
		Paused: s.Paused, HourlyCap: s.HourlyCap, DailyCap: s.DailyCap, UpdatedBy: s.UpdatedBy,
		Rules: make([]*pb.GtmAutoRule, 0, len(s.Rules)),
	}
	if !s.UpdatedAt.IsZero() {
		out.UpdatedAt = timeOut(s.UpdatedAt)
	}
	for _, r := range s.Rules {
		out.Rules = append(out.Rules, autoRuleOut(r))
	}
	return out
}

func suppressionOut(e gtmsvc.Suppression) *pb.GtmSuppression {
	return &pb.GtmSuppression{Entry: e.Entry, CreatedBy: e.CreatedBy, CreatedAt: timeOut(e.CreatedAt)}
}

func autoActionOut(a gtmsvc.AutoAction) *pb.GtmAutoAction {
	return &pb.GtmAutoAction{
		Id: a.ID, RuleId: a.RuleID, RuleRevision: a.RuleRevision, RuleName: a.RuleName, Approver: a.Approver,
		ItemId: a.ItemID, Action: enumOut[pb.GtmAutoActionKind](a.Action, pb.GtmAutoActionKind_value),
		ContentHash: a.ContentHash, Outcome: enumOut[pb.GtmAutoActionOutcome](a.Outcome, pb.GtmAutoActionOutcome_value),
		GmailMessageId: a.GmailMessageID, SendFromReview: a.SendFromReview,
		FromStatus: enumOut[pb.GtmItemStatus](a.FromStatus, pb.GtmItemStatus_value),
		CreatedAt:  timeOut(a.CreatedAt), Text: a.Text(), RuleCreatedBy: a.RuleCreatedBy,
		FromAddress: a.FromAddress,
	}
}

func sendAsOut(as []gtmsvc.SendAsAddress) []*pb.GtmSendAs {
	out := make([]*pb.GtmSendAs, 0, len(as))
	for _, a := range as {
		out = append(out, &pb.GtmSendAs{
			Email: a.Email, DisplayName: a.DisplayName, IsPrimary: a.IsPrimary, IsDefault: a.IsDefault,
			VerificationStatus: a.VerificationStatus, Sendable: a.Sendable,
		})
	}
	return out
}
