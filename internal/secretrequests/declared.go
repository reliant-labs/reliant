// Copyright (c) 2025 Reliant Labs

package secretrequests

import (
	"context"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/secretasks"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// declaredReason is a declared request's reason when the workflow gives none.
const declaredReason = "Declared in the workflow's secrets: block."

// DeclaredInput is a workflow's declared asks (secrets: NAME: {mint: …} or
// {request: …}), filed for the workflow's current version as the person who
// saved or enabled it, in their organization.
type DeclaredInput struct {
	UserID, OrgID string
	// ChatID is where the cards are raised; empty raises them with no chat
	// (the Inbox lists them).
	ChatID string
	// ProjectID is the project the workflow's runs are in.
	ProjectID string
	// Exactly one of WorkflowID or WorkflowSlug (a saved workflow of
	// UserID's) and WorkflowPath (a file of ProjectID, relative to the
	// project root).
	WorkflowID, WorkflowSlug, WorkflowPath string
	// SavedVersion binds a tool call's asks to the approved saved draft.
	// Required with ToolCallID; non-tool callers file independently reviewed cards.
	SavedVersion int64
	// ToolCallID is the workflow tool call whose approved save files them.
	ToolCallID string
	Asks       []secretasks.Ask
}

// DeclaredResult is what filing one ask did: Filed, or Err (a refusal of
// this ask alone; the others are filed regardless).
type DeclaredResult struct {
	Ask   secretasks.Ask
	Filed *Filed
	Err   error
}

// FileDeclared files every ask in in for the workflow's current version (the
// digest a run of it starting now records, which an approval binds to), each
// only if the workflow does not already have what it asks for: a workflow
// re-saved or re-enabled with nothing new files nothing. The error is one
// that stops them all (no workflow version); each ask's own refusal is in
// its result.
func (s *Service) FileDeclared(ctx context.Context, in DeclaredInput) ([]DeclaredResult, error) {
	if len(in.Asks) == 0 {
		return nil, nil
	}
	if s.deps.Versions == nil {
		return nil, svcerr.WithReason(svcerr.FailedPrecondition("secret requests are not available here"), ReasonUnavailable)
	}
	if in.ToolCallID != "" && (in.SavedVersion <= 0 || in.WorkflowID == "" || in.WorkflowPath != "") {
		return nil, svcerr.FailedPrecondition("an approved workflow save must name its saved version")
	}
	if in.UserID == "" || in.OrgID == "" {
		return nil, svcerr.FailedPrecondition("a secret request is made for a person in an organization; this workflow has no organization")
	}
	if in.WorkflowSlug != "" && in.WorkflowID == "" && in.WorkflowPath == "" {
		if s.deps.Drafts == nil {
			return nil, svcerr.NotFound("workflow")
		}
		d, err := s.deps.Drafts.FindWorkflowDraftBySlug(ctx, in.UserID, in.WorkflowSlug)
		if err != nil {
			return nil, err
		}
		if d == nil {
			return nil, svcerr.NotFound("workflow")
		}
		in.WorkflowID = d.ID
	}
	p := core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow}
	switch {
	case in.WorkflowID != "" && in.WorkflowPath == "":
		if s.deps.Drafts == nil {
			return nil, svcerr.NotFound("workflow")
		}
		d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, in.WorkflowID)
		if err != nil {
			if svcerr.IsNotFound(err) {
				return nil, svcerr.NotFound("workflow")
			}
			return nil, err
		}
		// The request is made on the person's behalf, for their own runs.
		if d == nil || d.UserID != in.UserID {
			return nil, svcerr.NotFound("workflow")
		}
<<<<<<< HEAD
=======
		if in.SavedVersion > 0 && d.Version != in.SavedVersion {
			return nil, svcerr.FailedPrecondition("the workflow changed after the approved save; review it again before requesting secrets")
		}
>>>>>>> refs/remotes/origin/main
		p.Source, p.WorkflowID = core.WorkflowSourceAccount, in.WorkflowID
	case in.WorkflowPath != "" && in.WorkflowID == "" && in.ProjectID != "":
		p.Source, p.ProjectID, p.Path = core.WorkflowSourceProject, in.ProjectID, workflowref.ProjectRelative(strings.TrimSpace(in.WorkflowPath))
	default:
		return nil, svcerr.InvalidArgument("name one workflow: a saved workflow's id, or a file of the project")
	}
	v, err := s.deps.Versions.WorkflowVersionOf(ctx, p, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if v.Ref == "" {
		return nil, svcerr.FailedPrecondition("this workflow has no name its runs record, so it cannot be granted a secret")
	}
<<<<<<< HEAD
=======
	// Version resolution reads the draft again. Check after it too, so an
	// update during that read cannot attach this approval to a newer digest.
	if in.SavedVersion > 0 {
		if s.deps.Drafts == nil {
			return nil, svcerr.NotFound("workflow")
		}
		d, err := s.deps.Drafts.LoadWorkflowDraft(ctx, in.WorkflowID)
		if err != nil {
			return nil, err
		}
		if d == nil || d.Version != in.SavedVersion {
			return nil, svcerr.FailedPrecondition("the workflow changed after the approved save; review it again before requesting secrets")
		}
	}
>>>>>>> refs/remotes/origin/main
	p.Digest = v.Digest
	out := make([]DeclaredResult, 0, len(in.Asks))
	for _, a := range in.Asks {
		reason := a.Reason
		if reason == "" {
			reason = declaredReason
		}
		f, err := s.File(ctx, FileInput{
			UserID: in.UserID, OrgID: in.OrgID, ChatID: in.ChatID, ProjectID: in.ProjectID,
			Environment: a.Environment, SecretName: a.Name,
			Workflow: p, WorkflowName: v.Ref, Hosts: a.Hosts, Reason: reason,
			Kind: a.Kind, Scopes: a.Scopes, TTLDays: a.TTLDays,
			OnlyIfMissing: true, ToolCallID: in.ToolCallID,
		})
		out = append(out, DeclaredResult{Ask: a, Filed: f, Err: err})
	}
	return out, nil
}
