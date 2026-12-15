// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for OauthClientRegistration. The generated
// oauth_client_registration_orm_gen.go is Tier-1 (a live projection of the
// migrations, regenerated every run); hand-written queries belong HERE.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The OAuth clients Reliant registers at an MCP server's authorization server
// (dev-docs/design/integration-mcp-backend.md §7.4). A client is registered
// once per (integration, issuer, redirect URI): the caller takes
// LockOAuthClientRegistration in a transaction, re-reads
// ActiveOAuthClientRegistration, and registers and inserts only if it is
// still missing.

// InsertOAuthClientRegistration stores r. r.ID is the caller's; a zero
// r.CreatedAt is filled from the database clock. A second active
// registration for the same key, or a second DCR row with the same client id,
// is core.ErrOAuthClientRegistrationExists. A CIMD identity replaces its old
// generation; the caller must hold LockOAuthClientRegistration in a transaction.
func InsertOAuthClientRegistration(ctx context.Context, db orm.Context, r *core.OAuthClientRegistration) error {
	row := &OauthClientRegistration{
		ID: r.ID, IntegrationID: r.IntegrationID, Issuer: r.Issuer, RedirectURI: r.RedirectURI,
		Method: r.Method, ClientID: r.ClientID, ClientSecretSealed: r.ClientSecretSealed,
		TokenEndpointAuthMethod:       r.TokenEndpointAuthMethod,
		RegistrationAccessTokenSealed: r.RegistrationAccessTokenSealed,
		RegistrationClientURI:         emptyToNil(r.RegistrationClientURI),
		AuthorizationEndpoint:         r.AuthorizationEndpoint, TokenEndpoint: r.TokenEndpoint,
		RevocationEndpoint:    emptyToNil(r.RevocationEndpoint),
		ClientSecretExpiresAt: r.ClientSecretExpiresAt, CreatedAt: r.CreatedAt, InvalidatedAt: r.InvalidatedAt,
	}
	insert := db.Bun().NewInsert().Model(row)
	if r.Method == "cimd" {
		// A CIMD URL is a fixed client identity, not a freshly issued DCR
		// client. Replace its generation atomically. Old flows retain the old
		// row ID and fail closed; old connections must reconnect before any
		// refresh can use the replacement's (possibly changed) issuer.
		if _, err := db.Exec(ctx, `UPDATE connections SET status = 'needs_reauth'
			WHERE integration_id = $1 AND oauth_client = $2 AND status = 'active'
			AND EXISTS (SELECT 1 FROM oauth_client_registrations WHERE integration_id = $1 AND client_id = $2)`, r.IntegrationID, r.ClientID); err != nil {
			return err
		}
		insert = insert.On("CONFLICT (integration_id, client_id) DO UPDATE").
			Set("id = EXCLUDED.id").
			Set("issuer = EXCLUDED.issuer").
			Set("redirect_uri = EXCLUDED.redirect_uri").
			Set("authorization_endpoint = EXCLUDED.authorization_endpoint").
			Set("token_endpoint = EXCLUDED.token_endpoint").
			Set("revocation_endpoint = EXCLUDED.revocation_endpoint").
			Set("invalidated_at = NULL").
			Set("created_at = EXCLUDED.created_at").
			Where("oauth_client_registrations.method = 'cimd'")
	}
	res, err := insert.Returning("?", bun.Ident(OauthClientRegistrationFieldCreatedAt)).Exec(ctx)
	if err != nil {
		switch orm.ConstraintName(err) {
		case OauthClientRegistrationConstraintActive, OauthClientRegistrationConstraintClient:
			return fmt.Errorf("%w: %s", core.ErrOAuthClientRegistrationExists, err)
		}
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return core.ErrOAuthClientRegistrationExists
	}
	r.CreatedAt = row.CreatedAt
	return nil
}

