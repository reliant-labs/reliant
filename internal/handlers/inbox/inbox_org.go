// Copyright (c) 2025 Reliant Labs
package inbox

import (
	"context"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ListInbox's org scope (org_id): which org each item is about, read before
// the scope applies, and the filter itself.

// itemPlacement is where an item belongs for ListInbox's org scope.
type itemPlacement int

const (
	// placedUnknown: it names a chat, automation or project whose org could
	// not be read. Left out of every named org (fail closed).
	placedUnknown itemPlacement = iota
	// placedInOrg: about something of one org, or of none yet (a nil org:
	// written before orgs), which the default org lists.
	placedInOrg
	// placedEveryOrg: about a machine (its storage, its worktrees), not about
	// anything of an org: listed in every org.
	placedEveryOrg
)

// inScope keeps the items of scope's org (all of them for a nil scope): an
// item about a machine in every org; one of an org, or of none yet, as
// scope.Includes decides; and one whose org could not be read in none (fail
// closed: it is never taken for one of no org).
func (r *inboxReads) inScope(items []*reliantv1.InboxItem, scope *core.OrgScope) []*reliantv1.InboxItem {
	if scope == nil {
		return items
	}
	kept := items[:0]
	for _, it := range items {
		org, placed := r.itemOrg(it)
		if placed == placedEveryOrg || (placed == placedInOrg && scope.Includes(org)) {
			kept = append(kept, it)
		}
	}
	return kept
}

// itemOrgKeys is what an item's org is decided by, in order: its chat, else
// its automation, else its project. None for an item about a machine (its
// storage, its worktrees), which is placed in every org.
//
// TODO(orgs): a machine belongs to one org (control-plane Daemon.org_id,
// cp#2424), but reliant's daemons rows do not carry it yet; once they do,
// place a machine's items in its org instead of every org.
func itemOrgKeys(it *reliantv1.InboxItem) []string {
	switch it.Kind {
	case reliantv1.InboxItemKind_INBOX_ITEM_KIND_STORAGE, reliantv1.InboxItemKind_INBOX_ITEM_KIND_WORKTREE_RECLAIM:
		return nil
	}
	var keys []string
	for _, k := range [][2]string{{"chat:", it.ChatId}, {"trigger:", it.TriggerId}, {"project:", it.ProjectId}} {
		if k[1] != "" {
			keys = append(keys, k[0]+k[1])
		}
	}
	return keys
}

// itemOrg is where an item belongs: placedInOrg with the org of the first of
// its keys (itemOrgKeys) whose org was read (nil: one with no org yet, or a
// project that is gone); placedEveryOrg for an item about a machine; and
// placedUnknown when it names something but no org of it was read.
func (r *inboxReads) itemOrg(it *reliantv1.InboxItem) (*string, itemPlacement) {
	if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_ORG_PROVIDER_KEY_REJECTED {
		// About the org itself: listed in that org's scope.
		org := orgKeyItemOrg(it)
		return &org, placedInOrg
	}
	if org, ok := noticeOrg(it); ok {
		// Sent by a run of that org; stored with it, so it stays in that
		// org's scope after the run is gone.
		return org, placedInOrg
	}
	if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_ML_REMEDIATION {
		// About the org's fleet: listed in that org's scope.
		org := it.GetMlRemediation().GetOrgId()
		return &org, placedInOrg
	}
	if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL {
		// About an app environment of that org: listed in that org's scope.
		org := it.GetAdminActionApproval().GetOrgId()
		return &org, placedInOrg
	}
	if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_GTM_REVIEW {
		// About the org's GTM work: listed in that org's scope.
		org := it.GetGtmReview().GetOrgId()
		return &org, placedInOrg
	}
	if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_CONNECTION_GRANT_REQUEST {
		// About the connection's organization; a personal connection's
		// request is its owner's, in every scope.
		if org := it.GetConnectionGrantRequest().GetOrgId(); org != "" {
			return &org, placedInOrg
		}
		return nil, placedEveryOrg
	}
	if it.Kind == reliantv1.InboxItemKind_INBOX_ITEM_KIND_SECRET_REQUEST {
		// About the request's organization, whichever chat filed it.
		org := it.GetSecretRequest().GetCard().GetOrgId()
		return &org, placedInOrg
	}
	if org, ok := automationNoticeOrg(it); ok {
		// Named by its org (an admin's item is about an automation not
		// theirs, whose org this read never looked up).
		return &org, placedInOrg
	}
	keys := itemOrgKeys(it)
	if len(keys) == 0 {
		return nil, placedEveryOrg
	}
	for _, key := range keys {
		if org, read := r.orgs[key]; read {
			return org, placedInOrg
		}
	}
	return nil, placedUnknown
}

// listScope is ListInbox's org filter (orgs.ListScope): nil when the request
// names no org, or the deployment has none.
func (s *Service) listScope(ctx context.Context, userID, requested string) (*core.OrgScope, error) {
	if s.deps.Orgs == nil {
		return nil, nil
	}
	return s.deps.Orgs.ListScope(ctx, userID, requested, s.deps.Repo.AssignUnassignedOrg)
}

// resolveOrg reads the org of what it is about (itemOrgKeys), unless one of
// its keys already was: a chat, or a project; a trigger's org is known from
// the triggers listed.
func (r *itemReads) resolveOrg(ctx context.Context, userID string, it *reliantv1.InboxItem) {
	keys := itemOrgKeys(it)
	r.mu.Lock()
	for _, key := range keys {
		if _, read := r.orgs[key]; read {
			r.mu.Unlock()
			return
		}
	}
	r.mu.Unlock()
	if it.ChatId != "" {
		r.chat(ctx, userID, it.ChatId)
		r.mu.Lock()
		_, read := r.orgs["chat:"+it.ChatId]
		r.mu.Unlock()
		if read {
			return
		}
	}
	// No chat, or its read failed: the project decides.
	if it.ProjectId != "" {
		r.project(ctx, userID, it.ProjectId)
	}
}
