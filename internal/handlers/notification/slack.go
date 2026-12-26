package notification

import (
	"context"
	"slices"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/notify/slackchannel"
)

// slackConnections are the Slack connections userID may be notified through:
// their own, those of orgID when it is named, and those of savedOrg, the org of
// the connection they saved. An org they left, or cannot be shown to be in, is
// an error for orgID; savedOrg is left out when they left it.
func (s *Service) slackConnections(ctx context.Context, userID, orgID, savedOrg string) ([]*core.Connection, error) {
	out, err := s.deps.Connections.List(ctx, userID, slackchannel.Integration)
	if err != nil {
		return nil, err
	}
	out = slices.Clone(out)
	if orgID != "" {
		org, err := s.deps.Connections.ListOrg(ctx, userID, orgID, slackchannel.Integration)
		if err != nil {
			return nil, err
		}
		out = append(out, org...)
	}
	if savedOrg != "" && savedOrg != orgID {
		org, err := s.deps.Connections.ListOrg(ctx, userID, savedOrg, slackchannel.Integration)
		if err != nil && connections.CodeOf(err) != connections.CodePermissionDenied {
			return nil, err
		}
		out = append(out, org...)
	}
	return out, nil
}

// connectSlack makes c what next sends with, and the person's own member id in
// its workspace where it sends to. saved is what they had: its address is kept
// for the same connection, so other settings can change while Slack is down. A
// connection that says who made it is asked again, for that costs nothing.
func (s *Service) connectSlack(ctx context.Context, next, saved *core.NotificationChannel, c *core.Connection) error {
	if c == nil {
		return notReachable(notify.ProblemNotConnected)
	}
	if c.Status != core.ConnectionStatusActive {
		return notReachable(notify.ProblemNeedsReconnect)
	}
	orgID := ""
	if owner := c.Owner(); owner.Kind == core.ConnectionOwnerOrg {
		orgID = owner.ID
	}
	next.ConnectionID, next.ConnectionOrgID = c.ID, orgID
	known := saved != nil && saved.ConnectionID == c.ID && saved.Address != "" && saved.Problem != string(notify.ProblemNoAddress)
	if known && (orgID != "" || c.SenderID == nil) {
		next.Address = saved.Address
		return nil
	}
	email, _ := auth.GetUserEmailFromContext(ctx)
	ctx, cancel := context.WithTimeout(ctx, slackTimeout)
	defer cancel()
	address, err := s.deps.Slack.Address(ctx, next.UserID, email, c)
	if err != nil {
		notSent, ok := notify.AsNotSent(err)
		if !ok {
			return svcerr.WithCause(svcerr.Unavailable("Slack did not answer; try again"), err)
		}
		switch notSent.Problem {
		case notify.ProblemRateLimited, notify.ProblemUnavailable:
			return svcerr.WithCause(svcerr.Unavailable("Slack could not be asked right now; try again"), err)
		}
		return svcerr.WithCause(notReachable(notSent.Problem), err)
	}
	next.Address = address
	return nil
}

// notReachable is the refusal to turn a channel on, with the problem as its
// reason.
func notReachable(p notify.Problem) error {
	message := "Slack refused to find you in this workspace"
	switch p {
	case notify.ProblemNotConnected:
		message = "choose a Slack connection you can use"
	case notify.ProblemNeedsReconnect:
		message = "this Slack connection must be reconnected first"
	case notify.ProblemNoAddress:
		message = "no member of this Slack workspace has the email address you sign in with"
	case notify.ProblemNotAllowed:
		message = "your organization's policy does not allow Slack"
	}
	return svcerr.WithReason(svcerr.FailedPrecondition(message), string(p))
}
