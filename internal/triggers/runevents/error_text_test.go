// Copyright (c) 2026 Reliant Labs
package runevents

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

func TestErrorForLeavesOutTheTextOfAnEndUsersRun(t *testing.T) {
	t.Parallel()
	cause := fmt.Errorf("invalid value %q: %w", "please cancel my order", svcerr.InvalidArgument("bad"))
	own := map[string]any{}
	MarkEndUserRun(own, false)
	marked := map[string]any{}
	MarkEndUserRun(marked, true)

	assert.Same(t, cause, ErrorFor(own, "filter error", cause))
	assert.NoError(t, ErrorFor(marked, "filter error", nil))

	kept := ErrorFor(marked, "filter error", cause)
	assert.Equal(t, "filter error: its text is left out, because it can quote what an end user wrote", kept.Error())
	assert.NotContains(t, fmt.Sprintf("%+v", errors.Unwrap(kept)), "cancel my order")
	assert.ErrorIs(t, kept, cause)
	assert.Equal(t, svcerr.Classify(cause), svcerr.Classify(kept))
	// A class the cause states, which its kind alone would not give.
	offline := svcerr.WithClass(svcerr.Unavailable("offline"), svcerr.ClassUser)
	assert.Equal(t, svcerr.ClassUser, svcerr.Classify(ErrorFor(marked, "filter error", offline)))
	assert.Equal(t, svcerr.ClassCanceled, svcerr.Classify(ErrorFor(marked, "filter error", context.Canceled)))
}

// A refusal that quotes nothing of the run's keeps its own words.
func TestErrorForKeepsAFixedText(t *testing.T) {
	t.Parallel()
	payload := map[string]any{}
	MarkEndUserRun(payload, true)
	refusal := errors.New("this run has no machine")

	kept := ErrorFor(payload, "the run could not be launched", fmt.Errorf("launch: %w", FixedText(refusal)))

	require.EqualError(t, kept, "this run has no machine")
	require.ErrorIs(t, kept, refusal)
}
