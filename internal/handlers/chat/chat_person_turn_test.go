// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	"github.com/reliant-labs/reliant/internal/chatselection"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// A person's send into a chat a trigger or an agent launched makes it
// attended from then on (org-provider-accounts §11.1, I2); nothing else does.
// In one started from the command line it is recorded too.
func TestRecordPersonTurn(t *testing.T) {
	person := auth.WithCredential(context.Background(), auth.CredentialSession)
	cli := auth.WithCredential(context.Background(), auth.CredentialAccessToken)
	triggered := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: string(core.TriggerEventKindSchedule), TriggerID: ptr.Of("t1")}
	sentByRun := db.WithMessageOrigin(context.Background(), db.MessageOrigin{ThreadID: "sender-run", Kind: core.AgentMessageKindRunMessage})
	spawned := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: string(core.TriggerEventKindAgentStartRun)}
	started := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: string(core.TriggerEventKindChatStart)}
	commandLine := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: string(core.TriggerEventKindCLIRun)}
	branch := &db.Chat{ID: "c1", UserID: "alice", Origin: core.ChatOriginUser}
	eventGone := &db.Chat{ID: "c1", UserID: "alice", Origin: core.ChatOriginAutomation}
	laterKind := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: "added.later", Origin: core.ChatOriginAutomation}
	runNow := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: string(core.TriggerEventKindManualRun)}
	builderTest := &db.Chat{ID: "c1", UserID: "alice", LaunchKind: string(core.TriggerEventKindBuilderTest)}

	for _, tc := range []struct {
		name   string
		ctx    context.Context
		sender string
		chat   *db.Chat
		want   bool
	}{
		{"the owner's send into a trigger's chat", person, "alice", triggered, true},
		{"the owner's send into an agent-started chat", person, "alice", spawned, true},
		{"the owner's send into a command-line chat", person, "alice", commandLine, true},
		{"the CLI login's into a command-line chat", cli, "alice", commandLine, false},
		{"a chat a person started needs no mark", person, "alice", started, false},
		{"a branch needs no mark", person, "alice", branch, false},
		{"Run now needs no mark", person, "alice", runNow, false},
		{"the builder's Run needs no mark", person, "alice", builderTest, false},
		{"the owner's send into an automation's chat whose launch event is gone", person, "alice", eventGone, true},
		{"the owner's send into a chat of a kind this build does not know", person, "alice", laterKind, true},
		{"a credential software can hold is not a person", cli, "alice", triggered, false},
		{"another run's message, sent as the owner, is not a person", sentByRun, "alice", triggered, false},
		{"a sender other than the owner is not the person whose accounts it spends", person, "bob", triggered, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &MockRepository{}
			var recorded []string
			repo.RecordChatPersonTurnFunc = func(_ context.Context, chatID, userID string) error {
				recorded = append(recorded, chatID+"/"+userID)
				return nil
			}
			require.NoError(t, (&Service{deps: Deps{Repo: repo, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo), Questions: &MockQuestions{}, Spawns: &MockSpawns{}, Selections: &chatselection.MockStore{}, Mailbox: &MockMailbox{}, AgentMessages: &MockAgentMessages{}, Messages: &MockMessages{}, ToolBlocks: &MockToolBlocks{}, Senders: &MockSenders{}}}).recordPersonTurn(tc.ctx, tc.sender, tc.chat))
			if tc.want {
				assert.Equal(t, []string{"c1/" + tc.sender}, recorded)
			} else {
				assert.Empty(t, recorded)
			}
		})
	}

	t.Run("a failed write fails the transaction that saves the message", func(t *testing.T) {
		repo := &MockRepository{RecordChatPersonTurnFunc: func(context.Context, string, string) error { return errors.New("db down") }}
		assert.Error(t, (&Service{deps: Deps{Repo: repo, Chats: chataccesstest.For(repo), Projects: projectaccesstest.For(repo), Questions: &MockQuestions{}, Spawns: &MockSpawns{}, Selections: &chatselection.MockStore{}, Mailbox: &MockMailbox{}, AgentMessages: &MockAgentMessages{}, Messages: &MockMessages{}, ToolBlocks: &MockToolBlocks{}, Senders: &MockSenders{}}}).recordPersonTurn(person, "alice", triggered))
	})
}

// launchByTrigger makes chatID the chat a schedule trigger's fire launched.
func launchByTrigger(t *testing.T, ctx context.Context, repo *db.TestDB, chatID string) {
	t.Helper()
	at := time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)
	triggerID := "trg-" + chatID
	require.NoError(t, triggertest.Create(ctx, repo, &core.Trigger{
		ID: triggerID, UserID: "test-user", ProjectID: mustChatProject(t, ctx, repo, chatID),
		Name: "nightly", Kind: core.TriggerKindSchedule, Enabled: true, Workflow: "builtin://agent",
		Config: []byte(`{"interval":"1h"}`), CreatedAt: at, UpdatedAt: at,
	}))
	created, err := rowreads.Of(repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: "evt-" + chatID, TriggerID: &triggerID, UserID: "test-user",
		Kind: core.TriggerEventKindSchedule, DedupeKey: "fire-" + chatID, OccurredAt: at,
		Payload: map[string]any{"trigger_name": "nightly"},
		Outcome: core.TriggerEventLaunched, ChatID: &chatID, CreatedAt: at,
	})
	require.NoError(t, err)
	require.True(t, created)
}

