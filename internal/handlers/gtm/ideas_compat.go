package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Proposals retain the v1 DRAFT wire value. PROPOSED is input terminology,
// not a silent response enum upgrade for existing clients.
func storedWireStrategyStatus(s gtmsvc.StrategyStatus) string {
	if s == gtmsvc.StrategyProposed {
		return string(gtmsvc.StrategyLegacyDraft)
	}
	return string(s)
}

//nolint:staticcheck // The deprecated v1 API must remain operational.
func ideaOut(i gtmsvc.Idea) *pb.GtmIdea {
	return &pb.GtmIdea{Id: i.ID, OrgId: i.OrgID, Kind: enumOut[pb.GtmIdeaKind](i.Kind, pb.GtmIdeaKind_value), Title: i.Title, BodyMd: i.BodyMD, Evidence: evidenceOut(i.Evidence), Status: enumOut[pb.GtmIdeaStatus](i.Status, pb.GtmIdeaStatus_value), Source: enumOut[pb.GtmIdeaSource](i.Source, pb.GtmIdeaSource_value), SourceChatId: i.SourceChatID, CreatedBy: i.CreatedBy, CampaignId: i.CampaignID, Revision: i.Revision, CreatedAt: timeOut(i.CreatedAt), UpdatedAt: timeOut(i.UpdatedAt), LibraryKey: i.LibraryKey, TailorAnswers: tailorAnswersOut(i.TailorAnswers), SuggestedWorkflowMd: i.SuggestedWorkflowMD}
}

//nolint:staticcheck // The deprecated v1 API must remain operational.
func ideasOut(is []gtmsvc.Idea) []*pb.GtmIdea {
	out := make([]*pb.GtmIdea, 0, len(is))
	for _, i := range is {
		out = append(out, ideaOut(i))
	}
	return out
}
