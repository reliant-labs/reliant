// Copyright (c) 2027 Reliant Labs

package connections

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/vault"
)

const useManifest = `
id: github
version: 1
display_name: GitHub
connection:
  base_url: https://api.github.com
  auth:
    - api_key: { in: header, name: Authorization, prefix: "Bearer ", label: Personal access token }
actions:
  - id: user.get
    placement: server
    params: { type: object }
    request: { method: GET, path: /user }
`

// useStore holds alice's one API key connection. Its "used" row stalls with
// stallingSink's flag, its last-used stamp with touchStalled.
type useStore struct {
	resolverStore
	stallingSink
	touchStalled bool
	touched      int
}

func (*useStore) conn() *core.Connection {
	return &core.Connection{
		ID: "conn-1", UserID: "alice", OwnerKind: core.ConnectionOwnerUser, IntegrationID: "github",
		AuthKind: core.ConnectionAuthAPIKey, Status: core.ConnectionStatusActive, AccessMode: core.ConnectionAccessOwner,
	}
}

func (s *useStore) GetConnection(context.Context, string, string) (*core.Connection, error) {
	return s.conn(), nil
}

func (s *useStore) GetOwnedConnection(context.Context, core.ConnectionOwner, string) (*core.Connection, error) {
	return s.conn(), nil
}

func (s *useStore) GetOwnedSecrets(context.Context, core.ConnectionOwner, string) (map[string]core.ConnectionSecret, error) {
	return map[string]core.ConnectionSecret{core.SecretFieldAPIKey: {Field: core.SecretFieldAPIKey, Ciphertext: []byte("sealed")}}, nil
}

func (s *useStore) AppendConnectionEvent(ctx context.Context, ev core.ConnectionEvent) error {
	return s.stallingSink.AppendConnectionEvent(ctx, ev)
}

func (s *useStore) GetLiveConnection(context.Context, string) (*core.Connection, error) {
	return s.conn(), nil
}

func (s *useStore) TouchOwnedConnectionUsed(ctx context.Context, _ core.ConnectionOwner, _ string) error {
	if s.touchStalled {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.touched++
	return nil
}

// openVault opens every secret, after calling opened.
type openVault struct {
	Sealer
	opened func()
}

func (v openVault) OpenSecret(context.Context, vault.Tenant, []byte, []byte) (vault.Secret, error) {
	v.opened()
	return vault.NewSecret([]byte("canary")), nil
}

func useResolver(t *testing.T, store *useStore, opened func()) *Resolver {
	t.Helper()
	m, err := manifest.Parse([]byte(useManifest), manifest.TrustCurated)
	require.NoError(t, err)
	reg, err := ProvidersFromCatalog([]*reliantv1.IntegrationManifest{m}, nil)
	require.NoError(t, err)
	return NewResolver(ResolverDeps{Store: store, Tokens: NewTokenSource(store, openVault{opened: opened}, reg, nil)})
}

// The row and the stamp of a use are each given up at their deadline, and the
// use goes on without them.
func TestUse_AStalledWriteEndsAtItsDeadlineAndTheUseSucceeds(t *testing.T) {
	for name, c := range map[string]struct {
		row, stamp    bool
		rows, touched int
		wait          time.Duration
	}{
		"the used row":        {row: true, touched: 1, wait: auditInsertTimeout},
		"the last-used stamp": {stamp: true, rows: 1, wait: auditInsertTimeout},
		"both":                {row: true, stamp: true, wait: 2 * auditInsertTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				store := &useStore{touchStalled: c.stamp}
				store.stalled.Store(c.row)
				r := useResolver(t, store, func() {})
				start := time.Now()
				resolved, err := r.ForUser(context.Background(), "alice", Ref{ConnectionID: "conn-1"})
				require.NoError(t, err)
				require.NotNil(t, resolved)
				require.Equal(t, c.wait, time.Since(start))
				require.Len(t, store.rows, c.rows)
				require.Equal(t, c.touched, store.touched)
			})
		})
	}
}

// A caller who leaves once the secret is read still leaves the record.
func TestUse_ACallerWhoLeavesStillLeavesTheRecord(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	store := &useStore{}
	_, err := useResolver(t, store, cancel).ForUser(ctx, "alice", Ref{ConnectionID: "conn-1"})
	require.NoError(t, err)
	require.Error(t, ctx.Err())
	require.Equal(t, []string{core.ConnectionEventUsed}, store.kinds())
	require.Equal(t, 1, store.touched)
}
