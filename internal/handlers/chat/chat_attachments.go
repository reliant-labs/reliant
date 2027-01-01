package chat

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
)

// requireUsableAttachments refuses a send that names an attachment chat cannot
// hold (store.GetAttachmentsForChat; for a chat not yet created, which has no
// history, chatattach.UsableInChat). Knowing an id confers nothing. A missing
// id and someone else's answer the same NotFound, so a send cannot probe for
// ids.
//
// The save path checks again and puts a note in place of an unusable id, which
// is what every other writer of messages relies on; refusing here, before
// anything is written, is what a person sending a message should see instead
// of a note.
func (s *Service) requireUsableAttachments(ctx context.Context, chat *db.Chat, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	if chat.ID == "" {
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
	usable, err := s.deps.Repo.GetAttachmentsForChat(authz.WithPersonAttaching(ctx), chat.ID, ids)
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to read the message's attachments"))
	}
	for _, id := range ids {
		if usable[id] == nil {
			return svcerr.NotFound("attachment " + id)
		}
	}
	return nil
}
