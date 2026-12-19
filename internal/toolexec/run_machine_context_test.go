// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The run's daemon selector crosses to the executing tool in the request's
// server-built context, as JSON (the daemon wire), so a tool can name the
// machine the run's override routed it to.
func TestRunMachineCrossesInTheToolContext(t *testing.T) {
	req := &ToolRequest{UserID: "u", ChatID: "c", DaemonSelector: &DaemonSelector{Name: "cicd"}}
	wire, err := json.Marshal(req.toolContextMap())
	require.NoError(t, err)
	var contextMap map[string]interface{}
	require.NoError(t, json.Unmarshal(wire, &contextMap))
	machine, ok := contextMap[RunMachineContextKey].(map[string]interface{})
	require.True(t, ok, "context %v", contextMap)
	assert.Equal(t, "cicd", machine["name"])

	_, present := (&ToolRequest{UserID: "u", ChatID: "c"}).toolContextMap()[RunMachineContextKey]
	assert.False(t, present, "no selector: the chat's default machine, nothing to carry")
}

// The run's CPU weight crosses to the executing tool in the request's
// server-built context, in process (a server-placed tool) and as JSON (the
// daemon wire), so the daemon can weigh the commands it starts.
func TestRunCPUWeightCrossesInTheToolContext(t *testing.T) {
	inProcess := (&ToolRequest{UserID: "u", ChatID: "c", CPUWeight: 600}).toolContextMap()
	wire, err := json.Marshal(inProcess)
	require.NoError(t, err)
	var overJSON map[string]interface{}
	require.NoError(t, json.Unmarshal(wire, &overJSON))
	for name, m := range map[string]map[string]interface{}{"in process": inProcess, "over JSON": overJSON} {
		assert.Equal(t, 600, cpuWeightFromContext(m), name)
	}

	m := (&ToolRequest{UserID: "u", ChatID: "c"}).toolContextMap()
	_, present := m[RunCPUWeightContextKey]
	assert.False(t, present, "no weight declared: nothing to carry")
	assert.Zero(t, cpuWeightFromContext(m))
	assert.Zero(t, cpuWeightFromContext(map[string]interface{}{RunCPUWeightContextKey: 1.5}), "not a whole number")
}

// The run's CPU tier crosses the same way as its weight; a value that is not
// a tier name never reaches the daemon.
func TestRunCPUTierCrossesInTheToolContext(t *testing.T) {
	inProcess := (&ToolRequest{UserID: "u", ChatID: "c", CPUTier: "gate"}).toolContextMap()
	wire, err := json.Marshal(inProcess)
	require.NoError(t, err)
	var overJSON map[string]interface{}
	require.NoError(t, json.Unmarshal(wire, &overJSON))
	for name, m := range map[string]map[string]interface{}{"in process": inProcess, "over JSON": overJSON} {
		assert.Equal(t, "gate", cpuTierFromContext(m), name)
	}

	m := (&ToolRequest{UserID: "u", ChatID: "c"}).toolContextMap()
	_, present := m[RunCPUTierContextKey]
	assert.False(t, present, "no tier: nothing to carry")
	assert.Empty(t, cpuTierFromContext(m))
	assert.Empty(t, cpuTierFromContext(map[string]interface{}{RunCPUTierContextKey: "../gate"}), "not a tier name")
	assert.Empty(t, cpuTierFromContext(map[string]interface{}{RunCPUTierContextKey: 7}), "not a string")
}
