// Copyright (c) 2026 Reliant Labs

package connauth

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// NewMemberSource is the credential source for a person's own act outside
// any run (a GTM ads press), audited by its caller: userID acting in orgID,
// resolved by connections.Resolver.ForMember (the user's own connection, or
// one of orgID's they are a live member of), the use attributed to the user.
// Unlike ForUser's it allows writes: the act is the person's, and the caller
// records it. A daemon-placed action is refused.
func NewMemberSource(r *connections.Resolver, userID, orgID string) httpaction.CredentialSource {
	return memberSource{r: r, userID: userID, orgID: orgID}
}

// NewMemberReads is NewMemberSource for a person's own reads (their org's
// mailbox a GTM email went out from): the same connections, and a write is
// refused, as ForUser's is.
func NewMemberReads(r *connections.Resolver, userID, orgID string) httpaction.CredentialSource {
	return memberSource{r: r, userID: userID, orgID: orgID, readOnly: true}
}

type memberSource struct {
	r             *connections.Resolver
	userID, orgID string
	readOnly      bool
}

func (m memberSource) Credential(ctx context.Context, req httpaction.CredentialRequest) (httpaction.Credential, error) {
	if m.r == nil {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "connections are not available in this process"}
	}
	if m.userID == "" {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: "no user to resolve a connection for"}
	}
	if !req.ServerPlaced {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeFailedPrecondition, Message: connections.ErrDaemonPlacement.Error(), Err: connections.ErrDaemonPlacement}
	}
	if m.readOnly && req.Mutates {
		return nil, &httpaction.CredentialError{Code: httpaction.CodeInvalidArgument, Message: fmt.Sprintf("%s/%s changes external state, which a read never does", req.IntegrationID, req.ActionID)}
	}
	resolved, err := m.r.ForMember(ctx, m.userID, m.orgID, refFor(req.ConnectionID, req.IntegrationID, req.Connection))
	if err != nil {
		return nil, mapError(err)
	}
	return credential{r: resolved}, nil
}
