package gtm

import (
	"context"

	"connectrpc.com/connect"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// SaveAdDraft drafts an AD item's platform spec (Service.SaveAdDraft).
func (s *Service) SaveAdDraft(
	ctx context.Context,
	req *connect.Request[pb.SaveAdDraftRequest],
) (*connect.Response[pb.SaveAdDraftResponse], error) {
	m := req.Msg
	a, err := s.begin(ctx, m.GetOrgId(), m)
	if err != nil {
		return nil, err
	}
	create, err := jsonObjectIn("create_arguments_json", m.GetCreateArgumentsJson())
	if err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	budget, err := jsonObjectIn("budget_arguments_json", m.GetBudgetArgumentsJson())
	if err != nil {
		return nil, s.invalid(ctx, a, err)
	}
	ad, err := s.deps.Service.SaveAdDraft(ctx, a, gtmsvc.SaveAdDraftInput{
		ItemID: m.GetItemId(), ExpectedRevision: m.GetExpectedRevision(),
		Platform: enumIn[gtmsvc.AdPlatform](m.GetPlatform()), AccountID: m.GetAccountId(), ConnectionID: m.GetConnectionId(),
		CreateArgs: create, BudgetArgs: budget, Currency: m.GetCurrency(),
		DailyCapMinor: m.GetDailyCapMinor(), LifetimeCapMinor: m.GetLifetimeCapMinor(),
		StartsOn: m.GetStartsOn(), EndsOn: m.GetEndsOn(), FinalURL: m.GetFinalUrl(),
	})
	if err != nil {
		return nil, wireErr(err)
	}
	return connect.NewResponse(&pb.SaveAdDraftResponse{Ad: adOut(ad)}), nil
}
