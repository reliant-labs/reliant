// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"sync"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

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
	mine, err := s.memberOrgs(ctx, userID, jwt)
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
	for _, org := range mine {
		orgID, slug := org.ID, org.Slug
		if s.mlOffFor(orgID, now) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			got := s.orgMlRemediations(ctx, jwt, orgID, slug, now)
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
func (s *Service) orgMlRemediations(ctx context.Context, jwt, orgID, slug string, now time.Time) []*reliantv1.InboxItem {
	if s.deps.MlRemediations == nil {
		return nil
	}
	cctx, cancel := context.WithTimeout(ctx, mlRemediationTimeout)
	defer cancel()
	actions, err := s.deps.MlRemediations.ListPendingMlRemediations(cctx, jwt, orgID, now)
	if err != nil {
		switch connect.CodeOf(err) {
		case connect.CodeUnimplemented:
			// Service absence applies to everyone; permission denials may
			// instead be specific to this caller's membership or credential.
			s.mlOff.Store(orgID, now.Add(mlOffTTL))
		case connect.CodePermissionDenied:
			// The control plane checks the caller's membership first, so this
			// reason is about the org. Never turn any other denial, which may
			// be this caller's alone, into an org-wide capability decision.
			if orgNotEntitled(err) {
				s.mlOff.Store(orgID, now.Add(mlOffTTL))
			}
		default:
			if ctx.Err() == nil {
				logging.WarnContext(ctx, "Failed to list ML remediation proposals for inbox", "org_id", orgID, "error", err)
			}
		}
		return nil
	}
	items := make([]*reliantv1.InboxItem, 0, len(actions))
	for _, a := range actions {
		items = append(items, mlRemediationItem(a, slug))
	}
	return items
}

// reasonFeatureNotEntitled is the control plane's reason for refusing an org
// that does not have the feature (its internal/entitlement).
const reasonFeatureNotEntitled = "FEATURE_NOT_ENTITLED"

// orgNotEntitled reports whether the control plane refused because the org
// does not have the feature, whoever in it asks.
func orgNotEntitled(err error) bool {
	var ce *connect.Error
	return errors.As(err, &ce) && ce.Meta().Get(svcerr.ReasonHeader) == reasonFeatureNotEntitled
}

// mlOffFor reports whether orgID answered "nothing to ask" within mlOffTTL.
func (s *Service) mlOffFor(orgID string, now time.Time) bool {
	v, ok := s.mlOff.Load(orgID)
	return ok && now.Before(v.(time.Time))
}

type memberOrgsEntry struct {
	orgs    []controlplane.MyOrganization
	expires time.Time
}

// memberOrgs is every org userID is a live member of (with its slug), per
// control-plane, cached for adminOrgsTTL.
func (s *Service) memberOrgs(ctx context.Context, userID, jwt string) ([]controlplane.MyOrganization, error) {
	if v, ok := s.memberOrgCache.Load(userID); ok {
		if e := v.(memberOrgsEntry); time.Now().Before(e.expires) {
			return e.orgs, nil
		}
	}
	if s.deps.MyOrgs == nil {
		return nil, nil
	}
	mine, err := s.deps.MyOrgs.ListMyOrganizations(ctx, jwt)
	if err != nil {
		return nil, err
	}
	s.memberOrgCache.Store(userID, memberOrgsEntry{orgs: mine, expires: time.Now().Add(adminOrgsTTL)})
	return mine, nil
}

// mlRemediationItem is the inbox item of one pending proposal.
func mlRemediationItem(a controlplane.MlRemediation, orgSlug string) *reliantv1.InboxItem {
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
			OrgSlug: orgSlug,
		}},
	}
}
