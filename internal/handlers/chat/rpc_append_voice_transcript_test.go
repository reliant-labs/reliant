// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"sync"
	"testing"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// runTouchRecorder is a Temporal client that records every way a handler
// could start, wake or signal a run. Any other SDK call panics (the embedded
// nil client.Client), so a transcript write that reached for a run some
// other way fails the test too.
type runTouchRecorder struct {
	client.Client
	mu      sync.Mutex
	touches []string
}

func (c *runTouchRecorder) record(what string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.touches = append(c.touches, what)
}

func (c *runTouchRecorder) ExecuteWorkflow(_ context.Context, options client.StartWorkflowOptions, _ interface{}, _ ...interface{}) (client.WorkflowRun, error) {
	c.record("start " + options.ID)
	return &fakeWorkflowRun{id: options.ID, runID: "run-" + options.ID}, nil
}

func (c *runTouchRecorder) SignalWorkflow(_ context.Context, workflowID, _ string, signalName string, _ interface{}) error {
	c.record("signal " + signalName + " " + workflowID)
	return nil
}

func (c *runTouchRecorder) SignalWithStartWorkflow(_ context.Context, workflowID, signalName string, _ interface{}, _ client.StartWorkflowOptions, _ interface{}, _ ...interface{}) (client.WorkflowRun, error) {
	c.record("signal-with-start " + signalName + " " + workflowID)
	return &fakeWorkflowRun{id: workflowID, runID: "run-" + workflowID}, nil
}

func (c *runTouchRecorder) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.touches...)
}

func voiceTranscriptService(t *testing.T, repo *db.TestDB) (*Service, *runTouchRecorder) {
	t.Helper()
	temporal := &runTouchRecorder{}
	return &Service{
		deps: Deps{
			Repo: catalogpintest.Repo(t, repo), Writer: testMessageWriter(repo), Projects: projectaccesstest.For(repo), Chats: chataccess.NewFromORM(repo.ORM()),
			Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()),
			TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Spawns: store.NewToolCallExtStore(repo.ORM()),
			Selections: store.NewChatSelectionExtStore(repo.ORM()), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: store.NewMessageContentBlockExtStore(repo.ORM()),
			Senders: store.NewThreadExtStore(repo.ORM()), Temporal: temporal,
			Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
			AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		},
		runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: store.NewQuestionExtStore(repo.ORM()), Temporal: temporal, Pause: nil, Waits: nil}),
	}, temporal
}

func voiceTurn(speaker reliantv1.VoiceSpeaker, text string, cut bool) *reliantv1.VoiceTranscriptTurn {
	return &reliantv1.VoiceTranscriptTurn{ClientTurnId: uuid.NewString(), Speaker: speaker, Text: text, Cut: cut}
}

func countRows(t *testing.T, repo *db.TestDB, query string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, repo.ORM().QueryRow(context.Background(), query, args...).Scan(&n))
	return n
}

// A voice call's turns are saved into the chat's root thread as TRANSCRIPT
// messages the person reads, and nothing else happens: the chat's run, live
// here, is not started, signalled or woken, and nothing is queued in its
// mailbox, so the chat's agent never answers them. Each saved turn publishes
// a chat update, which is what shows it live in an open chat.
func TestAppendVoiceTranscript_SavesTurnsWithoutTouchingTheRun(t *testing.T) {
	testkit.Slow(t, "runs ChatService against pgtest's Postgres")
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-user", db.Active())
	service, temporal := voiceTranscriptService(t, repo)

	person := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, "  Spawn a reviewer for the auth PR ", false)
	agent := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_AGENT, "Starting a reviewer for", true)
	resp, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(&reliantv1.AppendVoiceTranscriptRequest{
		ChatId: fx.chatID, Turns: []*reliantv1.VoiceTranscriptTurn{person, agent},
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{person.ClientTurnId, agent.ClientTurnId}, resp.Msg.MessageIds,
		"each turn's row is named by its client_turn_id, in request order")

	assert.Empty(t, temporal.all(), "a transcript write never starts, signals or wakes a run")
	assert.Zero(t, countRows(t, repo, "SELECT count(*) FROM agent_messages WHERE chat_id = $1", fx.chatID),
		"a transcript write queues nothing in a mailbox")
	assert.Equal(t, 2, countRows(t, repo, "SELECT count(*) FROM chat_updates WHERE chat_id = $1 AND entity_id IN ($2, $3)",
		fx.chatID, person.ClientTurnId, agent.ClientTurnId), "each saved turn publishes a chat update")

	listed, err := service.ListMessages(ctx, connect.NewRequest(&reliantv1.ListMessagesRequest{ChatId: fx.chatID}))
	require.NoError(t, err)
	byID := map[string]*reliantv1.Message{}
	for _, m := range listed.Msg.Messages {
		byID[m.Id] = m
	}
	require.Contains(t, byID, person.ClientTurnId)
	require.Contains(t, byID, agent.ClientTurnId)

	saidByPerson, saidByAgent := byID[person.ClientTurnId], byID[agent.ClientTurnId]
	assert.Equal(t, fx.rootThreadID, saidByPerson.Thread)
	assert.Equal(t, reliantv1.MessageRole_MESSAGE_ROLE_USER, saidByPerson.Role)
	assert.Equal(t, reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT, saidByPerson.GetDisplayStyle())
	assert.Equal(t, "Spawn a reviewer for the auth PR", saidByPerson.ContentBlocks[0].GetContent())
	assert.Equal(t, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, saidByAgent.Role)
	assert.Equal(t, reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT, saidByAgent.GetDisplayStyle())
	assert.Equal(t, "Starting a reviewer for —", saidByAgent.ContentBlocks[0].GetContent(),
		"a turn the person cut off reads as cut off")
	assert.Less(t, saidByPerson.Seq, saidByAgent.Seq, "turns are saved in spoken order")
}

