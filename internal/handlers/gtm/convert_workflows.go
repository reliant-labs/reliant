// Copyright (c) 2026 Reliant Labs

package gtm

import (
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
)

func campaignWorkflowOut(w gtmsvc.CampaignWorkflow) *pb.GtmCampaignWorkflow {
	return &pb.GtmCampaignWorkflow{
		Id:              w.ID,
		OrgId:           w.OrgID,
		CampaignId:      w.CampaignID,
		WorkflowId:      w.WorkflowID,
		WorkflowName:    w.WorkflowName,
		WorkflowSlug:    w.WorkflowSlug,
		WorkflowOwnerId: w.WorkflowOwnerID,
		Purpose:         enumOut[pb.GtmWorkflowPurpose](w.Purpose, pb.GtmWorkflowPurpose_value),
		Label:           w.Label,
		CreatedBy:       w.CreatedBy,
		CreatedAt:       timeOut(w.CreatedAt),
		WorkflowMissing: w.WorkflowMissing,
		Complete:        w.Complete,
		Enabled:         w.Activity.Enabled,
		ActivationCount: count32(w.Activity.Activations),
		LastFiredAt:     optTimeOut(w.Activity.LastFiredAt),
		LastRunState:    enumOut[pb.GtmWorkflowRunState](w.Activity.LastRunState, pb.GtmWorkflowRunState_value),
		LastRunChatId:   w.Activity.LastRunChatID,
	}
}

func campaignWorkflowsOut(ws []gtmsvc.CampaignWorkflow) []*pb.GtmCampaignWorkflow {
	out := make([]*pb.GtmCampaignWorkflow, 0, len(ws))
	for _, w := range ws {
		out = append(out, campaignWorkflowOut(w))
	}
	return out
}

func workflowTemplateOut(t gtmsvc.WorkflowTemplate) *pb.GtmWorkflowTemplate {
	return &pb.GtmWorkflowTemplate{
		Id:                     t.ID,
		OrgId:                  t.OrgID,
		Key:                    t.Key,
		Name:                   t.Name,
		Purpose:                enumOut[pb.GtmWorkflowPurpose](t.Purpose, pb.GtmWorkflowPurpose_value),
		DescriptionMd:          t.DescriptionMD,
		Definition:             t.Definition,
		Source:                 enumOut[pb.GtmWorkflowTemplateSource](t.Source, pb.GtmWorkflowTemplateSource_value),
		Revision:               t.Revision,
		UpdatedBy:              t.UpdatedBy,
		CreatedAt:              timeOut(t.CreatedAt),
		UpdatedAt:              timeOut(t.UpdatedAt),
		NeedsMcp:               t.NeedsMCP,
		DefaultMachinePoolId:   t.DefaultMachinePoolID,
		DefaultMachinePoolName: t.DefaultMachinePoolName,
		Available:              t.Available,
		MissingTools:           t.MissingTools,
		NeedsMachine:           t.NeedsMachine,
	}
}

func workflowTemplatesOut(ts []gtmsvc.WorkflowTemplate) []*pb.GtmWorkflowTemplate {
	out := make([]*pb.GtmWorkflowTemplate, 0, len(ts))
	for _, t := range ts {
		out = append(out, workflowTemplateOut(t))
	}
	return out
}
