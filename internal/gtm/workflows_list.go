// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Every GTM workflow of an org (ListWorkflows): the ones linked to a campaign,
// and the ones that name a GTM tool, which nobody has to link. It makes a fixed
// number of reads however many workflows and campaigns there are.

// Limits.
const (
	// MaxListedWorkflows is the most workflows ListWorkflows returns.
	MaxListedWorkflows = 200
	// maxWorkflowCandidates is the most workflows it reads to find them: more
	// than it returns, as one that only mentions a GTM tool in a prompt or a
	// comment is read and then left out.
	maxWorkflowCandidates = 3 * MaxListedWorkflows
	// maxListedWorkflowLinks is the most campaign links it reads.
	maxListedWorkflowLinks = 2000
	// maxWorkflowDescriptionLen cuts a workflow's own description.
	maxWorkflowDescriptionLen = 1000
)

// WorkflowTriggerKind is what starts a workflow.
type WorkflowTriggerKind string

// WorkflowTriggerKind values.
const (
	WorkflowTriggerSchedule      WorkflowTriggerKind = "GTM_WORKFLOW_TRIGGER_KIND_SCHEDULE"
	WorkflowTriggerIntegration   WorkflowTriggerKind = "GTM_WORKFLOW_TRIGGER_KIND_INTEGRATION"
	WorkflowTriggerWebhook       WorkflowTriggerKind = "GTM_WORKFLOW_TRIGGER_KIND_WEBHOOK"
	WorkflowTriggerWorkflowEvent WorkflowTriggerKind = "GTM_WORKFLOW_TRIGGER_KIND_WORKFLOW_EVENT"
	WorkflowTriggerOther         WorkflowTriggerKind = "GTM_WORKFLOW_TRIGGER_KIND_OTHER"
)

// WorkflowSchedule is the schedule a trigger runs on.
type WorkflowSchedule struct {
	Cron     []string
	Interval string
	// Timezone is an IANA zone, "" for UTC, or "owner".
	Timezone string
	// Own is the owner's own schedule over the declared one.
	Own bool
}

// WorkflowTrigger is one thing that starts a workflow.
type WorkflowTrigger struct {
	// ID is the activation's; "" for a declared trigger not set up yet, or
	// for a reader who is not its owner.
	ID      string
	Kind    WorkflowTriggerKind
	Enabled bool
	// Schedule is set for WorkflowTriggerSchedule.
	Schedule *WorkflowSchedule
	// Integration and Events are set for WorkflowTriggerIntegration.
	Integration string
	Events      []string
}

// WorkflowLink is a workflow's link to a campaign.
type WorkflowLink struct {
	WorkflowID   string          `bun:"workflow_id"`
	CampaignID   string          `bun:"campaign_id"`
	CampaignName string          `bun:"campaign_name"`
	Purpose      WorkflowPurpose `bun:"purpose"`
	Label        string          `bun:"label"`
}

// Workflow is one of the org's GTM workflows.
type Workflow struct {
	ID      string
	Name    string
	Slug    string
	OwnerID string
	// Description is "" for a workflow the actor may not read.
	Description string
	// Campaigns are the ones it works for, by name; Purpose is "" for one
	// that only its campaign_id input names.
	Campaigns []WorkflowLink
	// CampaignUnset is a workflow that takes a campaign and has none.
	CampaignUnset bool
	Complete      bool
	// Triggers is what starts it: its activations' triggers, or the ones it
	// declares before it has any.
	Triggers []WorkflowTrigger
	Activity WorkflowActivity
}

// ListWorkflowsResult is Service.ListWorkflows' result.
type ListWorkflowsResult struct {
	Workflows []Workflow
	// Truncated is more workflows, or links, than were read.
	Truncated bool
}

