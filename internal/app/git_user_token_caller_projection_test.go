// Copyright (c) 2025 Reliant Labs
package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/forgetest"
)

func TestGitUserTokenCallerWorkloadProjection(t *testing.T) {
	forge := forgetest.Pinned(t) // KCL evaluation is slow and skips under -short.
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	cmd := forge.Command(t.Context(), "kcl", "eval", "deploy/kcl/testdata/git_user_token_caller.k", "-S", "cases")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "evaluate caller secret deployment env: %s", out)
	var cases map[string]map[string]any
	require.NoError(t, json.Unmarshal(out, &cases))
	require.Len(t, cases, 5)
	const secret = "GIT_USER_TOKEN_CALLER_SECRET"
	for _, name := range []string{"opted_api", "opted_worker"} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, map[string]any{
				"name": "caller-signing", "key": "assertion-key",
				"store_key": secret, "optional": true,
			}, cases[name][secret], "only an optional SecretRef, never plaintext")
		})
	}
	for _, name := range []string{"unopted_api", "unopted_worker", "gateway"} {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, cases, name)
			require.NotContains(t, cases[name], secret, "caller credentials require explicit workload opt-in")
		})
	}
}
