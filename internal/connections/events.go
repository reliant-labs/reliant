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

// workerEvent is what the worker did to conn by itself (renewing its token): on
// a person's own connection that is theirs, and on an organization's nobody's,
// not the admin's who once connected it.
func workerEvent(kind string, conn *core.Connection) core.ConnectionEvent {
	ev := core.ConnectionEvent{Kind: kind, Actor: ActorWorker}
	if conn.OwnerKind != core.ConnectionOwnerOrg {
		ev.UserID = conn.UserID
	}
	return ev
}

// eventLog is the append-only audit sink. Appending a "used" event must never
// fail a call that already succeeded, so it only logs.
type eventLog interface {
	AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error
}

// appendBestEffort outlives the caller's request, but not auditInsertTimeout.
func appendBestEffort(ctx context.Context, log eventLog, ev core.ConnectionEvent) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditInsertTimeout)
	defer cancel()
	if err := log.AppendConnectionEvent(ctx, ev); err != nil {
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
//
// A deleted connection of the org keeps its history for those who see all of
// it; to anyone else, and for a personal connection, it is not found.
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
		owner := core.OrgConnectionOwner(orgID)
		_, gone := s.store.GetOwnedConnection(ctx, owner, f.ConnectionID)
		if gone != nil && !isNotFound(gone) {
			return nil, mapStoreErr(gone)
		}
		f.UserID = userID
		switch err := authz.RequireOrgAdmin(ctx, userID, orgID); {
		case err == nil:
			f.UserID = ""
		case errors.Is(err, authz.ErrMembershipUnavailable):
			return nil, &Error{Code: CodeUnavailable, Message: "could not check your role in the organization; try again", Err: err}
		}
		if gone != nil {
			existed := false
			if f.UserID == "" {
				var err error
				if existed, err = s.store.OwnedConnectionExists(ctx, owner, f.ConnectionID); err != nil {
					return nil, mapStoreErr(err)
				}
			}
			if !existed {
				return nil, mapStoreErr(gone)
			}
		}
	}
	evs, err := s.store.QueryConnectionEvents(ctx, f)
	return evs, mapStoreErr(err)
}

// EventRetention is how long a connection's audit rows are kept; the nightly
// retention job deletes older ones.
const EventRetention = 400 * 24 * time.Hour
