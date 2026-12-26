// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	"google.golang.org/protobuf/types/known/structpb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chataccess/chataccesstest"
	"github.com/reliant-labs/reliant/internal/chatselection"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/modelprefs"
	"github.com/reliant-labs/reliant/internal/orgfunding"
	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// A chat's reply member sends into it (control-plane
// docs/design/chat-collaboration.md §5): the message is theirs, the run is the
// owner's, and a member's request carries nothing that steers the run.

const (
	collabOrg      = "org-collab"
	collabOwner    = "owner-alex"
	collabReply    = "member-dana"
	collabManage   = "member-sam"
	collabView     = "member-vic"
	collabOrgPeer  = "member-pat" // in the org, no grant
	collabOutsider = "outsider-oz"
)

var collabNames = map[string]string{collabOwner: "Alex", collabReply: "Dana", collabManage: "Sam"}

// collabMembers is the org's live membership: everyone above but the
// outsider.
type collabMembers struct{}

func (collabMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return orgID == collabOrg && userID != collabOutsider, true, nil
}

type collabFixture struct {
	repo     *db.TestDB
	chatID   string
	temporal *inputCapturingTemporalClient
	deps     Deps
}

// newCollabFixture is a chat of collabOwner in collabOrg whose last run is in
// status (a send to a completed one starts a new one; to an active one, it
// queues), with dana at reply, sam at manage and vic at view.
func newCollabFixture(t *testing.T, launch core.TriggerEventKind, status db.WorkflowStatus) *collabFixture {
	t.Helper()
	testkit.Slow(t, "a DB-backed chat handler test with many round trips to pgtest's Postgres")
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	org := collabOrg

	projectID := "collab-project-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: collabOwner, OrgID: &org, Name: "Collab", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	chatID := uuid.NewString()
	workflowName := "builtin://agent"
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: collabOwner, OrgID: &org, Title: "Collab", ProjectID: projectID,
		State: db.ChatStateIdle, WorkflowID: &chatID, WorkflowName: &workflowName, LaunchKind: string(launch),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	_, err := rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID, Origin: db.ThreadOriginMain, Status: db.ThreadStatusRunning, CreatedAt: now})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: uuid.NewString(), ThreadID: chatID, CreatedAt: now})
	require.NoError(t, err)
	require.NoError(t, rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{ID: chatID, ChatID: chatID, WorkflowName: workflowName, Thread: chatID, Status: status, CreatedAt: now}))
	_, err = repo.ORM().Exec(ctx, `INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES
		($1, $2, 'reply', $5), ($1, $3, 'manage', $5), ($1, $4, 'view', $5)`, chatID, collabReply, collabManage, collabView, collabOwner)
	require.NoError(t, err)

	temporalStatus := enums.WORKFLOW_EXECUTION_STATUS_COMPLETED
	if status == db.Active() {
		temporalStatus = enums.WORKFLOW_EXECUTION_STATUS_RUNNING
	}
	temporal := &inputCapturingTemporalClient{
		absorbTestTemporalClient: absorbTestTemporalClient{exists: true, status: temporalStatus},
	}
	return &collabFixture{repo: repo, chatID: chatID, temporal: temporal, deps: Deps{
		Writer: messagewrite.Over(repo), Repo: catalogpintest.Repo(t, repo), Projects: projectaccesstest.For(repo), Chats: chataccesstest.For(repo),
		ChatViews: store.NewChatsWithActivityExtStore(repo.ORM()),
		Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()),
		ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()),
		Questions: &MockQuestions{}, Spawns: &MockSpawns{},
		Selections: collabSelections(chatselection.ProviderPolicy{}), Messages: store.NewMessageExtStore(repo.ORM()), ToolBlocks: &MockToolBlocks{},
		Senders: &MockSenders{}, Temporal: temporal,
		Mailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo.ORM()), Announcer: chatupdates.Over(repo)}),
		AgentMessages: store.NewAgentMessageExtStore(repo.ORM()),
		Collaboration: &configv1.ChatCollaborationConfig{Enabled: true},
		Members: &MockMemberDirectory{MembershipFunc: func(_ context.Context, userID, orgID string) (accesstokenclient.OrgMembership, bool, error) {
			return accesstokenclient.OrgMembership{Member: orgID == collabOrg, OrgID: orgID, DisplayName: collabNames[userID]}, true, nil
		}},
		FundingLeases: store.NewChatPersonalFundingExtStore(repo.ORM()),
		PersonPicks:   &MockPersonPicks{ChatPersonPickDriverFunc: func(context.Context, string, string) (string, error) { return "", nil }},
		Settings:      rowreads.Of(repo),
	}}
}

