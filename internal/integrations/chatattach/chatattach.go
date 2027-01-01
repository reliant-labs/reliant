// Copyright (c) 2025 Reliant Labs

// Package chatattach is httpaction.Attachments over the attachments table:
// the chat attachments an integration executor may read and store for one
// call (CallSite.Attachments), bound to the chat the call runs in. It is how
// a file moves between a chat and an integration by reference, so its bytes
// never pass through the model: an agent names an attachment id, and the
// executor opens it here (Gmail MCP's send_message attachments), or stores a
// fetched file here and hands the agent its id (gmail/attachment.get).
//
// The user is always the CHAT's owner, read from the chats row at call time,
// never the request context's identity, which may belong to someone else (a
// teammate approving a run, an automation), and never anything the model
// sends.
//
//forge:exclude-contract: implements the httpaction.Attachments contract (ForChat returns it); Store is the consumer-declared role over tools.RepoWithChats
package chatattach

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/logging"
)

// MaxSaveBytes caps one attachment Save stores: Gmail's own limit on a
// message's attachments. Executor writes bypass the upload handler's size
// limit, so this is their only bound.
const MaxSaveBytes = 25 << 20

// Store is what the attachments need of the database. tools.RepoWithChats
// (tools.ChatsPublishing) is one.
type Store interface {
	Runs
	GetChat(ctx context.Context, id string) (*db.Chat, error)
	GetAttachment(ctx context.Context, id string) (*db.Attachment, error)
	GetAttachmentsForChat(ctx context.Context, chatID string, ids []string) (map[string]*db.Attachment, error)
	CreateAttachment(ctx context.Context, attachment *db.Attachment) error
}

// ForChat is the attachments of chatID's owner as a call in that chat may use
// them, or nil (no attachments here) when there is no chat or no store. The
// chat is read on each Open and Save, not here: most calls never touch an
// attachment, and a binding must not cost them a read.
func ForChat(store Store, chatID string) httpaction.Attachments {
	if store == nil || strings.TrimSpace(chatID) == "" {
		return nil
	}
	return &chatAttachments{store: store, chatID: chatID}
}

type chatAttachments struct {
	store  Store
	chatID string
}

// errNoOwner: the chat cannot be read as anyone's, so nothing is opened or
// stored for it.
var errNoOwner = errors.New("the chat has no owner to read or store attachments for")

func (a *chatAttachments) chat(ctx context.Context) (*db.Chat, error) {
	chat, err := a.store.GetChat(ctx, a.chatID)
	if err != nil {
		return nil, fmt.Errorf("read chat %s: %w", a.chatID, err)
	}
	if chat == nil || chat.UserID == "" {
		return nil, errNoOwner
	}
	return chat, nil
}

// Open returns the attachment when the chat's owner may read it here
// (Readable) and a run of the chat may name it (store.GetAttachmentsForChat),
// else ErrAttachmentNotFound, whatever the reason, so an id is
// never an oracle for another user's or another org's files.
func (a *chatAttachments) Open(ctx context.Context, id string, maxBytes int64) (*httpaction.AttachmentFile, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, httpaction.ErrAttachmentNotFound
	}
	chat, err := a.chat(ctx)
	if errors.Is(err, errNoOwner) {
		return nil, httpaction.ErrAttachmentNotFound
	}
	if err != nil {
		return nil, err
	}
	att, err := a.store.GetAttachment(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("read attachment %s: %w", id, err)
	}
	if !Readable(ctx, chat, att) {
		return nil, httpaction.ErrAttachmentNotFound
	}
	// Readable says whose the file is. Which of those a run may name by id is
	// the chat's read.
	named, err := a.store.GetAttachmentsForChat(ctx, a.chatID, []string{id})
	if err != nil {
		// The cause can quote the database, and this error's words reach
		// the step that asked.
		logging.WarnContext(ctx, "[attachment] could not read whether the chat may take the file",
			"chat_id", a.chatID, "attachment_id", id, "error", err)
		return nil, svcerr.WithCause(errors.New("whether this chat may take the attachment could not be read; try again"), err)
	}
	if named[id] == nil {
		return nil, httpaction.ErrAttachmentNotFound
	}
	if maxBytes > 0 && int64(len(att.Content)) > maxBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, over the %d byte limit",
			httpaction.ErrAttachmentTooLarge, att.Filename, len(att.Content), maxBytes)
	}
	return &httpaction.AttachmentFile{Filename: att.Filename, MimeType: att.MimeType, Content: att.Content}, nil
}

