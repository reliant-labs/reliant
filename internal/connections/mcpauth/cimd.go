// Copyright (c) 2025 Reliant Labs

package mcpauth

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// CIMDConfig is what Reliant's client ID metadata document declares.
type CIMDConfig struct {
	// URL is where the document is served, and so its client_id. Vendors
	// cache it: it must never change once used.
	URL        string
	ClientName string
	ClientURI  string
	LogoURI    string
	// RedirectURIs are the callbacks of every mcp_oauth integration.
	RedirectURIs []string
}

type cimdDocument struct {
	ClientID                string   `json:"client_id"`
	ClientName              string   `json:"client_name,omitempty"`
	ClientURI               string   `json:"client_uri,omitempty"`
	LogoURI                 string   `json:"logo_uri,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// CIMDDocument renders the client ID metadata document served at cfg.URL: a
// public client (token_endpoint_auth_method none) whose client_id is the
// document's own URL. The redirect URIs are deduplicated and sorted, so the
// bytes are stable for a cache.
func CIMDDocument(cfg CIMDConfig) ([]byte, error) {
	u, err := httpsURL(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("mcpauth: CIMD URL: %w", err)
	}
	// The draft requires a path: the bare origin cannot be a client_id.
	if strings.Trim(u.Path, "/") == "" || u.Fragment != "" {
		return nil, fmt.Errorf("mcpauth: CIMD URL %q needs a path and no fragment", cfg.URL)
	}
	if len(cfg.RedirectURIs) == 0 {
		return nil, fmt.Errorf("mcpauth: CIMD document needs at least one redirect URI")
	}
	redirects := slices.Clone(cfg.RedirectURIs)
	slices.Sort(redirects)
	redirects = slices.Compact(redirects)
	for _, r := range redirects {
		if err := checkRedirectURI(r); err != nil {
			return nil, err
		}
	}
	for name, v := range map[string]string{"client_uri": cfg.ClientURI, "logo_uri": cfg.LogoURI} {
		if v == "" {
			continue
		}
		if _, err := httpsURL(v); err != nil {
			return nil, fmt.Errorf("mcpauth: CIMD %s: %w", name, err)
		}
	}
	return json.MarshalIndent(cimdDocument{
		ClientID:                cfg.URL,
		ClientName:              cfg.ClientName,
		ClientURI:               cfg.ClientURI,
		LogoURI:                 cfg.LogoURI,
		RedirectURIs:            redirects,
		GrantTypes:              []string{"authorization_code", "refresh_token"},
		ResponseTypes:           []string{"code"},
		TokenEndpointAuthMethod: AuthNone,
	}, "", "  ")
}