// An accepted send by the owner, signed in as a person, records their turn in
// the trigger's chat; the same send on a credential software can hold does
// not, nor does another run's message, which carries only the owner's id.
func TestSendMessage_PersonTurn(t *testing.T) {
	testkit.Slow(t, "a DB-backed chat handler test with many round trips to pgtest's Postgres")
	for _, tc := range []struct {
		name string
		cred auth.Credential
		want bool
	}{
		{name: "a person", cred: auth.CredentialSession, want: true},
		{name: "the CLI login", cred: auth.CredentialAccessToken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo, cleanup := db.SetupTestDB(t)
			t.Cleanup(cleanup)
			ctx, fx := setupAbsorbFixture(t, repo, "test-user", db.Completed())
			launchByTrigger(t, ctx, repo, fx.chatID)
			ctx = auth.WithCredential(ctx, tc.cred)
			temporal := &inputCapturingTemporalClient{
				absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: enums.WORKFLOW_EXECUTION_STATUS_COMPLETED},
			}
			service := &Service{deps: Deps{Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccesstest.For(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Questions: &MockQuestions{}, Spawns: &MockSpawns{}, Selections: &chatselection.MockStore{}, Messages: &MockMessages{}, ToolBlocks: &MockToolBlocks{}, Senders: &MockSenders{}, Temporal: temporal, Mailbox: &MockMailbox{}, AgentMessages: &MockAgentMessages{}}, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Questions: &MockQuestions{}, Temporal: temporal, Pause: nil})}

			_, err := service.SendMessage(ctx, sendMessageRequest(t, fx.chatID, "one more thing"))
			require.NoError(t, err)
			turn, err := store.ChatPersonTurnAt(ctx, repo.ORM(), fx.chatID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, turn != nil)
		})
	}
	// Only a run that is going accepts another run's message.
	t.Run("another run", func(t *testing.T) {
		sender := newWaitFixture(t, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
		f := newWaitFixtureIn(t, sender.repo, db.Active(), enums.WORKFLOW_EXECUTION_STATUS_RUNNING)
		launchByTrigger(t, f.ctx, f.repo, f.chatID)

		sendsMessage(t, asRunOf(sender)(f.ctx), f)

		assert.False(t, f.ownerTookATurn(t))
	})
}

// An automation's chat stays one when its launch event is gone, or is of a kind
// this build does not know: the chat's stored origin says so.
func TestSendMessage_AnAutomationsChatWithoutItsLaunchEvent(t *testing.T) {
	testkit.Slow(t, "several chats over pgtest's Postgres")
	holdOwnersSession(t)
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	// A later release's migration admits its new kind before this build is gone.
	_, err := repo.ORM().Exec(context.Background(), `ALTER TABLE trigger_events DROP CONSTRAINT trigger_events_kind_check`)
	require.NoError(t, err)
	for name, change := range map[string]string{
		"gone":            `DELETE FROM trigger_events WHERE chat_id = $1`,
		"an unknown kind": `UPDATE trigger_events SET kind = 'added.later' WHERE chat_id = $1`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newWaitFixtureIn(t, repo, db.Completed(), enums.WORKFLOW_EXECUTION_STATUS_COMPLETED)
			launchByTrigger(t, f.ctx, repo, f.chatID)
			_, err := repo.ORM().Exec(f.ctx, `UPDATE chats SET origin = 2 WHERE id = $1`, f.chatID)
			require.NoError(t, err)
			_, err = repo.ORM().Exec(f.ctx, change, f.chatID)
			require.NoError(t, err)

			sendsMessage(t, asCLILogin(f.ctx), f)
			assert.Equal(t, handedToRun{started: true, unattended: true}, handedByStart(t, f))

			chat, err := f.svc.getChatForUser(f.ctx, f.chatID, "test-user")
			require.NoError(t, err)
			alone, err := f.svc.automationAlone(f.ctx, chat)
			require.NoError(t, err)
			assert.True(t, alone)

			_, err = f.svc.SendMessage(asPerson(f.ctx), sendMessageRequest(t, f.chatID, "and this"))
			require.NoError(t, err)
			at, err := store.NewChatExtStore(repo.ORM()).ChatPersonTurnAt(f.ctx, f.chatID)
			require.NoError(t, err)
			assert.NotNil(t, at, "the owner's message is their turn here too")
		})
	}
}
