package runtime

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/chatmarkers"
	"github.com/reliant-labs/reliant/internal/chatproto"
)

// The provider a member's held turn is recorded under (the wait marker's,
// read back as Chat.usage_limit_provider) is parsed whole from the hold's
// message, so the reason code names it.
func TestParseUsageLimit_ACollaboratorHoldKeepsItsReason(t *testing.T) {
	t.Parallel()
	detail := "your organization's AI accounts (" + chatproto.CollaboratorHoldWhy + ")"
	msg := chatmarkers.Wrap(chatmarkers.KindProviderUsageLimit, "",
		chatmarkers.ProviderUsageLimitLead+" ("+detail+") — reset time unknown. Switch to another provider, or send a message after it resets")
	got, ok := parseUsageLimit(fmt.Errorf("activity error: %w", temporal.NewNonRetryableApplicationError(msg, "ProviderUsageLimit", nil)))
	require.True(t, ok)
	require.Equal(t, detail, got.Provider)
	require.NotNil(t, chatproto.UsageLimitWaitReason(got.Provider))
}
