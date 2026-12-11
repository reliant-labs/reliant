package trigger

import (
	"context"
	"sort"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/secretasks"
	"github.com/reliant-labs/reliant/internal/secretrequests"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// A workflow's `secrets:` may say how it asks for a secret it does not have
// (mint: or request:, internal/secretasks). Enabling it is when it starts to
// run unattended, so a successful enable files each ask its version does not
// already have, as the person enabling it in the project's organization:
// the requests reach the organization's owners and admins (their Inbox and
// email). The enable stands whatever filing does; each secret's outcome is in
// EnableWorkflowResponse.secret_requests.

// fileEnabledSecretAsks files what wf, just enabled by userID in projectID,
// asks for. nil when it asks for nothing.
func (s *Service) fileEnabledSecretAsks(ctx context.Context, userID, projectID, orgID string, scope launch.Scope, ref string, wf *reliantv1.Workflow) []*reliantv1.WorkflowSecretRequest {
	asks, _ := secretasks.All(wf)
	if len(asks) == 0 {
		return nil
	}
	out := make([]*reliantv1.WorkflowSecretRequest, 0, len(asks))
	for _, a := range asks {
		out = append(out, &reliantv1.WorkflowSecretRequest{SecretName: a.Name, Environment: a.Environment, Kind: a.Kind})
	}
	fail := func(msg string) []*reliantv1.WorkflowSecretRequest {
		for _, r := range out {
			r.Status, r.Message = "failed", msg
		}
		return out
	}
	if s.deps.SecretAsks == nil {
		return fail("Secret requests need Reliant's hosted control plane; an owner can allow the secret with `forge env secret allow`.")
	}
	if orgID == "" {
		return fail("This project belongs to no organization, whose owners and admins would decide the request.")
	}
	in := secretrequests.DeclaredInput{UserID: userID, OrgID: orgID, ProjectID: projectID, Asks: asks}
	desc, err := launch.DescribeRunWorkflow(ctx, s.deps.Repo, scope, ref)
	if err != nil || desc == nil || desc.Resolved == nil {
		return fail("The workflow's source could not be read, so no request was filed.")
	}
	switch desc.Source {
	case workflowref.SourceUser:
		in.WorkflowSlug = workflowref.Slug(desc.Ref.Name)
	case workflowref.SourceProject:
		in.WorkflowPath = workflowref.ProjectRelative(desc.Path)
	default:
		return fail("A built-in workflow cannot be granted a secret.")
	}
	results, err := s.deps.SecretAsks.FileDeclared(ctx, in)
	if err != nil {
		return fail("No request was filed: " + secretAskErrorText(err))
	}
	byName := map[string]*reliantv1.WorkflowSecretRequest{}
	for _, r := range out {
		byName[r.SecretName] = r
	}
	for _, res := range results {
		r := byName[res.Ask.Name]
		if r == nil {
			continue
		}
		switch {
		case res.Err != nil:
			r.Status, r.Message = "failed", secretAskErrorText(res.Err)
		case res.Filed != nil && res.Filed.Satisfied:
			r.Status = "satisfied"
		case res.Filed != nil:
			r.Status, r.RequestId = "pending", res.Filed.RequestID
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SecretName < out[j].SecretName })
	return out
}

// secretAskErrorText is a refusal's own words when the person can act on
// it, and a generic line otherwise (never an internal cause).
func secretAskErrorText(err error) string {
	switch svcerr.Code(err) {
	case connect.CodeInvalidArgument, connect.CodeNotFound, connect.CodeFailedPrecondition,
		connect.CodePermissionDenied, connect.CodeResourceExhausted:
		if msg := svcerr.ToConnect(err).Message(); msg != "" {
			return msg
		}
	}
	return "the control plane could not take it right now; enabling again retries"
}
