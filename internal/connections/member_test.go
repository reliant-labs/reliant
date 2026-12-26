// Copyright (c) 2026 Reliant Labs

package connections_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
)

// ForMember resolves for a person acting in their org outside any run: an
// org connection is usable by a live member of that org, as in a run of it,
// and the use is attributed to the member.
func TestForMember_OrgConnectionUsableByAMemberOfThatOrg(t *testing.T) {
	e := newEnv(t)
	members := orgMembers{"org-1": {"admin", "dana"}, "org-2": {"dana", "erin"}}
	ctx := authz.WithMembership(context.Background(), members)
	conn := e.orgConnection("org-1", "admin", "Org GitHub", "org-key-0001")
	ref := connections.Ref{ConnectionID: conn.ID, IntegrationID: "github"}

	got, err := e.resolver.ForMember(ctx, "dana", "org-1", ref)
	require.NoError(t, err)
	require.Equal(t, conn.ID, got.ConnectionID)
	require.Equal(t, 1, e.count(`SELECT count(*) FROM connection_events
		WHERE connection_id=$1 AND kind='used' AND user_id='dana' AND actor='user:dana'`, conn.ID))

	for name, c := range map[string]struct{ user, org string }{
		"a non-member":             {"mallory", "org-1"},
		"a member of another org":  {"erin", "org-2"},
		"a member, in another org": {"dana", "org-2"},
		"no org":                   {"dana", ""},
	} {
		_, err := e.resolver.ForMember(ctx, c.user, c.org, ref)
		require.Error(t, err, name)
		require.Equal(t, connections.CodeFailedPrecondition, connections.CodeOf(err), "%s: %v", name, err)
	}
}