// A flush retried after its response was lost saves nothing again: each turn
// answers with the row its first attempt wrote, and a batch that repeats some
// turns and adds others saves only the new ones.
func TestAppendVoiceTranscript_IsIdempotentPerTurn(t *testing.T) {
	testkit.Slow(t, "runs ChatService against pgtest's Postgres")
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-user", db.Active())
	service, _ := voiceTranscriptService(t, repo)

	first := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, "What's the status?", false)
	second := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_AGENT, "Two agents are running.", false)
	req := &reliantv1.AppendVoiceTranscriptRequest{ChatId: fx.chatID, Turns: []*reliantv1.VoiceTranscriptTurn{first, second}}

	_, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	countMessages := func() int {
		return countRows(t, repo, "SELECT count(*) FROM messages WHERE chat_id = $1", fx.chatID)
	}
	saved := countMessages()

	again, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(req))
	require.NoError(t, err)
	assert.Equal(t, []string{first.ClientTurnId, second.ClientTurnId}, again.Msg.MessageIds)
	assert.Equal(t, saved, countMessages(), "a repeat saves nothing again")

	third := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, "Thanks", false)
	mixed, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(&reliantv1.AppendVoiceTranscriptRequest{
		ChatId: fx.chatID, Turns: []*reliantv1.VoiceTranscriptTurn{second, third},
	}))
	require.NoError(t, err)
	assert.Equal(t, []string{second.ClientTurnId, third.ClientTurnId}, mixed.Msg.MessageIds)
	assert.Equal(t, saved+1, countMessages(), "only the new turn is saved")
}

// Only the chat's owner writes its transcript, only once the chat has a root
// thread, and a client_turn_id is never a handle on another message.
func TestAppendVoiceTranscript_Refusals(t *testing.T) {
	testkit.Slow(t, "runs ChatService against pgtest's Postgres")
	t.Parallel()

	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx, fx := setupAbsorbFixture(t, repo, "voice-owner", db.Active())
	_, other := setupAbsorbFixture(t, repo, "voice-owner", db.Active())
	service, _ := voiceTranscriptService(t, repo)
	append1 := func(ctx context.Context, chatID string, turn *reliantv1.VoiceTranscriptTurn) error {
		_, err := service.AppendVoiceTranscript(ctx, connect.NewRequest(&reliantv1.AppendVoiceTranscriptRequest{
			ChatId: chatID, Turns: []*reliantv1.VoiceTranscriptTurn{turn},
		}))
		return err
	}

	stranger := context.WithValue(context.Background(), auth.UserIDContextKey, "someone-else")
	err := append1(stranger, fx.chatID, voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, "hi", false))
	assert.True(t, svcerr.IsNotFound(err), "another user's chat is not found: %v", err)

	// A chat whose root run never started has no thread to write into.
	unstarted := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: unstarted, UserID: "voice-owner", Title: "Unstarted", ProjectID: projectOf(t, repo, fx.chatID),
		State: db.ChatStateIdle,
	}))
	err = append1(ctx, unstarted, voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, "hi", false))
	assert.True(t, svcerr.IsFailedPrecondition(err), "an unstarted chat is refused: %v", err)

	// A turn id already used in another chat, or for a message this chat did
	// not get from a transcript write, is refused the same way.
	turn := voiceTurn(reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, "hi", false)
	require.NoError(t, append1(ctx, other.chatID, turn))
	err = append1(ctx, fx.chatID, turn)
	assert.True(t, svcerr.IsAlreadyExists(err), "another chat's turn id is refused: %v", err)

	typed := seedAssistantTurn(t, ctx, repo, fx)
	err = append1(ctx, fx.chatID, &reliantv1.VoiceTranscriptTurn{ClientTurnId: typed, Speaker: reliantv1.VoiceSpeaker_VOICE_SPEAKER_PERSON, Text: "hi"})
	assert.True(t, svcerr.IsAlreadyExists(err), "a non-transcript message's id is refused: %v", err)
}

func projectOf(t *testing.T, repo *db.TestDB, chatID string) string {
	t.Helper()
	var projectID string
	require.NoError(t, repo.ORM().QueryRow(context.Background(), "SELECT project_id FROM chats WHERE id = $1", chatID).Scan(&projectID))
	return projectID
}
