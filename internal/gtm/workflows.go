// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/store"
)

// Linked workflows: the user workflows that work for a campaign
// (gtm_campaign_workflows), and the org's workflow templates an agent
// tailors them from (gtm_workflow_templates).
//
// A workflow is a saved workflow of the workflows domain, reached through
// WorkflowCatalog; its activations and firings through TriggerStatus. Linking
// records which campaign a workflow works for and never enables it: enabling
// is a person's act, through the trigger service, as that person.

// WorkflowPurpose is what a linked workflow does for its campaign.
type WorkflowPurpose string

// WorkflowPurpose values.
const (
	WorkflowProspectFinder WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER"
	WorkflowDrafter        WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_DRAFTER"
	WorkflowReplyWatcher   WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_REPLY_WATCHER"
	WorkflowFollowUpSender WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER"
	WorkflowCRMSync        WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_CRM_SYNC"
	WorkflowBlogPublisher  WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER"
	WorkflowOther          WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_OTHER"
	// These workflows are org-wide: their templates declare no campaign_id.
	WorkflowSignalWatch   WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH"
	WorkflowEventFinder   WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_EVENT_FINDER"
	WorkflowEventFollowUp WorkflowPurpose = "GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP"
)

var workflowPurposes = []WorkflowPurpose{
	WorkflowProspectFinder, WorkflowDrafter, WorkflowReplyWatcher, WorkflowFollowUpSender,
	WorkflowCRMSync, WorkflowBlogPublisher, WorkflowOther, WorkflowSignalWatch, WorkflowEventFinder, WorkflowEventFollowUp,
}

// orgWidePurposes are the purposes whose templates work for no one
// campaign, so declare no inputs.campaign_id.
var orgWidePurposes = []WorkflowPurpose{WorkflowReplyWatcher, WorkflowSignalWatch, WorkflowEventFinder, WorkflowEventFollowUp}

// WorkflowTemplateSource is who wrote a workflow template.
type WorkflowTemplateSource string

// WorkflowTemplateSource values.
const (
	WorkflowTemplateSeed   WorkflowTemplateSource = "GTM_WORKFLOW_TEMPLATE_SOURCE_SEED"
	WorkflowTemplatePerson WorkflowTemplateSource = "GTM_WORKFLOW_TEMPLATE_SOURCE_PERSON"
)

// WorkflowRunState is how a linked workflow's latest firing went. "" is
// never fired.
type WorkflowRunState string

// WorkflowRunState values.
const (
	WorkflowRunPending      WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_PENDING"
	WorkflowRunSkipped      WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_SKIPPED"
	WorkflowRunLaunchFailed WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_LAUNCH_FAILED"
	WorkflowRunRunning      WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_RUNNING"
	WorkflowRunSucceeded    WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_SUCCEEDED"
	WorkflowRunFailed       WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_FAILED"
	WorkflowRunCancelled    WorkflowRunState = "GTM_WORKFLOW_RUN_STATE_CANCELLED"
)

// Limits.
const (
	// MaxCampaignWorkflows is the most workflows one campaign links.
	MaxCampaignWorkflows = 50
	// MaxWorkflowTemplates is the most workflow templates an org holds.
	MaxWorkflowTemplates = 100
	// MaxWorkflowTemplateBytes caps a template's definition.
	MaxWorkflowTemplateBytes = 262144
	maxWorkflowLabelLen      = 100
	maxWorkflowTemplateName  = 100
	maxMachinePoolIDLen      = 200
)

var (
	workflowTemplateKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	machinePoolID       = regexp.MustCompile(`^[A-Za-z0-9_.:-]*$`)
)

// Errors of the linked workflows.
var (
	// ErrWorkflowsUnavailable is a link with no workflow catalog wired.
	ErrWorkflowsUnavailable = svcerr.Unavailable("workflows are not available here")
	// ErrWorkflowOtherOrg is a link to a workflow that belongs to another
	// organization than the campaign's (FailedPrecondition). Only a
	// workflow the caller may read gets this far, so it reveals nothing.
	ErrWorkflowOtherOrg = svcerr.FailedPrecondition("the workflow belongs to another organization than the campaign")
	// ErrTooManyCampaignWorkflows is a link past MaxCampaignWorkflows.
	ErrTooManyCampaignWorkflows = svcerr.ResourceExhausted(fmt.Sprintf("a campaign links at most %d workflows", MaxCampaignWorkflows))
	// ErrWorkflowOrgUnset is a link that was saved to a workflow whose org
	// could not then be set (Unavailable): the link stays, the workflow
	// lists as missing until it is linked again, which sets it.
	ErrWorkflowOrgUnset = svcerr.Unavailable("the link was saved, but the workflow's organization could not be set: link it again")
	// ErrWorkflowTemplateExists is a template key the org already holds.
	ErrWorkflowTemplateExists = svcerr.AlreadyExists("a workflow template with this key exists")
	// ErrTooManyWorkflowTemplates is a template past MaxWorkflowTemplates.
	ErrTooManyWorkflowTemplates = svcerr.ResourceExhausted(fmt.Sprintf("an organization holds at most %d workflow templates", MaxWorkflowTemplates))
)

