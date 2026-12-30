// Copyright (c) 2026 Reliant Labs

package replaytest

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/worker"
	sdkworkflow "go.temporal.io/sdk/workflow"

	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
)

// The run's attribution is part of an activity's input, not of its commands: a
// recorded run whose activities carried none replays through code that now
// puts it on them, so it needs no version gate.
func TestAttributionOnActivityInputsNeedsNoVersionGate(t *testing.T) {
	quietProcessLogging()
	for _, name := range []string{"spawn", "router_dispatch", "late_message_at_run_end"} {
		t.Run(name, func(t *testing.T) {
			history, workflowID, err := loadFixtureHistory(filepath.Join("fixtures", name+".json"))
			require.NoError(t, err)
			require.NotZero(t, attributeRecordedRun(t, history), "a root load to attribute")
			require.NoError(t, newProductionMirroredReplayer(t).ReplayWorkflowHistoryWithOptions(replayLogger(), history,
				worker.ReplayWorkflowHistoryOptions{OriginalExecution: sdkworkflow.Execution{ID: workflowID}}))
		})
	}
}

// attributeRecordedRun gives every recorded load an org and an end user, which
// is what makes the workflow attribute the run, and returns how many it
// changed. The recorded activity inputs stay without an attribution.
func attributeRecordedRun(t *testing.T, history *historypb.History) int {
	t.Helper()
	converter := rtemporal.NewFlexibleDataConverter()
	changed := 0
	for _, event := range history.GetEvents() {
		marker := event.GetMarkerRecordedEventAttributes()
		result := marker.GetDetails()["result"].GetPayloads()
		if len(result) != 1 {
			continue
		}
		var loaded map[string]json.RawMessage
		if converter.FromPayload(result[0], &loaded) != nil || loaded["workflow_json"] == nil {
			continue
		}
		loaded["org_id"], loaded["end_user_id"] = json.RawMessage(`"org"`), json.RawMessage(`"end-user"`)
		payload, err := converter.ToPayload(loaded)
		require.NoError(t, err)
		result[0] = payload
		changed++
	}
	return changed
}
