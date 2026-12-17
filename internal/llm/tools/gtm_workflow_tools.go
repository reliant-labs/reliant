// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// The GTM linked-workflow tools: an agent reads a workflow template, tailors
// it into one of the user's workflows with create_workflow, and links that
// workflow to a campaign. They never enable anything: enabling a workflow is
// a person's act, in the automation dialog (the activation tools need an
// interactive approval, and are withheld from unattended runs).

const (
	ToolLinkGtmWorkflow        = names.ToolLinkGtmWorkflow
	ToolGetGtmWorkflowTemplate = names.ToolGetGtmWorkflowTemplate
)

// GTMWorkflowService is the part of gtm.Service the linked-workflow tools
// call. The factory's GTM service satisfies it; one that does not makes the
// tools report GTM unavailable.
type GTMWorkflowService interface {
	LinkCampaignWorkflow(ctx context.Context, actor gtm.Actor, in gtm.LinkCampaignWorkflowInput) (gtm.LinkCampaignWorkflowResult, error)
	ListWorkflowTemplates(ctx context.Context, actor gtm.Actor, in gtm.ListWorkflowTemplatesInput) (gtm.ListWorkflowTemplatesResult, error)
	GetWorkflowTemplate(ctx context.Context, actor gtm.Actor, in gtm.GetWorkflowTemplateInput) (gtm.WorkflowTemplate, error)
}

const gtmWorkflowPurpose = "GTM_WORKFLOW_PURPOSE_"

// gtmWorkflowSentinels are the linked-workflow errors whose fixed message a
// tool may return as is.
var gtmWorkflowSentinels = []error{
	gtm.ErrWorkflowsUnavailable, gtm.ErrWorkflowOtherOrg, gtm.ErrTooManyCampaignWorkflows, gtm.ErrWorkflowOrgUnset,
	gtm.ErrWorkflowTemplateExists, gtm.ErrTooManyWorkflowTemplates,
}

func gtmWorkflowFailure(err error, notFound string, write bool) ToolResponse {
	for _, safe := range gtmWorkflowSentinels {
		if errors.Is(err, safe) {
			msg := svcerr.ToConnect(safe).Message()
			// The one write failure that saved something: the link is
			// there, only the workflow's org is not set.
			if write && safe != gtm.ErrWorkflowOrgUnset {
				msg += ". Nothing was saved."
			}
			return NewTextErrorResponse(msg)
		}
	}
	return gtmFailure(err, notFound, write)
}

// gtmWorkflowTool is one linked-workflow tool.
type gtmWorkflowTool[P any] struct {
	repo        runCallerStore
	svc         GTMWorkflowService
	name        string
	description string
	run         func(ctx context.Context, svc GTMWorkflowService, actor gtm.Actor, p P) ToolResponse
}

func newGTMWorkflowTool[P any](repo runCallerStore, svc GTMService, name, description string, run func(context.Context, GTMWorkflowService, gtm.Actor, P) ToolResponse) Tool {
	wf, _ := svc.(GTMWorkflowService)
	return NewToolWrapper[P, ToolResponse](&gtmWorkflowTool[P]{repo: repo, svc: wf, name: name, description: description, run: run})
}

func (t *gtmWorkflowTool[P]) Name() string        { return t.name }
func (t *gtmWorkflowTool[P]) Description() string { return t.description + gtmAgentLimits }

// RequiresPermission is false: a link records which campaign a workflow
// works for, and runs or enables nothing.
func (t *gtmWorkflowTool[P]) RequiresPermission(P) (bool, error) { return false, nil }

func (t *gtmWorkflowTool[P]) Execute(ctx *rctx.ToolContext, p P) (ToolResponse, error) {
	actor, failure := gtmActor(ctx, t.repo)
	if failure != nil {
		return *failure, nil
	}
	if t.svc == nil {
		return NewTextErrorResponse(gtmUnavailable), nil
	}
	return t.run(ctx.Context, t.svc, actor, p), nil
}

