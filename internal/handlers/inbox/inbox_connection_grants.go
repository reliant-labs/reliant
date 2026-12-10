// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"context"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// connectionGrantItemLimit bounds how many pending access requests one read
// lists.
const connectionGrantItemLimit = 100

// connectionGrantCandidatePage is how many organizations with a pending
// request are read, and checked for the caller's role, at a time.
const connectionGrantCandidatePage = 100

// connectionGrantItems returns one item per pending access request of the
// connections the caller administers: an owner or admin of the connection's
// organization, and the owner of a personal connection. Nothing is shown to a
// plain member. The organizations are the control plane's answer for the
// caller's session (adminOrgIDs, reused for adminOrgsTTL, so a role change is
// seen after at most that long: the decision itself is always judged live).
// With no control plane to ask, each organization that has a pending request
// is checked on its own with authz.RequireOrgAdmin, which answers from the
// deployment's own membership, and a deployment with none (authz.NoOrgs)
// shows an organization's requests to no one. An outage and a credential
// that is not a person's show an organization's requests to no one either
// (fail closed); a person's own personal connections are theirs in any case.
//
// Only a person is told, and that is decided first, before adminOrgs is
// consulted: the cache is keyed by user alone, so an agent holding the
// admin's CLI login or an API token must not read what the admin's session
// warmed.
func (s *Service) connectionGrantItems(ctx context.Context, userID string) ([]*reliantv1.InboxItem, error) {
	if s.deps.GrantRequests == nil || orgs.RequirePerson(ctx, "see the access requests of an organization's connections") != nil {
		return nil, nil
	}
	var orgIDs []string
	if s.deps.MyOrgs == nil {
		after := ""
		for {
			candidates, err := s.deps.GrantRequests.PendingGrantRequestOrgIDs(ctx, after, connectionGrantCandidatePage)
			if err != nil {
				return nil, err
			}
			for _, org := range candidates {
				if authz.RequireOrgAdmin(ctx, userID, org) == nil {
					orgIDs = append(orgIDs, org)
				}
			}
			if len(candidates) < connectionGrantCandidatePage {
				break
			}
			after = candidates[len(candidates)-1]
		}
	} else if jwt := callerJWT(ctx); jwt != "" {
		ids, err := s.adminOrgIDs(ctx, userID, jwt)
		if err != nil {
			// Not knowing the caller's orgs lists no organization's request:
			// never a guess from local rows.
			ids = nil
		}
		orgIDs = ids
	}
	pending, err := s.deps.GrantRequests.ListPendingGrantRequestsFor(ctx, userID, orgIDs, connectionGrantItemLimit)
	if err != nil {
		return nil, err
	}
	items := make([]*reliantv1.InboxItem, 0, len(pending))
	for _, p := range pending {
		items = append(items, connectionGrantItem(p.Request.ID, p.Request.ConnectionID, p.ConnectionName, p.OrgID, p.Request.RequestedBy,
			p.Request.Workflow.Source, p.Request.Workflow.WorkflowID, p.Request.Workflow.ProjectID, p.Request.Workflow.Path, p.Request.Workflow.Digest, p.Request.CreatedAt))
	}
	return items, nil
}

func connectionGrantItem(id, connectionID, connectionName, orgID, requestedBy, source, workflowID, projectID, path, digest string, at time.Time) *reliantv1.InboxItem {
	return &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_CONNECTION_GRANT_REQUEST,
		ItemId:       inboxConnectionGrantPrefix + id,
		WaitingSince: at.UTC().Format(time.RFC3339Nano),
		Payload: &reliantv1.InboxItem_ConnectionGrantRequest{ConnectionGrantRequest: &reliantv1.InboxConnectionGrantRequest{
			RequestId: id, ConnectionId: connectionID, ConnectionName: connectionName, OrgId: orgID, RequestedBy: requestedBy,
			Workflow: &reliantv1.ConnectionGrantWorkflow{
				Source: source, WorkflowId: workflowID, ProjectId: projectID, Path: path, DefinitionDigest: digest,
			},
		}},
	}
}
