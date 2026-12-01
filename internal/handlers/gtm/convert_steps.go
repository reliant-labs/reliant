// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

// Campaign steps and templates (gtm_steps.proto) to and from the domain.

func templateStepsIn(steps []*pb.GtmCampaignTemplateStep) []gtmsvc.TemplateStep {
	out := make([]gtmsvc.TemplateStep, 0, len(steps))
	for _, st := range steps {
		out = append(out, gtmsvc.TemplateStep{
			Title:         st.GetTitle(),
			DescriptionMD: st.GetDescriptionMd(),
			Kind:          enumIn[gtmsvc.CampaignStepKind](st.GetKind()),
		})
	}
	return out
}

// formatNamesIn is GtmItemFormat value names (gtm_steps.proto cannot import
// the enum) as domain formats; the domain refuses an unknown one.
func formatNamesIn(names []string) []gtmsvc.ItemFormat {
	out := make([]gtmsvc.ItemFormat, 0, len(names))
	for _, n := range names {
		out = append(out, gtmsvc.ItemFormat(n))
	}
	return out
}

func campaignTemplateOut(t gtmsvc.CampaignTemplate) *pb.GtmCampaignTemplate {
	steps := make([]*pb.GtmCampaignTemplateStep, 0, len(t.Steps))
	for _, st := range t.Steps {
		steps = append(steps, &pb.GtmCampaignTemplateStep{
			Title:         st.Title,
			DescriptionMd: st.DescriptionMD,
			Kind:          enumOut[pb.GtmCampaignStepKind](st.Kind, pb.GtmCampaignStepKind_value),
		})
	}
	formats := make([]string, 0, len(t.DefaultFormats))
	for _, f := range t.DefaultFormats {
		formats = append(formats, string(f))
	}
	return &pb.GtmCampaignTemplate{
		Id:             t.ID,
		OrgId:          t.OrgID,
		Key:            t.Key,
		Name:           t.Name,
		DescriptionMd:  t.DescriptionMD,
		Steps:          steps,
		DefaultFormats: formats,
		Source:         enumOut[pb.GtmCampaignTemplateSource](t.Source, pb.GtmCampaignTemplateSource_value),
		Revision:       t.Revision,
		CreatedBy:      t.CreatedBy,
		UpdatedBy:      t.UpdatedBy,
		CreatedAt:      timeOut(t.CreatedAt),
		UpdatedAt:      timeOut(t.UpdatedAt),
	}
}

func campaignStepOut(s gtmsvc.CampaignStep) *pb.GtmCampaignStep {
	out := &pb.GtmCampaignStep{
		Id:            s.ID,
		OrgId:         s.OrgID,
		CampaignId:    s.CampaignID,
		Position:      s.Position,
		Title:         s.Title,
		DescriptionMd: s.DescriptionMD,
		Kind:          enumOut[pb.GtmCampaignStepKind](s.Kind, pb.GtmCampaignStepKind_value),
		Status:        enumOut[pb.GtmCampaignStepStatus](s.Status, pb.GtmCampaignStepStatus_value),
		Note:          s.Note,
		DoneBy:        s.DoneBy,
		DoneAt:        optTimeOut(s.DoneAt),
		Revision:      s.Revision,
		CreatedBy:     s.CreatedBy,
		UpdatedBy:     s.UpdatedBy,
		CreatedAt:     timeOut(s.CreatedAt),
		UpdatedAt:     timeOut(s.UpdatedAt),
	}
	if p := s.Progress; p != nil {
		out.Progress = &pb.GtmCampaignStepProgress{Done: count32(p.Done), Total: count32(p.Total), Unit: p.Unit}
	}
	return out
}

func campaignStepsOut(steps []gtmsvc.CampaignStep) []*pb.GtmCampaignStep {
	out := make([]*pb.GtmCampaignStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, campaignStepOut(s))
	}
	return out
}
