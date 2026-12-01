// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
)

// The GTM outreach tools: a campaign's steps (its plan as a checklist). Like
// every GTM tool (gtm_tools.go) they act as gtm.Actor{Kind: Agent} for the
// chat's user, in the chat's org, are feature-gated behind GTM and
// server-placed. An agent reads a campaign's steps and moves a TODO or DOING
// one forward (to DOING or DONE) with a note; editing, adding, reordering,
// reopening, skipping, and any change to a DONE or SKIPPED step are a
// person's, in the GTM pages of the web app (gtm's agentStepChange).

const (
	ToolListGtmCampaignSteps  = names.ToolListGtmCampaignSteps
	ToolUpdateGtmCampaignStep = names.ToolUpdateGtmCampaignStep
)

// Enum short-name prefixes, as in gtm_tools.go.
const (
	gtmStepKind   = "GTM_CAMPAIGN_STEP_KIND_"
	gtmStepStatus = "GTM_CAMPAIGN_STEP_STATUS_"
)

type gtmStepView struct {
	ID            string `json:"id"`
	Position      int32  `json:"position"`
	Title         string `json:"title"`
	DescriptionMD string `json:"description_md,omitempty"`
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	Note          string `json:"note,omitempty"`
	// Progress is the derived counter: "12/40 approved", or "12 drafted".
	Progress string `json:"progress,omitempty"`
	DoneAt   string `json:"done_at,omitempty"`
	Revision int32  `json:"revision"`
}

func gtmStep(s gtm.CampaignStep) gtmStepView {
	v := gtmStepView{
		ID: s.ID, Position: s.Position, Title: s.Title, DescriptionMD: s.DescriptionMD,
		Kind: gtmShort(gtmStepKind, string(s.Kind)), Status: gtmShort(gtmStepStatus, string(s.Status)),
		Note: s.Note, DoneAt: gtmTimeOut(s.DoneAt), Revision: s.Revision,
	}
	if p := s.Progress; p != nil {
		if p.Total > 0 {
			v.Progress = fmt.Sprintf("%d/%d %s", p.Done, p.Total, p.Unit)
		} else {
			v.Progress = fmt.Sprintf("%d %s", p.Done, p.Unit)
		}
	}
	return v
}

// --- list_gtm_campaign_steps ---

type ListGtmCampaignStepsParams struct {
	CampaignID string `json:"campaign_id" jsonschema:"required,description=The campaign (list_gtm_campaigns)."`
}

const listGtmCampaignStepsDescription = "List a GTM campaign's steps: its plan as a checklist, in order, each TODO, DOING, DONE or SKIPPED with its note, and for some kinds a progress counter derived from the campaign's items (\"12/40 approved\"). Read it before working on a campaign, then mark the step you take on DOING and the step you finish DONE with update_gtm_campaign_step."

func listGtmCampaignSteps(ctx context.Context, svc GTMService, actor gtm.Actor, p ListGtmCampaignStepsParams) ToolResponse {
	id := strings.TrimSpace(p.CampaignID)
	if id == "" {
		return NewTextErrorResponse("campaign_id is required (list_gtm_campaigns)")
	}
	steps, err := svc.ListCampaignSteps(ctx, actor, gtm.ListCampaignStepsInput{CampaignID: id})
	if err != nil {
		return gtmFailure(err, gtmNotFound("campaign", id, ToolListGtmCampaigns), false)
	}
	out := struct {
		Steps []gtmStepView `json:"steps"`
		Hint  string        `json:"hint,omitempty"`
	}{Steps: []gtmStepView{}}
	for _, s := range steps {
		out.Steps = append(out.Steps, gtmStep(s))
	}
	if len(steps) == 0 {
		out.Hint = "This campaign has no steps yet; a person adds them, or starts it from a template, in the GTM pages of the Reliant web app."
	}
	return gtmJSON(out)
}

// --- update_gtm_campaign_step ---

type UpdateGtmCampaignStepParams struct {
	ID               string  `json:"id" jsonschema:"required,description=The step (list_gtm_campaign_steps)."`
	ExpectedRevision int32   `json:"expected_revision" jsonschema:"required,description=The step's revision you read."`
	Status           string  `json:"status,omitempty" jsonschema:"enum=DOING,enum=DONE,description=DOING when you start the step; DONE when it is finished."`
	Note             *string `json:"note,omitempty" jsonschema:"description=A short status note a person reads beside the step: what was done and what is left (at most 2000 characters). Replaces the step's note."`
}

const updateGtmCampaignStepDescription = "Mark a step of a GTM campaign DOING when you start it or DONE when it is finished, with a short note on what was done and what is left. Only a TODO or DOING step: TODO to DOING, TODO or DOING to DONE, and the note of a TODO or DOING step. Read the step's id, status and revision with list_gtm_campaign_steps. A DONE or SKIPPED step is a person's, as are editing, adding, reordering, reopening and skipping steps."

func updateGtmCampaignStep(ctx context.Context, svc GTMService, actor gtm.Actor, p UpdateGtmCampaignStepParams) ToolResponse {
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return gtmInvalid("id is required (list_gtm_campaign_steps)")
	}
	in := gtm.UpdateCampaignStepInput{ID: id, ExpectedRevision: p.ExpectedRevision, Note: p.Note}
	// The schema admits DOING and DONE only; this holds a call that skipped it.
	switch status := strings.TrimSpace(p.Status); status {
	case "":
		if p.Note == nil {
			return gtmInvalid("Set status (DOING or DONE), note, or both")
		}
	case "DOING", "DONE":
		st := gtm.CampaignStepStatus(gtmLong(gtmStepStatus, status))
		in.Status = &st
	default:
		return gtmInvalid("status is DOING or DONE; only a person moves a step to TODO or SKIPPED, or changes a DONE or SKIPPED step")
	}
	s, err := svc.UpdateCampaignStep(ctx, actor, in)
	if err != nil {
		return gtmFailure(err, gtmNotFound("campaign step", id, ToolListGtmCampaignSteps), true)
	}
	return gtmJSON(gtmStep(s))
}

func NewListGtmCampaignStepsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolListGtmCampaignSteps, listGtmCampaignStepsDescription, listGtmCampaignSteps)
}

func NewUpdateGtmCampaignStepTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMTool(gtmDeps{repo, svc}, ToolUpdateGtmCampaignStep, updateGtmCampaignStepDescription, updateGtmCampaignStep)
}

func (f *ToolsFactory) ListGtmCampaignSteps() Tool {
	return NewListGtmCampaignStepsTool(f.store(), f.gtm())
}

func (f *ToolsFactory) UpdateGtmCampaignStep() Tool {
	return NewUpdateGtmCampaignStepTool(f.store(), f.gtm())
}
