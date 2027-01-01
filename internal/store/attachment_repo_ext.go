// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for Attachment. The generated attachment_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: attachmentRepo (a *crud.Repo[Attachment]) and the
//     package-level GetAttachmentByID / ListAttachment / CreateAttachment / UpdateAttachment / DeleteAttachment
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     Attachment struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindAttachmentBy(ctx context.Context, db orm.Context, /* args */) ([]*Attachment, error) {
//		var rows []*Attachment
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("user_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveAttachments(ctx context.Context, db orm.Context) ([]*Attachment, error) {
//		return ListAttachment(ctx, db, orm.WhereEq("user_id", true))
//	}
package store

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/uptrace/bun"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// InsertAttachment stores a new attachment. Its created_at and updated_at are
// the time of the write, whatever a carries; both are written back onto a.
func InsertAttachment(ctx context.Context, db orm.Context, a *core.Attachment) error {
	row := &Attachment{
		ID:             a.ID,
		UserID:         a.UserID,
		Filename:       a.Filename,
		Size:           a.Size,
		MimeType:       a.MimeType,
		FileHash:       a.FileHash,
		FilePath:       a.FilePath,
		AttachmentType: a.AttachmentType,
		Content:        a.Content,
		OrgID:          a.OrgID,
		EndUserID:      a.EndUserID,
		MadeInChatID:   a.MadeInChatID,
	}
	if err := CreateAttachment(ctx, db, row); err != nil {
		return err
	}
	a.CreatedAt, a.UpdatedAt = row.CreatedAt, row.UpdatedAt
	return nil
}

// GetAttachment returns the attachment, or (nil, nil) when there is none.
func GetAttachment(ctx context.Context, db orm.Context, id string) (*core.Attachment, error) {
	row, err := GetAttachmentByID(ctx, db, id)
	if errors.Is(err, svcerr.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return attachmentToCore(row), nil
}

// GetAttachmentForUserInOrg returns the attachment id when userID owns it and
// it is stamped with orgID (attachments.org_id: the owner was a live member of
// orgID when it was stored), or (nil, nil) when there is none such: another
// user's, another org's, one stamped with none (org_id NULL, every row written
// before attachments recorded an org), or none at all. A blank userID or
// orgID matches nothing. It is the read for a caller acting in one org that
// must not reach the user's attachments from any other (GTM's
// attach-from-chat).
func GetAttachmentForUserInOrg(ctx context.Context, db orm.Context, userID, orgID, id string) (*core.Attachment, error) {
	if userID == "" || orgID == "" || id == "" {
		return nil, nil
	}
	rows, err := ListAttachment(ctx, db,
		orm.WhereEq(AttachmentFieldID, id),
		orm.WhereEq(AttachmentFieldUserID, userID),
		orm.WhereEq(AttachmentFieldOrgID, orgID),
		orm.WithLimit(1))
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return attachmentToCore(rows[0]), nil
}

// GetAttachmentsByIDs returns the attachments among ids that exist, in no
// particular order and without their Content: its callers describe the files a
// message names, and loading the files themselves was most of a slow transcript
// read. GetAttachment reads one with its Content.
func GetAttachmentsByIDs(ctx context.Context, db orm.Context, ids []string) ([]*core.Attachment, error) {
	if len(ids) == 0 {
		return []*core.Attachment{}, nil
	}
	var rows []*Attachment
	if err := db.Bun().NewSelect().Model(&rows).ExcludeColumn(AttachmentFieldContent).
		Where("id IN (?)", bun.List(ids)).Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]*core.Attachment, len(rows))
	for i, row := range rows {
		out[i] = attachmentToCore(row)
	}
	return out, nil
}

// RemoveAttachment deletes the attachment. A missing one is not an error.
func RemoveAttachment(ctx context.Context, db orm.Context, id string) error {
	if err := DeleteAttachment(ctx, db, id); err != nil && !errors.Is(err, orm.ErrNoRows) {
		return err
	}
	return nil
}

func attachmentToCore(row *Attachment) *core.Attachment {
	return &core.Attachment{
		ID:             row.ID,
		UserID:         row.UserID,
		Filename:       row.Filename,
		Size:           row.Size,
		MimeType:       row.MimeType,
		FileHash:       row.FileHash,
		FilePath:       row.FilePath,
		AttachmentType: row.AttachmentType,
		Content:        row.Content,
		OrgID:          row.OrgID,
		EndUserID:      row.EndUserID,
		MadeInChatID:   row.MadeInChatID,
		CreatedAt:      row.CreatedAt,
		UpdatedAt:      row.UpdatedAt,
	}
}

// AttachmentExtra carries fields on Attachment that are NOT columns — computed
// values, transient state, anything derived rather than stored. Attachment is
// embedded on AttachmentExtra (see attachment_orm.go), so a field added here is a field on
// every Attachment value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type AttachmentExtra struct {
}

