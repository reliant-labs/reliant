// Copyright (c) 2026 Reliant Labs
package triggerspec

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const gib = uint64(1) << 30

func TestParseDiskSize(t *testing.T) {
	for in, want := range map[string]uint64{"100GiB": 100 * gib, " 10 GiB ": 10 * gib, "500MB": 500e6, "1.5GiB": gib + gib/2, "2T": 2048 * gib} {
		got, err := ParseDiskSize(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "0", "0GiB", "100", "1048576", "-5GiB", "100GiBs", "lots", "5000TiB", "'10GiB'"} {
		_, err := ParseDiskSize(in)
		require.Error(t, err, in)
	}
}

func TestCompileMinFreeDisk(t *testing.T) {
	const urgent = "'urgent' in trigger.payload.labels ? '30GiB' : '100GiB'"
	for _, tc := range []struct {
		value  string
		labels []any
		want   uint64
	}{
		{"", nil, 0},
		{"100GiB", nil, 100 * gib},
		{urgent, []any{"urgent"}, 30 * gib},
		{urgent, []any{}, 100 * gib},
		{"'reconcile' in trigger.payload.labels ? '0' : '100GiB'", []any{"reconcile"}, 0},
		{"cel.bind(l, trigger.payload.labels, 'urgent' in l ? '30GiB' : '100GiB')", []any{"urgent"}, 30 * gib},
	} {
		d, err := CompileMinFreeDisk(tc.value)
		require.NoError(t, err, tc.value)
		got, err := d.Evaluate(Scope{Trigger: map[string]any{"payload": map[string]any{"labels": tc.labels}}})
		require.NoError(t, err, tc.value)
		require.Equal(t, tc.want, got, tc.value)
	}

	// Refused when the workflow is saved, a bad size in one branch included.
	for _, value := range []string{
		"0GiB", "100", "-5GiB", "100GiBs", "100 gigs", "trigger.payload.", "{{ '1GiB' }}", "10 + 5", "true", "'lots'",
		"'urgent' in trigger.payload.labels ? '30' : '100GiB'",
		"cel.bind(l, trigger.payload.labels, 'urgent' in l ? '30GiB' : '100GiBB')",
	} {
		_, err := CompileMinFreeDisk(value)
		require.Error(t, err, value)
	}

	// What only a firing can show is an error there.
	d, err := CompileMinFreeDisk("trigger.payload.disk")
	require.NoError(t, err)
	for _, disk := range []any{"lots", 5, nil} {
		_, err = d.Evaluate(Scope{Trigger: map[string]any{"payload": map[string]any{"disk": disk}}})
		require.Error(t, err, "%v", disk)
	}
}
