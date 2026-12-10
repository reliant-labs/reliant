// Copyright (c) 2025 Reliant Labs

package connections_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/vault"
)

// The secret of a host-pinned connection is sealed with an AAD that also
// binds its host list. The release before this one opens every secret with
// SecretAAD alone, so a rollback cannot use a pinned key it would no longer
// hold to its hosts.

func (e *env) sealedSecret(connID, field string) []byte {
	e.t.Helper()
	var ct []byte
	require.NoError(e.t, e.raw.QueryRow(`SELECT ciphertext FROM connection_secrets WHERE connection_id = $1 AND field = $2`, connID, field).Scan(&ct))
	return ct
}

func TestHostBoundSecret_PlainAADCannotOpenAPinnedSecret(t *testing.T) {
	e := pinnedEnv(t)
	ctx := context.Background()
	conn, err := e.createPinned("alice", "pinned", "b.example.com", "a.example.com")
	require.NoError(t, err)
	ct := e.sealedSecret(conn.ID, "api_key")
	tenant := vault.UserTenant("alice")

	// What the previous release does.
	_, err = e.vault.Open(ctx, tenant, ct, connections.SecretAAD(conn.ID, "api_key"))
	require.Error(t, err, "the plain AAD is refused")
	assert.NotContains(t, err.Error(), secretCanary)

	// The AAD of the stored list opens it, in the list's stored (sorted) order.
	pt, err := e.vault.Open(ctx, tenant, ct, connections.PinnedSecretAAD(conn.ID, "api_key", []string{"a.example.com", "b.example.com"}))
	require.NoError(t, err)
	assert.Equal(t, secretCanary, string(pt))
	assert.Equal(t, string(connections.SecretAAD(conn.ID, "api_key"))+"\x00hosts=a.example.com,b.example.com",
		string(connections.PinnedSecretAAD(conn.ID, "api_key", []string{"a.example.com", "b.example.com"})))

	// A refused open has no side effect: the row, its generation and its
	// events are as they were, and the connection still resolves.
	before := e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1`, conn.ID)
	gen := e.generation(conn.ID, "api_key")
	for i := 0; i < 2; i++ {
		_, err = e.vault.Open(ctx, tenant, ct, connections.SecretAAD(conn.ID, "api_key"))
		require.Error(t, err)
	}
	assert.Equal(t, before, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1`, conn.ID))
	assert.Equal(t, gen, e.generation(conn.ID, "api_key"))
	assert.Equal(t, 1, e.count(`SELECT count(*) FROM connections WHERE id = $1 AND status = 'active' AND allowed_hosts IS NOT NULL`, conn.ID))
	_, err = e.resolvePinned("alice", conn.ID)
	require.NoError(t, err)
}

func TestHostBoundSecret_BasicAndUnpinnedRows(t *testing.T) {
	e := pinnedEnv(t)
	ctx := context.Background()
	basic, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "pinsvc", Name: "basic", Kind: connections.APIKeyKindBasic,
		Fields: map[string]string{"username": "u", "password": "p"}, AllowedHosts: []string{"api.example.com"},
	})
	require.NoError(t, err)
	for _, field := range []string{"api_key", "password"} {
		_, err = e.vault.Open(ctx, vault.UserTenant("alice"), e.sealedSecret(basic.ID, field), connections.SecretAAD(basic.ID, field))
		require.Error(t, err, field)
	}
	got, err := e.resolvePinned("alice", basic.ID)
	require.NoError(t, err)
	require.NoError(t, got.Apply(mustReq(t, "https://api.example.com/x")))

	// A row without hosts is unchanged: sealed and opened with the plain AAD.
	plain, err := e.svc.CreateAPIKey(ctx, connections.CreateAPIKeyParams{
		UserID: "alice", IntegrationID: "github", Name: "plain", Kind: connections.APIKeyKindAPIKey, Fields: map[string]string{"api_key": "k"},
	})
	require.NoError(t, err)
	pt, err := e.vault.Open(ctx, vault.UserTenant("alice"), e.sealedSecret(plain.ID, "api_key"), connections.SecretAAD(plain.ID, "api_key"))
	require.NoError(t, err)
	assert.Equal(t, "k", string(pt))
	assert.Equal(t, connections.SecretAAD("c", "f"), connections.PinnedSecretAAD("c", "f", nil))
}

// A pinned row whose allowed_hosts is cleared or changed by hand no longer
// opens its secret, and the connection is refused at use (never sent).
func TestHostBoundSecret_AlteredHostsFailToOpen(t *testing.T) {
	for name, set := range map[string]string{
		"cleared":   `allowed_hosts = NULL`,
		"replaced":  `allowed_hosts = ARRAY['evil.example.net']`,
		"extended":  `allowed_hosts = ARRAY['api.example.com','evil.example.net']`,
		"same list": `allowed_hosts = ARRAY['api.example.com']::text[]`, // rewritten, unchanged: must still open
	} {
		t.Run(name, func(t *testing.T) {
			e := pinnedEnv(t)
			conn, err := e.createPinned("alice", "pinned", "api.example.com")
			require.NoError(t, err)
			_, err = e.raw.Exec(`UPDATE connections SET `+set+`, access_mode = 'owner' WHERE id = $1`, conn.ID)
			require.NoError(t, err)

			got, err := e.resolveGrantsMode("alice", conn.ID)
			if name == "same list" {
				require.NoError(t, err, "an identical list opens")
				return
			}
			require.Error(t, err)
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), secretCanary)
			assert.Equal(t, 0, e.count(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND kind = 'used'`, conn.ID))
		})
	}
}

// access_mode is not bound: putting a row back in owner mode by hand, the
// documented fix-forward, still opens its secret and resolves.
func TestHostBoundSecret_AccessModeIsNotBound(t *testing.T) {
	e := pinnedEnv(t)
	conn, err := e.createPinned("alice", "pinned", "api.example.com")
	require.NoError(t, err)
	require.Equal(t, "grants", conn.AccessMode)
	_, err = e.raw.Exec(`UPDATE connections SET access_mode = 'owner' WHERE id = $1`, conn.ID)
	require.NoError(t, err)

	got, err := e.resolveGrantsMode("alice", conn.ID)
	require.NoError(t, err)
	req := mustReq(t, "https://api.example.com/x")
	require.NoError(t, got.Apply(req))
	assert.Equal(t, "Bearer "+secretCanary, req.Header.Get("Authorization"))
}
