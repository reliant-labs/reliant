package app

import (
	"context"
	"errors"
	"testing"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/stretchr/testify/require"
)

type reachAuthority struct {
	tokenauthority.Authority
	infos  []tokenauthority.TokenInfo
	err    error
	owners []string
}

func (a *reachAuthority) ListForUser(_ context.Context, user string, scope fat.Scope) ([]tokenauthority.TokenInfo, error) {
	a.owners = append(a.owners, user)
	if scope != "" {
		panic("reach must list all live tokens")
	}
	return a.infos, a.err
}

func TestReliantCloudReach(t *testing.T) {
	id := "minted"
	empty := ""
	unavailable := errors.New("authority unavailable")
	for _, tc := range []struct {
		name   string
		conn   *core.Connection
		infos  []tokenauthority.TokenInfo
		events []string
		err    error
		want   bool
		listed bool
	}{
		{name: "matching readable token", conn: &core.Connection{MintedTokenID: &id}, infos: []tokenauthority.TokenInfo{{ID: id, Scopes: []string{"obs:read"}}}, want: true, listed: true},
		{name: "nil connection"},
		{name: "pasted token", conn: &core.Connection{}},
		{name: "empty minted ID", conn: &core.Connection{MintedTokenID: &empty}},
		{name: "unrelated ID", conn: &core.Connection{MintedTokenID: &id}, infos: []tokenauthority.TokenInfo{{ID: "other", Scopes: []string{"obs:read"}}}, listed: true},
		{name: "revoked or expired", conn: &core.Connection{MintedTokenID: &id}, listed: true},
		{name: "resource bound", conn: &core.Connection{MintedTokenID: &id}, infos: []tokenauthority.TokenInfo{{ID: id, Scopes: []string{"obs:read"}, Resource: &fat.Resource{}}}, listed: true},
		{name: "insufficient scopes", conn: &core.Connection{MintedTokenID: &id}, infos: []tokenauthority.TokenInfo{{ID: id, Scopes: []string{"deploy:read"}}}, listed: true},
		{name: "unknown family", conn: &core.Connection{MintedTokenID: &id}, infos: []tokenauthority.TokenInfo{{ID: id, Scopes: []string{"obs:read"}}}, events: []string{"unknown.event"}, listed: true},
		{name: "unreadable sibling family", conn: &core.Connection{MintedTokenID: &id}, infos: []tokenauthority.TokenInfo{{ID: id, Scopes: []string{"obs:read"}}}, events: []string{"alert.firing", "vulnerability.found"}, listed: true},
		{name: "authority error", conn: &core.Connection{MintedTokenID: &id}, err: unavailable, listed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := &reachAuthority{infos: tc.infos, err: tc.err}
			events := tc.events
			if events == nil {
				events = []string{"alert.firing", "issue.regressed"}
			}
			got, err := (reliantCloudReach{tokens: a}).Reaches(context.Background(), "activation-owner", tc.conn, core.IntegrationConfig{Events: events})
			require.ErrorIs(t, err, tc.err)
			require.Equal(t, tc.want, got)
			if tc.listed {
				require.Equal(t, []string{"activation-owner"}, a.owners)
			} else {
				require.Empty(t, a.owners)
			}
		})
	}
}