// Readable reports whether a call in chat may read att's bytes: it stores
// bytes (a file reference records only a path), the chat's owner owns it
// (authz.CanAccessPersonal), the owner may still see a row of the
// attachment's org (authz.CanReadOwn: a live member of it, or no org at
// all), and the attachment's org is the chat's. So an agent in one org's
// chat cannot send a file its owner attached in another org, or one stamped
// with none (uploaded in a personal chat, or before attachments recorded an
// org): the same rule as GTM's attach-from-chat
// (store.GetAttachmentForUserInOrg). Likewise a personal chat sends only
// attachments of no org, never an org's file.
//
// It is made for the end user the chat's runs act for, or for none when they
// act for none (authz.SameEndUser).
//
// It is stricter than what a chat may hold (UsableInChat, its history): an
// attachment that leaves Reliant (an email to a third party) needs more than
// the id the model happened to see.
func Readable(ctx context.Context, chat *db.Chat, att *db.Attachment) bool {
	if chat == nil || att == nil || len(att.Content) == 0 {
		return false
	}
	return authz.SameEndUser(chat, att) &&
		authz.CanAccessPersonal(ctx, chat.UserID, att.UserID) &&
		authz.CanReadOwn(ctx, chat.UserID, att.OrgID) &&
		orgKey(att.OrgID) == orgKey(chat.OrgID)
}

// UsableInChat reports whether att is chat's to take (authz.OwnAttachment):
// the chat's owner owns it, it was made for the end user the chat's runs act
// for, and it is stamped with no org or with the chat's.
//
// It is looser than Readable, which governs files leaving Reliant: a row
// stamped with no org (uploaded before attachments recorded one, or pasted
// text, which the composer uploads unstamped) stays usable in its owner's
// org chats, and a file reference, which stores no bytes of its own, counts.
// A nil chat or attachment is never usable.
func UsableInChat(ctx context.Context, chat *db.Chat, att *db.Attachment) bool {
	return authz.OwnAttachment(ctx, chat, att)
}

// chatReader is what Get needs of the database.
type chatReader interface {
	GetChat(ctx context.Context, id string) (*db.Chat, error)
	GetAttachment(ctx context.Context, id string) (*db.Attachment, error)
	GetAttachmentsForChat(ctx context.Context, chatID string, ids []string) (map[string]*db.Attachment, error)
}

// Get is attachment id, with its content, as a run of chatID may take it by id
// (store.GetAttachmentsForChat), or (nil, nil) when it may not or there is
// none: the caller says the same of both. A chat that cannot be read is an
// error, whatever the id, so the error says nothing about the id either.
func Get(ctx context.Context, store chatReader, chatID, id string) (*db.Attachment, error) {
	if strings.TrimSpace(chatID) == "" {
		return nil, errNoOwner
	}
	chat, err := store.GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Errorf("read chat %s: %w", chatID, err)
	}
	if chat == nil {
		return nil, errNoOwner
	}
	usable, err := store.GetAttachmentsForChat(ctx, chatID, []string{id})
	if err != nil || usable[id] == nil {
		return nil, err
	}
	return store.GetAttachment(ctx, id)
}

// Runs is what Stamp asks about a chat's runs.
type Runs interface {
	// ChatRunNamesEndUser reports whether a run in chatID was started for an
	// end user.
	ChatRunNamesEndUser(ctx context.Context, chatID string) (bool, error)
}

// errEndUserUnknown: the end user a file belongs to cannot be established, so
// it is not stored.
var errEndUserUnknown = errors.New("the end user the file is for could not be established, so it is not stored")

// Stamp records on att whose it is when a run of chat stores it: the chat's
// owner, the org (Org), the end user the run was started for (endUser) and the
// chat itself, as the one that made the file.
// Every attachment a run makes is stamped by it (internal/architecture
// attachment_writers_test); one made for a chat that cannot be read is not
// stored.
//
// chat is best read before the work that makes the file: it is then what a
// context that says nothing about the run (authz.RunEndUser) goes by.
//
// Reliant Engine's start request takes no file today. A field that adds one
// has to record the end user the same way.
func Stamp(ctx context.Context, runs Runs, chat *db.Chat, att *db.Attachment) error {
	if chat == nil || chat.UserID == "" {
		return errNoOwner
	}
	forEndUser, err := endUser(ctx, runs, chat)
	if err != nil {
		return err
	}
	att.UserID, att.OrgID, att.EndUserID = chat.UserID, Org(ctx, chat.UserID, chat), forEndUser
	if att.MadeInChatID == nil {
		madeIn := chat.ID
		att.MadeInChatID = &madeIn
	}
	return nil
}

