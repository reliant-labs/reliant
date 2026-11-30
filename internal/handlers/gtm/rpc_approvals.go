// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// The approvals settings: auto-approve rules, the kill switch, the
// suppression list and the audit. The domain refuses every one to an agent
// (a non-person credential): PermissionDenied for a caller GTM admits,
// NotFound for anyone else.

// GetApprovalSettings returns the kill switch and every rule.
func (s *Service) GetApprovalSettings(ctx context.Context, req *connect.Request[pb.GetApprovalSettingsRequest]) (*connect.Response[pb.GetApprovalSettingsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.GetApprovalSettings(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(approvalSettingsOut(set)), nil
}

// SetAutoRulesPaused flips the kill switch.
func (s *Service) SetAutoRulesPaused(ctx context.Context, req *connect.Request[pb.SetAutoRulesPausedRequest]) (*connect.Response[pb.SetAutoRulesPausedResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	set, err := s.deps.Service.SetAutoRulesPaused(ctx, a, m.GetPaused())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SetAutoRulesPausedResponse{Paused: set.Paused}), nil
}

// CreateAutoRule adds a rule.
func (s *Service) CreateAutoRule(ctx context.Context, req *connect.Request[pb.CreateAutoRuleRequest]) (*connect.Response[pb.CreateAutoRuleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	r, err := s.deps.Service.CreateAutoRule(ctx, a, gtmsvc.CreateAutoRuleInput{
		Kind:     enumIn[gtmsvc.AutoRuleKind](m.GetKind()),
		Settings: autoRuleSettingsIn(m.GetSettings()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.CreateAutoRuleResponse{Rule: autoRuleOut(r)}), nil
}

// UpdateAutoRule replaces a rule's settings.
func (s *Service) UpdateAutoRule(ctx context.Context, req *connect.Request[pb.UpdateAutoRuleRequest]) (*connect.Response[pb.UpdateAutoRuleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	r, err := s.deps.Service.UpdateAutoRule(ctx, a, gtmsvc.UpdateAutoRuleInput{
		ID: m.GetId(), ExpectedRevision: m.GetExpectedRevision(), Settings: autoRuleSettingsIn(m.GetSettings()),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.UpdateAutoRuleResponse{Rule: autoRuleOut(r)}), nil
}

// DeleteAutoRule removes a rule.
func (s *Service) DeleteAutoRule(ctx context.Context, req *connect.Request[pb.DeleteAutoRuleRequest]) (*connect.Response[pb.DeleteAutoRuleResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.DeleteAutoRule(ctx, a, gtmsvc.DeleteAutoRuleInput{ID: m.GetId()}); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.DeleteAutoRuleResponse{}), nil
}

// ListSuppressions lists the suppression list.
func (s *Service) ListSuppressions(ctx context.Context, req *connect.Request[pb.ListSuppressionsRequest]) (*connect.Response[pb.ListSuppressionsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	list, err := s.deps.Service.ListSuppressions(ctx, a)
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListSuppressionsResponse{Suppressions: make([]*pb.GtmSuppression, 0, len(list))}
	for _, e := range list {
		out.Suppressions = append(out.Suppressions, suppressionOut(e))
	}
	return connect.NewResponse(out), nil
}

// AddSuppression adds an entry.
func (s *Service) AddSuppression(ctx context.Context, req *connect.Request[pb.AddSuppressionRequest]) (*connect.Response[pb.AddSuppressionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	e, err := s.deps.Service.AddSuppression(ctx, a, m.GetEntry())
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.AddSuppressionResponse{Suppression: suppressionOut(e)}), nil
}

// RemoveSuppression takes an entry off.
func (s *Service) RemoveSuppression(ctx context.Context, req *connect.Request[pb.RemoveSuppressionRequest]) (*connect.Response[pb.RemoveSuppressionResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	if err := s.deps.Service.RemoveSuppression(ctx, a, m.GetEntry()); err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.RemoveSuppressionResponse{}), nil
}

// ListAutoActions lists what the rules did.
func (s *Service) ListAutoActions(ctx context.Context, req *connect.Request[pb.ListAutoActionsRequest]) (*connect.Response[pb.ListAutoActionsResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	res, err := s.deps.Service.ListAutoActions(ctx, a, gtmsvc.ListAutoActionsInput{Days: int(m.GetDays())})
	if err != nil {
		return nil, wireErr(err)
	}
	out := &pb.ListAutoActionsResponse{Truncated: res.Truncated, Actions: make([]*pb.GtmAutoAction, 0, len(res.Actions))}
	for _, x := range res.Actions {
		out.Actions = append(out.Actions, autoActionOut(x))
	}
	return connect.NewResponse(out), nil
}

func autoRuleSettingsIn(m *pb.GtmAutoRuleSettings) gtmsvc.AutoRuleSettings {
	return gtmsvc.AutoRuleSettings{
		Name: m.GetName(), Enabled: m.GetEnabled(), AllCampaigns: m.GetAllCampaigns(), CampaignIDs: m.GetCampaignIds(),
		Formats: formatsIn(m.GetFormats()), AllowAnyRecipient: m.GetAllowAnyRecipient(), AllowedDomains: m.GetAllowedDomains(),
		AllowedAddresses: m.GetAllowedAddresses(), HourlyCap: m.GetHourlyCap(), DailyCap: m.GetDailyCap(),
		ConnectionID: m.GetConnectionId(), SenderAddress: m.GetSenderAddress(), SendFromReview: m.GetSendFromReview(),
	}
}

func autoRuleOut(r gtmsvc.AutoRule) *pb.GtmAutoRule {
	return &pb.GtmAutoRule{
		Id: r.ID, OrgId: r.OrgID, Name: r.Name, Kind: enumOut[pb.GtmAutoRuleKind](r.Kind, pb.GtmAutoRuleKind_value),
		Enabled: r.Enabled, AllCampaigns: r.AllCampaigns, CampaignIds: r.CampaignIDs, Formats: formatsOut(r.Formats),
		AllowAnyRecipient: r.AllowAnyRecipient, AllowedDomains: r.AllowedDomains, AllowedAddresses: r.AllowedAddresses,
		HourlyCap: r.HourlyCap, DailyCap: r.DailyCap, ConnectionId: r.ConnectionID, SenderAddress: r.SenderAddress,
		SendFromReview: r.SendFromReview, CreatedBy: r.CreatedBy, UpdatedBy: r.UpdatedBy, Revision: r.Revision,
		CreatedAt: timeOut(r.CreatedAt), UpdatedAt: timeOut(r.UpdatedAt),
	}
}

func approvalSettingsOut(s gtmsvc.ApprovalSettings) *pb.GetApprovalSettingsResponse {
	out := &pb.GetApprovalSettingsResponse{Paused: s.Paused, UpdatedBy: s.UpdatedBy, Rules: make([]*pb.GtmAutoRule, 0, len(s.Rules))}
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
		CreatedAt:  timeOut(a.CreatedAt), Text: a.Text(),
	}
}
