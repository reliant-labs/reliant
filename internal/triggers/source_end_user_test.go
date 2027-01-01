// Copyright (c) 2026 Reliant Labs
package triggers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestSourceToProtoShowsEndUserRuns(t *testing.T) {
	var out reliantv1.Trigger
	require.NoError(t, sourceToProto(&core.Trigger{Kind: core.TriggerKindWorkflowEvent, Config: []byte(`{"end_user_runs":true}`)}, &out))
	assert.True(t, out.GetWorkflowEvent().GetEndUserRuns())
}
