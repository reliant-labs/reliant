// Copyright (c) 2025 Reliant Labs

package secretrequests

import (
	"context"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// AgentInput is an agent's request (request_credential): who asks is the
// calling chat's owner in its organization, never a value the model names.
type AgentInput struct {
	UserID, OrgID, ChatID, ProjectID string
	Environment, SecretName          string
	// Exactly one of WorkflowID (a saved workflow) and WorkflowPath (a
	// project workflow file, relative to the project root).
	WorkflowID, WorkflowPath string
	Hosts                    []string
	Reason                   string
}

// FileForAgent files an agent's request for the workflow it names, at the
// workflow's current version: the digest a run of it starting now would
// record, which is what an approval binds to. The workflow must be the
// caller's own saved workflow, or a file of the chat's project.
func (s *Service) FileForAgent(ctx context.Context, in AgentInput) (*Filed, error) {
	if s.deps.Versions == nil {
		return nil, svcerr.WithReason(svcerr.FailedPrecondition("secret requests are not available here"), ReasonUnavailable)
	}
	p := core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow}
	switch {
	case in.WorkflowID != "" && in.WorkflowPath == "":
		p.Source, p.WorkflowID = core.WorkflowSourceAccount, in.WorkflowID
	case in.WorkflowPath != "" && in.WorkflowID == "" && in.ProjectID != "":
		p.Source, p.ProjectID, p.Path = core.WorkflowSourceProject, in.ProjectID, workflowref.ProjectRelative(strings.TrimSpace(in.WorkflowPath))
	default:
		return nil, svcerr.InvalidArgument("name one workflow: a saved workflow's id, or a file of this chat's project")
	}
	if p.Source == core.WorkflowSourceAccount {
		// Only the caller's own saved workflow: its runs are theirs, and the
		// request is made on their behalf. Another person's is the same
		// NotFound an unknown one is, before anything of it is read.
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
		if !authz.CanReadWorkflow(ctx, in.UserID, d) {
			return nil, svcerr.NotFound("workflow")
		}
	}
	v, err := s.deps.Versions.WorkflowVersionOf(ctx, p, in.ProjectID)
	if err != nil {
		return nil, err
	}
	if v.Ref == "" {
		return nil, svcerr.FailedPrecondition("this workflow has no name its runs record, so it cannot be granted a secret")
	}
	p.Digest = v.Digest
	return s.File(ctx, FileInput{
		UserID: in.UserID, OrgID: in.OrgID, ChatID: in.ChatID, ProjectID: in.ProjectID,
		Environment: in.Environment, SecretName: in.SecretName,
		Workflow: p, WorkflowName: v.Ref, Hosts: in.Hosts, Reason: in.Reason,
	})
}

// FileRefusedSecret is FileRefusal for a step activity
// (handlers.SecretRequestFiler): it returns only the request's id.
func (s *Service) FileRefusedSecret(ctx context.Context, runID string, ref stepsecrets.Ref, host string) (string, error) {
	f, err := s.FileRefusal(ctx, RefusalInput{RunID: runID, Ref: ref, Host: host})
	if err != nil {
		return "", err
	}
	return f.RequestID, nil
}