// WorkflowInfo is a saved workflow as GTM sees it.
type WorkflowInfo struct {
	ID      string
	Name    string
	Slug    string
	OwnerID string
	// OrgID is the workflow's org; "" for one that has none yet.
	OrgID string
	// Complete is a runnable workflow, not a draft.
	Complete bool
	// CallerOwns is the reader's read being the owner's (authz decided it,
	// in Get): only the owner's link stamps an org-less workflow's org.
	CallerOwns bool
}

// WorkflowCatalog is the workflows domain as linking reads and writes it
// (internal/app implements it over workflow_drafts).
type WorkflowCatalog interface {
	// Get returns workflow id as userID may read it (their own, or one
	// shared with an org they are a live member of). A workflow they may
	// not read is ErrNotFound, exactly as a missing one.
	Get(ctx context.Context, userID, id string) (WorkflowInfo, error)
	// AssignOrg gives ownerID's workflow id orgID when it has no org, under
	// the owner's org lock, and returns its org afterwards: orgID, or the org
	// it already had. A workflow that is not ownerID's is ErrNotFound.
	AssignOrg(ctx context.Context, ownerID, id, orgID string) (string, error)
	// Describe returns orgID's workflows among ids, by id. One that is
	// gone, or not orgID's, is absent. It is not scoped to a caller: it
	// serves every GTM member of the org the links they share.
	Describe(ctx context.Context, orgID string, ids []string) (map[string]WorkflowInfo, error)
	// ListGTM returns, in one read of at most limit, orgID's workflows among
	// linked, and those whose definition mentions a GTM tool that userID may
	// read (their own, or one shared with the org): the linked ones first,
	// then the most recently changed. A linked one userID may not read has no
	// Definition.
	ListGTM(ctx context.Context, orgID, userID string, linked []string, limit int) ([]WorkflowSource, error)
	// OfChat returns the id of the saved workflow chat chatID runs: its
	// owner's own, as a ref resolves. "" for a chat that runs none (a builtin
	// or a repository's workflow) or is gone. It is not scoped to a caller.
	OfChat(ctx context.Context, chatID string) (string, error)
	// CanOpenChat reports whether userID may open chat chatID; false for one
	// that is gone.
	CanOpenChat(ctx context.Context, userID, chatID string) (bool, error)
}

// WorkflowSource is a saved workflow with its YAML.
type WorkflowSource struct {
	WorkflowInfo
	// Definition is "" when the reader may not read the workflow: they see
	// it only as a campaign's link shows it.
	Definition string
}

// WorkflowActivity is what a workflow's activations in an org say about it.
// It carries no run content.
type WorkflowActivity struct {
	// Activations counts its activations in the org, enabled or not.
	Activations int
	// Enabled is any of them enabled.
	Enabled bool
	// LastFiredAt is the latest firing across them; nil if never.
	LastFiredAt *time.Time
	// LastRunState is how that firing went.
	LastRunState WorkflowRunState
	// LastRunChatID is the run it launched, if any.
	LastRunChatID string
	// Triggers is each activation's trigger, on the schedule it runs on.
	Triggers []WorkflowTrigger
	// CampaignIDs are the campaigns its activations set (inputs.campaign_id).
	CampaignIDs []string
}

// TriggerStatus reads workflows' activations and firings (internal/app
// implements it over the trigger store).
type TriggerStatus interface {
	// ForWorkflows returns, by workflow id, the activity of orgID's
	// workflows among ids: the activations of each workflow's owner in
	// orgID that run it. A workflow with none is absent. LastRunChatID and
	// each trigger's ID are set only where viewerID may read the activation
	// (authz: its owner), so a teammate sees the state, never the run (gap d).
	ForWorkflows(ctx context.Context, orgID, viewerID string, ids []string) (map[string]WorkflowActivity, error)
}

// ToolCatalog says which agent tools this deployment registers (internal/app
// implements it over the tool registry), so a template that names a tool not
// registered yet is reported unusable rather than tailored into a workflow
// that fails at run start.
type ToolCatalog interface {
	// Has reports whether the tool named name is registered.
	Has(name string) bool
}

// MachinePools names machine pools for display.
type MachinePools interface {
	// Name is poolID's name when userID may use it (their own), else "".
	Name(ctx context.Context, userID, poolID string) (string, error)
}

