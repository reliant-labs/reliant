package messageproto

import (
	"testing"

	"github.com/stretchr/testify/assert"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// A status notice card shows what was read as the chat's owner: nobody else on
// the chat is sent it. The rest of the update is theirs as before.
func TestAViewerIsNotSentAStatusNoticeCard(t *testing.T) {
	update := `{"id":"a1","status":"pending","title":"Publish a status notice on prod","status_notice":{"environment":"prod","grant_request_json":"{\"shown\":{\"body\":\"secret draft\"}}"}}`
	for name, shape := range map[string]func(reliantv1.ChatUpdateType, string) string{"viewer": ViewerChatUpdate, "member": MemberChatUpdate} {
		got := shape(reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL, update)
		assert.JSONEq(t, `{"id":"a1","status":"pending","title":"Publish a status notice on prod"}`, got, name)
	}
}