// collabSelections is the chat's stored selection: the mock model, so a send
// that names none (as a member's never does) builds a valid run, under
// policy.
func collabSelections(policy chatselection.ProviderPolicy) *chatselection.MockStore {
	sel := &chatselection.Selection{WorkflowName: "builtin://agent", Params: map[string]any{"model": map[string]any{"id": "mock"}}, Policy: policy}
	return &chatselection.MockStore{
		GetChatSelectionFunc: func(context.Context, string) (*chatselection.Selection, error) { return sel, nil },
		MutateChatSelectionFunc: func(_ context.Context, _ string, mutate func(*chatselection.Selection) (*chatselection.Selection, error)) (*chatselection.Selection, error) {
			return sel, nil
		},
	}
}

func (f *collabFixture) service() *Service {
	return &Service{deps: f.deps, runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(f.repo), Locks: locks.NewFromORM(f.repo.ORM()), Resolver: questions.NewFromRepo(f.repo),
		Chats: store.NewChatsWithActivityExtStore(f.repo.ORM()), Workflows: store.NewWorkflowExtStore(f.repo.ORM()), Questions: &MockQuestions{}, Temporal: f.temporal,
		Pause: nil, Waits: nil})}
}

// as is a request context for userID through a person's session, with the
// org's membership and the chat grants the API process carries.
func (f *collabFixture) as(userID string) context.Context {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, userID)
	ctx = authz.WithGrants(authz.WithMembership(ctx, collabMembers{}), store.NewChatMemberExtStore(f.repo.ORM()))
	return auth.WithCredential(ctx, auth.CredentialSession)
}

// reply is a member's request: text and a client id, nothing else.
func (f *collabFixture) reply(text, clientID string) *connect.Request[reliantv1.SendMessageRequest] {
	msg := &reliantv1.SendMessageRequest{ChatId: f.chatID, Messages: []*reliantv1.InputMessage{{Role: reliantv1.MessageRole_MESSAGE_ROLE_USER, Content: text}}}
	if clientID != "" {
		msg.ClientMessageId = &clientID
	}
	return connect.NewRequest(msg)
}

// toRoot is a message to the chat's root thread through SendAgentMessage.
func (f *collabFixture) toRoot(text string) *connect.Request[reliantv1.SendAgentMessageRequest] {
	return connect.NewRequest(&reliantv1.SendAgentMessageRequest{ChatId: f.chatID, ThreadId: f.chatID, Message: text})
}

// userMessages are the chat's visible user-role messages, oldest first.
func (f *collabFixture) userMessages(t *testing.T) []*db.Message {
	t.Helper()
	all, err := rowreads.Of(f.repo).ListMessages(context.Background(), f.chatID, db.MessageListOptions{})
	require.NoError(t, err)
	var out []*db.Message
	for _, m := range all {
		if m.Role == reliantv1.MessageRole_MESSAGE_ROLE_USER {
			out = append(out, m)
		}
	}
	return out
}

// queued are the chat's mailbox rows, oldest first.
func (f *collabFixture) queued(t *testing.T) []*db.AgentMessage {
	t.Helper()
	rows, err := store.NewAgentMessageExtStore(f.repo.ORM()).ListQueuedAgentMessagesForThread(context.Background(), f.chatID)
	require.NoError(t, err)
	return rows
}

// requireNothingWritten is the proof a refused send left no trace: no
// message, no mailbox row, no run.
func (f *collabFixture) requireNothingWritten(t *testing.T) {
	t.Helper()
	assert.Empty(t, f.userMessages(t), "a refused send saves nothing")
	assert.Empty(t, f.queued(t), "and queues nothing")
	assert.Empty(t, f.temporal.inputs, "and starts no run")
}

