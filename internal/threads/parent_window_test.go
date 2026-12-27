package threads

import (
	"context"
	"errors"
	"fmt"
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

// failingWindow answers the read of one context window with err.
type failingWindow struct {
	Repository
	id  string
	err error
}

func (r failingWindow) GetContextWindow(ctx context.Context, id string) (*db.ContextWindow, error) {
	if id == r.id {
		return nil, r.err
	}
	return r.Repository.GetContextWindow(ctx, id)
}

// A branch whose source chat was deleted goes on with its own messages, in
// every reader; a read of the source that merely failed is an error in all of
// them, never the shorter history.
func TestInheritedHistory_EndsWhereTheSourceChatWasDeleted(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	source, sourceCW := h.createThread(h.chatID, h.chatID)
	h.addMessageWithID(uuid.NewString(), h.chatID, source.ID, sourceCW.ID, 0, 1)
	branchChat := h.createChat("")
	branch, branchCW := h.forkThread(branchChat, branchChat, source.ID, 0, sourceCW.ID)
	first := h.addMessageWithID(uuid.NewString(), branchChat, branch.ID, branchCW.ID, 0, 1)
	h.addMessageWithID(uuid.NewString(), branchChat, branch.ID, branchCW.ID, 1, 2)
	// A branch of the branch reaches the deleted chat through a live one.
	secondChat := h.createChat("")
	second, _ := h.forkThread(secondChat, secondChat, branch.ID, 1, branchCW.ID)

	reads := func(repo Repository) map[string]func(thread string) (int, error) {
		svc := New(Deps{Repo: repo, Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil})
		return map[string]func(thread string) (int, error){
			"current":        func(id string) (int, error) { m, err := svc.LoadCurrentMessages(ctx, id); return len(m), err },
			"display":        func(id string) (int, error) { m, err := svc.LoadDisplayMessages(ctx, id); return len(m), err },
			"recent display": func(id string) (int, error) { m, err := svc.LoadRecentDisplayMessages(ctx, id, 50); return len(m), err },
			"page": func(id string) (int, error) {
				m, _, err := svc.LoadRecentMessagesBefore(ctx, id, 0, 50)
				return len(m), err
			},
			"count": func(id string) (int, error) { return svc.CountDisplayMessages(ctx, id) },
		}
	}
	expect := func(when string, want int) {
		for name, read := range reads(rowreads.WithRepo(h.repo)) {
			for _, thread := range []string{branch.ID, second.ID} {
				n, err := read(thread)
				require.NoError(t, err, "%s: %s", when, name)
				require.Equal(t, want, n, "%s: %s", when, name)
			}
		}
	}
	expect("before", 3)
	for _, fault := range []error{errors.New("connection reset by peer"), context.Canceled, context.DeadlineExceeded,
		fmt.Errorf("%w: %w", context.Canceled, svcerr.NotFound("context window"))} {
		for name, read := range reads(failingWindow{Repository: rowreads.WithRepo(h.repo), id: sourceCW.ID, err: fault}) {
			n, err := read(branch.ID)
			require.ErrorIs(t, err, fault, name)
			require.Zero(t, n, name)
		}
	}

	require.NoError(t, rowreads.Of(h.repo).DeleteChat(ctx, h.chatID))
	expect("after", 2)

	// Scrolling back ends at the branch's first message.
	svc := New(Deps{Repo: rowreads.WithRepo(h.repo), Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil})
	page, more, err := svc.LoadRecentMessagesBefore(ctx, branch.ID, 0, 1)
	require.NoError(t, err)
	require.True(t, more)
	page, more, err = svc.LoadRecentMessagesBefore(ctx, branch.ID, page[0].Seq, 1)
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, first.ID, page[0].ID)
	page, more, err = svc.LoadRecentMessagesBefore(ctx, branch.ID, first.Seq, 1)
	require.NoError(t, err)
	require.False(t, more)
	require.Empty(t, page)
}

// The window a compaction continues from is the same thread's: it missing is
// damage, not a deleted source chat.
func TestInheritedHistory_AThreadMissingItsOwnWindowIsAnError(t *testing.T) {
	t.Parallel()
	h := newTestHelper(t)
	defer h.Close()
	ctx := context.Background()
	thread, cw := h.createThread(h.chatID, h.chatID)
	summary := h.addMessageWithID(uuid.NewString(), h.chatID, thread.ID, cw.ID, 0, 1)
	h.compact(thread.ID, summary.ID)

	svc := New(Deps{Repo: failingWindow{Repository: rowreads.WithRepo(h.repo), id: cw.ID, err: svcerr.NotFound("context window")},
		Chats: nil, Messages: nil, Senders: nil, Signaler: nil, ToolCanceler: nil})
	_, err := svc.LoadDisplayMessages(ctx, thread.ID)
	require.True(t, svcerr.IsNotFound(err), "%v", err)
}
