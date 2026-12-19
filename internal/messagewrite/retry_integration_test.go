package messagewrite_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// raceOnce is the message rows with SaveMessageAtomic losing its first race:
// the attempt's rows land and then the insert reports a unique violation, as a
// seq taken by a concurrent writer does.
type raceOnce struct {
	messagewrite.Messages
	attempts int
}

func (r *raceOnce) SaveMessageAtomic(ctx context.Context, w store.AtomicMessageWrite) (*store.AtomicMessageResult, error) {
	r.attempts++
	res, err := r.Messages.SaveMessageAtomic(ctx, w)
	if err != nil {
		return nil, err
	}
	if r.attempts == 1 {
		return nil, &pgconn.PgError{Code: "23505", Message: "injected: duplicate key value violates unique constraint"}
	}
	return res, nil
}

type countChats struct{ n int }

func (c *countChats) PublishChat(string, int64, core.ChatUpdate) { c.n++ }

// SaveMessageAtomic's 23505 is retried: forge's RunTx retries only
// 40001/40P01 by itself, so its policy names store.RetryRacedInsert. The failed
// attempt's rows and publish roll back with it; only the retry's are visible
// or reach the hub.
func TestSaveMessageAtomicRetriesARacedInsert(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID := "messagewrite-atomic-retry-test"
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: "test-user", ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	o := repo.ORM()
	cwID := chatID + ":" + chatID + ":0"
	_, err = store.NewContextWindowExtStore(o).InsertContextWindow(ctx, &core.ContextWindow{ID: cwID, ThreadID: chatID, CreatedAt: now})
	require.NoError(t, err)

	rows := &raceOnce{Messages: store.NewMessageExtStore(o)}
	pub := &countChats{}
	svc, err := messagewrite.New(messagewrite.Deps{Tx: repo, Order: store.NewMessageOrderCounterExtStore(o), Messages: rows, Windows: store.NewContextWindowExtStore(o), Threads: store.NewThreadExtStore(o), Workflows: store.NewWorkflowExtStore(o), Blocks: store.NewMessageContentBlockExtStore(o), Attachments: store.NewAttachmentExtStore(o), Updates: chatupdates.NewFromORM(o, repo, nil), Publisher: pub})
	require.NoError(t, err)

	id := uuid.NewString()
	_, err = svc.SaveMessageAtomic(ctx, store.AtomicMessageWrite{
		MessageID: id, ChatID: chatID, ThreadID: chatID, ContextWindowID: cwID,
		Role: pb.MessageRole_MESSAGE_ROLE_ASSISTANT, CreatedAt: now,
		ChatUpdateData:   func(_, _, _ int64) (string, error) { return "{}", nil },
		ChatUpdateType:   pb.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE,
		ChatUpdateEntity: id,
	})
	require.NoError(t, err)
	require.Equal(t, 2, rows.attempts)
	require.Equal(t, 1, pub.n)
	msgs, err := rowreads.Of(repo).ListMessages(ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	updates, err := store.ChatUpdatesSince(ctx, o, chatID, 0, 100)
	require.NoError(t, err)
	require.Len(t, updates, 1)
}

// A failure after the update was appended rolls back that attempt's rows and
// callback: SaveMessageToThread's transaction retries a 40001, and only the
// successful attempt becomes visible or notifies the hub.
func TestRetryDiscardsFailedAttemptNotification(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().UTC()
	chatID := "messagewrite-retry-test"
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, UserID: "test-user", ProjectID: "test-project", CreatedAt: now, UpdatedAt: now, LastActive: now}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, CreatedAt: now})
	require.NoError(t, err)
	var notifications, attempts int
	repo.SetUpdatePublisher(dbtest.Publisher{Chat: func(string, int64, db.ChatUpdate) { notifications++ }})
	updates := &messagewrite.MockUpdates{CreateChatUpdateFunc: func(ctx context.Context, chatID string, typ pb.ChatUpdateType, id, data string) error {
		attempts++
		if err := chatupdates.Over(repo).CreateChatUpdate(ctx, chatID, typ, id, data); err != nil {
			return err
		}
		if attempts == 1 {
			return &pgconn.PgError{Code: "40001", Message: "injected retry"}
		}
		return nil
	}}
	o := repo.ORM()
	svc, err := messagewrite.New(messagewrite.Deps{Tx: repo, Order: store.NewMessageOrderCounterExtStore(o), Messages: store.NewMessageExtStore(o), Windows: store.NewContextWindowExtStore(o), Threads: store.NewThreadExtStore(o), Workflows: store.NewWorkflowExtStore(o), Blocks: store.NewMessageContentBlockExtStore(o), Attachments: store.NewAttachmentExtStore(o), Updates: updates})
	require.NoError(t, err)
	_, err = svc.SaveMessageToThread(ctx, chatID, chatID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "retry", nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	require.Equal(t, 1, notifications)
	rows, err := rowreads.Of(repo).ListMessages(ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)
	require.Len(t, rows, 1)
}