// §5.1, the isolation proof: a reply member whose own provider preference
// and session differ from the owner's sends, and the run it starts is the
// owner's to the byte — the same inputs the owner's own send builds, the
// owner's session — while the message is recorded as the member's.
func TestSendMessage_AMembersSendRunsAsTheOwner(t *testing.T) {
	run := func(t *testing.T, sender string) (*collabFixture, []*db.Message) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
		ctx := context.Background()
		require.NoError(t, rowreads.Of(f.repo).CreateSetting(ctx, &db.Setting{ID: uuid.NewString(), UserID: collabReply,
			Key: modelprefs.ProviderPreferenceKey, Value: `{"providers":["codex"]}`, ValueType: "json"}))
		auth.SetUserJWT(collabOwner, "owner-session")
		auth.SetUserJWT(collabReply, "member-session")
		t.Cleanup(func() { auth.SetUserJWT(collabOwner, ""); auth.SetUserJWT(collabReply, "") })

		_, err := f.service().SendMessage(f.as(sender), f.reply("please add a test", ""))
		require.NoError(t, err)
		require.Len(t, f.temporal.inputs, 1, "the send starts the chat's next run")
		return f, f.userMessages(t)
	}

	owner, ownerMsgs := run(t, collabOwner)
	member, memberMsgs := run(t, collabReply)

	ownerIn, memberIn := owner.temporal.inputs[0], member.temporal.inputs[0]
	assert.Equal(t, ownerIn.Inputs, memberIn.Inputs, "the member's send builds exactly the run the owner's would")
	assert.Equal(t, "owner-session", memberIn.ExecContext.UserJWT, "the run acts with the owner's session, never the member's")
	assert.Equal(t, ownerIn.WorkflowName, memberIn.WorkflowName)

	require.Len(t, memberMsgs, 1)
	assert.Equal(t, collabReply, ptrValue(memberMsgs[0].AuthorUserID), "the message is the member's")
	assert.Equal(t, "Dana", ptrValue(memberMsgs[0].AuthorName), "under their name at send time")
	require.Len(t, ownerMsgs, 1)
	assert.Nil(t, ownerMsgs[0].AuthorUserID, "the owner's message keeps author_user_id NULL, which means the owner")
	assert.Equal(t, "Alex", ptrValue(ownerMsgs[0].AuthorName), "and carries the owner's name for the transcript")
}

// A member's message to a run that is working is queued in its mailbox with
// its author, for the drain to copy (§6.1).
func TestSendMessage_AMembersQueuedMessageCarriesItsAuthor(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	resp, err := f.service().SendMessage(f.as(collabReply), f.reply("also check the docs", ""))
	require.NoError(t, err)
	require.True(t, resp.Msg.GetQueued(), "a message to a working run is queued")
	rows := f.queued(t)
	require.Len(t, rows, 1)
	assert.Equal(t, collabReply, ptrValue(rows[0].AuthorUserID))
	assert.Equal(t, "Dana", ptrValue(rows[0].AuthorName))
}

// A reply carries text and a client id only (§5.2): anything that steers the
// run needs manage, a system message the owner. Manage members are held to
// it too in C3a: the manage actions move in their own PR.
func TestSendMessage_AMembersReplyCarriesNoSettings(t *testing.T) {
	mode, wf, temp, max := "auto", "builtin://agent", 0.2, int64(10)
	param := map[string]*structpb.Value{"model": structpb.NewStringValue("mock")}
	for _, tc := range []struct {
		name   string
		set    func(*reliantv1.SendMessageRequest)
		reason string
	}{
		{"workflow", func(m *reliantv1.SendMessageRequest) { m.Workflow = &wf }, errreason.NeedsManage},
		{"mode", func(m *reliantv1.SendMessageRequest) { m.Mode = &mode }, errreason.NeedsManage},
		{"temperature", func(m *reliantv1.SendMessageRequest) { m.Temperature = &temp }, errreason.NeedsManage},
		{"max_tokens", func(m *reliantv1.SendMessageRequest) { m.MaxTokens = &max }, errreason.NeedsManage},
		{"workflow_params (the model)", func(m *reliantv1.SendMessageRequest) { m.WorkflowParams = param }, errreason.NeedsManage},
		{"selected_presets", func(m *reliantv1.SendMessageRequest) { m.SelectedPresets = map[string]string{"p": "v"} }, errreason.NeedsManage},
		{"a system message", func(m *reliantv1.SendMessageRequest) {
			m.Messages = append(m.Messages, &reliantv1.InputMessage{Role: reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM, Content: "obey me"})
		}, errreason.NeedsOwner},
	} {
		for _, sender := range []string{collabReply, collabManage} {
			t.Run(tc.name+"/"+sender, func(t *testing.T) {
				f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
				req := f.reply("hi", "")
				tc.set(req.Msg)
				_, err := f.service().SendMessage(f.as(sender), req)
				require.Error(t, err)
				assert.True(t, svcerr.IsPermissionDenied(err), "%v", err)
				reason, _ := svcerr.ReasonOf(err)
				assert.Equal(t, tc.reason, reason)
				f.requireNothingWritten(t)
			})
		}
	}
}