// =============================================================================
// get_gtm_workflow_template
// =============================================================================

type GetGtmWorkflowTemplateParams struct {
	Key string `json:"key,omitempty" jsonschema:"description=The template's key (e.g. prospect-finder). Omit it to list the org's templates."`
	// StartLine pages a definition too long for one result.
	StartLine   int `json:"start_line,omitempty" jsonschema:"minimum=1,description=The definition's first line to return (1-based). Only for a definition too long for one result: the result names the start_line that continues."`
	StartColumn int `json:"start_column,omitempty" jsonschema:"minimum=1,description=1-based byte column within start_line. Use next_start_column from the previous result for oversized lines."`
}

// gtmTemplateDefinitionBudget is how much of a template's definition one
// get_gtm_workflow_template result carries, JSON-escaped, leaving the rest of
// the tool output ceiling (MaxOutputSize) to its other fields.
const gtmTemplateDefinitionBudget = MaxOutputSize - 8_000

// gtmDefinitionWindow is the part of def from line start (1-based) whose
// JSON encoding fits budget: the lines, their range, and the total.
func gtmDefinitionWindow(def string, start, column, budget int) (window string, first, last, total, nextLine, nextColumn int) {
	lines := strings.SplitAfter(def, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	total = len(lines)
	first = max(start, 1)
	last = first - 1
	if first > total {
		return
	}
	offset := min(max(column-1, 0), len(lines[first-1]))
	for offset > 0 && offset < len(lines[first-1]) && !utf8.RuneStart(lines[first-1][offset]) {
		offset--
	}
	// Count the JSON encoding of each rune, not its source bytes: quotes,
	// backslashes and control characters can expand substantially.
	size := 2
	var part strings.Builder
	defer func() { window = part.String() }()
	for i := first - 1; i < total; i++ {
		line := lines[i]
		for j := offset; j < len(line); {
			_, n := utf8.DecodeRuneInString(line[j:])
			b, _ := json.Marshal(line[j : j+n])
			if size+len(b)-2 > budget {
				nextLine, nextColumn = i+1, j+1
				return
			}
			size += len(b) - 2
			part.WriteString(line[j : j+n])
			last = i + 1
			j += n
		}
		offset = 0
	}
	return
}

// gtmJSONPrefix is the longest prefix of s, cut at a rune boundary, whose
// JSON encoding fits budget, and whether it is shorter than s.
func gtmJSONPrefix(s string, budget int) (string, bool) {
	size := 2
	for i, r := range s {
		b, _ := json.Marshal(string(r))
		if size+len(b)-2 > budget {
			return s[:i], true
		}
		size += len(b) - 2
	}
	return s, false
}

const getGtmWorkflowTemplateDescription = "Read one of the org's GTM workflow templates by key (prospect-finder, drafter, reply-watcher, follow-up-sender, crm-sync, blog-publisher, founder-reminders, fundraising-research, fundraising-review, growth-review, investor-finder, investor-update, teardown-outreach, rebuild-outreach, event-finder, event-calendar, video-shotlist, or one the org added), or list them with no key. " +
	"A template is workflow YAML to tailor for one campaign: create the workflow from it with create_workflow gtm_template (its key; never copy a long definition by hand), then with edit_workflow set inputs.campaign_id's default to the campaign's id (the reply-watcher has none: one per mailbox covers every campaign) and adjust the schedule and the TAILOR lines (ask the person for what only they know), then call link_gtm_workflow with the new workflow's id. " +
	"A long definition arrives in parts: definition_lines says which lines this result holds, and next_start_line plus next_start_column give the start_line and 1-based byte start_column that continue losslessly (including within a long line); description_md comes with the first part only (description_truncated true when it was cut to fit). " +
	"run_on says where the workflow must run: needs_mcp means a machine, because MCP servers (Apollo, a CRM) are not reachable from a no-machine run, and needs_machine means a machine too (for example one with the site repository checked out). " +
	"available false means a tool it names (missing_tools) is not part of Reliant here yet: do not create the workflow; tell the person it is not usable yet. " +
	"Never enable the workflow and never call an activation tool: tell the person to review it in the workflow builder and enable it from the automation dialog, on the machine or pool run_on names, in a GTM project they own (they create one if they have none; it needs no repo)."

func getGtmWorkflowTemplate(ctx context.Context, svc GTMWorkflowService, actor gtm.Actor, p GetGtmWorkflowTemplateParams) ToolResponse {
	key := strings.TrimSpace(p.Key)
	if key == "" {
		res, err := svc.ListWorkflowTemplates(ctx, actor, gtm.ListWorkflowTemplatesInput{})
		if err != nil {
			return gtmWorkflowFailure(err, "Not found.", false)
		}
		type entry struct {
			Key          string   `json:"key"`
			Name         string   `json:"name"`
			Purpose      string   `json:"purpose"`
			NeedsMCP     bool     `json:"needs_mcp"`
			NeedsMachine bool     `json:"needs_machine"`
			Available    bool     `json:"available"`
			MissingTools []string `json:"missing_tools,omitempty"`
			Description  string   `json:"description_md"`
		}
		out := make([]entry, 0, len(res.Templates))
		for _, t := range res.Templates {
			out = append(out, entry{Key: t.Key, Name: t.Name, Purpose: gtmShort(gtmWorkflowPurpose, string(t.Purpose)), NeedsMCP: t.NeedsMCP,
				NeedsMachine: t.NeedsMachine, Available: t.Available, MissingTools: t.MissingTools, Description: t.DescriptionMD})
		}
		return gtmJSON(struct {
			Templates []entry `json:"templates"`
		}{out})
	}
	t, err := svc.GetWorkflowTemplate(ctx, actor, gtm.GetWorkflowTemplateInput{Key: key})
	if err != nil {
		return gtmWorkflowFailure(err, gtmNotFound("workflow template", key, "get_gtm_workflow_template with no key"), false)
	}
	type pool struct {
		ID   string `json:"id"`
		Name string `json:"name,omitempty"`
	}
	// The description comes with the first part only, and at most half the
	// budget of it, so every part has room to make progress on the definition.
	var description string
	var descriptionCut bool
	if p.StartLine <= 1 && p.StartColumn <= 1 {
		description, descriptionCut = gtmJSONPrefix(t.DescriptionMD, gtmTemplateDefinitionBudget/2)
	}
	descriptionJSON, _ := json.Marshal(description)
	window, first, last, total, nextLine, nextColumn := gtmDefinitionWindow(t.Definition, p.StartLine, p.StartColumn, gtmTemplateDefinitionBudget-len(descriptionJSON)-len(t.MissingTools)*64)
	out := struct {
		Key                string   `json:"key"`
		Name               string   `json:"name"`
		Purpose            string   `json:"purpose"`
		DescriptionMD      string   `json:"description_md,omitempty"`
		DescriptionCut     bool     `json:"description_truncated,omitempty"`
		Definition         string   `json:"definition"`
		DefinitionLines    string   `json:"definition_lines,omitempty"`
		NextStartLine      int      `json:"next_start_line,omitempty"`
		NextStartColumn    int      `json:"next_start_column,omitempty"`
		NeedsMCP           bool     `json:"needs_mcp"`
		NeedsMachine       bool     `json:"needs_machine"`
		DefaultMachinePool *pool    `json:"default_machine_pool,omitempty"`
		Available          bool     `json:"available"`
		MissingTools       []string `json:"missing_tools,omitempty"`
		NotUsable          string   `json:"not_usable,omitempty"`
		RunOn              string   `json:"run_on"`
		Revision           int32    `json:"revision"`
	}{
		Key: t.Key, Name: t.Name, Purpose: gtmShort(gtmWorkflowPurpose, string(t.Purpose)), DescriptionMD: description,
		DescriptionCut: descriptionCut, Definition: window, NeedsMCP: t.NeedsMCP, NeedsMachine: t.NeedsMachine, Available: t.Available, MissingTools: t.MissingTools,
		RunOn: gtmWorkflowRunOn(t), Revision: t.Revision,
	}
	if !t.Available {
		out.NotUsable = "This template is not usable yet: Reliant here does not have these tools it needs: " + strings.Join(t.MissingTools, ", ") +
			". Do not create a workflow from it; tell the person it is not usable yet, and why."
	}
	if first != 1 || p.StartColumn > 1 || last != total || nextLine != 0 {
		out.DefinitionLines = fmt.Sprintf("%d-%d of %d", first, last, total)
		out.NextStartLine, out.NextStartColumn = nextLine, nextColumn
	}
	if t.DefaultMachinePoolID != "" {
		out.DefaultMachinePool = &pool{ID: t.DefaultMachinePoolID, Name: t.DefaultMachinePoolName}
	}
	return gtmJSON(out)
}

// gtmTemplateSource is create_workflow's gtm_template: the definition of the
// caller's org's template, read as the agent the chat runs as (the same
// gate and org as get_gtm_workflow_template). Nil when svc is no GTM
// service.
func gtmTemplateSource(repo runCallerStore, svc GTMService) GTMTemplateSource {
	wf, ok := svc.(GTMWorkflowService)
	if !ok || wf == nil {
		return nil
	}
	return func(ctx *rctx.ToolContext, key string) (string, error) {
		actor, failure := gtmActor(ctx, repo)
		if failure != nil {
			return "", errors.New(failure.Content)
		}
		t, err := wf.GetWorkflowTemplate(ctx.Context, actor, gtm.GetWorkflowTemplateInput{Key: key})
		if err != nil {
			return "", errors.New(gtmWorkflowFailure(err, gtmNotFound("workflow template", key, "get_gtm_workflow_template with no key"), false).Content)
		}
		if !t.Available {
			return "", fmt.Errorf("the GTM workflow template %s is not usable yet: Reliant here does not have these tools it needs: %s. Do not create a workflow from it; tell the person", key, strings.Join(t.MissingTools, ", "))
		}
		return t.Definition, nil
	}
}

// gtmEnableInProject is what the agent relays about the project an
// activation needs: enabling takes a project the enabling person owns, and
// GTM is org-level, so each person who enables uses a small GTM project of
// their own.
const gtmEnableInProject = "Enable it in a GTM project you own. Create one if you don't have one; it needs no repo."

// gtmWorkflowRunOn is what the agent tells the person about where to enable
// a workflow made from t.
func gtmWorkflowRunOn(t gtm.WorkflowTemplate) string {
	project := " Also tell the person: \"" + gtmEnableInProject + "\""
	var need, where string
	switch {
	case t.NeedsMCP:
		need = "Needs MCP, so it must run on a machine"
		where = "a machine or machine pool of their own where the MCP servers it uses are configured"
	case t.NeedsMachine:
		need = "Needs a machine (no MCP)"
		where = "a machine of their own with what description_md names, such as a checkout of the site repository"
	default:
		return "No MCP and no machine needed: enabling it with no machine (no_machine) is fine." + project
	}
	switch {
	case t.DefaultMachinePoolID != "" && t.DefaultMachinePoolName != "":
		return need + ": tell the person to enable it on the machine pool \"" + t.DefaultMachinePoolName + "\" (id " + t.DefaultMachinePoolID + "), never with no machine." + project
	case t.DefaultMachinePoolID != "":
		// The pool is named only for its owner: this one is another person's
		// (or gone), so the caller cannot enable on it.
		return need + ". The template's default machine pool (id " + t.DefaultMachinePoolID + ") is another person's pool, so it cannot be used here: tell the person to enable it on " + where + ", never with no machine." + project
	}
	return need + ": tell the person to enable it on " + where + ", never with no machine. No default pool is set; a person can set one on the template." + project
}

// =============================================================================
// link_gtm_workflow
// =============================================================================

type LinkGtmWorkflowParams struct {
	CampaignID string `json:"campaign_id" jsonschema:"required,description=The campaign (list_gtm_campaigns)."`
	WorkflowID string `json:"workflow_id" jsonschema:"required,description=The workflow's id, as create_workflow returned it."`
	Purpose    string `json:"purpose" jsonschema:"required,enum=PROSPECT_FINDER,enum=DRAFTER,enum=REPLY_WATCHER,enum=FOLLOW_UP_SENDER,enum=CRM_SYNC,enum=BLOG_PUBLISHER,enum=OTHER,enum=SIGNAL_WATCH,description=What the workflow does for the campaign."`
	Label      string `json:"label,omitempty" jsonschema:"description=A short label shown with the link (at most 100 characters)."`
}

const linkGtmWorkflowDescription = "Link one of the user's workflows (create_workflow's id) to a GTM campaign, as what it does for it (purpose), so the campaign's Workflows tab lists it with its status. " +
	"Linking a workflow already linked to the campaign changes nothing. It never enables the workflow: after linking, tell the person to review it and enable it from the automation dialog, where the template's run_on says, and: \"" + gtmEnableInProject + "\""

func linkGtmWorkflow(ctx context.Context, svc GTMWorkflowService, actor gtm.Actor, p LinkGtmWorkflowParams) ToolResponse {
	res, err := svc.LinkCampaignWorkflow(ctx, actor, gtm.LinkCampaignWorkflowInput{
		CampaignID: strings.TrimSpace(p.CampaignID),
		WorkflowID: strings.TrimSpace(p.WorkflowID),
		Purpose:    gtm.WorkflowPurpose(gtmLong(gtmWorkflowPurpose, p.Purpose)),
		Label:      p.Label,
	})
	if err != nil {
		return gtmWorkflowFailure(err, gtmNotFound("campaign", p.CampaignID, "list_gtm_campaigns"), true)
	}
	w := res.Workflow
	return gtmJSON(struct {
		LinkID       string `json:"link_id"`
		CampaignID   string `json:"campaign_id"`
		WorkflowID   string `json:"workflow_id"`
		WorkflowName string `json:"workflow_name,omitempty"`
		Purpose      string `json:"purpose"`
		Label        string `json:"label,omitempty"`
		Created      bool   `json:"created"`
		Enabled      bool   `json:"enabled"`
		Next         string `json:"next"`
	}{
		LinkID: w.ID, CampaignID: w.CampaignID, WorkflowID: w.WorkflowID, WorkflowName: w.WorkflowName,
		Purpose: gtmShort(gtmWorkflowPurpose, string(w.Purpose)), Label: w.Label, Created: res.Created, Enabled: w.Activity.Enabled,
		Next: "Linked, not enabled. Ask the person to review the workflow in the builder, mark it complete, and enable it from the automation dialog (project, machine or no machine, connection). Tell them: \"" + gtmEnableInProject + "\" Do not enable it yourself.",
	})
}

func NewGetGtmWorkflowTemplateTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMWorkflowTool(repo, svc, ToolGetGtmWorkflowTemplate, getGtmWorkflowTemplateDescription, getGtmWorkflowTemplate)
}

func NewLinkGtmWorkflowTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMWorkflowTool(repo, svc, ToolLinkGtmWorkflow, linkGtmWorkflowDescription, linkGtmWorkflow)
}

func (f *ToolsFactory) GetGtmWorkflowTemplate() Tool {
	return NewGetGtmWorkflowTemplateTool(f.store(), f.gtm())
}
func (f *ToolsFactory) LinkGtmWorkflow() Tool { return NewLinkGtmWorkflowTool(f.store(), f.gtm()) }
