package chat

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
)

// requireUsableAttachments refuses a send that names an attachment chat cannot
// use (chatattach.UsableInChat): another user's, or one stamped with another
// org. Knowing an id confers nothing. A missing id and someone else's answer
// the same NotFound, so a send cannot probe for ids.
//
// The save path checks again and puts a note in place of an unusable id
// (threads.buildUserContentBlocks), which is what every other writer of user
// messages relies on; refusing here, before anything is written, is what a
// person sending a message should see instead of a note.
func (s *Service) requireUsableAttachments(ctx context.Context, chat *db.Chat, ids []string) error {
	for _, id := range ids {
		att, err := s.deps.Repo.GetAttachment(ctx, id)
		if err != nil {
			return svcerr.WrapOr(err, svcerr.Internal("failed to read an attachment"))
		}
		if !chatattach.UsableInChat(ctx, chat, att) {
			return svcerr.NotFound("attachment " + id)
		}
	}
	return nil
}