// ListWorkflows lists the org's GTM workflows the actor may see.
func (s *service) ListWorkflows(ctx context.Context, actor Actor) (ListWorkflowsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListWorkflowsResult{}, err
	}
	if s.workflows == nil {
		return ListWorkflowsResult{}, nil
	}
	links, err := s.store.ListWorkflowLinks(ctx, actor.OrgID, maxListedWorkflowLinks+1)
	if err != nil {
		return ListWorkflowsResult{}, err
	}
	var res ListWorkflowsResult
	if len(links) > maxListedWorkflowLinks {
		links, res.Truncated = links[:maxListedWorkflowLinks], true
	}
	linksOf := map[string][]WorkflowLink{}
	var linked []string
	for _, l := range links {
		if _, ok := linksOf[l.WorkflowID]; !ok {
			linked = append(linked, l.WorkflowID)
		}
		linksOf[l.WorkflowID] = append(linksOf[l.WorkflowID], l)
	}
	sources, err := s.workflows.ListGTM(ctx, actor.OrgID, actor.UserID, linked, maxWorkflowCandidates+1)
	if err != nil {
		return ListWorkflowsResult{}, err
	}
	if len(sources) > maxWorkflowCandidates {
		sources, res.Truncated = sources[:maxWorkflowCandidates], true
	}

	defs := make(map[string]workflowDefinition, len(sources))
	ids := make([]string, 0, len(sources))
	for _, src := range sources {
		def := parseWorkflowDefinition(src.Definition)
		// The catalog matched the text; a tool named only in a comment or a
		// prompt is not one the workflow uses.
		if len(linksOf[src.ID]) == 0 && !def.usesGTM {
			continue
		}
		if len(ids) == MaxListedWorkflows {
			res.Truncated = true
			break
		}
		defs[src.ID] = def
		ids = append(ids, src.ID)
	}
	var acts map[string]WorkflowActivity
	if s.triggers != nil && len(ids) > 0 {
		// Unlike a campaign's list, a failed read fails this one: a row would
		// say "not enabled" of a workflow that runs.
		if acts, err = s.triggers.ForWorkflows(ctx, actor.OrgID, actor.UserID, ids); err != nil {
			return ListWorkflowsResult{}, err
		}
	}
	for _, src := range sources {
		def, ok := defs[src.ID]
		if !ok {
			continue
		}
		w := Workflow{
			ID: src.ID, Name: src.Name, Slug: src.Slug, OwnerID: src.OwnerID, Complete: src.Complete,
			Description: def.description, Campaigns: linksOf[src.ID], Triggers: def.triggers, Activity: acts[src.ID],
		}
		if w.Activity.Activations > 0 {
			w.Triggers = w.Activity.Triggers
		}
		res.Workflows = append(res.Workflows, w)
	}
	if err := s.addInputCampaigns(ctx, actor.OrgID, res.Workflows, defs); err != nil {
		return ListWorkflowsResult{}, err
	}
	sort.SliceStable(res.Workflows, func(i, j int) bool {
		return strings.ToLower(res.Workflows[i].Name) < strings.ToLower(res.Workflows[j].Name)
	})
	return res, nil
}

// addInputCampaigns adds to each workflow the campaigns its campaign_id input
// names and no link does: its activations' values, else the input's default.
// Only a workflow the actor may read has a definition, so only its input is
// told.
func (s *service) addInputCampaigns(ctx context.Context, orgID string, ws []Workflow, defs map[string]workflowDefinition) error {
	inputs := map[string][]string{}
	var ids []string
	for _, w := range ws {
		def := defs[w.ID]
		if !def.takesCampaign {
			continue
		}
		named := w.Activity.CampaignIDs
		if len(named) == 0 && def.campaignID != "" {
			named = []string{def.campaignID}
		}
		inputs[w.ID] = named
		ids = append(ids, named...)
	}
	names := map[string]string{}
	if len(ids) > 0 {
		var err error
		if names, err = s.store.CampaignNames(ctx, orgID, ids); err != nil {
			return err
		}
	}
	for i := range ws {
		w := &ws[i]
		have := map[string]bool{}
		for _, c := range w.Campaigns {
			have[c.CampaignID] = true
		}
		for _, id := range inputs[w.ID] {
			if name, ok := names[id]; ok && !have[id] {
				have[id] = true
				w.Campaigns = append(w.Campaigns, WorkflowLink{WorkflowID: w.ID, CampaignID: id, CampaignName: name})
			}
		}
		w.CampaignUnset = defs[w.ID].takesCampaign && len(w.Campaigns) == 0
		sort.SliceStable(w.Campaigns, func(a, b int) bool { return w.Campaigns[a].CampaignName < w.Campaigns[b].CampaignName })
	}
	return nil
}

