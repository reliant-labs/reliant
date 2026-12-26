// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatproto"
	"github.com/reliant-labs/reliant/internal/llm/models"
)

// A member's turn held for the org's accounts is what Chat.usage_limit_wait_reason
// names COLLABORATOR_ORG_ACCOUNTS (chatproto.UsageLimitWaitReason reads it off
// the wait's provider, which the workflow parses from this error). No other
// hold is.
func TestCollaboratorHold_IsWhatTheWaitReasonNames(t *testing.T) {
	assert.Equal(t, chatproto.CollaboratorHoldWhy, collaboratorHoldWhy, "the reason a reader is told is the hold's own")

	for _, background := range []bool{false, true} {
		err := collaboratorHold(llmCallSpec{Background: background}, models.ModelSelector{ID: "claude-sonnet-5@claude"})
		require.Error(t, err)
		assert.NotNil(t, chatproto.UsageLimitWaitReason(err.Error()), "background %v: %v", background, err)
	}
	assert.Nil(t, chatproto.UsageLimitWaitReason(fundingHold("claude", "rate-limited").Error()), "the owner's own turn waiting for the org's accounts")
	assert.Nil(t, chatproto.UsageLimitWaitReason("Anthropic"))
}
