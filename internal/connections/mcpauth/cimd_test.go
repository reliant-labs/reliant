// Copyright (c) 2025 Reliant Labs

package mcpauth_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/connections/mcpauth"
)

func TestCIMDDocument(t *testing.T) {
	const docURL = "https://api.reliantapi.com/integrations/oauth/client-metadata.json"
	raw, err := mcpauth.CIMDDocument(mcpauth.CIMDConfig{
		URL:        docURL,
		ClientName: "Reliant",
		ClientURI:  "https://reliantlabs.io",
		LogoURI:    "https://reliantlabs.io/logo.png",
		RedirectURIs: []string{
			"https://api.reliantapi.com/integrations/oauth/zeta/callback",
			"https://api.reliantapi.com/integrations/oauth/attio/callback",
			"https://api.reliantapi.com/integrations/oauth/zeta/callback",
		},
	})
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	require.Equal(t, map[string]any{
		"client_id":   docURL,
		"client_name": "Reliant",
		"client_uri":  "https://reliantlabs.io",
		"logo_uri":    "https://reliantlabs.io/logo.png",
		"redirect_uris": []any{
			"https://api.reliantapi.com/integrations/oauth/attio/callback",
			"https://api.reliantapi.com/integrations/oauth/zeta/callback",
		},
		"grant_types":                []any{"authorization_code", "refresh_token"},
		"response_types":             []any{"code"},
		"token_endpoint_auth_method": "none",
	}, doc)
}

func TestCIMDDocumentRefusesBadConfig(t *testing.T) {
	ok := []string{"https://api.reliantapi.com/integrations/oauth/attio/callback"}
	for name, cfg := range map[string]mcpauth.CIMDConfig{
		"http url":      {URL: "http://api.reliantapi.com/m.json", RedirectURIs: ok},
		"no path":       {URL: "https://api.reliantapi.com/", RedirectURIs: ok},
		"no redirects":  {URL: "https://api.reliantapi.com/m.json"},
		"http redirect": {URL: "https://api.reliantapi.com/m.json", RedirectURIs: []string{"http://api.reliantapi.com/cb"}},
		"http logo":     {URL: "https://api.reliantapi.com/m.json", RedirectURIs: ok, LogoURI: "http://reliantlabs.io/logo.png"},
	} {
		_, err := mcpauth.CIMDDocument(cfg)
		require.Error(t, err, name)
	}
}
