// Copyright (c) 2025 Reliant Labs
package approval

import (
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A status notice approval (Approval.status_notice) is a manage_status_notice
// call that publishes, hides, cancels or changes a notice. Unlike every other
// card it has no approval without the control plane's grant: the chat's owner
// asks for it with their own browser session as they click, and Approve
// carries its id (StatusService.GrantStatusNotice). The card is decided on its
// own, and Approve takes nothing else for it. A client that predates it, an
// API token or an Engine end user can therefore only deny it. The control
// plane checks the grant itself, so a made-up id approves a call that is then
// refused.

const (
	// ReasonStatusNoticeGrantRequired: Approve of a status notice card
	// without the grant.
	ReasonStatusNoticeGrantRequired = "status_notice_grant_required"
	// ReasonStatusNoticeApprovedAlone: a status notice card in a batch.
	ReasonStatusNoticeApprovedAlone = "status_notice_approved_alone"
)

// checkStatusNoticeApproval refuses an approval d can't give a: a status
// notice card takes its grant and nothing else.
func (d decision) checkStatusNoticeApproval(a *db.Approval) error {
	if !d.approved || a.StatusNotice() == nil {
		return nil
	}
	if d.statusNoticeGrant() == "" {
		return svcerr.WithReason(svcerr.FailedPrecondition(
			"A status page notice is approved on its card in the Reliant web or desktop app, which asks for your grant as you click. Update Reliant, or open this chat in the web app. It was not approved and is still waiting."),
			ReasonStatusNoticeGrantRequired)
	}
	if (d.actionTaken != nil && *d.actionTaken != "") || d.connectionID != "" || len(d.changeGrants) > 0 {
		return svcerr.InvalidArgument("a status page notice is approved with its status_notice_grant_id alone: nothing in it can be changed on approval")
	}
	return nil
}

func (d decision) statusNoticeGrant() string { return strings.TrimSpace(d.noticeGrant) }

func statusNoticeApprovedAlone() error {
	return svcerr.WithReason(svcerr.FailedPrecondition(
		"A status page notice is approved on its own card, after reading it: approve it alone, not with others."), ReasonStatusNoticeApprovedAlone)
}

// statusNoticeGrantFor is the grant d records for a.
func (d decision) statusNoticeGrantFor(a *db.Approval) string {
	if !d.approved || a == nil || a.StatusNotice() == nil {
		return ""
	}
	return d.statusNoticeGrant()
}

// statusNoticeToProto is a status notice card as the API shows it.
func statusNoticeToProto(c *core.StatusNoticeCard) *reliantv1.StatusNoticeCard {
	return &reliantv1.StatusNoticeCard{Environment: c.Environment, GrantRequestJson: c.GrantRequestJSON}
}
