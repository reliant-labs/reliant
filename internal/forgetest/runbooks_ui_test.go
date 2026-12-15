package forgetest

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// This proves the generated schema and runtime projection, not hosted prod.
func TestRunbooksUIProjection(t *testing.T) {
	forge := Pinned(t)
	cmd := forge.Command(t.Context(), "kcl", "eval", "deploy/kcl/testdata/runbooks_ui.k")
	cmd.Dir = kclRoot(t)
	out, err := cmd.Output()
	require.NoError(t, err, "%s", out)
	var doc map[string]map[string]string
	require.NoError(t, json.Unmarshal(out, &doc))
	require.Contains(t, doc["runbooks_default"], "RUNBOOKS_UI")
	require.Equal(t, "", doc["runbooks_default"]["RUNBOOKS_UI"])
	require.Equal(t, "true", doc["runbooks_enabled"]["RUNBOOKS_UI"])
}
