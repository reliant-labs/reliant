// Copyright (c) 2026 Reliant Labs
package tools

import (
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// The GTM work ledger and prospect-key tools (research/gtm/phase5/
// design-workflow-state.md §3.2), invoke_tool nodes with no model and
// usable in a chat:
//   - claim_gtm_work: a run claims the subjects it picked, and the service
//     skips the ones leased, BLOCKED or not eligible yet;
//   - finish_gtm_work: the run closes them, from its finally;
//   - filter_new_gtm_prospects: a finder drops the people the org already
//     holds before it spends research or credits on them.
//
// The claiming run is the run the call executes in (integrationRunID),
// never a value from the input. Unblocking is a person's (ResetWorkAttempt).

const (
	ToolClaimGtmWork          = names.ToolClaimGtmWork
	ToolFinishGtmWork         = names.ToolFinishGtmWork
	ToolFilterNewGtmProspects = names.ToolFilterNewGtmProspects
)

// gtmWorkSubjectKinds are the subject kinds a tool names.
var gtmWorkSubjectKinds = map[string]gtm.WorkSubjectKind{
	"contact": gtm.WorkSubjectContact, "item": gtm.WorkSubjectItem,
}

func gtmWorkSubjectKindIn(v string) (gtm.WorkSubjectKind, error) {
	if k, ok := gtmWorkSubjectKinds[strings.ToLower(strings.TrimSpace(v))]; ok {
		return k, nil
	}
	return "", fmt.Errorf("subject_kind %q is not contact or item", v)
}

// --- claim_gtm_work ---

type ClaimGtmWorkParams struct {
	WorkflowKey  string   `json:"workflow_key" jsonschema:"required,description=The ledger: the GTM workflow template's key (teardown-outreach)."`
	SubjectKind  string   `json:"subject_kind" jsonschema:"required,enum=contact,enum=item,description=What the subjects are."`
	SubjectIDs   []string `json:"subject_ids" jsonschema:"required,description=The candidates' ids\\, best first; at most 100."`
	Max          int      `json:"max,omitempty" jsonschema:"minimum=0,description=Claim at most this many; 0 claims every eligible one."`
	LeaseMinutes int      `json:"lease_minutes,omitempty" jsonschema:"minimum=0,maximum=10080,description=How long the claim holds if the run never closes it (default 360)."`
	MaxAttempts  int      `json:"max_attempts,omitempty" jsonschema:"minimum=0,maximum=10,description=Failures before a subject is blocked (default 3)."`
}

// GtmWorkSkipView is a subject a claim left.
type GtmWorkSkipView struct {
	SubjectID string `json:"subject_id"`
	// Reason is leased, blocked, not_eligible, over_max or not_found.
	Reason string `json:"reason"`
	Until  string `json:"until,omitempty"`
}

// ClaimGtmWorkOutput is claim_gtm_work's result (nodes.<id>.data).
type ClaimGtmWorkOutput struct {
	Claimed []string          `json:"claimed"`
	Skipped []GtmWorkSkipView `json:"skipped"`
}

const claimGtmWorkDescription = "Claim the subjects (contacts or items) a GTM workflow run picked, in a workflow's work ledger, before working on them. It skips each one another run holds, one blocked after failing max_attempts times, and one not eligible again yet (a retry delay), and counts an attempt on each it claims. " +
	"Close every claimed subject with finish_gtm_work when the run ends. Returns claimed (ids, in the order given) and skipped (id and reason). Ids only."

func claimGtmWork(ctx *rctx.ToolContext, svc GTMService, actor gtm.Actor, p ClaimGtmWorkParams) ToolResponse {
	kind, err := gtmWorkSubjectKindIn(p.SubjectKind)
	if err != nil {
		return NewTextErrorResponse(err.Error() + ".")
	}
	res, err := svc.ClaimWork(ctx.Context, actor, gtm.ClaimWorkInput{
		WorkflowKey: strings.TrimSpace(p.WorkflowKey), SubjectKind: kind, SubjectIDs: p.SubjectIDs,
		RunID: integrationRunID(ctx.ChatID, ctx.Thread), Max: p.Max,
		Lease: time.Duration(p.LeaseMinutes) * time.Minute, MaxAttempts: p.MaxAttempts,
	})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := ClaimGtmWorkOutput{Claimed: nonNilStrings(res.Claimed), Skipped: []GtmWorkSkipView{}}
	for _, s := range res.Skipped {
		v := GtmWorkSkipView{SubjectID: s.SubjectID, Reason: s.Reason}
		if s.Until != nil {
			v.Until = s.Until.UTC().Format(time.RFC3339)
		}
		out.Skipped = append(out.Skipped, v)
	}
	return gtmStructured(out)
}

// --- finish_gtm_work ---

type GtmWorkResultParam struct {
	SubjectID      string `json:"subject_id" jsonschema:"required"`
	Outcome        string `json:"outcome" jsonschema:"required,enum=done,enum=failed"`
	Error          string `json:"error,omitempty" jsonschema:"description=For a failure: a short reason (no personal data); at most 500 characters are kept."`
	RetryAfterDays int    `json:"retry_after_days,omitempty" jsonschema:"minimum=0,maximum=366,description=Do not claim it again for this many days."`
}

type FinishGtmWorkParams struct {
	WorkflowKey string               `json:"workflow_key" jsonschema:"required,description=The ledger the subjects were claimed in."`
	SubjectKind string               `json:"subject_kind" jsonschema:"required,enum=contact,enum=item"`
	Results     []GtmWorkResultParam `json:"results" jsonschema:"required,description=One per subject this run claimed; at most 100."`
	MaxAttempts int                  `json:"max_attempts,omitempty" jsonschema:"minimum=0,maximum=10,description=Failures before a subject is blocked (default 3); the claim's."`
}

// GtmWorkAttemptView is a subject as its ledger holds it.
type GtmWorkAttemptView struct {
	SubjectID      string `json:"subject_id"`
	State          string `json:"state"`
	Attempts       int32  `json:"attempts"`
	NextEligibleAt string `json:"next_eligible_at,omitempty"`
	LastError      string `json:"last_error,omitempty"`
}

// FinishGtmWorkOutput is finish_gtm_work's result (nodes.<id>.data).
type FinishGtmWorkOutput struct {
	Closed     []GtmWorkAttemptView `json:"closed"`
	NotClaimed []string             `json:"not_claimed"`
	// Blocked are the subjects this close blocked.
	Blocked []string `json:"blocked"`
}

const finishGtmWorkDescription = "Close the subjects this run claimed with claim_gtm_work: done (the attempt count resets), or failed with a short reason. A failure at the claim's max_attempts blocks the subject until a person resets it in GTM. retry_after_days keeps it from being claimed again for that long. " +
	"A subject this run does not hold is listed in not_claimed and left as it is."

func finishGtmWork(ctx *rctx.ToolContext, svc GTMService, actor gtm.Actor, p FinishGtmWorkParams) ToolResponse {
	kind, err := gtmWorkSubjectKindIn(p.SubjectKind)
	if err != nil {
		return NewTextErrorResponse(err.Error() + ".")
	}
	in := gtm.FinishWorkInput{
		WorkflowKey: strings.TrimSpace(p.WorkflowKey), SubjectKind: kind,
		RunID: integrationRunID(ctx.ChatID, ctx.Thread), MaxAttempts: p.MaxAttempts,
	}
	for _, r := range p.Results {
		if r.RetryAfterDays < 0 || r.RetryAfterDays > 366 {
			return NewTextErrorResponse("retry_after_days is 0 to 366.")
		}
		in.Results = append(in.Results, gtm.WorkResult{
			SubjectID: strings.TrimSpace(r.SubjectID), Outcome: gtm.WorkOutcome(strings.ToLower(strings.TrimSpace(r.Outcome))),
			Error: r.Error, RetryAfter: time.Duration(r.RetryAfterDays) * 24 * time.Hour,
		})
	}
	res, err := svc.FinishWork(ctx.Context, actor, in)
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	out := FinishGtmWorkOutput{Closed: []GtmWorkAttemptView{}, NotClaimed: nonNilStrings(res.NotClaimed), Blocked: []string{}}
	for _, a := range res.Closed {
		v := GtmWorkAttemptView{
			SubjectID: a.SubjectID, State: strings.ToLower(strings.TrimPrefix(string(a.State), "GTM_WORK_STATE_")),
			Attempts: a.Attempts, LastError: a.LastError,
		}
		if a.NextEligibleAt != nil {
			v.NextEligibleAt = a.NextEligibleAt.UTC().Format(time.RFC3339)
		}
		if a.State == gtm.WorkBlocked {
			out.Blocked = append(out.Blocked, a.SubjectID)
		}
		out.Closed = append(out.Closed, v)
	}
	return gtmStructured(out)
}

// --- filter_new_gtm_prospects ---

type FilterNewGtmProspectsParams struct {
	Source string   `json:"source" jsonschema:"required,enum=apollo,enum=web,enum=person,enum=crm,enum=import,description=The source the refs are from."`
	Refs   []string `json:"refs" jsonschema:"required,description=The candidates' source keys (an Apollo person id; a web prospect's or a fundraising opportunity's key or URL); at most 500."`
}

// FilterNewGtmProspectsOutput is filter_new_gtm_prospects' result.
type FilterNewGtmProspectsOutput struct {
	NewRefs []string `json:"new_refs"`
}

const filterNewGtmProspectsDescription = "Of a source's candidate prospect keys (at most 500), return those no contact of the org holds (as its source and source_ref), in the order given and as given: the finder's step before research or enrichment, so nobody is researched or paid for twice. A URL matches however it is spelled (case of the host, a trailing slash, a fragment). An empty key or one listed twice is dropped. Keys only. Read-only."

func filterNewGtmProspects(ctx *rctx.ToolContext, svc GTMService, actor gtm.Actor, p FilterNewGtmProspectsParams) ToolResponse {
	src := gtm.ProspectSource("GTM_PROSPECT_SOURCE_" + strings.ToUpper(strings.TrimSpace(p.Source)))
	if len(p.Refs) > gtm.MaxProspectCandidates {
		return NewTextErrorResponse(fmt.Sprintf("at most %d refs at once.", gtm.MaxProspectCandidates))
	}
	refs, err := svc.FilterNewProspects(ctx.Context, actor, gtm.FilterNewProspectsInput{Source: src, Refs: p.Refs})
	if err != nil {
		return gtmFailure(err, "Not found.", false)
	}
	return gtmStructured(FilterNewGtmProspectsOutput{NewRefs: nonNilStrings(refs)})
}

// --- constructors ---

func newGTMCtxTool[P any](repo runCallerStore, svc GTMService, name, description string, exec func(*rctx.ToolContext, GTMService, gtm.Actor, P) ToolResponse) Tool {
	return NewToolWrapper[P, ToolResponse](&gtmTool[P]{gtmDeps: gtmDeps{repo, svc}, name: name, description: description, exec: exec})
}

func NewClaimGtmWorkTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMCtxTool(repo, svc, ToolClaimGtmWork, claimGtmWorkDescription, claimGtmWork)
}

func NewFinishGtmWorkTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMCtxTool(repo, svc, ToolFinishGtmWork, finishGtmWorkDescription, finishGtmWork)
}

func NewFilterNewGtmProspectsTool(repo runCallerStore, svc GTMService) Tool {
	return newGTMCtxTool(repo, svc, ToolFilterNewGtmProspects, filterNewGtmProspectsDescription, filterNewGtmProspects)
}

func (f *ToolsFactory) ClaimGtmWork() Tool { return NewClaimGtmWorkTool(f.store(), f.gtm()) }

func (f *ToolsFactory) FinishGtmWork() Tool { return NewFinishGtmWorkTool(f.store(), f.gtm()) }

func (f *ToolsFactory) FilterNewGtmProspects() Tool {
	return NewFilterNewGtmProspectsTool(f.store(), f.gtm())
}
