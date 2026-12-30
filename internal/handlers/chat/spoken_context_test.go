// Copyright (c) 2026 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"golang.org/x/sync/errgroup"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
)

// What was said in a chat's voice calls reaches its agent with the next
// message that starts or continues its run (internal/spokencontext).

func say(t *testing.T, service *Service, ctx context.Context, chatID string, lines ...string) {
	t.Helper()
	req := &reliantv1.AppendVoiceTranscriptRequest{ChatId: chatID}
	for i, line := range lines {
		speaker := reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON
		if i%2 == 1 {
			speaker = reliantv1.VoiceSpeaker_VOICE_SPEAKER_AGENT
		}
		req.Turns = append(req.Turns, voiceTurn(speaker, line, false))
	}
	_, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(req))
	require.NoError(t, err)
}

// modelRow is one row of the chat a model reads: every one but TRANSCRIPT.
type modelRow struct {
	hidden bool
	text   string
}

func modelRows(t *testing.T, repo *db.TestDB, chatID string) []modelRow {
	t.Helper()
	ctx := context.Background()
	msgs, err := rowreads.Of(repo).ListMessages(ctx, chatID, db.MessageListOptions{})
	require.NoError(t, err)
	var out []modelRow
	for _, m := range msgs {
		if m.TranscriptOnly() {
			continue
		}
		blocks, err := rowreads.Of(repo).ListContentBlocks(ctx, m.ID)
		require.NoError(t, err)
		require.NotEmpty(t, blocks)
		require.NotNil(t, blocks[0].Content)
		out = append(out, modelRow{
			hidden: m.DisplayStyle != nil && *m.DisplayStyle == reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN,
			text:   *blocks[0].Content,
		})
	}
	return out
}

func spokenContextService(t *testing.T, repo *db.TestDB, status enums.WorkflowExecutionStatus) *Service {
	t.Helper()
	service, _ := voiceTranscriptService(t, repo)
	temporal := &absorbTestTemporalClient{exists: true, status: status}
	service.deps.Temporal = temporal
	service.runs = runs.New(runs.Deps{
		Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo),
		Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()),
		Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal,
		Pause: nil, Waits: nil,
	})
	return service
}

func TestSpokenContext_ComesOnceBeforeTheNextMessage(t *testing.T) {
	testkit.Slow(t, "runs ChatService against pgtest's Postgres")
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-user", db.Completed())
	service := spokenContextService(t, repo, enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)

	say(t, service, ctx, fx.chatID, "Is prod healthy?", "Yes, no alerts.")
	assert.Empty(t, modelRows(t, repo, fx.chatID), "a call that ended gives the agent nothing by itself")

	req := sendMessageRequest(t, fx.chatID, "write that up")
	id := uuid.NewString()
	req.Msg.ClientMessageId = &id
	_, err := service.SendMessage(ctx, req)
	require.NoError(t, err)
	rows := modelRows(t, repo, fx.chatID)
	require.Len(t, rows, 2)
	assert.True(t, rows[0].hidden, "the lines are on screen already: this copy is the model's alone")
	assert.Contains(t, rows[0].text, "User: Is prod healthy?\nVoice assistant: Yes, no alerts.\n")
	assert.Equal(t, modelRow{text: "write that up"}, rows[1], "the message follows its context directly")

	// The same send again, as a client retries a lost response.
	repeat := sendMessageRequest(t, fx.chatID, "write that up")
	repeat.Msg.ClientMessageId = &id
	_, err = service.SendMessage(ctx, repeat)
	require.NoError(t, err)
	assert.Equal(t, rows, modelRows(t, repo, fx.chatID), "a repeated send writes nothing again")

	_, err = service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "and send it"))
	require.NoError(t, err)
	after := modelRows(t, repo, fx.chatID)
	require.Len(t, after, 3, "nothing was said since: no context")
	assert.Equal(t, rows, after[:2], "history already sent to the model never changes")

	say(t, service, ctx, fx.chatID, "One more thing")
	_, err = service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "go"))
	require.NoError(t, err)
	after = modelRows(t, repo, fx.chatID)
	require.Len(t, after, 5)
	assert.Contains(t, after[3].text, "User: One more thing\n")
	assert.NotContains(t, after[3].text, "prod healthy", "a line is given once")
}

