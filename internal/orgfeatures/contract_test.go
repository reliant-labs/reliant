// Copyright (c) 2026 Reliant Labs
package orgfeatures_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
	"github.com/reliant-labs/reliant/internal/store"
)

// table is org_feature_opt_ins in memory; err fails every read.
type table struct {
	rows map[string]*store.OrgFeatureOptIn
	err  error
}

func (tb *table) mocks() (*orgfeatures.MockRows, *orgfeatures.MockWrites) {
	rows := &orgfeatures.MockRows{GetOrgFeatureOptInByPKFunc: func(_ context.Context, orgID, feature string) (*store.OrgFeatureOptIn, error) {
		if tb.err != nil {
			return nil, tb.err
		}
		if r, ok := tb.rows[orgID+"/"+feature]; ok {
			return r, nil
		}
		return nil, svcerr.NotFound("no row")
	}}
	writes := &orgfeatures.MockWrites{SetOrgFeatureOptInFunc: func(_ context.Context, orgID, feature string, enabled bool, userID string) (*store.OrgFeatureOptIn, error) {
		r := &store.OrgFeatureOptIn{OrgID: orgID, Feature: feature, Enabled: enabled, UpdatedBy: userID, UpdatedAt: time.Unix(100, 0)}
		tb.rows[orgID+"/"+feature] = r
		return r, nil
	}}
	return rows, writes
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func newService(t *testing.T, tb *table, c *clock) (orgfeatures.Service, *orgfeatures.MockRows) {
	t.Helper()
	rows, writes := tb.mocks()
	svc, err := orgfeatures.New(orgfeatures.Deps{Rows: rows, Writes: writes, Now: c.now})
	require.NoError(t, err)
	return svc, rows
}

func TestGetNeverSetIsOff(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t, &table{rows: map[string]*store.OrgFeatureOptIn{}}, &clock{t: time.Unix(0, 0)})
	got, err := svc.Get(context.Background(), featuregate.GTM, "org-a")
	require.NoError(t, err)
	assert.Equal(t, orgfeatures.OptIn{OrgID: "org-a", Feature: featuregate.GTM}, got)
}

func TestSetIsSeenAtOnceAndCached(t *testing.T) {
	t.Parallel()
	c := &clock{t: time.Unix(0, 0)}
	tb := &table{rows: map[string]*store.OrgFeatureOptIn{}}
	svc, rows := newService(t, tb, c)
	ctx := context.Background()

	on, err := svc.OptedIn(ctx, featuregate.GTM, "org-a")
	require.NoError(t, err)
	assert.False(t, on)

	got, err := svc.Set(ctx, orgfeatures.SetInput{OrgID: "org-a", Feature: featuregate.GTM, Enabled: true, UserID: "ada"})
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.Equal(t, "ada", got.UpdatedBy)

	reads := rows.CallCount("GetOrgFeatureOptInByPK")
	on, err = svc.OptedIn(ctx, featuregate.GTM, "org-a")
	require.NoError(t, err)
	assert.True(t, on, "this process's set replaces its cached answer")
	assert.Equal(t, reads, rows.CallCount("GetOrgFeatureOptInByPK"), "answered from the cache")

	// Another process's write shows once the cache expires.
	tb.rows["org-a/gtm"].Enabled = false
	c.t = c.t.Add(orgfeatures.CacheTTL + time.Second)
	on, err = svc.OptedIn(ctx, featuregate.GTM, "org-a")
	require.NoError(t, err)
	assert.False(t, on)
}

func TestOptedInOutageIsAnErrorAndNotCached(t *testing.T) {
	t.Parallel()
	down := errors.New("database down")
	tb := &table{rows: map[string]*store.OrgFeatureOptIn{"org-a/gtm": {OrgID: "org-a", Feature: "gtm", Enabled: true}}, err: down}
	svc, _ := newService(t, tb, &clock{t: time.Unix(0, 0)})
	_, err := svc.OptedIn(context.Background(), featuregate.GTM, "org-a")
	require.ErrorIs(t, err, down)

	tb.err = nil
	on, err := svc.OptedIn(context.Background(), featuregate.GTM, "org-a")
	require.NoError(t, err)
	assert.True(t, on)
}

func TestOnlySelfServeFeatures(t *testing.T) {
	t.Parallel()
	svc, _ := newService(t, &table{rows: map[string]*store.OrgFeatureOptIn{}}, &clock{t: time.Unix(0, 0)})
	_, err := svc.Set(context.Background(), orgfeatures.SetInput{OrgID: "org-a", Feature: featuregate.Engine, Enabled: true, UserID: "ada"})
	require.ErrorIs(t, err, orgfeatures.ErrNotSelfServe)
	on, err := svc.OptedIn(context.Background(), featuregate.Engine, "org-a")
	require.NoError(t, err)
	assert.False(t, on)
	_, err = svc.Set(context.Background(), orgfeatures.SetInput{Feature: featuregate.GTM, Enabled: true, UserID: "ada"})
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(svcerr.ToConnect(err)))
}