// GetAttachmentsForChat returns, by id, those of ids that a message of chatID
// may hold. One it may not hold and one that does not exist are both absent, so
// the two cannot be told apart. A chat may hold its owner's own made for the
// end user its runs act for (authz.OwnAttachment), and one its stored messages
// already hold, its own or inherited from a chat of the same owner it was
// branched from (authz.HeldAttachment). So a chat moved to another org keeps
// its files, and one recorded with no owner stays with the chat that has it.
//
// A chat started from an end user's run names no end user, so its owner's
// files of no end user would all be its own. It takes by id only what it made
// (made_in_chat_id) and what its history holds. The read for a file a person
// attaches by hand is not limited so (authz.WithPersonAttaching).
// The attachments returned do not include their Content.
//
// The history is read once for all of ids, and only for those the owner check
// does not settle.
//
// Every writer of an attachment block reads through this, never GetAttachment.
func GetAttachmentsForChat(ctx context.Context, db orm.Context, chatID string, ids []string) (map[string]*core.Attachment, error) {
	found, err := GetAttachmentsByIDs(ctx, db, ids)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	chat, err := GetChatRow(ctx, db, chatID)
	if err != nil {
		return nil, err
	}
	madeHere := func(att *core.Attachment) bool {
		return att.MadeInChatID != nil && *att.MadeInChatID == chatID
	}
	// The mark is read only when the answer can turn on it.
	ownOnly := false
	if chat.EndUserID == nil && !authz.PersonAttaches(ctx) &&
		slices.ContainsFunc(found, func(att *core.Attachment) bool { return !madeHere(att) }) {
		if ownOnly, err = ChatHasEndUser(ctx, db, chatID); err != nil {
			return nil, err
		}
	}
	usable := make(map[string]*core.Attachment, len(found))
	unsettled := map[string]*core.Attachment{}
	for _, att := range found {
		switch own := authz.OwnAttachment(ctx, chat, att); {
		case own && (!ownOnly || madeHere(att)):
			usable[att.ID] = att
		case own, authz.HeldAttachment(chat, att):
			unsettled[att.ID] = att
		}
	}
	if len(unsettled) == 0 {
		return usable, nil
	}
	var held []string
	if err := db.Bun().NewRaw(chatHeldAttachmentsSQL, chatID, orm.Arg(slices.Sorted(maps.Keys(unsettled))),
		int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE),
		int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT),
		int32(reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE),
	).Scan(ctx, &held); err != nil {
		return nil, fmt.Errorf("read the attachments chat %s holds: %w", chatID, err)
	}
	for _, id := range held {
		usable[id] = unsettled[id]
	}
	return usable, nil
}

// chatHeldAttachmentsSQL returns those of the ids ?1 that an attachment block
// (?2-?4) stored in the history of chat ?0 names: in the context windows of its
// threads, and in those they were forked or compacted from, within one owner.
// Each fork cuts only its direct parent's messages at the fork seq (or -1 for
// an empty-parent fork). Compactions inherit the whole parent. Neither cut
// propagates to older windows, whose own incoming boundaries apply instead.
//
// It reads outward from those windows to their messages to their blocks, and
// each OFFSET 0 holds that order. Nothing indexes block content, so a plan that
// started from the blocks would read every chat's. Likewise each parent is
// looked up from the window that names it, never found among all the owner's
// windows. A window reached more than once is read once, at its widest cut:
// whole if any path inherits it whole.
const chatHeldAttachmentsSQL = `
WITH RECURSIVE history_windows AS (
    SELECT cw.id, cw.parent_context_window_id, cw.fork_at_message_id,
           cw.compaction_summary_message_id, NULL::bigint AS max_seq
    FROM context_windows cw
    JOIN threads t ON t.id = cw.thread_id
    WHERE t.chat_id = ?0
    UNION
    SELECT parent.id, parent.parent_context_window_id, parent.fork_at_message_id,
           parent.compaction_summary_message_id,
           CASE WHEN w.compaction_summary_message_id IS NOT NULL THEN NULL::bigint
                ELSE COALESCE((SELECT seq FROM messages WHERE id = w.fork_at_message_id), -1)
           END AS max_seq
    FROM history_windows w
    CROSS JOIN LATERAL (
        SELECT id, parent_context_window_id, fork_at_message_id, compaction_summary_message_id, thread_id
        FROM context_windows WHERE id = w.parent_context_window_id OFFSET 0
    ) parent
    CROSS JOIN LATERAL (
        SELECT 1
        FROM threads pt
        JOIN chats pc ON pc.id = pt.chat_id
        JOIN chats owner ON owner.id = ?0
        WHERE pt.id = parent.thread_id
          AND owner.user_id <> '' AND pc.user_id = owner.user_id
          AND pc.end_user_id IS NOT DISTINCT FROM owner.end_user_id
        OFFSET 0
    ) same_owner
)
SELECT DISTINCT held.content
FROM (
    SELECT id, CASE WHEN bool_or(max_seq IS NULL) THEN NULL ELSE max(max_seq) END AS max_seq
    FROM history_windows GROUP BY id
) w
CROSS JOIN LATERAL (
    SELECT id FROM messages
    WHERE context_window_id = w.id AND (w.max_seq IS NULL OR seq <= w.max_seq)
    OFFSET 0
) m
CROSS JOIN LATERAL (
    SELECT content FROM message_content_blocks
    WHERE message_id = m.id AND block_type IN (?2, ?3, ?4) AND content = ANY(?1::text[])
    OFFSET 0
) held`
