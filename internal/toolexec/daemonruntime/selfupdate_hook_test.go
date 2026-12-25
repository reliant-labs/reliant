// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A build without the selfupdate_e2e tag, as this one, keeps its self-update
// waits and its per-command cgroups.
func TestNormalBuildHasNoSelfUpdateTestHook(t *testing.T) {
	require.Nil(t, selfUpdateTestWaits)
	require.Empty(t, testCgroupRoot)
}