// CampaignWorkflow is one workflow linked to a campaign.
type CampaignWorkflow struct {
	ID              string
	OrgID           string
	CampaignID      string
	WorkflowID      string
	WorkflowName    string
	WorkflowSlug    string
	WorkflowOwnerID string
	Purpose         WorkflowPurpose
	Label           string
	CreatedBy       string
	CreatedAt       time.Time
	// WorkflowMissing is a workflow that is gone or no longer the org's.
	WorkflowMissing bool
	Complete        bool
	Activity        WorkflowActivity
}

// WorkflowTemplate is a workflow template.
type WorkflowTemplate struct {
	ID            string
	OrgID         string
	Key           string
	Name          string
	Purpose       WorkflowPurpose
	DescriptionMD string
	Definition    string
	Source        WorkflowTemplateSource
	NeedsMCP      bool
	// NeedsMachine is true when a run needs a machine: for MCP (NeedsMCP
	// implies it) or for what is on the machine, such as a checkout.
	NeedsMachine bool
	// DefaultMachinePoolID is the pool a person chose to enable it on.
	DefaultMachinePoolID string
	// DefaultMachinePoolName is its name, for the actor (MachinePools);
	// "" when it is not theirs or cannot be read.
	DefaultMachinePoolName string
	// Available is false when a tool its definition names is not registered
	// here (MissingTools, sorted): it cannot run yet. Read, not stored.
	Available    bool
	MissingTools []string
	// OrgWide is a definition with no inputs.campaign_id: it works for the
	// whole org. Read, not stored.
	OrgWide   bool
	Revision  int32
	UpdatedBy string
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ListCampaignWorkflowsInput is the input to Service.ListCampaignWorkflows.
type ListCampaignWorkflowsInput struct {
	CampaignID string
}

// ListCampaignWorkflowsResult is Service.ListCampaignWorkflows' result.
type ListCampaignWorkflowsResult struct {
	Workflows []CampaignWorkflow
}

// LinkCampaignWorkflowInput is the input to Service.LinkCampaignWorkflow.
type LinkCampaignWorkflowInput struct {
	CampaignID string
	WorkflowID string
	Purpose    WorkflowPurpose
	Label      string
}

// LinkCampaignWorkflowResult is Service.LinkCampaignWorkflow's result.
type LinkCampaignWorkflowResult struct {
	Workflow CampaignWorkflow
	// Created is false when the link existed: it is returned unchanged.
	Created bool
}

// UnlinkCampaignWorkflowInput is the input to Service.UnlinkCampaignWorkflow.
type UnlinkCampaignWorkflowInput struct {
	CampaignID string
	WorkflowID string
}

// ListWorkflowTemplatesInput is the input to Service.ListWorkflowTemplates.
type ListWorkflowTemplatesInput struct {
	// Purpose keeps one purpose's templates; "" is all.
	Purpose WorkflowPurpose
}

// ListWorkflowTemplatesResult is Service.ListWorkflowTemplates' result.
type ListWorkflowTemplatesResult struct {
	Templates []WorkflowTemplate
}

// GetWorkflowTemplateInput is the input to Service.GetWorkflowTemplate.
type GetWorkflowTemplateInput struct {
	Key string
}

// UpsertWorkflowTemplateInput is the input to Service.UpsertWorkflowTemplate.
// ID "" creates (Key, Name, Purpose and Definition required); otherwise a
// nil field is left alone.
type UpsertWorkflowTemplateInput struct {
	ID                   string
	ExpectedRevision     int32
	Key                  string
	Name                 *string
	Purpose              *WorkflowPurpose
	DescriptionMD        *string
	Definition           *string
	NeedsMCP             *bool
	NeedsMachine         *bool
	DefaultMachinePoolID *string
}

// UpsertWorkflowTemplateResult is Service.UpsertWorkflowTemplate's result.
type UpsertWorkflowTemplateResult struct {
	Template WorkflowTemplate
	Created  bool
}

// --- links ---

// ListCampaignWorkflows lists a campaign's links, oldest first, with what
// the workflows and their activations say now.
func (s *service) ListCampaignWorkflows(ctx context.Context, actor Actor, in ListCampaignWorkflowsInput) (ListCampaignWorkflowsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListCampaignWorkflowsResult{}, err
	}
	if err := checkID("campaign_id", in.CampaignID); err != nil {
		return ListCampaignWorkflowsResult{}, err
	}
	if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
		return ListCampaignWorkflowsResult{}, s.notFound(ctx, err, "campaign", in.CampaignID)
	}
	rows, err := s.store.ListCampaignWorkflows(ctx, actor.OrgID, in.CampaignID)
	if err != nil {
		return ListCampaignWorkflowsResult{}, err
	}
	out := make([]CampaignWorkflow, 0, len(rows))
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, campaignWorkflowFromRow(r))
		ids = append(ids, r.WorkflowID)
	}
	s.describeWorkflows(ctx, actor, out, ids)
	return ListCampaignWorkflowsResult{Workflows: out}, nil
}

