// Copyright (c) 2025 Reliant Labs

package chatattach_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
)

// fakeStore is chatattach.Store over maps.
type fakeStore struct {
	mu          sync.Mutex
	chats       map[string]*db.Chat
	attachments map[string]*db.Attachment
	getErr      error
	// runsErr fails the read of the chat's runs.
	runsErr error
	// namesErr fails the read of what a run of the chat may name.
	namesErr error
}

func newStore(chats ...*db.Chat) *fakeStore {
	s := &fakeStore{chats: map[string]*db.Chat{}, attachments: map[string]*db.Attachment{}}
	for _, c := range chats {
		s.chats[c.ID] = c
	}
	return s
}

func (s *fakeStore) ChatRunNamesEndUser(context.Context, string) (bool, error) {
	return false, s.runsErr
}

func (s *fakeStore) GetChat(_ context.Context, id string) (*db.Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chats[id], nil
}

func (s *fakeStore) GetAttachment(_ context.Context, id string) (*db.Attachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.getErr != nil {
		return nil, s.getErr
	}
	return s.attachments[id], nil
}

// GetAttachmentsForChat answers every row for every chat: which of them a run
// may name is store.GetAttachmentsForChat's, tested on a real database.
func (s *fakeStore) GetAttachmentsForChat(_ context.Context, _ string, ids []string) (map[string]*db.Attachment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.namesErr != nil {
		return nil, s.namesErr
	}
	found := map[string]*db.Attachment{}
	for _, id := range ids {
		if att := s.attachments[id]; att != nil {
			found[id] = att
		}
	}
	return found, nil
}

func (s *fakeStore) CreateAttachment(_ context.Context, a *db.Attachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.attachments[a.ID] = a
	return nil
}

func (s *fakeStore) put(a *db.Attachment) { s.attachments[a.ID] = a }

// members is an authz.Membership: member[user+"/"+org] is a live membership.
type members map[string]bool

func (m members) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m[userID+"/"+orgID], true, nil
}

func strp(s string) *string { return &s }

func TestForChatWithoutChatOrStoreIsNil(t *testing.T) {
	t.Parallel()
	assert.Nil(t, chatattach.ForChat(newStore(), ""), "no chat: no attachments here")
	assert.Nil(t, chatattach.ForChat(nil, "chat-1"), "no store: no attachments here")
}

// The chat's owner opens their own attachment; another user's id, a file
// reference with no bytes, and an id that does not exist are all the same
// not-found, so an id is never an oracle.
func TestOpenOnlyTheChatOwnersAttachmentWithBytes(t *testing.T) {
	t.Parallel()
	store := newStore(&db.Chat{ID: "chat-1", UserID: "alice"})
	store.put(&db.Attachment{ID: "mine", UserID: "alice", Filename: "q3.pdf", MimeType: "application/pdf", Content: []byte("%PDF-1")})
	store.put(&db.Attachment{ID: "bobs", UserID: "bob", Filename: "salary.pdf", MimeType: "application/pdf", Content: []byte("%PDF-2")})
	store.put(&db.Attachment{ID: "ref", UserID: "alice", Filename: "main.go", FilePath: "alice/main.go"})
	att := chatattach.ForChat(store, "chat-1")
	ctx := context.Background()

	f, err := att.Open(ctx, "mine", 0)
	require.NoError(t, err)
	assert.Equal(t, &httpaction.AttachmentFile{Filename: "q3.pdf", MimeType: "application/pdf", Content: []byte("%PDF-1")}, f)

	for _, id := range []string{"bobs", "ref", "missing", " "} {
		_, err := att.Open(ctx, id, 0)
		assert.ErrorIs(t, err, httpaction.ErrAttachmentNotFound, id)
	}
}

func TestOpenCapsByMaxBytes(t *testing.T) {
	t.Parallel()
	store := newStore(&db.Chat{ID: "chat-1", UserID: "alice"})
	store.put(&db.Attachment{ID: "big", UserID: "alice", Filename: "big.bin", Content: make([]byte, 11)})
	att := chatattach.ForChat(store, "chat-1")

	_, err := att.Open(context.Background(), "big", 10)
	assert.ErrorIs(t, err, httpaction.ErrAttachmentTooLarge)
	_, err = att.Open(context.Background(), "big", 11)
	assert.NoError(t, err, "exactly maxBytes fits")
	_, err = att.Open(context.Background(), "big", 0)
	assert.NoError(t, err, "maxBytes <= 0 is no cap")
}

