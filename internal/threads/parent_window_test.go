package threads

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// chatReadCounter counts the chat reads of a walk.
type chatReadCounter struct {
	Repository
	chats int
}

func (r *chatReadCounter) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	r.chats++
	return r.Repository.GetChat(ctx, id)
}

// A branch reads the history it inherits while both chats have one owner.
// Every reader of that history answers with an error otherwise, a page of it
// included, and never with the branch's own messages alone.
func TestInheritedHistory_IsReadWithinOneOwner(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	source, sourceCW := h.createThread(h.chatID+"-main", h.chatID)
	h.addMessageWithTokens(h.chatID, source.ID, sourceCW.ID, 0, 1, 100, 0)
	h.addMessageWithID(uuid.NewString(), h.chatID, source.ID, sourceCW.ID, 1, 2)
	branchChat := h.createChat("")
	branch, branchCW := h.forkThread(branchChat, branchChat, source.ID, 1, sourceCW.ID)
	h.addMessageWithID(uuid.NewString(), branchChat, branch.ID, branchCW.ID, 0, 1)

	repo := &chatReadCounter{Repository: rowreads.WithRepo(h.repo)}
	svc := New(Deps{Repo: repo, Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil})
	reads := map[string]func(thread string) (int, error){
		"current": func(id string) (int, error) { m, err := svc.LoadCurrentMessages(ctx, id); return len(m), err },
		"display": func(id string) (int, error) { m, err := svc.LoadDisplayMessages(ctx, id); return len(m), err },
		"provenance": func(id string) (int, error) {
			m, err := svc.LoadDisplayMessagesWithProvenance(ctx, id)
			return len(m), err
		},
		"recent display": func(id string) (int, error) { m, err := svc.LoadRecentDisplayMessages(ctx, id, 50); return len(m), err },
		"page": func(id string) (int, error) {
			m, _, err := svc.LoadRecentMessagesBefore(ctx, id, 0, 50)
			return len(m), err
		},
		"count": func(id string) (int, error) { return svc.CountDisplayMessages(ctx, id) },
	}
	for name, read := range reads {
		repo.chats = 0
		n, err := read(branch.ID)
		require.NoError(t, err, name)
		require.Equal(t, 3, n, name)
		require.Equal(t, 2, repo.chats, "%s: both chats, once", name)
		repo.chats = 0
		_, err = read(source.ID)
		require.NoError(t, err, name)
		require.Zero(t, repo.chats, "%s: within one chat no chat is read", name)
	}
	tokens, err := svc.GetThreadTokenCount(ctx, branch.ID, nil)
	require.NoError(t, err)
	require.EqualValues(t, 100, tokens)
	usage, err := rowreads.Of(h.repo).GetContextUsage(ctx, branchChat, branch.ID)
	require.NoError(t, err)
	require.EqualValues(t, 100, usage.ThreadTokenCount)

	_, err = h.repo.ORM().Exec(ctx, `UPDATE chats SET user_id = 'someone-else' WHERE id = $1`, h.chatID)
	require.NoError(t, err)
	for name, read := range reads {
		n, err := read(branch.ID)
		require.True(t, svcerr.IsPermissionDenied(err), "%s: %v", name, err)
		require.Zero(t, n, name)
	}
	_, err = svc.GetThreadTokenCount(ctx, branch.ID, nil)
	require.True(t, svcerr.IsPermissionDenied(err), "%v", err)
	_, err = rowreads.Of(h.repo).GetContextUsage(ctx, branchChat, branch.ID)
	require.True(t, svcerr.IsPermissionDenied(err), "%v", err)
}

// A fork inside a chat reads no chat.
func TestInheritedHistory_WithinAChat(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	source, sourceCW := h.createThread(h.chatID+"-main", h.chatID)
	h.addMessageWithID(uuid.NewString(), h.chatID, source.ID, sourceCW.ID, 0, 1)
	fork, _ := h.forkThread(h.chatID+"-fork", h.chatID, source.ID, 0, sourceCW.ID)

	repo := &chatReadCounter{Repository: rowreads.WithRepo(h.repo)}
	msgs, err := New(Deps{Repo: repo, Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil}).LoadCurrentMessages(ctx, fork.ID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Zero(t, repo.chats)
}
