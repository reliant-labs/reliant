// Copyright (c) 2026 Reliant Labs
package wfyaml

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkflowMemoryRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		yaml, namespace, write string
		read                   []string
	}{
		{yaml: "memory: {namespace: gtm}", namespace: "gtm"},
		{yaml: "memory:\n  read: [gtm, general]\n  write: gtm", read: []string{"gtm", "general"}, write: "gtm"},
		{yaml: "memory: {namespace: pr-review, read: [pr-review]}", namespace: "pr-review", read: []string{"pr-review"}},
	} {
		wf, err := ParseWorkflow([]byte("name: w\nentry: [a]\n" + tc.yaml + approvalPolicyNodes))
		require.NoError(t, err, tc.yaml)
		require.Equal(t, tc.namespace, wf.GetMemory().GetNamespace(), tc.yaml)
		require.Equal(t, tc.read, wf.GetMemory().GetRead(), tc.yaml)
		require.Equal(t, tc.write, wf.GetMemory().GetWrite(), tc.yaml)
		out, err := MarshalWorkflow(wf)
		require.NoError(t, err)
		again, err := ParseWorkflow(out)
		require.NoError(t, err, string(out))
		require.Equal(t, wf.GetMemory().GetNamespace(), again.GetMemory().GetNamespace())
		require.Equal(t, wf.GetMemory().GetRead(), again.GetMemory().GetRead())
		require.Equal(t, wf.GetMemory().GetWrite(), again.GetMemory().GetWrite())
	}

	none, err := ParseWorkflow([]byte("name: w\nentry: [a]" + approvalPolicyNodes))
	require.NoError(t, err)
	require.Nil(t, none.GetMemory(), "absent is general")
	out, err := MarshalWorkflow(none)
	require.NoError(t, err)
	require.NotContains(t, string(out), "memory:")
}

// A malformed `memory:` is a parse error, never ignored.
func TestWorkflowMemoryRejectsBadShapes(t *testing.T) {
	for _, bad := range []string{
		"memory: gtm",
		"memory: {namespace: ''}",
		"memory: {namespace: [gtm]}",
		"memory: {read: gtm}",
		"memory: {read: [gtm, [general]]}",
		"memory: {purpose: gtm}",
		"memory: {namespace: gtm, namespace: seo}",
	} {
		_, err := ParseWorkflow([]byte("name: w\nentry: [a]\n" + bad + approvalPolicyNodes))
		require.Error(t, err, bad)
	}
}
