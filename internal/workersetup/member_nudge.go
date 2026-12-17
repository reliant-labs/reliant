// Copyright (c) 2026 Reliant Labs
package workersetup

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// The daily email nudge about unread Inbox notices
// (research/gtm/phase4/design-repo-free-gtm.md §2.6 D, decision D8): a
// workflow's notice reaches someone who never opens Reliant and has no Slack.
// The worker finds each member and org with a notice that arrived unread since
// the last ask (inbox_notice_nudges) and asks control-plane to email them a
// count and a link. Control-plane renders the fixed template (never a notice's
// text), resolves the address, honours the member's opt-out and deduplicates
// per day; the worker asks at most once per member, org and UTC day.

// MemberNudger asks control-plane to nudge a member. controlplane.Service is
// one.
type MemberNudger interface {
	NotifyMemberUnreadNotices(ctx context.Context, n controlplane.MemberUnreadNotice) (controlplane.MemberUnreadAnswer, error)
}

// MemberNudgeSweepInterval is how often a worker looks for members due a
// nudge.
const MemberNudgeSweepInterval = 10 * time.Minute

// memberNudgeGrace is how long a notice waits unread before it counts toward
// a nudge: time to see it in the app first.
const memberNudgeGrace = time.Hour

// memberNudgeBatch bounds one sweep's asks.
const memberNudgeBatch = 200

// memberNudgeStore is the worker's view of the nudge ledger;
// store.InboxNoticeNudgeExtStore is one.
type memberNudgeStore interface {
	DueInboxNudges(ctx context.Context, now, day time.Time, grace time.Duration, limit int) ([]store.InboxNudgeDue, error)
	RecordInboxNudge(ctx context.Context, userID, orgID string, day time.Time, unread int, outcome string, now time.Time) error
}

// sweepMemberNudges asks control-plane to nudge every member and org due one,
// records each answer, and reports how many it asked about. An ask that fails
// is not recorded, so the next sweep asks again; a control plane without the
// rpc is recorded as unsupported, so it is asked again the next day, not
// every sweep.
func sweepMemberNudges(ctx context.Context, ledger memberNudgeStore, nudger MemberNudger, now time.Time) int {
	day := now.UTC().Truncate(24 * time.Hour)
	due, err := ledger.DueInboxNudges(ctx, now, day, memberNudgeGrace, memberNudgeBatch)
	if err != nil {
		logging.WarnContext(ctx, "Could not list the members due an inbox nudge", "error", err)
		return 0
	}
	asked := 0
	for _, d := range due {
		if d.Unread < 1 || d.UserID == "" || d.OrgID == "" {
			continue
		}
		answer, err := nudger.NotifyMemberUnreadNotices(ctx, controlplane.MemberUnreadNotice{OrgID: d.OrgID, UserID: d.UserID, Unread: d.Unread, Day: day})
		var outcome string
		switch {
		case errors.Is(err, controlplane.ErrOrgNotifyUnsupported):
			outcome = "unsupported"
		case err != nil:
			logging.WarnContext(ctx, "Could not ask the control plane to nudge a member about unread notices; the next sweep asks again",
				"orgID", d.OrgID, "error", err)
			continue
		default:
			outcome = memberNudgeOutcome(answer)
		}
		if err := ledger.RecordInboxNudge(ctx, d.UserID, d.OrgID, day, d.Unread, outcome, now); err != nil {
			logging.WarnContext(ctx, "Could not record an inbox nudge; control-plane deduplicates the next ask", "orgID", d.OrgID, "error", err)
			continue
		}
		asked++
	}
	if asked > 0 {
		logging.InfoContext(ctx, "Asked the control plane to nudge members about unread inbox notices", "asked", asked)
	}
	return asked
}

// memberNudgeOutcome is the ledger's name of control-plane's answer.
func memberNudgeOutcome(a controlplane.MemberUnreadAnswer) string {
	switch {
	case a.OptedOut:
		return "opted_out"
	case a.NotAMember:
		return "not_a_member"
	case a.Suppressed:
		return "suppressed"
	case a.Deduplicated:
		return "deduplicated"
	}
	// Sent, or asked of a control plane with no mail provider (nobody
	// emailed, nothing to ask again).
	return "sent"
}

// runMemberNudges sweeps at once and every interval until ctx ends.
func runMemberNudges(ctx context.Context, interval time.Duration, ledger memberNudgeStore, nudger MemberNudger) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		sweepMemberNudges(ctx, ledger, nudger, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
