// Copyright (c) 2026 Reliant Labs
package wfyaml

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const stallWatchdogYAML = `
name: leased
entry: [heartbeat]
nodes:
  - id: heartbeat
    type: run
    stall_watchdog: %s
    command: beat
`

func TestStallWatchdog_ParsesAndRoundTrips(t *testing.T) {
	t.Parallel()
	wf, err := ParseWorkflow([]byte(strings.Replace(stallWatchdogYAML, "%s", "ignore", 1)))
	require.NoError(t, err)
	assert.Equal(t, "ignore", wf.GetNodes()[0].GetStallWatchdog())

	out, err := MarshalWorkflow(wf)
	require.NoError(t, err)
	again, err := ParseWorkflow(out)
	require.NoError(t, err)
	assert.Equal(t, "ignore", again.GetNodes()[0].GetStallWatchdog())

	unset, err := ParseWorkflow([]byte(strings.Replace(stallWatchdogYAML, "    stall_watchdog: %s\n", "", 1)))
	require.NoError(t, err)
	out, err = MarshalWorkflow(unset)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "stall_watchdog", "unset is not written")

	_, err = ParseWorkflow([]byte(strings.Replace(stallWatchdogYAML, "%s", "[ignore]", 1)))
	assert.ErrorContains(t, err, "stall_watchdog must be a string")
}