// describeWorkflows fills each link's workflow and activity. Both are
// display: a read that fails is logged and leaves the fields unset.
func (s *service) describeWorkflows(ctx context.Context, actor Actor, links []CampaignWorkflow, ids []string) {
	if len(ids) == 0 {
		return
	}
	if s.workflows != nil {
		infos, err := s.workflows.Describe(ctx, actor.OrgID, ids)
		if err != nil {
			s.log.WarnContext(ctx, "gtm: describing linked workflows failed", "org_id", actor.OrgID, "error", err)
		} else {
			for i := range links {
				info, ok := infos[links[i].WorkflowID]
				if !ok {
					links[i].WorkflowMissing = true
					continue
				}
				links[i].WorkflowName, links[i].WorkflowSlug, links[i].Complete = info.Name, info.Slug, info.Complete
			}
		}
	}
	if s.triggers != nil {
		acts, err := s.triggers.ForWorkflows(ctx, actor.OrgID, actor.UserID, ids)
		if err != nil {
			s.log.WarnContext(ctx, "gtm: reading linked workflows' activations failed", "org_id", actor.OrgID, "error", err)
			return
		}
		for i := range links {
			links[i].Activity = acts[links[i].WorkflowID]
		}
	}
}

// LinkCampaignWorkflow links a workflow the actor may read to a campaign. A
// workflow with no org takes the campaign's; one of another org is refused.
// A link that exists is returned unchanged.
func (s *service) LinkCampaignWorkflow(ctx context.Context, actor Actor, in LinkCampaignWorkflowInput) (LinkCampaignWorkflowResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return LinkCampaignWorkflowResult{}, err
	}
	if err := firstErr(
		checkID("campaign_id", in.CampaignID),
		checkID("workflow_id", in.WorkflowID),
		checkLen("label", in.Label, 0, maxWorkflowLabelLen),
		checkWorkflowPurpose("purpose", in.Purpose),
	); err != nil {
		return LinkCampaignWorkflowResult{}, err
	}
	if _, err := s.store.GetCampaign(ctx, actor.OrgID, in.CampaignID); err != nil {
		return LinkCampaignWorkflowResult{}, s.notFound(ctx, err, "campaign", in.CampaignID)
	}
	if s.workflows == nil {
		return LinkCampaignWorkflowResult{}, ErrWorkflowsUnavailable
	}
	info, err := s.workflows.Get(ctx, actor.UserID, in.WorkflowID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return LinkCampaignWorkflowResult{}, &LinkError{Field: "workflow_id", ID: in.WorkflowID}
		}
		return LinkCampaignWorkflowResult{}, err
	}
	// A workflow with no org (written before orgs, or where no org was
	// known) becomes the campaign's, but only its owner's link stamps it: the
	// gate has just said the actor is a live member of this org. Anyone else
	// linking it reads as a missing workflow. The stamp is the workflows
	// domain's write, made after the link is: a link that fails stamps
	// nothing.
	assign := info.OrgID == ""
	switch {
	case assign && !info.CallerOwns:
		return LinkCampaignWorkflowResult{}, &LinkError{Field: "workflow_id", ID: in.WorkflowID}
	case !assign && info.OrgID != actor.OrgID:
		return LinkCampaignWorkflowResult{}, ErrWorkflowOtherOrg
	}
	now := s.now()
	row := &store.GtmCampaignWorkflow{
		ID:              ulid.Make().String(),
		OrgID:           actor.OrgID,
		CampaignID:      in.CampaignID,
		WorkflowID:      info.ID,
		WorkflowOwnerID: info.OwnerID,
		Purpose:         string(in.Purpose),
		Label:           in.Label,
		CreatedBy:       actor.UserID,
		CreatedAt:       now,
	}
	var res LinkCampaignWorkflowResult
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		existing, err := s.store.GetCampaignWorkflow(ctx, actor.OrgID, in.CampaignID, info.ID)
		switch {
		case err == nil:
			res = LinkCampaignWorkflowResult{Workflow: campaignWorkflowFromRow(existing)}
			return nil
		case !errors.Is(err, ErrNotFound):
			return err
		}
		n, err := s.store.CountCampaignWorkflows(ctx, actor.OrgID, in.CampaignID)
		if err != nil {
			return err
		}
		if n >= MaxCampaignWorkflows {
			return ErrTooManyCampaignWorkflows
		}
		r := *row
		if err := s.store.CreateCampaignWorkflow(ctx, &r); err != nil {
			return err
		}
		res = LinkCampaignWorkflowResult{Workflow: campaignWorkflowFromRow(&r), Created: true}
		return nil
	})
	if err != nil {
		return LinkCampaignWorkflowResult{}, err
	}
	if assign {
		// After the link, never before: across the two domains there is no
		// one transaction, so the failure left is a link whose workflow has
		// no org yet (listed as missing; linking again assigns it), never an
		// org stamped for a link that failed.
		org, err := s.workflows.AssignOrg(ctx, actor.UserID, info.ID, actor.OrgID)
		if err != nil {
			s.log.WarnContext(ctx, "gtm: setting a linked workflow's org failed", "workflow_id", info.ID, "error", err)
			return LinkCampaignWorkflowResult{}, ErrWorkflowOrgUnset
		}
		if org != actor.OrgID {
			// It took another org between the read and the stamp: undo the
			// link this call made.
			if res.Created {
				if _, derr := s.store.DeleteCampaignWorkflow(ctx, actor.OrgID, in.CampaignID, info.ID); derr != nil {
					s.log.WarnContext(ctx, "gtm: removing a link to a workflow of another org failed", "workflow_id", info.ID, "error", derr)
				}
			}
			return LinkCampaignWorkflowResult{}, ErrWorkflowOtherOrg
		}
	}
	links := []CampaignWorkflow{res.Workflow}
	s.describeWorkflows(ctx, actor, links, []string{info.ID})
	res.Workflow = links[0]
	return res, nil
}

