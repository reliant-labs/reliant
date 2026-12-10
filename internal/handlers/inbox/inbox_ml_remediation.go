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

// ML remediation proposals (forge docs/proposals/ml-remediation.md §7.4): the
// actions the ML remediation planner proposed for an org's fleet, waiting for
// a member to approve or decline them. The control plane holds them
// (MlRemediationService); the Inbox reads them live, as the caller, for each
// org they are a member of, so the list and its counts (the badge) come from
// the one ListInbox read every client already makes. The client decides an
// item on the control plane (ApproveMlRemediation / DeclineMlRemediation) and
// reads the Inbox again.
//
// Advisory, like every control-plane section: an outage, a slow control
// plane, an org without the "ml" entitlement and a deployment with no control
// plane all list no ML items and never fail the Inbox.

// inboxMlRemediationPrefix keys a proposal: its org and the planner's action
// id. A situation proposed again is the same action id, so a dismissal holds
// while it is proposed.
const inboxMlRemediationPrefix = "ml_remediation:"

// mlRemediationTimeout bounds one org's read: the Inbox does not wait on a
// slow control plane longer than this.
var mlRemediationTimeout = 3 * time.Second

// mlOffTTL is how long an org that answered "nothing to ask" (no "ml"
// entitlement, or no MlRemediationService) is not asked again. Entitlement is
// granted by request, rarely; a newly entitled org shows within it.
var mlOffTTL = 5 * time.Minute

// mlRemediationConcurrency bounds how many orgs one read asks at once.
const mlRemediationConcurrency = 4

// mlRemediationItems is the caller's pending ML remediation proposals,
// across every org they are a live member of. Only a person is asked for: the
// control plane refuses a machine credential (reason human_only).
func (s *Service) mlRemediationItems(ctx context.Context, userID string) []*reliantv1.InboxItem {
	if s.deps.MlRemediations == nil || s.deps.MyOrgs == nil {
		return nil
	}
	if orgs.RequirePerson(ctx, "see ML remediation proposals") != nil {
		return nil
	}
	jwt := callerJWT(ctx)
	if jwt == "" {
		return nil
	}
	orgIDs, err := s.memberOrgIDs(ctx, userID, jwt)
	if err != nil {
		if ctx.Err() == nil {
			logging.WarnContext(ctx, "Failed to list the caller's orgs for ML remediation inbox items", "error", err)
		}
		return nil
	}
	now := time.Now()
	var (
		mu    sync.Mutex
		items []*reliantv1.InboxItem
		wg    sync.WaitGroup
		sem   = make(chan struct{}, mlRemediationConcurrency)
	)
	for _, orgID := range orgIDs {
		if s.mlOffFor(orgID, now) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			got := s.orgMlRemediations(ctx, jwt, orgID, now)
			mu.Lock()
			items = append(items, got...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	return items
}

// orgMlRemediations is one org's pending proposals as inbox items; none on
// any failure, remembering an org that has nothing to ask about.
func (s *Service) orgMlRemediations(ctx context.Context, jwt, orgID string, now time.Time) []*reliantv1.InboxItem {
	cctx, cancel := context.WithTimeout(ctx, mlRemediationTimeout)
	defer cancel()
	actions, err := s.deps.MlRemediations.ListPendingMlRemediations(cctx, jwt, orgID, now)
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodePermissionDenied, connect.CodeUnimplemented:
			// Not entitled to "ml" (FEATURE_NOT_ENTITLED), no longer a
			// member, or a control plane without the service.
			s.mlOff.Store(orgID, now.Add(mlOffTTL))
		default:
			if ctx.Err() == nil {
				logging.WarnContext(ctx, "Failed to list ML remediation proposals for inbox", "org_id", orgID, "error", err)
			}
		}
		return nil
	}
	items := make([]*reliantv1.InboxItem, 0, len(actions))
	for _, a := range actions {
		items = append(items, mlRemediationItem(a))
	}
	return items
}

// mlOffFor reports whether orgID answered "nothing to ask" within mlOffTTL.
func (s *Service) mlOffFor(orgID string, now time.Time) bool {
	v, ok := s.mlOff.Load(orgID)
	return ok && now.Before(v.(time.Time))
}

// memberOrgIDs is every org userID is a live member of, per control-plane,
// cached for adminOrgsTTL.
func (s *Service) memberOrgIDs(ctx context.Context, userID, jwt string) ([]string, error) {
	if v, ok := s.memberOrgs.Load(userID); ok {
		if e := v.(adminOrgsEntry); time.Now().Before(e.expires) {
			return e.ids, nil
		}
	}
	mine, err := s.deps.MyOrgs.ListMyOrganizations(ctx, jwt)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(mine))
	for _, o := range mine {
		ids = append(ids, o.ID)
	}
	s.memberOrgs.Store(userID, adminOrgsEntry{ids: ids, expires: time.Now().Add(adminOrgsTTL)})
	return ids, nil
}

// mlRemediationItem is the inbox item of one pending proposal.
func mlRemediationItem(a controlplane.MlRemediation) *reliantv1.InboxItem {
	var expires string
	if !a.ExpiresAt.IsZero() {
		expires = a.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_ML_REMEDIATION,
		ItemId:       inboxMlRemediationPrefix + a.OrgID + ":" + a.ID,
		WaitingSince: a.CreatedAt.UTC().Format(time.RFC3339Nano),
		Payload: &reliantv1.InboxItem_MlRemediation{MlRemediation: &reliantv1.InboxMlRemediation{
			OrgId: a.OrgID, ActionId: a.ID, ClusterId: a.ClusterID, Env: a.Env,
			Rule: a.Rule, Action: a.Action,
			SubjectKind: a.SubjectKind, SubjectName: a.SubjectName, SubjectNamespace: a.SubjectNamespace,
			RunName: a.RunName, RunNamespace: a.RunNamespace,
			FindingId: a.FindingID, Reason: a.Reason, ExpiresAt: expires, State: a.State, Mode: a.Mode,
		}},
	}
}
