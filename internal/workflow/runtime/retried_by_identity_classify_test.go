// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// unreadableLimit is an error that is retried whatever it is wrapped in.
type unreadableLimit struct{ cause error }

func (unreadableLimit) Error() string      { return "could not read the run limit" }
func (e unreadableLimit) Unwrap() error    { return e.cause }
func (unreadableLimit) RetriedByIdentity() {}

// The text rules never make such an error final, though its cause and the
// layers around it use words that end a step.
func TestClassifyError_RunLimitReadThatFailedIsRetried(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("chat not found; invalid tool call: %w", unreadableLimit{cause: errors.New("permission denied")})

	assert.Equal(t, err, classifyError(err), "returned as it is, so the step's policy retries it")
}
