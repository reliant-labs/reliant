package memories_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

func newThread(t *testing.T, f *viewertest.Fixture, chatID string, parent *string) string {
	t.Helper()
	id := uuid.NewString()
	_, err := f.Repo.ORM().Exec(context.Background(), `INSERT INTO threads (id, chat_id, parent_thread_id, origin, created_at) VALUES ($1, $2, $3, 'node', now())`, id, chatID, parent)
	require.NoError(t, err)
	return id
}

// A memory call that names a thread names one of its chat: the main thread or
// a sub-agent's. Any other is not found, and nothing is recorded under it.
func TestNamedThreadIsTheChatsOwn(t *testing.T) {
	f, svc := newWorld(t)
	chat := f.ChatID
	main := f.Transcript.ThreadID
	sub := newThread(t, f, chat, &main)
	remember := func(subject, thread string) (*pb.Memory, error) {
		res, err := svc.Remember(f.Owner, connect.NewRequest(&pb.RememberMemoryRequest{
			ChatId: chat, ThreadId: thread, Subject: subject, Body: subject, Kind: pb.MemoryKind_MEMORY_KIND_FACT,
		}))
		if err != nil {
			return nil, err
		}
		return res.Msg.GetMemory(), nil
	}
	fact, err := remember("Builds run on Postgres", "")
	require.NoError(t, err)
	revise := func(thread string) error {
		_, err := svc.Revise(f.Owner, connect.NewRequest(&pb.ReviseMemoryRequest{
			ChatId: chat, ThreadId: thread, Id: fact.GetId(), Action: pb.ReviseMemoryAction_REVISE_MEMORY_ACTION_CONFIRM,
		}))
		return err
	}
	recallFrom := func(ctx context.Context, thread string) error {
		_, err := svc.Recall(ctx, connect.NewRequest(&pb.RecallMemoriesRequest{ChatId: chat, ThreadId: thread, Query: "Postgres"}))
		return err
	}

	for name, thread := range map[string]string{"another chat's": newThread(t, f, f.PrivateChatID, nil), "no thread": uuid.NewString()} {
		_, err := remember("Under "+name, thread)
		require.Equal(t, connect.CodeNotFound, code(err), "remember, %s: %v", name, err)
		require.Equal(t, connect.CodeNotFound, code(revise(thread)), "revise, %s", name)
		require.Equal(t, connect.CodeNotFound, code(recallFrom(f.Owner, thread)), "recall, %s", name)
		var n int
		require.NoError(t, f.Repo.ORM().QueryRow(context.Background(), `SELECT (SELECT count(*) FROM memory_sources WHERE thread_id = $1)
			+ (SELECT count(*) FROM memory_uses WHERE thread_id = $1)`, thread).Scan(&n))
		require.Zero(t, n, name)
	}
	for _, thread := range []string{main, sub} {
		_, err := remember("From "+thread, thread)
		require.NoError(t, err)
		require.NoError(t, revise(thread))
		require.NoError(t, recallFrom(f.Owner, thread))
		require.NoError(t, recallFrom(f.Viewer, thread), "a viewer of the shared chat reads as its agent would")
	}

	// Someone who cannot read the chat is told nothing of its threads.
	real, made := recallFrom(f.Outsider, main), recallFrom(f.Outsider, uuid.NewString())
	require.Equal(t, connect.CodeNotFound, code(real))
	require.EqualError(t, made, real.Error())
}

// Consolidation activates a candidate that two distinct threads taught. A
// thread id that names no thread of the chat is not one of them.
func TestUnknownThreadsCorroborateNothing(t *testing.T) {
	f, svc := newWorld(t)
	db := f.Repo.ORM()
	thread := newThread(t, f, f.PrivateChatID, nil)
	remember := func(thread string) (string, error) {
		res, err := svc.Remember(f.Owner, connect.NewRequest(&pb.RememberMemoryRequest{
			ChatId: f.PrivateChatID, ThreadId: thread, Subject: "API database", Body: "The API runs Postgres 16", Kind: pb.MemoryKind_MEMORY_KIND_FACT,
		}))
		if err != nil {
			return "", err
		}
		return res.Msg.GetMemory().GetId(), nil
	}
	id, err := remember(thread)
	require.NoError(t, err)
	_, err = db.Exec(f.Owner, `UPDATE memory_items SET author_kind = 'consolidator', status = 'candidate', approved_by = NULL, approved_at = NULL WHERE id = $1`, id)
	require.NoError(t, err)
	mem, err := memory.New(memory.Deps{DB: db})
	require.NoError(t, err)
	activate := func() bool {
		scope, err := mem.ScopeFor(f.Owner, memory.ScopeRequest{ActorUserID: f.OwnerID, ChatID: f.PrivateChatID})
		require.NoError(t, err)
		ok, err := store.ActivateCorroboratedMemoryItem(f.Owner, db, scope, id, 2)
		require.NoError(t, err)
		return ok
	}

	_, err = remember(uuid.NewString())
	require.Equal(t, connect.CodeNotFound, code(err), "%v", err)
	require.False(t, activate(), "one thread taught it")

	again, err := remember(newThread(t, f, f.PrivateChatID, nil))
	require.NoError(t, err)
	require.Equal(t, id, again)
	require.True(t, activate(), "two threads of the chat taught it")
}
