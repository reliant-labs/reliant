// Copyright (c) 2026 Reliant Labs

package work

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/work"
)

// actorIn is the request's caller acting in orgID. The domain decides
// everything else: the gate, org scoping and who may do what.
//
// Only a person-class credential is a person (auth.RequirePerson). Every other
// one, an rlat_ access token included, acts as an agent with no run: the CLI
// login every agent shell inherits is such a token, so it cannot accept a task
// out of triage, change the board, close a goal, clear a wait on a person or
// claim anything.
func actorIn(ctx context.Context, orgID string) (work.Actor, error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return work.Actor{}, svcerr.Wrap(svcerr.Unauthenticated("user ID not found in context"))
	}
	kind := work.ActorAgent
	if auth.RequirePerson(ctx, "use tasks") == nil {
		kind = work.ActorPerson
	}
	return work.Actor{UserID: userID, OrgID: orgID, Kind: kind}, nil
}
