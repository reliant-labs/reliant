// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"context"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// connectionGrantItemLimit bounds how many pending access requests one read
// lists.
const connectionGrantItemLimit = 100

// connectionGrantItems returns one item per pending access request of the
// connections the caller administers: an owner or admin of the connection's
// organization (control-plane's live answer, as for rejected keys:
// orgKeyItems), and the owner of a personal connection. Nothing is shown to a
// plain member, and an outage, a credential that is not a person's and a
// deployment with no control plane show an organization's requests to no one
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
	if jwt := callerJWT(ctx); s.deps.MyOrgs != nil && jwt != "" {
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
