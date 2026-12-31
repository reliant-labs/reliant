package activities

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/agentmailbox"
)

// Mail a finished thread never read is marked through the Mailbox, which tells
// the chat's clients: the store satisfies the same role, and says nothing.
func TestThreadsUnreadMailIsMarkedThroughTheMailbox(t *testing.T) {
	stores := newAgentMessageStores(nil, nil)
	assert.IsType(t, (*agentmailbox.Mailbox)(nil), stores.resolver)
	assert.IsType(t, (*agentmailbox.Mailbox)(nil), stores.enqueue)
}