// UnlinkCampaignWorkflow removes a workflow's link to a campaign; the
// workflow and its activations are untouched.
func (s *service) UnlinkCampaignWorkflow(ctx context.Context, actor Actor, in UnlinkCampaignWorkflowInput) error {
	if err := s.admit(ctx, actor); err != nil {
		return err
	}
	if err := firstErr(checkID("campaign_id", in.CampaignID), checkID("workflow_id", in.WorkflowID)); err != nil {
		return err
	}
	return s.store.InTx(ctx, func(ctx context.Context) error {
		deleted, err := s.store.DeleteCampaignWorkflow(ctx, actor.OrgID, in.CampaignID, in.WorkflowID)
		if err != nil {
			return err
		}
		if !deleted {
			return s.notFound(ctx, ErrNotFound, "campaign workflow", in.WorkflowID)
		}
		return nil
	})
}

// --- templates ---

// ensureWorkflowTemplates seeds the default templates the org lacks, and
// refreshes a seeded one nobody edited to a newer seed. Idempotent: a race
// inserts nothing twice (ON CONFLICT) and a refresh is conditional.
func (s *service) ensureWorkflowTemplates(ctx context.Context, orgID string) error {
	rows, err := s.store.ListWorkflowTemplates(ctx, orgID)
	if err != nil {
		return err
	}
	have := make(map[string]*store.GtmWorkflowTemplate, len(rows))
	for _, r := range rows {
		have[r.Key] = r
	}
	now := s.now()
	var seed, refresh []*store.GtmWorkflowTemplate
	for _, d := range defaultWorkflowTemplates {
		r, ok := have[d.Key]
		switch {
		case !ok:
			seed = append(seed, seededWorkflowTemplateRow(orgID, d, now))
		case WorkflowTemplateSource(r.Source) == WorkflowTemplateSeed && r.SeedVersion < d.Version:
			refresh = append(refresh, seededWorkflowTemplateRow(orgID, d, now))
		}
	}
	if len(seed) == 0 && len(refresh) == 0 {
		return nil
	}
	return s.store.InTx(ctx, func(ctx context.Context) error {
		if err := s.store.SeedWorkflowTemplates(ctx, seed); err != nil {
			return err
		}
		for _, r := range refresh {
			if err := s.store.RefreshSeededWorkflowTemplate(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListWorkflowTemplates lists the org's templates by key, seeding first.
func (s *service) ListWorkflowTemplates(ctx context.Context, actor Actor, in ListWorkflowTemplatesInput) (ListWorkflowTemplatesResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListWorkflowTemplatesResult{}, err
	}
	if in.Purpose != "" {
		if err := checkWorkflowPurpose("purpose", in.Purpose); err != nil {
			return ListWorkflowTemplatesResult{}, err
		}
	}
	if err := s.ensureWorkflowTemplates(ctx, actor.OrgID); err != nil {
		return ListWorkflowTemplatesResult{}, err
	}
	rows, err := s.store.ListWorkflowTemplates(ctx, actor.OrgID)
	if err != nil {
		return ListWorkflowTemplatesResult{}, err
	}
	out := make([]WorkflowTemplate, 0, len(rows))
	for _, r := range rows {
		if in.Purpose != "" && WorkflowPurpose(r.Purpose) != in.Purpose {
			continue
		}
		t := workflowTemplateFromRow(r)
		s.decorateTemplate(ctx, actor, &t)
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return ListWorkflowTemplatesResult{Templates: out}, nil
}

// GetWorkflowTemplate returns one template by key, seeding first.
func (s *service) GetWorkflowTemplate(ctx context.Context, actor Actor, in GetWorkflowTemplateInput) (WorkflowTemplate, error) {
	if err := s.admit(ctx, actor); err != nil {
		return WorkflowTemplate{}, err
	}
	if err := checkID("key", in.Key); err != nil {
		return WorkflowTemplate{}, err
	}
	if err := s.ensureWorkflowTemplates(ctx, actor.OrgID); err != nil {
		return WorkflowTemplate{}, err
	}
	row, err := s.store.GetWorkflowTemplateByKey(ctx, actor.OrgID, in.Key)
	if err != nil {
		return WorkflowTemplate{}, s.notFound(ctx, err, "workflow template", in.Key)
	}
	t := workflowTemplateFromRow(row)
	s.decorateTemplate(ctx, actor, &t)
	return t, nil
}

// UpsertWorkflowTemplate creates or changes a template: a person's act.
// A change to anything but the default machine pool makes a seeded
// template the person's (source PERSON), so a newer seed no longer replaces
// it.
func (s *service) UpsertWorkflowTemplate(ctx context.Context, actor Actor, in UpsertWorkflowTemplateInput) (UpsertWorkflowTemplateResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return UpsertWorkflowTemplateResult{}, err
	}
	if !actor.Person() {
		return UpsertWorkflowTemplateResult{}, personOnly("edit a workflow template")
	}
	var checks []error
	if in.Name != nil {
		checks = append(checks, checkLen("name", *in.Name, 1, maxWorkflowTemplateName))
	}
	if in.Purpose != nil {
		checks = append(checks, checkWorkflowPurpose("purpose", *in.Purpose))
	}
	if in.DescriptionMD != nil {
		checks = append(checks, checkLen("description_md", *in.DescriptionMD, 0, MaxShortTextLen))
	}
	// A definition is checked for its purpose: the one given, or on a change
	// that gives none the stored one (checked in the change, below).
	if in.Definition != nil && (in.ID == "" || in.Purpose != nil) {
		var purpose WorkflowPurpose
		if in.Purpose != nil {
			purpose = *in.Purpose
		}
		checks = append(checks, CheckWorkflowTemplateDefinition(purpose, *in.Definition))
	}
	if in.DefaultMachinePoolID != nil {
		checks = append(checks, checkMachinePoolID(*in.DefaultMachinePoolID))
	}
	if err := firstErr(checks...); err != nil {
		return UpsertWorkflowTemplateResult{}, err
	}
	if err := s.ensureWorkflowTemplates(ctx, actor.OrgID); err != nil {
		return UpsertWorkflowTemplateResult{}, err
	}
	if in.ID == "" {
		return s.createWorkflowTemplate(ctx, actor, in)
	}
	if err := checkRevision(in.ExpectedRevision); err != nil {
		return UpsertWorkflowTemplateResult{}, err
	}
	var out WorkflowTemplate
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetWorkflowTemplate(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "workflow template", in.ID)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if in.Key != "" && in.Key != row.Key {
			return invalid("key", "fixed at creation")
		}
		content := false
		set := func(dst *string, v *string) {
			if v != nil && *v != *dst {
				*dst, content = *v, true
			}
		}
		set(&row.Name, in.Name)
		if in.Purpose != nil {
			p := string(*in.Purpose)
			set(&row.Purpose, &p)
		}
		set(&row.DescriptionMd, in.DescriptionMD)
		set(&row.Definition, in.Definition)
		// The definition as changed, for the purpose as changed: a reply
		// watcher's (no campaign_id) may not become another purpose's.
		if in.Definition != nil || in.Purpose != nil {
			if err := CheckWorkflowTemplateDefinition(WorkflowPurpose(row.Purpose), row.Definition); err != nil {
				return err
			}
		}
		if in.NeedsMCP != nil && *in.NeedsMCP != row.NeedsMCP {
			row.NeedsMCP, content = *in.NeedsMCP, true
		}
		if in.NeedsMachine != nil && *in.NeedsMachine != row.NeedsMachine {
			row.NeedsMachine, content = *in.NeedsMachine, true
		}
		// MCP is reached only from a machine.
		row.NeedsMachine = row.NeedsMachine || row.NeedsMCP
		if in.DefaultMachinePoolID != nil {
			row.DefaultMachinePoolID = *in.DefaultMachinePoolID
		}
		if content {
			row.Source = string(WorkflowTemplatePerson)
		}
		row.UpdatedBy = actor.UserID
		row.UpdatedAt = s.now()
		if err := s.store.UpdateWorkflowTemplate(ctx, row, in.ExpectedRevision); err != nil {
			return s.writeErr(err, in.ID, in.ExpectedRevision, func() (int32, error) {
				cur, err := s.store.GetWorkflowTemplate(ctx, actor.OrgID, in.ID)
				if err != nil {
					return 0, err
				}
				return cur.Revision, nil
			})
		}
		stored, err := s.store.GetWorkflowTemplate(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "workflow template", in.ID)
		}
		out = workflowTemplateFromRow(stored)
		return nil
	})
	if err != nil {
		return UpsertWorkflowTemplateResult{}, err
	}
	s.decorateTemplate(ctx, actor, &out)
	return UpsertWorkflowTemplateResult{Template: out}, nil
}

func (s *service) createWorkflowTemplate(ctx context.Context, actor Actor, in UpsertWorkflowTemplateInput) (UpsertWorkflowTemplateResult, error) {
	switch {
	case !workflowTemplateKey.MatchString(in.Key):
		return UpsertWorkflowTemplateResult{}, invalid("key", "required: lowercase letters, digits and hyphens, at most 64")
	case in.Name == nil:
		return UpsertWorkflowTemplateResult{}, invalid("name", "required")
	case in.Purpose == nil:
		return UpsertWorkflowTemplateResult{}, invalid("purpose", "required")
	case in.Definition == nil:
		return UpsertWorkflowTemplateResult{}, invalid("definition", "required")
	}
	now := s.now()
	row := &store.GtmWorkflowTemplate{
		ID:            ulid.Make().String(),
		OrgID:         actor.OrgID,
		Key:           in.Key,
		Name:          *in.Name,
		Purpose:       string(*in.Purpose),
		DescriptionMd: deref(in.DescriptionMD),
		Definition:    *in.Definition,
		Source:        string(WorkflowTemplatePerson),
		NeedsMCP:      in.NeedsMCP != nil && *in.NeedsMCP,
		NeedsMachine:  (in.NeedsMachine != nil && *in.NeedsMachine) || (in.NeedsMCP != nil && *in.NeedsMCP),
		Revision:      1,
		UpdatedBy:     actor.UserID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if in.DefaultMachinePoolID != nil {
		row.DefaultMachinePoolID = *in.DefaultMachinePoolID
	}
	var out WorkflowTemplate
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		rows, err := s.store.ListWorkflowTemplates(ctx, actor.OrgID)
		if err != nil {
			return err
		}
		if len(rows) >= MaxWorkflowTemplates {
			return ErrTooManyWorkflowTemplates
		}
		r := *row
		if err := s.store.CreateWorkflowTemplate(ctx, &r); err != nil {
			return err
		}
		out = workflowTemplateFromRow(&r)
		return nil
	})
	if err != nil {
		return UpsertWorkflowTemplateResult{}, err
	}
	s.decorateTemplate(ctx, actor, &out)
	return UpsertWorkflowTemplateResult{Template: out, Created: true}, nil
}

