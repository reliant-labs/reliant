// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/work"
)

// The domain the api and the worker are wired with is closed unless a control
// plane grants the org `work` and the deployment has orgs.
func TestNewWorkDomainFailsClosed(t *testing.T) {
	env := storetest.New(t)
	resolver := orgs.New(gtmMembers{})
	granting := func() *grantingStore { return &grantingStore{orgs: []string{gtmTestOrg}} }
	for name, tc := range map[string]struct {
		authority  tokenauthority.Authority
		membership *orgs.Resolver
		open       bool
	}{
		"no token authority":           {membership: resolver},
		"a store with no entitlements": {authority: grantStore{}, membership: resolver},
		"no organizations":             {authority: granting()},
		"granted to nobody":            {authority: &grantingStore{}, membership: resolver},
		"granted to this org":          {authority: granting(), membership: resolver, open: true},
	} {
		t.Run(name, func(t *testing.T) {
			domain, err := NewWorkDomain(WorkDomainDeps{DB: env.ORM, Authority: tc.authority, Membership: tc.membership})
			require.NoError(t, err)
			got, err := domain.GetAccess(context.Background(), work.Actor{UserID: gtmTestUser, OrgID: gtmTestOrg, Kind: work.ActorPerson})
			require.NoError(t, err)
			assert.Equal(t, tc.open, got)
		})
	}
}
