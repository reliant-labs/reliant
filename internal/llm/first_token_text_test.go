// Copyright (c) 2026 Reliant Labs
package llm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The text of a first-token cut is a contract: the retry rules, the chat's
// summary (runtime.firstTokenTimeoutSummary) and log queries all match on it.
func TestFirstTokenTimeoutTextIsStable(t *testing.T) {
	t.Parallel()
	assert.EqualError(t, ErrStreamFirstTokenTimeout,
		"llm stream first-token timeout: no output token before the first-token deadline")
}
