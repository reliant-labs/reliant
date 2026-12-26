// Copyright (c) 2026 Reliant Labs
package orgs

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// MaxListed bounds the orgs one list asks membership of. A list reads one org
// more than this, for ReadableOf to refuse.
const MaxListed = 100

// ReadableOf is which of orgIDs, within scope, userID may read their own rows
// of, for a list of such rows that found one it may not show.
//
// When an org's membership cannot be checked the list fails, as one that names
// the org does (ListScope). Leaving the org out would make the list look whole,
// and the pages after it would never come back to the rows left out.
func ReadableOf(ctx context.Context, userID string, scope *core.OrgScope, orgIDs []string) (*core.ChatOrgs, error) {
	if len(orgIDs) > MaxListed {
		return nil, svcerr.FailedPrecondition(fmt.Sprintf("this list spans more than %d organizations; list one at a time with org_id", MaxListed))
	}
	readable := func(orgID *string) (bool, error) {
		if !scope.Includes(orgID) {
			return false, nil
		}
		_, err := authz.ReadChatAccess(ctx, userID, &core.Chat{UserID: userID, OrgID: orgID})
		if errors.Is(err, authz.ErrMembershipUnavailable) {
			return false, LookupFailed(ctx, "could not verify the organization; try again", err)
		}
		return err == nil, nil
	}
	out := &core.ChatOrgs{}
	var err error
	if out.Unassigned, err = readable(nil); err != nil {
		return nil, err
	}
	for _, id := range orgIDs {
		ok, err := readable(&id)
		if err != nil {
			return nil, err
		}
		if ok {
			out.IDs = append(out.IDs, id)
		}
	}
	return out, nil
}
