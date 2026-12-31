package account

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/logging"
)

// DeleteAccount permanently removes every row reliant holds for the caller.
func (s *Service) DeleteAccount(
	ctx context.Context,
	req *connect.Request[reliantv1.DeleteAccountRequest],
) (*connect.Response[reliantv1.DeleteAccountResponse], error) {
	userID, email, err := s.callerIdentity(ctx, req.Header().Get("Authorization"))
	if err != nil {
		return nil, err
	}

	// The confirmation is verified here, not only in the dialog: a client that
	// skips its own UI still cannot delete an account by accident.
	//
	// An anonymous session has no email claim. Requiring a typed confirmation
	// it cannot know would strand exactly the half-upgraded users this feature
	// exists to rescue, so for them the confirmation is waived — they have no
	// email to type, and the JWT already proves the session is theirs.
	if email != "" {
		got := strings.ToLower(strings.TrimSpace(req.Msg.GetConfirmEmail()))
		want := strings.ToLower(strings.TrimSpace(email))
		if got != want {
			return nil, svcerr.InvalidArgument("confirmation does not match your email address")
		}
	}

	logging.WarnContext(ctx, "[AccountService] deleting account", "user_id", userID)

	bearer := auth.BearerToken(req.Header().Get("Authorization"))
	var response *connect.Response[reliantv1.DeleteAccountResponse]
	deleteAccount := func() error {
		response, err = s.deleteAccount(ctx, userID, bearer)
		return err
	}
	if serialized, ok := s.deps.OpenRuns.(interface {
		WithAccountDeletion(context.Context, string, func() error) error
	}); ok {
		err = serialized.WithAccountDeletion(ctx, userID, deleteAccount)
	} else {
		err = deleteAccount()
	}
	return response, err
}

func (s *Service) deleteAccount(ctx context.Context, userID, bearer string) (*connect.Response[reliantv1.DeleteAccountResponse], error) {
	var err error
	// In this order, so that a failure leaves the least behind:
	//
	//  1. Ask the control plane whether it would refuse (a paid subscription).
	//     A refusal, or no answer, leaves the account as it was, its runs
	//     working.
	//  2. End the runs. If one is not known to have ended, stop: the account
	//     still exists, and trying again ends the rest.
	//  3. Delete the platform account. It settles the wallet: the paid part
	//     goes back to the card, promotional credit is forfeited.
	//  4. End the runs that started meanwhile, and purge the local data.
	//
	// The platform account goes before the data because the other order can
	// destroy every chat and project and leave the billing running. If the
	// purge then fails, the user is locked out of the platform but their data
	// is still here, and a retry finds the platform account deleted and
	// resumes at step 4 (controlPlaneAccountAlreadyDeleted).
	resp := &reliantv1.DeleteAccountResponse{}
	platformDeleted := false
	if s.deps.ControlPlane != nil {
		platformDeleted, err = s.platformAllowsDeletion(ctx, bearer)
		if err != nil {
			return nil, err
		}
	}
	if !platformDeleted {
		if err := s.endRuns(ctx, userID, endRunsBudget); err != nil {
			return nil, svcerr.WithCause(svcerr.Internal("some of your runs could not be stopped; "+runsMayBeStopped+", please try again"), err)
		}
	}
	if s.deps.ControlPlane != nil && !platformDeleted {
		if err := s.deletePlatformAccount(ctx, bearer, userID, resp); err != nil {
			return nil, err
		}
		platformDeleted = true
	}
	failure := svcerr.Internal("account deletion failed; " + runsMayBeStopped + ", please try again")
	if platformDeleted {
		// The user must not be told "nothing was deleted" any more.
		failure = svcerr.Internal("your platform account was deleted, but removing your Reliant data failed; please try again to finish deleting it")
		// Not a reason to stop: without an account behind it such a run gets
		// nowhere, and the purge records its chat as deleted.
		if err := s.endRuns(ctx, userID, endLateRunsBudget); err != nil {
			logging.ErrorContext(ctx, "[AccountService] a deleted account's late runs did not end; purging its data all the same",
				"user_id", userID, "error", err)
		}
	}
	deleted, err := s.purgeWithRetry(ctx, userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, failure)
	}

	logging.WarnContext(ctx, "[AccountService] account deleted", "user_id", userID, "rows", deleted,
		"refund_pending", resp.RefundPending)

	resp.DeletedRowCount = deleted
	resp.UserId = userID
	return connect.NewResponse(resp), nil
}

