// Copyright (c) 2026 Reliant Labs
package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/forgetest"
	"github.com/stretchr/testify/require"
)

func TestGtmShareOriginWorkloadProjection(t *testing.T) {
	forge := forgetest.Pinned(t) // KCL evaluation skips under -short.
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	cmd := forge.Command(t.Context(), "kcl", "eval", "deploy/kcl/testdata/gtm_share_origin.k", "-S", "cases")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "evaluate share origin deployment env: %s", out)
	var cases map[string]map[string]any
	require.NoError(t, json.Unmarshal(out, &cases))
	require.Len(t, cases, 5)
	for _, name := range []string{"enabled_api", "enabled_worker"} {
		require.Equal(t, "https://share.example.com", cases[name]["GTM_SHARE_ORIGIN"], name)
	}
	for _, name := range []string{"default_api", "default_worker", "enabled_gateway"} {
		require.Contains(t, cases, name)
		require.NotContains(t, cases[name], "GTM_SHARE_ORIGIN", name)
	}
}
