// Copyright (c) 2026 Reliant Labs
package previewtunnel_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/previewtunnel"
	"github.com/reliant-labs/reliant/internal/previewtunnel/previewtunneltest"
)

// A gateway names a machine's preview URL only when it could serve a request
// through it: with no grant keys it refuses every one.
func TestURLTemplateNeedsGrantKeysAndAnEndpoint(t *testing.T) {
	grants := previewtunnel.GrantConfig{
		Keys:     previewtunneltest.KeySet(previewtunneltest.NewKey(t, "k1")),
		Issuer:   previewtunneltest.Issuer,
		Audience: previewtunneltest.Audience,
	}
	template := func(id string) string { return "https://{port}-" + id + ".example.com" }
	for name, tc := range map[string]struct {
		cfg  previewtunnel.Config
		want string
	}{
		"ready":       {previewtunnel.Config{Endpoint: "10.0.0.1:9192", Grants: grants, URLTemplate: template}, "https://{port}-d1.example.com"},
		"no keys":     {previewtunnel.Config{Endpoint: "10.0.0.1:9192", URLTemplate: template}, ""},
		"no endpoint": {previewtunnel.Config{Grants: grants, URLTemplate: template}, ""},
		"no template": {previewtunnel.Config{Endpoint: "10.0.0.1:9192", Grants: grants}, ""},
	} {
		r, err := previewtunnel.NewRegistry(tc.cfg, nil)
		require.NoError(t, err)
		require.Equal(t, tc.want, r.URLTemplate("d1"), name)
	}
}
