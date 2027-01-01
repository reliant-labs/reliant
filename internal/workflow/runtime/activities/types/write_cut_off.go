// Copyright (c) 2026 Reliant Labs
package types

// The Temporal error types of an action step that writes and, after its
// request may have gone out, ran out of its own `timeout` or had to be started
// again. Both are non-retryable: the step's retries never send such a request
// again.
const (
	// WriteCutOffErrType: a person is behind the run. It pauses, and
	// continuing it sends the request again, which its message says.
	WriteCutOffErrType = "StepWriteCutOff"
	// WriteCutOffUnattendedErrType: nobody is present. The run ends instead of
	// pausing (PauseController.endsRunInsteadOfPausing), because an unattended
	// pause resumes by itself and would send the request again.
	WriteCutOffUnattendedErrType = "StepWriteCutOffUnattended"
)

const (
	// WriteCutOffMessage is what is known of a request whose step was cut off.
	WriteCutOffMessage = "The request was sent, but the step was cut off before an answer arrived, so it may or may not have gone through. " +
		"It was not sent again. Check with the service before you repeat it."
	// WriteForgottenMessage is WriteCutOffMessage for a step that first started
	// longer ago than the write ledger remembers.
	WriteForgottenMessage = "This step first started more than four weeks ago and was cut off. Reliant no longer has a record of whether its request went out, " +
		"so it may or may not have gone through. It was not sent now. Check with the service before you repeat it."
	// WriteCutOffResume follows either where a person can continue
	// the run: what Resume or a message does, and the way out.
	WriteCutOffResume = " Continuing, with Resume or with any message, sends the request again. If it went through, stop the run instead."
)
