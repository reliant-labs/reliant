// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

func writeCutOffError(errType, message string) error {
	return temporal.NewApplicationErrorWithOptions(message, errType,
		temporal.ApplicationErrorOptions{NonRetryable: true, Category: temporal.ApplicationErrorCategoryBenign})
}

// The verdict crosses to the workflow with its type, and its text is shown as
// it is, not as a provider's.
func TestWriteCutOffIsShownInItsOwnWords(t *testing.T) {
	t.Parallel()
	paused := writeCutOffError(types.WriteCutOffErrType, types.WriteCutOffMessage+types.WriteCutOffResume)
	for errType, err := range map[string]error{
		types.WriteCutOffErrType:           paused,
		types.WriteCutOffUnattendedErrType: writeCutOffError(types.WriteCutOffUnattendedErrType, types.WriteCutOffMessage),
	} {
		var app *temporal.ApplicationError
		require.ErrorAs(t, flattenForTemporal(classifyError(err)), &app)
		assert.Equal(t, errType, app.Type())
		assert.True(t, isTerminal(app))
	}

	assert.Equal(t, "Step 'send' failed: The request was sent, but the step was cut off before an answer arrived, so it may or may not have gone through. "+
		"It was not sent again. Check with the service before you repeat it. Continuing, with Resume or with any message, sends the request again. If it went through, stop the run instead. Workflow paused — send a message to retry.",
		humanizeRetryError("send", paused))
	assert.Equal(t, writeCutOffSummary(paused.Error()), extractLLMErrorSummary(paused.Error()))
	assert.Empty(t, writeCutOffSummary("Request timed out"))
}

// A node that tolerates its failure lets the run go on, so its error does not
// speak of continuing.
func TestWriteCutOff_Tolerated(t *testing.T) {
	t.Parallel()
	out, ok := toleratedFailure(&reliantv1.Node{TolerateFailure: true}, writeCutOffError(types.WriteCutOffErrType, types.WriteCutOffMessage+types.WriteCutOffResume))
	require.True(t, ok)
	assert.Equal(t, types.WriteCutOffMessage, out[toleratedErrorKey])
}

// With a person there the run pauses; with nobody there it ends, because its
// pause would resume by itself and send the request again.
func TestWriteCutOff_PauseOrEnd(t *testing.T) {
	t.Parallel()
	var pc PauseController
	assert.NoError(t, pc.endsRunInsteadOfPausing("send", writeCutOffError(types.WriteCutOffErrType, types.WriteCutOffMessage)))

	end := pc.endsRunInsteadOfPausing("send", writeCutOffError(types.WriteCutOffUnattendedErrType, types.WriteCutOffMessage))

	var app *temporal.ApplicationError
	require.ErrorAs(t, end, &app)
	assert.Equal(t, types.WriteCutOffUnattendedErrType, app.Type())
	assert.Equal(t, "step send failed: "+types.WriteCutOffMessage, app.Message())
}