// decorateTemplate fills what t's row does not store: whether its tools are
// registered, and its pool's name for actor (display only).
func (s *service) decorateTemplate(ctx context.Context, actor Actor, t *WorkflowTemplate) {
	t.Available, t.MissingTools = true, nil
	if s.tools != nil {
		for _, name := range RequiredTools(t.Definition) {
			if !s.tools.Has(name) {
				t.MissingTools = append(t.MissingTools, name)
			}
		}
		t.Available = len(t.MissingTools) == 0
	}
	if t.DefaultMachinePoolID == "" || s.pools == nil {
		return
	}
	name, err := s.pools.Name(ctx, actor.UserID, t.DefaultMachinePoolID)
	if err != nil {
		s.log.DebugContext(ctx, "gtm: machine pool name unknown", "pool_id", t.DefaultMachinePoolID, "error", err)
		return
	}
	t.DefaultMachinePoolName = name
}

// --- validation ---

func checkWorkflowPurpose(field string, p WorkflowPurpose) error {
	if !slices.Contains(workflowPurposes, p) {
		return invalid(field, "required: a known purpose")
	}
	return nil
}

func checkMachinePoolID(id string) error {
	if len(id) > maxMachinePoolIDLen || !machinePoolID.MatchString(id) {
		return invalid("default_machine_pool_id", "a machine pool id")
	}
	return nil
}

