// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/llm/models"
)

// Only another id helps a call naming a model that does not exist, so it fails
// once. The id itself must not decide that: a wrapper's "failed to stream" and
// a "404" in the id would otherwise read as a provider failure worth retrying.
func TestClassifyError_UnknownModelIsTerminal(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("failed to stream LLM response: %w", &models.UnknownModelError{ID: "claude-404"})
	assert.True(t, isTerminal(classifyError(err)))
}
