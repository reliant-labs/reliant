// Copyright (c) 2027 Reliant Labs
package workflow

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/serviceerror"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// SignalOpenRun signals the run there is, a held chat's too, and resets none
// that has ended.
func TestSignalOpenRun(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err    error
		open   bool
		failed bool
	}{
		"open":     {nil, true, false},
		"ended":    {serviceerror.NewNotFound("workflow execution already completed"), false, false},
		"no reply": {errors.New("connection reset"), false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo := newMockPauseRepo()
			repo.holds = []core.ChatHold{{Reason: core.ChatHoldProjectDeleted}}
			tc2 := &mockPauseTemporalClient{signalErr: tc.err}

			open, err := newPauseServiceOver(tc2, repo).SignalOpenRun(context.Background(), "wf-1", "signal.approval.a", nil)

			assert.Equal(t, tc.failed, err != nil, "err = %v", err)
			assert.Equal(t, tc.open, open)
			require.Len(t, tc2.signalCalls, 1)
			assert.False(t, tc2.resetCalled)
			assert.Empty(t, repo.updatedStatuses)
		})
	}
}