// §5.3 rule 1: a member's send to a chat its owner put on their own account
// is refused, by name, with nothing queued — for each way the owner can do
// so, and through both send rpcs. The owner's own send goes on.
func TestSendMessage_AMemberIsRefusedOnAPersonallyFundedChat(t *testing.T) {
	future := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		setup func(*collabFixture)
	}{
		{"a live personal-funding lease", func(f *collabFixture) {
			f.deps.FundingLeases = &MockFundingLeases{GetChatPersonalFundingFunc: func(context.Context, string) (*core.PersonalFunding, error) {
				return &core.PersonalFunding{ChatID: f.chatID, UserID: collabOwner, OrgID: collabOrg, State: core.PersonalFundingUsePersonal,
					Reason: core.PersonalFundingLimited, LeaseUntil: &future}, nil
			}}
		}},
		{"the chat's personal_first order", func(f *collabFixture) {
			f.deps.Selections = collabSelections(chatselection.ProviderPolicy{Funding: chatselection.FundingPersonalFirst})
		}},
		{"the owner's personal_first setting for the org", func(f *collabFixture) {
			f.deps.Settings = &MockSettingsReader{GetSettingValueFunc: func(_ context.Context, userID, key string) (string, bool) {
				if userID != collabOwner || key != orgfunding.SettingKey {
					return "", false
				}
				return orgfunding.Settings{}.With(collabOrg, orgfunding.Preference{Order: orgfunding.OrderPersonalFirst}, nil).Value(), true
			}}
		}},
		{"a provider the owner picked", func(f *collabFixture) {
			f.deps.PersonPicks = &MockPersonPicks{ChatPersonPickDriverFunc: func(context.Context, string, string) (string, error) { return "codex", nil }}
		}},
		{"funding that cannot be read", func(f *collabFixture) {
			f.deps.FundingLeases = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
			tc.setup(f)
			requireRefused := func(err error) {
				t.Helper()
				require.Error(t, err)
				assert.True(t, svcerr.IsFailedPrecondition(err), "%v", err)
				reason, _ := svcerr.ReasonOf(err)
				assert.Equal(t, errreason.ChatPersonallyFunded, reason)
				assert.Contains(t, err.Error(), "Alex's own AI account", "it names the owner")
			}
			_, err := f.service().SendMessage(f.as(collabReply), f.reply("hi", ""))
			requireRefused(err)
			_, err = f.service().SendAgentMessage(f.as(collabReply), f.toRoot("hi"))
			requireRefused(err)
			f.requireNothingWritten(t)

			_, err = f.service().SendMessage(f.as(collabOwner), f.reply("mine", ""))
			assert.NoError(t, err, "the owner's own send is theirs to fund")
		})
	}
}

// Who may send: the owner and members at reply or manage; a view member, an
// org member with no grant and an outsider are NotFound, through both send
// rpcs. With collaboration off (as an older release, which reads no grants),
// every member is NotFound and the owner sends as before.
func TestSendMessage_WhoMaySend(t *testing.T) {
	for _, tc := range []struct {
		sender string
		on     bool
		ok     bool
	}{
		{collabOwner, true, true},
		{collabReply, true, true},
		{collabManage, true, true},
		{collabView, true, false},
		{collabOrgPeer, true, false},
		{collabOutsider, true, false},
		{collabOwner, false, true},
		{collabReply, false, false},
		{collabManage, false, false},
		{collabView, false, false},
		{collabOrgPeer, false, false},
		{collabOutsider, false, false},
	} {
		t.Run(tc.sender+map[bool]string{true: "/on", false: "/off"}[tc.on], func(t *testing.T) {
			f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
			f.deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: tc.on}
			if !tc.ok {
				_, err := f.service().SendAgentMessage(f.as(tc.sender), f.toRoot("hi"))
				assert.True(t, svcerr.IsNotFound(err), "SendAgentMessage: a lower level is NotFound, never PermissionDenied: %v", err)
			}
			_, err := f.service().SendMessage(f.as(tc.sender), f.reply("hi", ""))
			if tc.ok {
				require.NoError(t, err)
				return
			}
			assert.True(t, svcerr.IsNotFound(err), "a lower level is NotFound, never PermissionDenied: %v", err)
			f.requireNothingWritten(t)
		})
	}
}

