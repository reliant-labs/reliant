// Copyright (c) 2025 Reliant Labs

package connections

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ActorUser, ActorWorker and ActorTrigger name who caused a connection event,
// so shared use stays attributable per user.
func ActorUser(userID string) string { return "user:" + userID }

// ActorWorker is the actor for refreshes and uses made by the worker.
const ActorWorker = "worker"

// ActorTrigger is the actor for a use made by an unattended trigger fire.
func ActorTrigger(triggerID string) string { return "trigger:" + triggerID }

func userEvent(kind, userID string) core.ConnectionEvent {
	return core.ConnectionEvent{Kind: kind, UserID: userID, Actor: ActorUser(userID)}
}

func workerEvent(kind, userID string) core.ConnectionEvent {
	return core.ConnectionEvent{Kind: kind, UserID: userID, Actor: ActorWorker}
}

// eventLog is the append-only audit sink. Appending a "used" event must never
// fail a call that already succeeded, so it only logs.
type eventLog interface {
	AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error
}

func appendBestEffort(ctx context.Context, log eventLog, ev core.ConnectionEvent) {
	if err := log.AppendConnectionEvent(context.WithoutCancel(ctx), ev); err != nil {
		slog.WarnContext(ctx, "connection audit event not recorded", "kind", ev.Kind, "connection_id", ev.ConnectionID, "error", err)
	}
}

// QueryEvents pages the audit trail of one connection the caller may see, as
// narrowed by f (f.ConnectionID and f.UserID are the service's to set, not the
// caller's). orgID is "" for the caller's own connection and the owning org's
// id for an org connection.
//
// Who sees what: the owner of a personal connection sees every row of it; an
// owner or admin of the org (as a person, read fresh) sees every member's rows
// of an org connection; any other member sees only the rows attributed to
// themselves, an admin acting through a credential an agent can hold
// included. A non-member is refused, and a membership lookup that cannot
// answer is CodeUnavailable, never a wider view.
func (s *Service) QueryEvents(ctx context.Context, userID, orgID string, f core.ConnectionEventFilter) ([]core.ConnectionEvent, error) {
	if orgID == "" {
		if _, err := s.store.GetConnection(ctx, userID, f.ConnectionID); err != nil {
			return nil, mapStoreErr(err)
		}
		f.UserID = ""
	} else {
		if err := requireOrgMember(ctx, userID, orgID); err != nil {
			return nil, err
		}
		if _, err := s.store.GetOwnedConnection(ctx, core.OrgConnectionOwner(orgID), f.ConnectionID); err != nil {
			return nil, mapStoreErr(err)
		}
		f.UserID = userID
		switch err := authz.RequireOrgAdmin(ctx, userID, orgID); {
		case err == nil:
			f.UserID = ""
		case errors.Is(err, authz.ErrMembershipUnavailable):
			return nil, &Error{Code: CodeUnavailable, Message: "could not check your role in the organization; try again", Err: err}
		}
	}
	evs, err := s.store.QueryConnectionEvents(ctx, f)
	return evs, mapStoreErr(err)
}

// EventRetention is how long a connection's audit rows are kept; the nightly
// retention job deletes older ones.
const EventRetention = 400 * 24 * time.Hour
