// Copyright (c) 2025 Reliant Labs
package connection

import (
	"context"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectiongrants"
	"github.com/reliant-labs/reliant/internal/connectionrpc"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// grantCaller is the caller of a grant rpc and the access its request names.
// Who may do what is the grants service's to decide against the connection's
// own organization; this only reads the caller and the (advisory) org hint.
func (s *Service) grantCaller(ctx context.Context, org *string) (connectiongrants.Access, error) {
	return s.grantCallerFor(ctx, org, nil)
}

// grantCallerFor is grantCaller for a request naming a workflow: an account
// workflow's project_id, when set, is the project its digest is computed in.
func (s *Service) grantCallerFor(ctx context.Context, org *string, w *reliantv1.WorkflowPrincipal) (connectiongrants.Access, error) {
	if s.deps.Grants == nil {
		return connectiongrants.Access{}, svcerr.Unavailable("connection grants are not available on this server")
	}
	userID, err := connectionrpc.Caller(ctx)
	if err != nil {
		return connectiongrants.Access{}, err
	}
	a := connectiongrants.Access{Caller: userID, OrgHint: strings.TrimSpace(derefStr(org))}
	if w.GetSource() == reliantv1.WorkflowSource_WORKFLOW_SOURCE_ACCOUNT {
		a.ProjectHint = strings.TrimSpace(w.GetProjectId())
	}
	return a, nil
}

func workflowPrincipalFromProto(w *reliantv1.WorkflowPrincipal) (core.GrantPrincipal, error) {
	p := core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow}
	switch w.GetSource() {
	case reliantv1.WorkflowSource_WORKFLOW_SOURCE_ACCOUNT:
		p.Source, p.WorkflowID = core.WorkflowSourceAccount, strings.TrimSpace(w.GetWorkflowId())
		// project_id is a hint, not part of the identity: the project whose
		// catalog the workflow's sub-workflows resolve against.
		if p.WorkflowID == "" || w.GetPath() != "" {
			return p, svcerr.InvalidArgument("an account workflow is named by workflow_id (and, optionally, the project_id its sub-workflows resolve in)")
		}
	case reliantv1.WorkflowSource_WORKFLOW_SOURCE_PROJECT:
		p.Source, p.ProjectID, p.Path = core.WorkflowSourceProject, strings.TrimSpace(w.GetProjectId()), w.GetPath()
		if p.ProjectID == "" || p.Path == "" || w.GetWorkflowId() != "" {
			return p, svcerr.InvalidArgument("a project workflow is named by project_id and path")
		}
		if probe := (core.GrantPrincipal{Kind: p.Kind, Source: p.Source, ProjectID: p.ProjectID, Path: p.Path, Digest: "x"}); probe.Validate() != nil {
			return p, svcerr.InvalidArgument("path must be the workflow file's clean path relative to the project root")
		}
	default:
		return p, svcerr.InvalidArgument("workflow.source is required")
	}
	return p, nil
}

func (s *Service) workflowToProto(ctx context.Context, p core.GrantPrincipal) *reliantv1.WorkflowPrincipal {
	out := &reliantv1.WorkflowPrincipal{
		Source: workflowSourceToProto(p.Source), WorkflowId: p.WorkflowID, ProjectId: p.ProjectID, Path: p.Path,
		DefinitionDigest: p.Digest,
	}
	if s.deps.Grants != nil {
		out.DisplayName = s.deps.Grants.DisplayName(ctx, p)
	}
	return out
}

func (s *Service) grantToProto(ctx context.Context, g *core.ConnectionGrant) *reliantv1.ConnectionGrant {
	out := &reliantv1.ConnectionGrant{
		Id: g.ID, ConnectionId: g.ConnectionID, GrantedBy: g.GrantedBy, CreatedAt: timestamppb.New(g.CreatedAt),
		RequestId: g.RequestID, RevokedBy: g.RevokedBy,
	}
	if g.RevokedAt != nil {
		out.RevokedAt = timestamppb.New(*g.RevokedAt)
	}
	if g.Principal.Kind == core.GrantPrincipalAttendedAgent {
		out.Principal = &reliantv1.ConnectionGrant_AttendedAgent{AttendedAgent: &reliantv1.AttendedAgentPrincipal{}}
	} else {
		out.Principal = &reliantv1.ConnectionGrant_Workflow{Workflow: s.workflowToProto(ctx, g.Principal)}
	}
	return out
}

func (s *Service) requestToProto(ctx context.Context, r *core.ConnectionGrantRequest) *reliantv1.ConnectionGrantRequest {
	out := &reliantv1.ConnectionGrantRequest{
		Id: r.ID, ConnectionId: r.ConnectionID, Workflow: s.workflowToProto(ctx, r.Workflow), RequestedBy: r.RequestedBy,
		RunId: r.RunID, Status: requestStatusToProto(r.Status), DecidedBy: r.DecidedBy, CreatedAt: timestamppb.New(r.CreatedAt),
	}
	if r.DecidedAt != nil {
		out.DecidedAt = timestamppb.New(*r.DecidedAt)
	}
	return out
}

func requestStatusToProto(s string) reliantv1.ConnectionGrantRequestStatus {
	switch s {
	case core.GrantRequestPending:
		return reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_PENDING
	case core.GrantRequestApproved:
		return reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_APPROVED
	case core.GrantRequestDenied:
		return reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_DENIED
	case core.GrantRequestStale:
		return reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_STALE
	}
	return reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_UNSPECIFIED
}

func requestStatusFromProto(s reliantv1.ConnectionGrantRequestStatus) string {
	switch s {
	case reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_APPROVED:
		return core.GrantRequestApproved
	case reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_DENIED:
		return core.GrantRequestDenied
	case reliantv1.ConnectionGrantRequestStatus_CONNECTION_GRANT_REQUEST_STATUS_STALE:
		return core.GrantRequestStale
	}
	return core.GrantRequestPending
}

// pageToken is the cursor of a request list: the last request's time and id.
func encodeRequestPageToken(r core.ConnectionGrantRequest) string {
	return r.CreatedAt.UTC().Format(time.RFC3339Nano) + "|" + r.ID
}

func decodeRequestPageToken(tok string) (*core.ConnectionGrantRequest, error) {
	at, id, ok := strings.Cut(tok, "|")
	if !ok || id == "" {
		return nil, svcerr.InvalidArgument("page_token is not one this server issued")
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return nil, svcerr.InvalidArgument("page_token is not one this server issued")
	}
	return &core.ConnectionGrantRequest{CreatedAt: t, ID: id}, nil
}