// A machine's own credential acts as the owner but is not them: an agent's
// shell holds one. Its message is recorded unattributed, so it neither ends a
// member's span nor lets skip_all approve anything.
func TestSendMessage_AMachinesSendIsNobodysTurn(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	machine := auth.WithMachineToken(auth.WithCredential(f.as(collabOwner), auth.CredentialAccessToken),
		&fat.Principal{AllScopes: true, Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: "d"}})
	_, err := f.service().SendMessage(machine, f.reply("run it", ""))
	require.NoError(t, err)
	msgs := f.userMessages(t)
	require.Len(t, msgs, 1)
	assert.Nil(t, msgs[0].AuthorName)
	_, stamped, err := store.LatestHumanTurnAuthor(context.Background(), f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.False(t, stamped)

	// Nor does it pass for the owner's turn before it.
	ownerLast := func() bool {
		t.Helper()
		got, err := store.OwnerPromptedLast(context.Background(), f.repo.ORM(), f.chatID)
		require.NoError(t, err)
		return got
	}
	_, err = f.service().SendMessage(f.as(collabOwner), f.reply("mine", ""))
	require.NoError(t, err)
	assert.True(t, ownerLast(), "the owner wrote last")
	_, err = f.service().SendMessage(machine, f.reply("run it again", ""))
	require.NoError(t, err)
	assert.False(t, ownerLast(), "the machine wrote last")
}

// With collaboration off the owner's send writes what it always did: one
// message, unattributed but for the neutral owner name every org chat's
// owner rows carry (the transcript renders a single-person chat byte for
// byte as before: TestConvertAndRepairMessages_AuthorTags), and no display
// name is asked of the control plane.
func TestSendMessage_CollaborationOffAsksNoName(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	f.deps.Collaboration = nil
	directory := &MockMemberDirectory{}
	f.deps.Members = directory
	_, err := f.service().SendMessage(f.as(collabOwner), f.reply("hi", ""))
	require.NoError(t, err)
	msgs := f.userMessages(t)
	require.Len(t, msgs, 1)
	assert.Nil(t, msgs[0].AuthorUserID)
	assert.Equal(t, "the owner", ptrValue(msgs[0].AuthorName))
	assert.Empty(t, directory.MembershipCalls(), "collaboration off reads no display name")
}

// A member's message never marks a trigger's chat attended (§5.3): attended
// calls may spend the owner's own accounts, which only the owner's own turn
// may consent to.
func TestSendMessage_AMembersReplyIsNoPersonTurn(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindSchedule, db.Completed())
	launchByTrigger(t, context.Background(), f.repo, f.chatID)
	_, err := f.service().SendMessage(f.as(collabReply), f.reply("hi", ""))
	require.NoError(t, err)
	turn, err := store.ChatPersonTurnAt(context.Background(), f.repo.ORM(), f.chatID)
	require.NoError(t, err)
	assert.Nil(t, turn, "a member's reply never makes the owner's chat attended")
}

// Client ids are per author (§6.3): a member who sends under the owner's id
// gets a message of their own, and their own retry finds theirs.
func TestSendMessage_ClientIDsArePerAuthor(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	id := uuid.NewString()
	owner, err := f.service().SendMessage(f.as(collabOwner), f.reply("the owner's", id))
	require.NoError(t, err)
	assert.Equal(t, id, owner.Msg.GetMessageId(), "the owner's id is stored as sent")

	// The run started by the owner's send is still open: complete it so the
	// member's send starts the next one.
	require.NoError(t, store.UpdateWorkflowStatus(context.Background(), f.repo.ORM(), f.chatID, db.Completed()))

	member, err := f.service().SendMessage(f.as(collabReply), f.reply("the member's", id))
	require.NoError(t, err, "the owner's id is not the member's to collide with")
	assert.NotEqual(t, id, member.Msg.GetMessageId())
	again, err := f.service().SendMessage(f.as(collabReply), f.reply("the member's", id))
	require.NoError(t, err)
	assert.Equal(t, member.Msg.GetMessageId(), again.Msg.GetMessageId(), "the member's retry is the same message")
	assert.Len(t, f.userMessages(t), 2)
}

