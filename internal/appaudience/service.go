// Copyright (c) 2026 Reliant Labs
package appaudience

import (
	"context"
	"errors"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

const (
	// attemptLease is how long a claimed app waits before it is due again,
	// should its attempt never write an answer (a crashed replica). A further
	// change makes it due at once.
	attemptLease = time.Minute
	// firstBackoff and maxBackoff bound the wait between attempts. The cap is
	// how long a recovered control plane can keep an old copy.
	firstBackoff = 5 * time.Second
	maxBackoff   = 5 * time.Minute
	// remarkAge is how often each app is sent again though nothing marked it,
	// and remarkBatch how many a pass marks.
	remarkAge   = 24 * time.Hour
	remarkBatch = 5
)

// BacklogMessage is the line ReportBacklog logs. The control plane's
// AppAudienceUnsent alert matches it: do not reword it.
const BacklogMessage = "app audience: unsent changes"

type service struct {
	db orm.Context
	cp ControlPlane
}

func (s *service) Converge(ctx context.Context, limit int) (Pass, error) {
	var pass Pass
	if s.cp == nil {
		return pass, nil
	}
	// A failed re-mark never holds back a change.
	remarked, remarkErr := store.RemarkAppAudience(ctx, s.db, remarkAge, remarkBatch)
	pass.Remarked = remarked
	for pass.Attempted < limit && ctx.Err() == nil {
		claim, err := store.ClaimAppAudience(ctx, s.db, attemptLease)
		if err != nil {
			return pass, errors.Join(remarkErr, err)
		}
		if claim == nil {
			break
		}
		pass.Attempted++
		err = s.send(ctx, claim)
		switch {
		case err == nil:
			pass.Sent++
		case errors.Is(err, controlplane.ErrAppAudienceUnsupported), errors.Is(err, controlplane.ErrAppAudienceUnreachable):
			// The control plane, not this app: the next pass tries the next.
			return pass, remarkErr
		}
	}
	return pass, remarkErr
}

// send sends claim's app as it is now. The error is why it is still unsent.
func (s *service) send(ctx context.Context, claim *store.AppAudienceClaim) error {
	state, ok, err := store.ReadAppAudience(ctx, s.db, claim.OrgID, claim.AppName)
	if err != nil {
		logging.WarnContext(ctx, "app audience: could not read an app; retried after the lease",
			"error", err, "org_id", claim.OrgID, "app", claim.AppName)
		return err
	}
	if !ok || state.HostedAppID == "" {
		return nil
	}
	outcome, err := s.cp.SetAppAudience(ctx, statement(claim.OrgID, state))
	switch {
	case errors.Is(err, controlplane.ErrAppAudienceAppNotFound):
		return s.recorded(ctx, claim, store.SettleGoneAppAudience(ctx, s.db, claim.OrgID, claim.AppName, state.Version))
	case err != nil:
		wait := backoff(claim.Attempts)
		// Once per change: ReportBacklog carries what stays unsent.
		if claim.Attempts == 1 {
			logging.WarnContext(ctx, "app audience: the control plane did not take an app's audience; retrying",
				"error", err, "org_id", claim.OrgID, "app", claim.AppName, "retry_in", wait)
		}
		if retryErr := store.RetryAppAudience(ctx, s.db, claim.OrgID, claim.AppName, state.Version, wait); retryErr != nil {
			return errors.Join(err, retryErr)
		}
		return err
	}
	if outcome == controlplane.AppAudienceHeldPrivate {
		logging.InfoContext(ctx, "app audience: the control plane kept an app private to its previous owner",
			"org_id", claim.OrgID, "app", claim.AppName, "project_id", state.ProjectID)
	}
	return s.recorded(ctx, claim, store.MarkAppAudienceSent(ctx, s.db, claim.OrgID, claim.AppName, state.Version))
}

// recorded logs a failure to record an answer: the app is sent again after the
// lease, which changes nothing at the control plane.
func (s *service) recorded(ctx context.Context, claim *store.AppAudienceClaim, err error) error {
	if err != nil {
		logging.WarnContext(ctx, "app audience: could not record the control plane's answer; retried after the lease",
			"error", err, "org_id", claim.OrgID, "app", claim.AppName)
	}
	return err
}

// statement is the full statement of who can open the app's project. An app no
// project holds, and one whose project is scheduled for deletion, is private.
// Every person named on the project is a reader, whatever their role.
func statement(orgID string, s store.AppAudienceState) controlplane.AppAudienceStatement {
	out := controlplane.AppAudienceStatement{
		OrgID: orgID, AppID: s.HostedAppID, Version: s.Version,
		ProjectID: s.ProjectID, OwnerUserID: s.OwnerUserID, ChosenByPerson: s.ChosenByPerson,
		Audience: controlplane.AppAudiencePrivate,
	}
	switch {
	case s.ProjectID == "" || s.Deleted:
	case s.SharedWithOrg:
		out.Audience = controlplane.AppAudienceOrg
	case len(s.MemberUserIDs) > 0:
		out.Audience = controlplane.AppAudiencePeople
		out.ReaderUserIDs = s.MemberUserIDs
	}
	return out
}

func (s *service) ReportBacklog(ctx context.Context) error {
	if s.cp == nil {
		return nil
	}
	due, oldest, err := store.AppAudienceBacklog(ctx, s.db)
	if err != nil {
		return err
	}
	logging.InfoContext(ctx, BacklogMessage, "due", due, "oldest_seconds", int64(oldest/time.Second))
	return nil
}

// backoff is the wait before attempt n+1: firstBackoff, doubling, at most
// maxBackoff.
func backoff(attempts int) time.Duration {
	wait := firstBackoff
	for i := 1; i < attempts && wait < maxBackoff; i++ {
		wait *= 2
	}
	return min(wait, maxBackoff)
}