// runsMayBeStopped is what is true of an account whose deletion stopped after
// its runs were ended and before anything was deleted.
const runsMayBeStopped = "nothing was deleted, but runs in progress may have been stopped"

// platformDeletionReserve is the time that must be left of the request for
// the platform deletion to start: its refunds go through the payment provider
// one after another, and the purge follows it. Cut off in between, it leaves
// the platform account gone and the data here.
const platformDeletionReserve = 8 * time.Second

// platformAllowsDeletion asks the control plane whether it would delete the
// account. done is true when an earlier attempt already deleted the platform
// account and the local data is what is left.
func (s *Service) platformAllowsDeletion(ctx context.Context, bearer string) (done bool, err error) {
	if s.deps.ControlPlane == nil {
		return true, nil
	}
	preview, err := s.deps.ControlPlane.PreviewAccountDeletion(ctx, bearer)
	switch {
	case err != nil && controlPlaneAccountAlreadyDeleted(err):
		return true, nil
	case err != nil:
		return false, svcerr.WithCause(svcerr.Unavailable("we could not check whether your account can be deleted; nothing was deleted, please try again"), err)
	case len(preview.Blockers) > 0:
		// FailedPrecondition with the blocker's own sentence: the user
		// gets "cancel your subscription first", not a generic error.
		return false, svcerr.FailedPrecondition(preview.Blockers[0].Detail)
	}
	return false, nil
}

// deletePlatformAccount deletes the caller's control-plane account and puts
// what became of the wallet in resp. The account's runs have ended by now, so
// every failure says so.
func (s *Service) deletePlatformAccount(ctx context.Context, bearer, userID string, resp *reliantv1.DeleteAccountResponse) error {
	if s.deps.ControlPlane == nil {
		return nil
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < platformDeletionReserve {
		return svcerr.Unavailable("deleting your account is taking too long; " + runsMayBeStopped + ", please try again")
	}
	result, err := s.deps.ControlPlane.DeleteCurrentUserAccount(ctx, bearer)
	switch {
	case err != nil && controlPlaneAccountAlreadyDeleted(err):
		// Another attempt deleted it since the preview.
		logging.WarnContext(ctx, "[AccountService] platform account already deleted; resuming the local purge",
			"user_id", userID)
		return nil
	case err != nil:
		// control-plane's error is a remote client's: it decides which
		// sentence this rpc says, and is the logged cause, never the
		// verdict itself (svcerr.Code reads the *connect.Error it is).
		if svcerr.Code(err) == connect.CodeUnavailable {
			// A refund's outcome could not be confirmed with the payment
			// provider. Nothing irreversible happened and retrying replays
			// the same refund rather than issuing another.
			return svcerr.WithCause(svcerr.Unavailable("we could not confirm your refund with our payment provider; "+runsMayBeStopped+", please try again in a minute"), err)
		}
		return svcerr.WithCause(svcerr.Internal("could not delete your platform account; "+runsMayBeStopped), err)
	case len(result.Blockers) > 0:
		// Something came to stand in the way since the preview.
		return svcerr.FailedPrecondition(result.Blockers[0].Detail + " Runs in progress may have been stopped.")
	}
	resp.RefundedCents = result.RefundedCents
	resp.RefundDestinations = refundDestinationsToProto(result.RefundDestinations)
	resp.ForfeitedPromoCents = result.ForfeitedPromoCents
	resp.RefundPending = result.RefundPending
	resp.RefundOwedCents = result.RefundOwedCents
	return nil
}