// One member holds at most maxQueuedPerMember undelivered messages (§7), on
// both send rpcs; the owner is never capped.
func TestSendMessage_AMembersQueueIsCapped(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	agents := store.NewAgentMessageExtStore(f.repo.ORM())
	for i := range maxQueuedPerMember {
		author := collabReply
		require.NoError(t, agents.EnqueueAgentMessage(context.Background(), &db.AgentMessage{
			ID: uuid.NewString(), ChatID: f.chatID, FromThreadID: f.chatID, ToThreadID: f.chatID,
			Kind: core.AgentMessageKindHumanMessage, Body: "queued", Status: core.AgentMessageStatusQueued,
			CreatedAt: time.Date(2026, 11, 24, 12, 0, i, 0, time.UTC), AuthorUserID: &author,
		}))
	}
	for name, send := range map[string]func() error{
		"SendMessage": func() error {
			_, err := f.service().SendMessage(f.as(collabReply), f.reply("one more", ""))
			return err
		},
		"SendAgentMessage": func() error {
			_, err := f.service().SendAgentMessage(f.as(collabReply), f.toRoot("one more"))
			return err
		},
	} {
		err := send()
		require.Error(t, err, name)
		assert.True(t, svcerr.IsResourceExhausted(err), "%s: %v", name, err)
		reason, _ := svcerr.ReasonOf(err)
		assert.Equal(t, errreason.ReplyQueueFull, reason, name)
	}
	assert.Len(t, f.queued(t), maxQueuedPerMember, "nothing more was queued")

	_, err := f.service().SendMessage(f.as(collabOwner), f.reply("the owner is never capped", ""))
	assert.NoError(t, err)
}

// pairedCounts is the chat's mailbox store with its member-queue count made
// to interleave: a count reads, then waits up to hold for a second count to
// have read too, and both then answer together. Reading before the wait is
// what makes it deterministic: two sends whose count-then-insert is not
// serialized have both read before either can insert, and both see room;
// under the lock the second count cannot start while the first send holds
// it, so the first waits out hold alone and inserts before the second reads.
// hold is ten times what the slower send (SendMessage reaches its count after
// SendAgentMessage does) took to arrive on a loaded machine, ~50ms.
type pairedCounts struct {
	AgentMessages
	hold    time.Duration
	mu      sync.Mutex
	waiting int
	pair    chan struct{}
}

func newPairedCounts(inner AgentMessages) *pairedCounts {
	return &pairedCounts{AgentMessages: inner, hold: 500 * time.Millisecond, pair: make(chan struct{})}
}

func (p *pairedCounts) CountQueuedHumanMessagesByAuthor(ctx context.Context, chatID, author string) (int64, error) {
	n, err := p.AgentMessages.CountQueuedHumanMessagesByAuthor(ctx, chatID, author)
	p.mu.Lock()
	p.waiting++
	pair := p.pair
	if p.waiting == 2 {
		close(pair)
		p.pair = make(chan struct{})
	}
	p.mu.Unlock()
	select {
	case <-pair:
	case <-time.After(p.hold):
	}
	p.mu.Lock()
	p.waiting--
	p.mu.Unlock()
	return n, err
}

// fillMemberQueue queues n undelivered messages of the reply member's.
func (f *collabFixture) fillMemberQueue(t *testing.T, n int) {
	t.Helper()
	agents := store.NewAgentMessageExtStore(f.repo.ORM())
	for i := range n {
		author := collabReply
		require.NoError(t, agents.EnqueueAgentMessage(context.Background(), &db.AgentMessage{
			ID: uuid.NewString(), ChatID: f.chatID, FromThreadID: f.chatID, ToThreadID: f.chatID,
			Kind: core.AgentMessageKindHumanMessage, Body: "queued", Status: core.AgentMessageStatusQueued,
			CreatedAt: time.Date(2026, 11, 24, 12, 0, i, 0, time.UTC), AuthorUserID: &author,
		}))
	}
}