// CheckWorkflowTemplateDefinition is a template definition's rule, for a
// template of purpose: workflow YAML (a mapping) with a name, that declares
// inputs.campaign_id (but an org-wide one's, orgWidePurposes: one reply
// watcher per mailbox covers every campaign its owner sends for, and the
// signal watcher and event workflows work for the org, so none works for one campaign) and never
// says enabled, at its top level or on a trigger: a person enables the
// workflow made from it. It does not run the workflow validator, which the
// workflow's own save does.
func CheckWorkflowTemplateDefinition(purpose WorkflowPurpose, def string) error {
	if len(def) > MaxWorkflowTemplateBytes {
		return invalid("definition", fmt.Sprintf("at most %d bytes", MaxWorkflowTemplateBytes))
	}
	var doc struct {
		Name     string                 `yaml:"name"`
		Inputs   map[string]yaml.Node   `yaml:"inputs"`
		Enabled  *yaml.Node             `yaml:"enabled"`
		Triggers []map[string]yaml.Node `yaml:"triggers"`
	}
	if err := yaml.Unmarshal([]byte(def), &doc); err != nil {
		return invalid("definition", "workflow YAML (a mapping with name, inputs and nodes)")
	}
	switch {
	case doc.Name == "":
		return invalid("definition", "a workflow name (name:)")
	case doc.Enabled != nil:
		return invalid("definition", "no enabled: a person enables the workflow")
	}
	if _, ok := doc.Inputs["campaign_id"]; !ok && !slices.Contains(orgWidePurposes, purpose) {
		return invalid("definition", "inputs.campaign_id: the campaign the workflow works for")
	}
	for _, t := range doc.Triggers {
		if _, ok := t["enabled"]; ok {
			return invalid("definition", "no enabled on a trigger: a person enables the workflow")
		}
	}
	return nil
}

