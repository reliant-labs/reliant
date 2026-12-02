// Copyright (c) 2025 Reliant Labs

package core

import (
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// OAuth client registration methods: how Reliant obtained its client at an
// MCP server's authorization server (dev-docs/design/integration-mcp-backend.md
// §7.4). A pre-registered client is deployment config and has no row.
const (
	OAuthClientRegistrationDCR  = "dcr"
	OAuthClientRegistrationCIMD = "cimd"
)

var (
	// ErrOAuthClientRegistrationNotFound: no registration matches (none
	// active for the key, or none with that client id).
	ErrOAuthClientRegistrationNotFound = svcerr.NotFound("oauth client registration")
	// ErrOAuthClientRegistrationExists: an active registration already holds
	// the (integration, issuer, redirect URI) key, or one already has the
	// client id. A caller that registers under LockOAuthClientRegistration
	// never sees it.
	ErrOAuthClientRegistrationExists = svcerr.AlreadyExists("oauth client registration already exists")
)

// OAuthClientRegistration is a client Reliant registered at an authorization
// server, by dynamic client registration or a client ID metadata document. At
// most one per (IntegrationID, Issuer, RedirectURI) is active; a connection
// made through it finds it again by (IntegrationID, ClientID). It never
// carries plaintext: the sealed fields are vault ciphertext, sealed with AAD
// ID + "client_secret" / ID + "registration_access_token".
type OAuthClientRegistration struct {
	ID            string
	IntegrationID string
	Issuer        string
	RedirectURI   string
	// Method is OAuthClientRegistrationDCR or OAuthClientRegistrationCIMD.
	Method   string
	ClientID string
	// ClientSecretSealed is nil for a public client (token endpoint auth
	// "none"), which is what Reliant registers as when it may.
	ClientSecretSealed []byte
	// TokenEndpointAuthMethod is "none", "client_secret_post" or
	// "client_secret_basic", as registered.
	TokenEndpointAuthMethod       string
	RegistrationAccessTokenSealed []byte
	RegistrationClientURI         string
	// The authorization server's endpoints as discovered when the client was
	// registered, so refresh and revoke never depend on discovery.
	AuthorizationEndpoint string
	TokenEndpoint         string
	RevocationEndpoint    string
	// ClientSecretExpiresAt is nil when the secret never expires (or there is
	// none).
	ClientSecretExpiresAt *time.Time
	CreatedAt             time.Time
	// InvalidatedAt is set once the authorization server refused the client
	// (invalid_client) or its secret expired; nil while it is active.
	InvalidatedAt *time.Time
}