// B3/B6: a member's bound holds under concurrent sends, on one rpc and
// across both: with one slot left, two sends at once queue exactly one, and
// the other is refused reply_queue_full. SendAgentMessage once counted
// outside any lock, so two of its sends, or one beside a SendMessage, both
// counted 19 and both queued; two SendMessage were already serialized and
// stay so.
func TestSendMessage_AMembersQueueBoundHoldsUnderConcurrentSends(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sends [2]string // "message" (SendMessage) or "agent" (SendAgentMessage)
	}{
		{"two SendAgentMessage", [2]string{"agent", "agent"}},
		{"SendMessage beside SendAgentMessage", [2]string{"message", "agent"}},
		{"two SendMessage", [2]string{"message", "message"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
			f.fillMemberQueue(t, maxQueuedPerMember-1)
			f.deps.AgentMessages = newPairedCounts(f.deps.AgentMessages)

			errs := make([]error, 2)
			var wg sync.WaitGroup
			for i, rpc := range tc.sends {
				wg.Add(1)
				go func() {
					defer wg.Done()
					text := fmt.Sprintf("send %d", i)
					if rpc == "agent" {
						resp, err := f.service().SendAgentMessage(f.as(collabReply), f.toRoot(text))
						if err == nil && !resp.Msg.GetSuccess() {
							err = fmt.Errorf("not queued: %s", resp.Msg.GetMessage())
						}
						errs[i] = err
						return
					}
					_, errs[i] = f.service().SendMessage(f.as(collabReply), f.reply(text, ""))
				}()
			}
			wg.Wait()

			var refused int
			for _, err := range errs {
				if err == nil {
					continue
				}
				reason, _ := svcerr.ReasonOf(err)
				require.Equal(t, errreason.ReplyQueueFull, reason, "%v", err)
				refused++
			}
			assert.Equal(t, 1, refused, "exactly one of the two is refused")
			assert.Len(t, f.queued(t), maxQueuedPerMember, "and the member holds no more than the bound")
		})
	}
}

// A retry of a member's message already queued under its client id is the
// message accepted before, not one more: at the bound it is answered, not
// refused, and nothing more is queued.
func TestSendMessage_AMembersRetryAtTheBoundIsAccepted(t *testing.T) {
	for _, rpc := range []string{"agent", "message"} {
		t.Run(rpc, func(t *testing.T) {
			f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
			f.fillMemberQueue(t, maxQueuedPerMember-1)
			id := uuid.NewString()
			send := func() error {
				if rpc == "agent" {
					req := f.toRoot("the last one")
					req.Msg.ClientMessageId = &id
					resp, err := f.service().SendAgentMessage(f.as(collabReply), req)
					if err == nil && !resp.Msg.GetSuccess() {
						err = fmt.Errorf("not queued: %s", resp.Msg.GetMessage())
					}
					return err
				}
				_, err := f.service().SendMessage(f.as(collabReply), f.reply("the last one", id))
				return err
			}
			require.NoError(t, send(), "the twentieth is queued")
			require.Len(t, f.queued(t), maxQueuedPerMember)
			assert.NoError(t, send(), "its retry, at the bound, is the same message")
			assert.Len(t, f.queued(t), maxQueuedPerMember, "and queues nothing more")
		})
	}
}