// A send with a note of its own and lines to hand over takes the thread's
// counters in the order a compaction does. Holding the message numbers while it
// waits for the context window's, it would deadlock with one.
func TestSpokenContext_ASendTakesTheCountersAsACompactionDoes(t *testing.T) {
	testkit.Slow(t, "runs ChatService against pgtest's Postgres")
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-user", db.Completed())
	service := spokenContextService(t, repo, enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	say(t, service, ctx, fx.chatID, "Is prod healthy?")

	req := sendMessageRequest(t, fx.chatID, "write that up")
	req.Msg.Messages = append([]*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, Content: "a note"}}, req.Msg.Messages...)
	const lock = `SELECT 1 FROM message_order_counters WHERE counter_kind = $1 AND scope_id = $2 FOR UPDATE`
	sent := make(chan error, 1)
	require.NoError(t, repo.RunTx(context.Background(), orm.ReadCommitted.WithMaxAttempts(1), func(tx context.Context) error {
		if _, err := repo.ORM().Exec(tx, lock, store.CounterContextWindow, fx.rootThreadID); err != nil {
			return err
		}
		go func() {
			_, err := service.SendMessage(ctx, req)
			sent <- err
		}()
		testkit.Eventually(t, "the send waits for the context window's counter", func() bool {
			var waiting int
			err := repo.ORM().QueryRow(context.Background(),
				`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
			return err == nil && waiting > 0
		})
		_, err := repo.ORM().Exec(tx, lock+` NOWAIT`, store.CounterOrdinal, fx.rootThreadID)
		return err
	}), "the waiting send holds no message number")
	require.NoError(t, <-sent)

	rows := modelRows(t, repo, fx.chatID)
	require.Len(t, rows, 3)
	assert.Equal(t, "a note", rows[0].text)
	assert.Contains(t, rows[1].text, "User: Is prod healthy?\n")
	assert.Equal(t, "write that up", rows[2].text)
}

// A message to a working agent waits in its mailbox, and the call's lines wait
// with it: writing them now could split a tool call from its result.
func TestSpokenContext_AQueuedMessageLeavesItForTheDrain(t *testing.T) {
	testkit.Slow(t, "runs ChatService against pgtest's Postgres")
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-user", db.Active())
	service := spokenContextService(t, repo, enums.WORKFLOW_EXECUTION_STATUS_RUNNING)

	say(t, service, ctx, fx.chatID, "Also check the docs")
	req := sendMessageRequest(t, fx.chatID, "hurry")
	req.Msg.WorkflowParams = nil // a live run would be asked for its inputs
	resp, err := service.SendMessage(ctx, req)
	require.NoError(t, err)
	require.True(t, resp.Msg.Queued)
	assert.Empty(t, modelRows(t, repo, fx.chatID))

	unread, err := store.TakeUnreadTranscript(ctx, repo.ORM(), fx.chatID, fx.rootThreadID, 10)
	require.NoError(t, err)
	require.NotNil(t, unread, "the lines are still there for the drain")
	assert.Equal(t, "Also check the docs", unread.Lines[0].Text)
}

func TestTakeUnreadTranscript(t *testing.T) {
	testkit.Slow(t, "races transactions against pgtest's Postgres")
	t.Parallel()
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-user", db.Completed())
	service, _ := voiceTranscriptService(t, repo)
	take := func(limit int) (lines []string, earlier int) {
		t.Helper()
		require.NoError(t, repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			unread, err := store.TakeUnreadTranscript(ctx, repo.ORM(), fx.chatID, fx.rootThreadID, limit)
			if err != nil || unread == nil {
				return err
			}
			earlier = unread.Earlier
			for _, l := range unread.Lines {
				lines = append(lines, l.Text)
			}
			return nil
		}))
		return lines, earlier
	}

	say(t, service, ctx, fx.chatID, "one", "two", "three")
	lines, earlier := take(2)
	assert.Equal(t, []string{"two", "three"}, lines, "the newest lines, oldest first")
	assert.Equal(t, 1, earlier)
	lines, _ = take(10)
	assert.Empty(t, lines, "a line the limit left out is not given later out of order")

	// A transaction that fails leaves the lines unread.
	say(t, service, ctx, fx.chatID, "four")
	require.Error(t, repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		unread, err := store.TakeUnreadTranscript(ctx, repo.ORM(), fx.chatID, fx.rootThreadID, 10)
		require.NoError(t, err)
		require.NotNil(t, unread)
		return fmt.Errorf("the message could not be saved")
	}))
	lines, _ = take(10)
	assert.Equal(t, []string{"four"}, lines)

	// Lines being written while others are taken: each is given exactly once.
	// A write that lost every one of its transaction's retries says so
	// (Aborted) and saved nothing; a caller repeats it under the same turn id,
	// as the app does.
	const writers, each = 4, 8
	var taken []string
	done := make(chan struct{})
	var g errgroup.Group
	for w := range writers {
		g.Go(func() error {
			for i := range each {
				turn := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, fmt.Sprintf("w%d-%d", w, i), false)
				for {
					_, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(&reliantv1.AppendVoiceTranscriptRequest{
						ChatId: fx.chatID, Turns: []*reliantv1.VoiceTranscriptTurn{turn},
					}))
					if err == nil {
						break
					}
					if svcerr.Code(err) != connect.CodeAborted {
						return err
					}
				}
			}
			return nil
		})
	}
	go func() { defer close(done); assert.NoError(t, g.Wait()) }()
	for writing := true; writing; {
		select {
		case <-done:
			writing = false
		default:
		}
		got, _ := take(1000)
		taken = append(taken, got...)
	}
	seen := map[string]int{}
	for _, line := range taken {
		seen[line]++
	}
	assert.Len(t, taken, writers*each, "given: %s", strings.Join(taken, " "))
	assert.Len(t, seen, writers*each, "none is given twice")
}
