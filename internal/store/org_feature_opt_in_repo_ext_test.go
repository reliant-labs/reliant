// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// SetOrgFeatureOptIn writes the switch, overwrites it on the next set, and
// keeps the row's first created_at; a switch never set is NotFound.
func TestSetOrgFeatureOptIn(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()

	if _, err := store.GetOrgFeatureOptInByPK(ctx, env.ORM, "org-a", "gtm"); !svcerr.IsNotFound(err) {
		t.Fatalf("never set: got %v, want NotFound", err)
	}
	first, err := store.SetOrgFeatureOptIn(ctx, env.ORM, "org-a", "gtm", true, "ada")
	if err != nil {
		t.Fatalf("SetOrgFeatureOptIn: %v", err)
	}
	if !first.Enabled || first.UpdatedBy != "ada" || first.CreatedAt.IsZero() {
		t.Fatalf("first set = %+v", first)
	}
	second, err := store.SetOrgFeatureOptIn(ctx, env.ORM, "org-a", "gtm", false, "olga")
	if err != nil {
		t.Fatalf("SetOrgFeatureOptIn again: %v", err)
	}
	if second.Enabled || second.UpdatedBy != "olga" || !second.CreatedAt.Equal(first.CreatedAt) || second.UpdatedAt.Before(first.UpdatedAt) {
		t.Fatalf("second set = %+v, first %+v", second, first)
	}
	got, err := store.GetOrgFeatureOptInByPK(ctx, env.ORM, "org-a", "gtm")
	if err != nil || got.Enabled || got.UpdatedBy != "olga" {
		t.Fatalf("read back = %+v, %v", got, err)
	}
	if _, err := store.GetOrgFeatureOptInByPK(ctx, env.ORM, "org-b", "gtm"); !svcerr.IsNotFound(err) {
		t.Fatalf("another org: got %v, want NotFound", err)
	}
	_, err = store.SetOrgFeatureOptIn(ctx, env.ORM, "org-b", "gtm", true, "bea")
	require.NoError(t, err)
	orgs, err := store.ListOptedInOrgs(ctx, env.ORM, "gtm")
	require.NoError(t, err)
	require.Equal(t, []string{"org-b"}, orgs, "disabled org-a must not be a candidate")
	orgs, err = store.ListOptedInOrgs(ctx, env.ORM, "engine")
	require.NoError(t, err)
	require.Empty(t, orgs, "another feature must not inherit GTM switches")
}