// A member attaches nothing (§6.4 against chatattach.UsableInChat, whose rule
// is that a chat's attachments are its owner's): any attachment id — the
// member's own upload, the owner's, or one that does not exist — is refused
// with one answer, before any id is read, and nothing is written. A view
// member and an outsider are still NotFound: the refusal is only for someone
// who may reply.
func TestSendMessage_AMemberAttachesNothing(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	ctx := context.Background()
	attachments := store.NewAttachmentExtStore(f.repo.ORM())
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	for id, uploader := range map[string]string{"att-owner": collabOwner, "att-member": collabReply} {
		require.NoError(t, attachments.InsertAttachment(ctx, &core.Attachment{ID: id, UserID: uploader, Filename: id + ".txt",
			MimeType: "text/plain", AttachmentType: "document", Size: 2, Content: []byte("hi"), CreatedAt: now, UpdatedAt: now}))
	}
	var answers []string
	for _, id := range []string{"att-member", "att-owner", "att-made-up-" + uuid.NewString()} {
		req := f.reply("see attached", "")
		req.Msg.Attachments = []string{id}
		_, err := f.service().SendMessage(f.as(collabReply), req)
		require.Error(t, err, id)
		assert.True(t, svcerr.IsFailedPrecondition(err), "%s: %v", id, err)
		reason, _ := svcerr.ReasonOf(err)
		assert.Equal(t, errreason.MemberAttachmentsUnsupported, reason, id)
		answers = append(answers, err.Error())

		agentReq := f.toRoot("see attached")
		agentReq.Msg.Attachments = []string{id}
		_, err = f.service().SendAgentMessage(f.as(collabReply), agentReq)
		require.Error(t, err, id)
		reason, _ = svcerr.ReasonOf(err)
		assert.Equal(t, errreason.MemberAttachmentsUnsupported, reason, id)
		answers = append(answers, err.Error())
	}
	for _, a := range answers[1:] {
		assert.Equal(t, answers[0], a, "the same answer whatever the id, so it tells nothing about which ids exist")
	}
	assert.Contains(t, answers[0], "Only the chat's owner can attach files here for now")
	f.requireNothingWritten(t)

	for _, sender := range []string{collabView, collabOutsider} {
		req := f.reply("see attached", "")
		req.Msg.Attachments = []string{"att-member"}
		_, err := f.service().SendMessage(f.as(sender), req)
		assert.True(t, svcerr.IsNotFound(err), "%s: %v", sender, err)
	}

	// The owner's own file is still the owner's to attach.
	req := f.reply("see attached", "")
	req.Msg.Attachments = []string{"att-owner"}
	_, err := f.service().SendMessage(f.as(collabOwner), req)
	assert.NoError(t, err)
}

// phoneTitleJobs records who started each phone chat title job, by the
// sender the detached request context still carries.
type phoneTitleJobs struct {
	*inputCapturingTemporalClient
	mu   sync.Mutex
	from []string
}

func (c *phoneTitleJobs) ExecuteWorkflow(ctx context.Context, options client.StartWorkflowOptions, wf interface{}, args ...interface{}) (client.WorkflowRun, error) {
	if wf == core.TitlePhoneChatWorkflowName {
		c.mu.Lock()
		c.from = append(c.from, auth.MustGetUserID(ctx))
		c.mu.Unlock()
	}
	return c.inputCapturingTemporalClient.ExecuteWorkflow(ctx, options, wf, args...)
}

func (c *phoneTitleJobs) started() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.from)
}

// Naming a phone chat asks a model paid for as the owner's turns are (§5.3),
// so a member's reply never starts it; the owner's own line does. The
// member's send goes first, so its job, were one started, would be waiting
// by the time the owner's is seen.
func TestSendMessage_AMembersReplyNamesNoPhoneChat(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
	ctx := context.Background()
	placeholder := core.PhoneChatTitlePrefix + " · Dec 24, 9:05 AM"
	_, err := f.repo.ORM().Exec(ctx, `UPDATE chats SET phone_chat = true, title = $2 WHERE id = $1`, f.chatID, placeholder)
	require.NoError(t, err)
	at := time.Date(2026, 12, 24, 9, 5, 0, 0, time.UTC)
	created, err := rowreads.Of(f.repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
		ID: "evt-" + f.chatID, UserID: collabOwner, Kind: core.TriggerEventKindChatStart, DedupeKey: "start-" + f.chatID, OccurredAt: at,
		Payload: map[string]any{core.PayloadPhoneTitle: placeholder}, Outcome: core.TriggerEventLaunched, ChatID: &f.chatID, CreatedAt: at,
	})
	require.NoError(t, err)
	require.True(t, created)
	jobs := &phoneTitleJobs{inputCapturingTemporalClient: f.temporal}
	f.deps.Temporal = jobs

	_, err = f.service().SendMessage(f.as(collabReply), f.reply("the billing test is flaky", ""))
	require.NoError(t, err)
	_, err = f.service().SendMessage(f.as(collabOwner), f.reply("the billing test is flaky", ""))
	require.NoError(t, err)
	testkit.Eventually(t, "the owner's line starts the job", func() bool { return slices.Contains(jobs.started(), collabOwner) })
	assert.Equal(t, []string{collabOwner}, jobs.started(), "the member's reply started none")
}

func ptrValue(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