// RequiredTools is the agent tools a workflow definition names in its nodes'
// tools lists (args.tools) and as its invoke_tool nodes' tool, sorted and
// once each: every literal name but an
// MCP tool (mcp__…, the run's machine supplies it), a tag (tag:…), a glob, an
// exclusion (!…) or an expression ({{…}}). Undecodable YAML names none: its
// own checks refuse it.
func RequiredTools(definition string) []string {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(definition), &doc); err != nil {
		return nil
	}
	return namedTools(&doc, literalTool)
}

// namedTools is the entries of doc's tools lists and invoke_tool nodes that
// keep accepts, sorted and once each.
func namedTools(doc *yaml.Node, keep func(string) bool) []string {
	seen := map[string]bool{}
	var walk func(n *yaml.Node)
	walk = func(n *yaml.Node) {
		if n.Kind == yaml.MappingNode {
			invoke := false
			for i := 0; i+1 < len(n.Content); i += 2 {
				invoke = invoke || (n.Content[i].Value == "type" && n.Content[i+1].Value == "invoke_tool")
			}
			for i := 0; i+1 < len(n.Content); i += 2 {
				key, val := n.Content[i], n.Content[i+1]
				// An invoke_tool node's tool, with no model.
				if invoke && key.Value == "tool" && val.Kind == yaml.ScalarNode && keep(val.Value) {
					seen[val.Value] = true
				}
				if key.Value == "tools" && val.Kind == yaml.SequenceNode {
					for _, item := range val.Content {
						if item.Kind == yaml.ScalarNode && keep(item.Value) {
							seen[item.Value] = true
						}
					}
				}
			}
		}
		for i, c := range n.Content {
			// A workflow's requires.tools are machine commands, not tools.
			if n.Kind == yaml.MappingNode && i%2 == 1 && n.Content[i-1].Value == "requires" {
				continue
			}
			walk(c)
		}
	}
	walk(doc)
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func literalTool(name string) bool {
	return name != "" && !strings.HasPrefix(name, "mcp__") && !strings.HasPrefix(name, "tag:") &&
		!strings.HasPrefix(name, "!") && !strings.ContainsAny(name, "*?[{")
}

// --- rows ---

func campaignWorkflowFromRow(r *store.GtmCampaignWorkflow) CampaignWorkflow {
	return CampaignWorkflow{
		ID:              r.ID,
		OrgID:           r.OrgID,
		CampaignID:      r.CampaignID,
		WorkflowID:      r.WorkflowID,
		WorkflowOwnerID: r.WorkflowOwnerID,
		Purpose:         WorkflowPurpose(r.Purpose),
		Label:           r.Label,
		CreatedBy:       r.CreatedBy,
		CreatedAt:       r.CreatedAt,
	}
}

func workflowTemplateFromRow(r *store.GtmWorkflowTemplate) WorkflowTemplate {
	return WorkflowTemplate{
		ID:                   r.ID,
		OrgID:                r.OrgID,
		Key:                  r.Key,
		Name:                 r.Name,
		Purpose:              WorkflowPurpose(r.Purpose),
		DescriptionMD:        r.DescriptionMd,
		Definition:           r.Definition,
		Source:               WorkflowTemplateSource(r.Source),
		NeedsMCP:             r.NeedsMCP,
		NeedsMachine:         r.NeedsMachine || r.NeedsMCP,
		DefaultMachinePoolID: r.DefaultMachinePoolID,
		OrgWide:              !parseWorkflowDefinition(r.Definition).takesCampaign,
		Revision:             r.Revision,
		UpdatedBy:            r.UpdatedBy,
		CreatedAt:            r.CreatedAt,
		UpdatedAt:            r.UpdatedAt,
	}
}
