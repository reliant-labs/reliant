// Copyright (c) 2026 Reliant Labs
package preset

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory/mempolicy"
)

func TestParsePreset_Memory(t *testing.T) {
	t.Parallel()
	p, err := ParsePreset([]byte("name: gtm\ntag: agent\nparams: {}\nmemory: {namespace: gtm}\n"), "gtm")
	require.NoError(t, err)
	want := map[string]interface{}{mempolicy.InputKey: map[string]any{
		"read": []any{"gtm", "general"}, "write": "gtm", "from": mempolicy.FromPreset,
	}}
	require.Equal(t, want, p.Memory.Inputs())
	require.Equal(t, want[mempolicy.InputKey], p.InputParams()[mempolicy.InputKey])
	// A grouped preset still writes the policy at the top level: it is a
	// fact about the run, not a param of the group.
	applied := ApplyToInputs(p, map[string]interface{}{}, "Reviewer")
	require.Equal(t, want[mempolicy.InputKey], applied[mempolicy.InputKey])
	require.NotContains(t, applied["Reviewer"], mempolicy.InputKey)

	none, err := ParsePreset([]byte("name: plain\ntag: agent\nparams: {}\n"), "plain")
	require.NoError(t, err)
	require.Nil(t, none.Memory.Inputs())
	require.NotContains(t, none.InputParams(), mempolicy.InputKey)
}

func TestParsePreset_MemoryRejectsBadPolicies(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{
		"memory: {namespace: GTM}",
		"memory: {read: [general], write: gtm}",
		"memory: {purpose: gtm}",
		"memory: gtm",
	} {
		_, err := ParsePreset([]byte("name: p\ntag: agent\nparams: {}\n"+bad+"\n"), "p")
		require.Error(t, err, bad)
	}
}