// A chat whose owner is gone (or never existed) opens nothing, and a read
// failure is an error, not a not-found that would hide an outage.
func TestOpenWithoutOwnerOrOnReadFailure(t *testing.T) {
	t.Parallel()
	store := newStore()
	store.put(&db.Attachment{ID: "a", UserID: "alice", Content: []byte("x")})
	_, err := chatattach.ForChat(store, "gone").Open(context.Background(), "a", 0)
	assert.ErrorIs(t, err, httpaction.ErrAttachmentNotFound)

	broken := newStore(&db.Chat{ID: "chat-1", UserID: "alice"})
	broken.getErr = errors.New("db down")
	_, err = chatattach.ForChat(broken, "chat-1").Open(context.Background(), "a", 0)
	require.Error(t, err)
	assert.NotErrorIs(t, err, httpaction.ErrAttachmentNotFound)
}

// In an org's chat only an attachment stamped with that org opens, and only
// while the owner is a live member: one from another org, or stamped with
// none, stays put. A personal chat opens only the owner's attachments of no
// org.
func TestOpenInAnOrgChatTakesOnlyThatOrgsAttachments(t *testing.T) {
	t.Parallel()
	store := newStore(
		&db.Chat{ID: "org-chat", UserID: "alice", OrgID: strp("acme")},
		&db.Chat{ID: "personal", UserID: "alice"},
	)
	store.put(&db.Attachment{ID: "acme", UserID: "alice", OrgID: strp("acme"), Content: []byte("a")})
	store.put(&db.Attachment{ID: "globex", UserID: "alice", OrgID: strp("globex"), Content: []byte("g")})
	store.put(&db.Attachment{ID: "none", UserID: "alice", Content: []byte("n")})
	member := authz.WithMembership(context.Background(), members{"alice/acme": true, "alice/globex": true})

	org := chatattach.ForChat(store, "org-chat")
	_, err := org.Open(member, "acme", 0)
	assert.NoError(t, err)
	for _, id := range []string{"globex", "none"} {
		_, err := org.Open(member, id, 0)
		assert.ErrorIs(t, err, httpaction.ErrAttachmentNotFound, id)
	}

	left := authz.WithMembership(context.Background(), members{})
	_, err = org.Open(left, "acme", 0)
	assert.ErrorIs(t, err, httpaction.ErrAttachmentNotFound, "an owner no longer in the org reads none of its files")

	personal := chatattach.ForChat(store, "personal")
	_, err = personal.Open(member, "none", 0)
	assert.NoError(t, err)
	for _, id := range []string{"acme", "globex"} {
		_, err := personal.Open(member, id, 0)
		assert.ErrorIs(t, err, httpaction.ErrAttachmentNotFound, "a personal chat never sends an org's file: %s", id)
	}
}

// Save stores a row owned by the chat's owner, stamped with the chat's org,
// with its hash and size, and the id it returns opens in the same chat.
func TestSaveStampsOwnerOrgAndOpensAgain(t *testing.T) {
	t.Parallel()
	store := newStore(&db.Chat{ID: "chat-1", UserID: "alice", OrgID: strp("acme")})
	ctx := authz.WithMembership(context.Background(), members{"alice/acme": true})
	att := chatattach.ForChat(store, "chat-1")
	content := []byte("%PDF-1.7 invoice")

	id, err := att.Save(ctx, httpaction.AttachmentFile{Filename: "../../invoice.pdf", Content: content})
	require.NoError(t, err)
	row := store.attachments[id]
	require.NotNil(t, row)
	sum := sha256.Sum256(content)
	assert.Equal(t, "alice", row.UserID)
	assert.Equal(t, strp("acme"), row.OrgID)
	assert.Equal(t, int64(len(content)), row.Size)
	assert.Equal(t, hex.EncodeToString(sum[:]), *row.FileHash)
	assert.Equal(t, "invoice.pdf", row.Filename, "a vendor's name cannot climb out of the attachment's directory")
	assert.Equal(t, "alice/"+id+"/invoice.pdf", row.FilePath)
	assert.Equal(t, "application/pdf", row.MimeType, "an empty MIME type comes from the extension")
	assert.Equal(t, string(attachment.TypeDocument), row.AttachmentType, "typed as an upload of the same name")

	f, err := att.Open(ctx, id, 0)
	require.NoError(t, err)
	assert.Equal(t, content, f.Content)
}

func TestSaveTypesAFileNoUploadAcceptsAsAReference(t *testing.T) {
	t.Parallel()
	store := newStore(&db.Chat{ID: "chat-1", UserID: "alice"})
	id, err := chatattach.ForChat(store, "chat-1").Save(context.Background(),
		httpaction.AttachmentFile{Filename: "data.zip", MimeType: "application/zip", Content: []byte("PK")})
	require.NoError(t, err)
	assert.Equal(t, string(attachment.TypeFileReference), store.attachments[id].AttachmentType)
	assert.Equal(t, "application/zip", store.attachments[id].MimeType)
}

