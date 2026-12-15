// Copyright (c) 2025 Reliant Labs

package app

import (
	"fmt"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/vault"
)

// newConnectionRegistry is the provider registry the api-server and the
// worker each build from the catalog ms: oauth2 providers with this
// deployment's OAuth clients, and mcp_oauth integrations (design §7) made
// connectable over the oauth_client_registrations table. Both processes
// need mcp_oauth: the api-server starts and completes the sign-in flow and
// revokes, the worker refreshes tokens. Without it an mcp_oauth integration
// lists as unavailable.
//
// Its HTTP client is mcpauth's netguard-guarded default, as the integration
// action runner's is (httpaction.NewRunner(netguard.New())): an MCP server
// or authorization server never resolves to a private address.
func newConnectionRegistry(ms []*reliantv1.IntegrationManifest, repo *db.Repo, keys vault.Service, clients connections.OAuthClients) (*connections.Registry, error) {
	providers, err := connections.ProvidersFromCatalog(ms, clients)
	if err != nil {
		return nil, fmt.Errorf("connections: %w", err)
	}
	return providers.WithMCPAuth(connections.MCPAuthConfig{
		Registrations: connections.NewRegistrations(repo.ORM(), keys),
	}), nil
}
