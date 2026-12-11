// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// inboxSecretRequestPrefix keys a pending secret request by its control-plane
// request id.
const inboxSecretRequestPrefix = "secret_request:"

// secretRequestItems is one item per pending secret request (a control-plane
// credential request, internal/secretrequests) of the organizations the
// caller administers: listed to an organization's owners and admins, as
// people, and to no one else. The organizations are control-plane's answer for
// the caller's session (adminOrgIDs) when the request carries one, and the
// organization the Inbox is scoped to, judged with authz.RequireOrgAdmin and
// reused for adminOrgsTTL (a role change is seen within it; the decision is
// always judged live, by control-plane). A failure to read lists none: the
// rest of the Inbox never fails for it.
func (s *Service) secretRequestItems(ctx context.Context, userID string, scope *core.OrgScope) []*reliantv1.InboxItem {
	if s.deps.SecretRequests == nil || orgs.RequirePerson(ctx, "see an organization's secret requests") != nil {
		return nil
	}
	orgIDs := s.secretRequestOrgs(ctx, userID, scope)
	if len(orgIDs) == 0 {
		return nil
	}
	cards, err := s.deps.SecretRequests.Pending(ctx, orgIDs)
	if err != nil {
		return nil
	}
	items := make([]*reliantv1.InboxItem, 0, len(cards))
	for _, a := range cards {
		if it := secretRequestItem(a); it != nil {
			items = append(items, it)
		}
	}
	return items
}

// secretRequestOrgs is the organizations whose secret requests the caller is
// shown: those they administer among their control-plane orgs, and the
// Inbox's own organization when they administer it.
func (s *Service) secretRequestOrgs(ctx context.Context, userID string, scope *core.OrgScope) []string {
	seen := map[string]bool{}
	var out []string
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	if jwt := callerJWT(ctx); jwt != "" && s.deps.MyOrgs != nil {
		if ids, err := s.adminOrgIDs(ctx, userID, jwt); err == nil {
			for _, id := range ids {
				add(id)
			}
		}
	}
	if scope != nil && scope.OrgID != "" && !seen[scope.OrgID] && s.administers(ctx, userID, scope.OrgID) {
		add(scope.OrgID)
	}
	return out
}

type orgAdminEntry struct {
	admin   bool
	expires time.Time
}

// administers is authz.RequireOrgAdmin of userID in orgID, reused for
// adminOrgsTTL. An outage is not remembered.
func (s *Service) administers(ctx context.Context, userID, orgID string) bool {
	key := userID + "\x00" + orgID
	if v, ok := s.orgAdmin.Load(key); ok {
		if e := v.(orgAdminEntry); time.Now().Before(e.expires) {
			return e.admin
		}
	}
	err := authz.RequireOrgAdmin(ctx, userID, orgID)
	if errors.Is(err, authz.ErrMembershipUnavailable) {
		return false
	}
	s.orgAdmin.Store(key, orgAdminEntry{admin: err == nil, expires: time.Now().Add(adminOrgsTTL)})
	return err == nil
}

// secretRequestItem is the Inbox item of one pending secret-request card.
func secretRequestItem(a *core.Approval) *reliantv1.InboxItem {
	card := db.SecretRequestCardProto(a)
	if card == nil {
		return nil
	}
	return &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_SECRET_REQUEST,
		ItemId:       inboxSecretRequestPrefix + card.RequestId,
		WaitingSince: a.CreatedAt.UTC().Format(time.RFC3339Nano),
		ChatId:       a.ChatID,
		Payload: &reliantv1.InboxItem_SecretRequest{SecretRequest: &reliantv1.InboxSecretRequest{
			Card: card, ApprovalId: a.ID,
		}},
	}
}