func TestSaveRefusesEmptyOversizedAndOwnerless(t *testing.T) {
	t.Parallel()
	store := newStore(&db.Chat{ID: "chat-1", UserID: "alice"})
	att := chatattach.ForChat(store, "chat-1")

	_, err := att.Save(context.Background(), httpaction.AttachmentFile{Filename: "empty.txt"})
	require.Error(t, err)
	_, err = att.Save(context.Background(), httpaction.AttachmentFile{Filename: "huge.bin", Content: make([]byte, chatattach.MaxSaveBytes+1)})
	assert.ErrorIs(t, err, httpaction.ErrAttachmentTooLarge)
	_, err = chatattach.ForChat(store, "gone").Save(context.Background(), httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("a")})
	require.Error(t, err)
	assert.True(t, strings.Contains(err.Error(), "owner"), err.Error())
	assert.Empty(t, store.attachments, "nothing refused is stored")
}

// UsableInChat decides which attachments a message may put in front of a
// chat's model: the owner's own, stamped with no org or with the chat's. It
// is looser than Readable on two counts, both pinned here: an unstamped row
// stays usable in an org chat, and a file reference with no bytes counts.
func TestUsableInChatIsTheOwnersOwnInTheChatsOrgOrNone(t *testing.T) {
	t.Parallel()

	acme, other := "acme", "other"
	inAcme := &db.Chat{ID: "c", UserID: "alice", OrgID: &acme}
	personal := &db.Chat{ID: "c", UserID: "alice"}
	att := func(owner string, org *string) *db.Attachment {
		return &db.Attachment{ID: "a", UserID: owner, OrgID: org, Content: []byte("x")}
	}
	// alice is a live member of both orgs: what keeps an "other" file out
	// of an acme chat is the chat's org, not her membership.
	ctx := authz.WithMembership(context.Background(), members{"alice/acme": true, "alice/other": true})
	for _, tc := range []struct {
		name string
		chat *db.Chat
		att  *db.Attachment
		want bool
	}{
		{"own, the chat's org", inAcme, att("alice", &acme), true},
		{"own, unstamped, in an org chat", inAcme, att("alice", nil), true},
		{"own, unstamped, in a personal chat", personal, att("alice", nil), true},
		{"own file reference, no bytes", personal, &db.Attachment{ID: "a", UserID: "alice"}, true},
		{"own, another org", inAcme, att("alice", &other), false},
		{"own, an org's, in a personal chat", personal, att("alice", &acme), false},
		{"another user's", inAcme, att("bob", &acme), false},
		{"another user's, unstamped", personal, att("bob", nil), false},
		{"no attachment", inAcme, nil, false},
		{"no chat", nil, att("alice", nil), false},
		{"an ownerless chat", &db.Chat{ID: "c"}, att("", nil), false},
	} {
		assert.Equal(t, tc.want, chatattach.UsableInChat(ctx, tc.chat, tc.att), tc.name)
	}

	left := authz.WithMembership(context.Background(), members{})
	assert.False(t, chatattach.UsableInChat(left, inAcme, att("alice", &acme)),
		"an owner who left the org no longer uses its attachments")
}

// Nothing is stored when the chat's runs cannot be asked whom they were
// started for.
func TestSaveStoresNothingWhenTheChatsRunsCannotBeRead(t *testing.T) {
	store := newStore(&db.Chat{ID: "chat-1", UserID: "user-1"})
	store.runsErr = errors.New("connection reset")

	_, err := chatattach.ForChat(store, "chat-1").Save(context.Background(), httpaction.AttachmentFile{Filename: "a.txt", Content: []byte("a")})

	require.ErrorIs(t, err, store.runsErr)
	assert.ErrorContains(t, err, "so it is not stored")
	assert.Empty(t, store.attachments)
}

// A read that fails refuses the file with an error to try again, never with
// "no such attachment".
func TestMarkedChatOpenThatCannotBeReadIsAnError(t *testing.T) {
	t.Parallel()
	store := newStore(&db.Chat{ID: "chat-1", UserID: "alice"})
	store.put(&db.Attachment{ID: "a", UserID: "alice", Filename: "a.txt", Content: []byte("a")})
	store.namesErr = errors.New("database is down")

	_, err := chatattach.ForChat(store, "chat-1").Open(context.Background(), "a", 0)

	require.ErrorIs(t, err, store.namesErr)
	assert.NotErrorIs(t, err, httpaction.ErrAttachmentNotFound)
	for layer := err; layer != nil; layer = errors.Unwrap(layer) {
		assert.NotContains(t, layer.Error(), "database is down", "the step is not told what the database said")
	}
}