// ActiveOAuthClientRegistration returns the registration that is active for
// the key, or core.ErrOAuthClientRegistrationNotFound.
func ActiveOAuthClientRegistration(ctx context.Context, db orm.Context, integrationID, issuer, redirectURI string) (*core.OAuthClientRegistration, error) {
	var row OauthClientRegistration
	err := db.Bun().NewSelect().Model(&row).
		Where("? = ?", bun.Ident(OauthClientRegistrationFieldIntegrationID), integrationID).
		Where("? = ?", bun.Ident(OauthClientRegistrationFieldIssuer), issuer).
		Where("? = ?", bun.Ident(OauthClientRegistrationFieldRedirectURI), redirectURI).
		Where("? IS NULL", bun.Ident(OauthClientRegistrationFieldInvalidatedAt)).
		Scan(ctx)
	return oauthClientRegistrationToCore(&row, err)
}

// OAuthClientRegistrationByClient returns the integration's registration with
// clientID, invalidated or not: a connection's refresh token is bound to the
// client that obtained it, so refresh finds the client this way and decides
// what an invalidated one means. Unknown is
// core.ErrOAuthClientRegistrationNotFound.
func OAuthClientRegistrationByClient(ctx context.Context, db orm.Context, integrationID, clientID string) (*core.OAuthClientRegistration, error) {
	var row OauthClientRegistration
	err := db.Bun().NewSelect().Model(&row).
		Where("? = ?", bun.Ident(OauthClientRegistrationFieldIntegrationID), integrationID).
		Where("? = ?", bun.Ident(OauthClientRegistrationFieldClientID), clientID).
		Scan(ctx)
	return oauthClientRegistrationToCore(&row, err)
}

var invalidateOAuthClientRegistrationSQL = `
		UPDATE oauth_client_registrations SET invalidated_at = COALESCE(invalidated_at, now())
		 WHERE id = ?`

// InvalidateOAuthClientRegistration marks the registration invalidated (the
// authorization server answered invalid_client, or its secret expired), so
// the next Start registers a new client. Invalidating one already
// invalidated keeps its first time; an unknown id is
// core.ErrOAuthClientRegistrationNotFound.
func InvalidateOAuthClientRegistration(ctx context.Context, db orm.Context, id string) error {
	res, err := db.Bun().NewRaw(invalidateOAuthClientRegistrationSQL, id).Exec(ctx)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", core.ErrOAuthClientRegistrationNotFound, id)
	}
	return nil
}

// LockOAuthClientRegistration takes the transaction-scoped advisory lock
// that serializes registering a client for one key (the caller's, normally
// integration, issuer and redirect URI), so concurrent Starts register one
// client, never two. ctx must carry a transaction: the lock is released when
// it ends.
func LockOAuthClientRegistration(ctx context.Context, db orm.Context, key string) error {
	if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "oauth-client-registration:"+key); err != nil {
		return fmt.Errorf("failed to lock the oauth client registration: %w", err)
	}
	return nil
}

func oauthClientRegistrationToCore(row *OauthClientRegistration, err error) (*core.OAuthClientRegistration, error) {
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.ErrOAuthClientRegistrationNotFound
	}
	if err != nil {
		return nil, err
	}
	return &core.OAuthClientRegistration{
		ID: row.ID, IntegrationID: row.IntegrationID, Issuer: row.Issuer, RedirectURI: row.RedirectURI,
		Method: row.Method, ClientID: row.ClientID, ClientSecretSealed: row.ClientSecretSealed,
		TokenEndpointAuthMethod:       row.TokenEndpointAuthMethod,
		RegistrationAccessTokenSealed: row.RegistrationAccessTokenSealed,
		RegistrationClientURI:         deref(row.RegistrationClientURI),
		AuthorizationEndpoint:         row.AuthorizationEndpoint, TokenEndpoint: row.TokenEndpoint,
		RevocationEndpoint:    deref(row.RevocationEndpoint),
		ClientSecretExpiresAt: row.ClientSecretExpiresAt, CreatedAt: row.CreatedAt, InvalidatedAt: row.InvalidatedAt,
	}, nil
}

// OauthClientRegistrationExtra carries fields on OauthClientRegistration that are NOT columns — computed
// values, transient state, anything derived rather than stored. OauthClientRegistration is
// embedded on OauthClientRegistrationExtra (see oauth_client_registration_orm.go), so a field added here is a field on
// every OauthClientRegistration value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type OauthClientRegistrationExtra struct {
}
