// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"sync"
	"time"

	"connectrpc.com/connect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// Admin action approvals (control-plane design K, §5.8): runs of an app's
// declared admin actions that wait for someone else to agree before the
// control plane calls the app. The control plane holds them
// (AdminActionsService); the Inbox reads them live, as the caller, for each
// org they are a member of, and the control plane answers only the ones the
// caller may decide now (their grant, the rule, four eyes, not yet decided
// by them). The client decides one on the control plane
// (DecideAdminActionRun) and reads the Inbox again.
//
// Advisory, like every control-plane section: an outage, a slow control
// plane, a control plane without the rpc and a deployment with no control
// plane all list no admin action items and never fail the Inbox.

// inboxAdminApprovalPrefix keys an approval: its org and the approval
// request's id, which stays the same while it waits, so a dismissal holds.
const inboxAdminApprovalPrefix = "admin_action_approval:"

// adminApprovalsTimeout bounds one org's read (every page of it).
var adminApprovalsTimeout = 3 * time.Second

// adminApprovalsOffTTL is how long an org whose control plane has no
// ListAdminActionApprovals is not asked again. A control plane gains the rpc
// with a release; the Inbox shows its items within this of it.
var adminApprovalsOffTTL = 5 * time.Minute

// adminApprovalsConcurrency bounds how many orgs one read asks at once.
const adminApprovalsConcurrency = 4

// adminApprovalItems is the admin action approvals the caller may decide,
// across every org they are a live member of. Only a person is asked for:
// the control plane decides nothing for a machine credential.
func (s *Service) adminApprovalItems(ctx context.Context, userID string) []*reliantv1.InboxItem {
	if s.deps.AdminActionApprovals == nil || s.deps.MyOrgs == nil {
		return nil
	}
	if orgs.RequirePerson(ctx, "see admin action approvals") != nil {
		return nil
	}
	jwt := callerJWT(ctx)
	if jwt == "" {
		return nil
	}
	mine, err := s.memberOrgs(ctx, userID, jwt)
	if err != nil {
		if ctx.Err() == nil {
			logging.WarnContext(ctx, "Failed to list the caller's orgs for admin action approval inbox items", "error", err)
		}
		return nil
	}
	now := time.Now()
	var (
		mu    sync.Mutex
		items []*reliantv1.InboxItem
		wg    sync.WaitGroup
		sem   = make(chan struct{}, adminApprovalsConcurrency)
	)
	for _, org := range mine {
		orgID, slug := org.ID, org.Slug
		if s.adminApprovalsOffFor(orgID, now) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			got := s.orgAdminApprovals(ctx, jwt, orgID, slug, now)
			mu.Lock()
			items = append(items, got...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return items
}

// orgAdminApprovals is one org's approvals as inbox items; none on any
// failure, remembering an org whose control plane lacks the rpc.
func (s *Service) orgAdminApprovals(ctx context.Context, jwt, orgID, slug string, now time.Time) []*reliantv1.InboxItem {
	if s.deps.AdminActionApprovals == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, adminApprovalsTimeout)
	defer cancel()
	approvals, err := s.deps.AdminActionApprovals.ListPendingAdminActionApprovals(cctx, jwt, orgID, now)
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeUnimplemented:
			// The control plane does not serve it, for anyone: not asked
			// again for a while.
			s.adminApprovalsOff.Store(orgID, now.Add(adminApprovalsOffTTL))
		case connect.CodePermissionDenied:
			// This caller's membership or credential: never an org-wide
			// decision.
		default:
			if ctx.Err() == nil {
				logging.WarnContext(ctx, "Failed to list admin action approvals for inbox", "org_id", orgID, "error", err)
			}
		}
		return nil
	}
	items := make([]*reliantv1.InboxItem, 0, len(approvals))
	for _, a := range approvals {
		items = append(items, adminApprovalItem(a, slug))
	}
	return items
}

// adminApprovalsOffFor reports whether orgID's control plane answered
// Unimplemented within adminApprovalsOffTTL.
func (s *Service) adminApprovalsOffFor(orgID string, now time.Time) bool {
	v, ok := s.adminApprovalsOff.Load(orgID)
	return ok && now.Before(v.(time.Time))
}

// adminApprovalItem is the inbox item of one approval waiting on the caller.
func adminApprovalItem(a controlplane.AdminActionApproval, orgSlug string) *reliantv1.InboxItem {
	var expires, since string
	if !a.ExpiresAt.IsZero() {
		expires = a.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	if !a.CreatedAt.IsZero() {
		since = a.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	runCount := a.RunCount
	if runCount < 1 {
		runCount = 1
	}
	return &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_ADMIN_ACTION_APPROVAL,
		ItemId:       inboxAdminApprovalPrefix + a.OrgID + ":" + a.ApprovalID,
		WaitingSince: since,
		Payload: &reliantv1.InboxItem_AdminActionApproval{AdminActionApproval: &reliantv1.InboxAdminActionApproval{
			OrgId: a.OrgID, ApprovalId: a.ApprovalID, RunId: a.RunID,
			EnvironmentId: a.EnvironmentID, EnvironmentName: a.EnvironmentName,
			Procedure: a.Procedure, Label: a.Label,
			RequesterKind: a.RequesterKind, RequesterId: a.RequesterID, RequesterName: a.RequesterName,
			ReasonPresent: a.ReasonPresent, ApprovalsReceived: a.ApprovalsReceived, ApprovalsRequired: a.ApprovalsNeeded,
			RequesterCounts: a.RequesterCounts, ExpiresAt: expires,
			BatchId: a.BatchID, RunCount: runCount, DryRun: a.DryRun,
			Via: a.Via, ActAsUserId: a.ActAsUserID, Workload: a.Workload, ReleaseId: a.ReleaseID,
			OrgSlug: orgSlug,
		}},
	}
}