// workflowDefinition is what a workflow's YAML says that the list shows.
type workflowDefinition struct {
	usesGTM     bool
	description string
	// takesCampaign is a declared inputs.campaign_id; campaignID its default.
	takesCampaign bool
	campaignID    string
	triggers      []WorkflowTrigger
}

// parseWorkflowDefinition reads def leniently: a draft may be half written,
// and a part that does not decode is left out. It never validates.
func parseWorkflowDefinition(def string) workflowDefinition {
	var out workflowDefinition
	var root yaml.Node
	if def == "" || yaml.Unmarshal([]byte(def), &root) != nil {
		return out
	}
	out.usesGTM = len(namedTools(&root, gtmTool)) > 0
	var doc struct {
		Description string                 `yaml:"description"`
		Inputs      map[string]yaml.Node   `yaml:"inputs"`
		Triggers    []map[string]yaml.Node `yaml:"triggers"`
	}
	// A type error leaves out what does not fit and keeps the rest.
	_ = root.Decode(&doc)
	out.description = truncateRunes(strings.TrimSpace(doc.Description), maxWorkflowDescriptionLen)
	if in, ok := doc.Inputs["campaign_id"]; ok {
		out.takesCampaign = true
		var input struct {
			Default string `yaml:"default"`
		}
		_ = in.Decode(&input)
		out.campaignID = input.Default
	}
	for _, t := range doc.Triggers {
		out.triggers = append(out.triggers, declaredTrigger(t))
	}
	return out
}

func declaredTrigger(t map[string]yaml.Node) WorkflowTrigger {
	if n, ok := t["schedule"]; ok {
		var src struct {
			Cron     yamlStrings `yaml:"cron"`
			Interval string      `yaml:"interval"`
			Timezone string      `yaml:"timezone"`
		}
		_ = n.Decode(&src)
		return WorkflowTrigger{Kind: WorkflowTriggerSchedule, Schedule: &WorkflowSchedule{Cron: src.Cron, Interval: src.Interval, Timezone: src.Timezone}}
	}
	if n, ok := t["integration"]; ok {
		var src struct {
			Integration string      `yaml:"integration"`
			Events      yamlStrings `yaml:"events"`
		}
		_ = n.Decode(&src)
		return WorkflowTrigger{Kind: WorkflowTriggerIntegration, Integration: src.Integration, Events: src.Events}
	}
	if _, ok := t["webhook"]; ok {
		return WorkflowTrigger{Kind: WorkflowTriggerWebhook}
	}
	if _, ok := t["workflow_event"]; ok {
		return WorkflowTrigger{Kind: WorkflowTriggerWorkflowEvent}
	}
	return WorkflowTrigger{Kind: WorkflowTriggerOther}
}

// yamlStrings is a list of strings that workflow YAML may write as one.
type yamlStrings []string

// UnmarshalYAML implements yaml.Unmarshaler.
func (s *yamlStrings) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = yamlStrings{n.Value}
		return nil
	}
	var list []string
	err := n.Decode(&list)
	*s = list
	return err
}

// gtmTool reports whether a tools entry names GTM's own tools: one, a glob of
// them, or their tag. The names are the registry's (TestGTMToolNames); the
// catalog's text match (store.ListGTMWorkflowDrafts) looks for the same.
func gtmTool(name string) bool {
	return !strings.HasPrefix(name, "!") && !strings.HasPrefix(name, "mcp__") &&
		(strings.Contains(name, "_gtm_") || name == "tag:gtm")
}