// endUser is the end user a file made in chat now belongs to, nil for none,
// or why that cannot be established. A run that says whom it was started for
// and a chat that says otherwise are refused, whichever of the two names the
// end user. Where neither names one, the chat's earlier runs are asked: a chat
// started for an end user never stores a file as no end user's.
func endUser(ctx context.Context, runs Runs, chat *db.Chat) (*string, error) {
	chatsOwn := authz.ChatEndUser(chat)
	if runsOwn, known := authz.RunEndUser(ctx); known && runsOwn != chatsOwn {
		logging.InfoContext(ctx, "[attachment] the run and its chat name different end users; not storing",
			"chat_id", chat.ID, "run_end_user_id", runsOwn, "chat_end_user_id", chatsOwn)
		return nil, errEndUserUnknown
	}
	if chatsOwn != "" {
		return chat.EndUserID, nil
	}
	if runs == nil {
		return nil, errEndUserUnknown
	}
	named, err := runs.ChatRunNamesEndUser(ctx, chat.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errEndUserUnknown, err)
	}
	if named {
		logging.InfoContext(ctx, "[attachment] the chat was started for an end user it no longer names; not storing",
			"chat_id", chat.ID)
		return nil, errEndUserUnknown
	}
	return nil, nil
}

// orgKey is an org reference as a comparable value: "" for none.
func orgKey(org *string) string {
	if org == nil {
		return ""
	}
	return *org
}

// Save stores f as a new attachment stamped with the chat's owner, org and end
// user (Stamp), so it opens again in the same chat, and returns its id. Empty content and content over MaxSaveBytes are refused before
// anything is stored.
func (a *chatAttachments) Save(ctx context.Context, f httpaction.AttachmentFile) (string, error) {
	if len(f.Content) == 0 {
		return "", errors.New("attachment is empty")
	}
	if len(f.Content) > MaxSaveBytes {
		return "", fmt.Errorf("%w: %d bytes, over the %d byte limit", httpaction.ErrAttachmentTooLarge, len(f.Content), MaxSaveBytes)
	}
	chat, err := a.chat(ctx)
	if err != nil {
		return "", err
	}
	filename := cleanFilename(f.Filename)
	mimeType := strings.TrimSpace(f.MimeType)
	if mimeType == "" {
		mimeType = attachment.GetMimeType(filepath.Ext(filename))
	}
	id := uuid.New().String()
	hash := sha256.Sum256(f.Content)
	fileHash := hex.EncodeToString(hash[:])
	now := time.Now().UTC()
	att := &db.Attachment{
		ID:             id,
		Filename:       filename,
		Size:           int64(len(f.Content)),
		MimeType:       mimeType,
		FileHash:       &fileHash,
		FilePath:       filepath.Join(chat.UserID, id, filename),
		AttachmentType: string(storedType(filename)),
		Content:        f.Content,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := Stamp(ctx, a.store, chat, att); err != nil {
		return "", err
	}
	if err := a.store.CreateAttachment(ctx, att); err != nil {
		return "", fmt.Errorf("store attachment %s: %w", filename, err)
	}
	return id, nil
}

// storedType is the type an upload of the same name would get
// (attachment.GetAttachmentType), so the row means what an uploaded file of
// that name means. A name no upload accepts (an archive, a spreadsheet, no
// extension) is a file reference with bytes: the one type no path renders or
// replays to a model as media (threads.toolAttachmentBlock skips it), so
// such a file is reachable only by its id, which is all Save promises.
func storedType(filename string) attachment.AttachmentType {
	if t := attachment.GetAttachmentType(filename); t != attachment.TypeUnsupported {
		return t
	}
	return attachment.TypeFileReference
}

// cleanFilename is the last element of a vendor-supplied name, so it cannot
// steer FilePath out of the attachment's own directory ("../x", "a/b").
func cleanFilename(name string) string {
	name = path.Base(strings.ReplaceAll(strings.TrimSpace(name), `\`, "/"))
	if name == "." || name == "/" || name == ".." || name == "" {
		return "attachment"
	}
	return name
}

// Org is the org stamped on an attachment ownerID makes in chat
// (attachments.org_id): the chat's org, once ownerID is verified a live
// member of it now. That is all the stamp means, the same as an upload's
// (handlers/attachment.uploadOrg): the owner was a member of the org when the
// attachment was stored. A chat's org is fixed at its creation and the chat
// outlives its owner's membership (a video job can finish after the owner was
// removed), so the chat row alone is never trusted.
//
// It fails closed to nil: a chat in no org, an owner who is not a member, a
// deployment with no orgs, a membership that cannot be checked (an outage, or
// a context authz was never wired on) and a credential bound to another org
// all stamp none, and an org-scoped read (store.GetAttachmentForUserInOrg,
// Readable) never takes such an attachment. Membership is the one every
// activity's context carries (authz.WithMembership, workersetup), else the
// process's.
func Org(ctx context.Context, ownerID string, chat *db.Chat) *string {
	if chat == nil || chat.OrgID == nil || *chat.OrgID == "" {
		return nil
	}
	org := *chat.OrgID
	if err := authz.OrgMemberDenial(ctx, ownerID, org); err != nil {
		logging.InfoContext(ctx, "[attachment] the owner is not verified a member of the chat's org; storing the attachment with no org",
			"user_id", ownerID, "org_id", org, "chat_id", chat.ID, "reason", err)
		return nil
	}
	return &org
}
