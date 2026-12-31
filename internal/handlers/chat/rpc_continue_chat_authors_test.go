package chat

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// A general chat with members, continued in a project: the copy keeps who
// wrote each message, and the new chat is funded by its owner's own first
// message, not by the member's words copied into it
// (chat-collaboration.md §5.3, §6.1).

const (
	continueOrg    = "acme" // an org moveOrgSource says the owner is in
	continueMember = "member-sam"
)

type continueAuthorsEnv struct {
	*startDaemonEnv
	sourceID    string
	destination string
}

// newContinueAuthorsEnv is an idle general chat of an org, and a project of
// that org to continue it in.
func newContinueAuthorsEnv(t *testing.T) *continueAuthorsEnv {
	t.Helper()
	e := newStartDaemonEnv(t)
	resolver := orgs.New(moveOrgSource{})
	e.svc.deps.Orgs = resolver
	e.ctx = authz.WithMembership(e.ctx, resolver)
	source, sourceWorktree := newInvariantTestProject(t, e.ctx, e.repo, true)
	destination, _ := newInvariantTestProject(t, e.ctx, e.repo, true)
	for _, id := range []string{e.projectID, source, destination} {
		_, err := e.repo.ORM().Exec(e.ctx, `UPDATE projects SET org_id = $1 WHERE id = $2`, continueOrg, id)
		require.NoError(t, err)
	}
	f := &moveFixture{t: t, ctx: e.ctx, repo: e.repo, service: e.svc, now: time.Now().UTC()}
	sourceID := f.chat(source, sourceWorktree, nil)
	_, err := e.repo.ORM().Exec(e.ctx, `UPDATE chats SET general_chat = true, org_id = $1, user_id = 'test-user' WHERE id = $2`, continueOrg, sourceID)
	require.NoError(t, err)
	return &continueAuthorsEnv{startDaemonEnv: e, sourceID: sourceID, destination: destination}
}

// say saves a message to the source chat as author's (zero: unstamped).
func (e *continueAuthorsEnv) say(t *testing.T, author db.MessageAuthor, role pb.MessageRole, text string) {
	t.Helper()
	_, err := e.svc.deps.Writer.SaveMessageToThread(db.WithMessageAuthor(e.ctx, author), e.sourceID, e.sourceID, int32(role), text, &e.sourceID, nil, nil)
	require.NoError(t, err)
}

func (e *continueAuthorsEnv) continueInProject(t *testing.T, ctx context.Context, id string) *pb.Chat {
	t.Helper()
	resp, err := e.svc.ContinueChatInProject(ctx, connect.NewRequest(&pb.ContinueChatInProjectRequest{
		ChatId: e.sourceID, ProjectId: e.destination, ContinuationId: &id,
	}))
	require.NoError(t, err)
	return resp.Msg.GetChat()
}

type copiedMessage struct {
	Role               pb.MessageRole
	Text, Author, Name string
}

func (e *continueAuthorsEnv) copied(t *testing.T, chatID string) []copiedMessage {
	t.Helper()
	msgs, err := rowreads.Of(e.repo).ListMessages(e.ctx, chatID, db.MessageListOptions{Thread: &chatID})
	require.NoError(t, err)
	out := make([]copiedMessage, 0, len(msgs))
	for _, m := range msgs {
		c := copiedMessage{Role: m.Role}
		if m.AuthorUserID != nil {
			c.Author = *m.AuthorUserID
		}
		if m.AuthorName != nil {
			c.Name = *m.AuthorName
		}
		blocks, err := rowreads.Of(e.repo).ListContentBlocks(e.ctx, m.ID)
		require.NoError(t, err)
		for _, b := range blocks {
			if b.Content != nil {
				c.Text += *b.Content
			}
		}
		out = append(out, c)
	}
	return out
}

// latestTurn is the read the funding span is decided from (collaboratorSpan):
// a member's id means the org's accounts only, "" stamped the owner's.
func (e *continueAuthorsEnv) latestTurn(t *testing.T, chatID string) (author string, stamped bool) {
	t.Helper()
	author, stamped, err := store.LatestHumanTurnAuthor(e.ctx, e.repo.ORM(), chatID)
	require.NoError(t, err)
	return author, stamped
}

func TestContinueChatInProjectKeepsEachMessagesAuthor(t *testing.T) {
	const user, assistant = pb.MessageRole_MESSAGE_ROLE_USER, pb.MessageRole_MESSAGE_ROLE_ASSISTANT
	e := newContinueAuthorsEnv(t)
	sam := db.MessageAuthor{UserID: continueMember, Name: "Sam"}
	e.say(t, db.MessageAuthor{Name: "Alex"}, user, "from the owner")
	e.say(t, sam, user, "from sam")
	e.say(t, db.MessageAuthor{}, assistant, "the reply")
	e.say(t, db.MessageAuthor{UserID: "member-anon"}, user, "from a member with no name")
	e.say(t, db.MessageAuthor{}, user, "the owner again")

	id := uuid.NewString()
	// An author on the request's own context is nobody's in the copy.
	chat := e.continueInProject(t, db.WithMessageAuthor(e.ctx, db.MessageAuthor{UserID: "leaked", Name: "Leaked"}), id)

	got := e.copied(t, chat.GetId())
	require.Len(t, got, 6, "five messages and the continuation note")
	require.Equal(t, []copiedMessage{
		{Role: user, Text: "from the owner"},
		{Role: user, Text: "from sam", Author: continueMember, Name: "Sam"},
		{Role: assistant, Text: "the reply"},
		{Role: user, Text: "from a member with no name", Author: "member-anon"},
		{Role: user, Text: "the owner again"},
	}, got[:5], "in the order written, and no author reaches the next message")
	require.Equal(t, pb.MessageRole_MESSAGE_ROLE_SYSTEM, got[5].Role)
	require.Empty(t, got[5].Author+got[5].Name, "the note is nobody's")

	again := e.continueInProject(t, e.ctx, id)
	require.Equal(t, chat.GetId(), again.GetId())
	require.Equal(t, got, e.copied(t, chat.GetId()), "a repeat copies nothing again")
}

// The member's copied message is the new chat's latest human turn, which would
// hold the owner's first message to the org's accounts unless that message is
// recorded as the owner's.
func TestContinueChatInProjectOwnersFirstMessageIsTheOwnersTurn(t *testing.T) {
	e := newContinueAuthorsEnv(t)
	e.say(t, db.MessageAuthor{UserID: continueMember, Name: "Sam"}, pb.MessageRole_MESSAGE_ROLE_USER, "from sam")
	e.say(t, db.MessageAuthor{}, pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "the reply")

	chatID := e.continueInProject(t, e.ctx, uuid.NewString()).GetId()

	author, stamped := e.latestTurn(t, chatID)
	require.True(t, stamped)
	require.Equal(t, continueMember, author, "until the owner sends, the latest turn is the member's")
	require.Empty(t, e.temporal.inputs, "and nothing runs on it")
	workflow, err := e.svc.deps.Workflows.LoadWorkflow(e.ctx, chatID)
	require.NoError(t, err)
	require.Equal(t, db.Pending(), workflow.Status)

	_, err = e.start(t, func(r *pb.StartChatRequest) {
		r.ChatId = &chatID
		r.ProjectId = ""
		r.Messages[0].Content = "carry on"
	})
	require.NoError(t, err)

	require.Len(t, e.temporal.inputs, 1, "the owner's message starts it")
	author, stamped = e.latestTurn(t, chatID)
	require.True(t, stamped)
	require.Empty(t, author, "the owner's first message is the owner's turn")
	got := e.copied(t, chatID)
	require.Equal(t, continueMember, got[0].Author, "the member's copy is still the member's")
	require.Equal(t, "carry on", got[len(got)-1].Text)
	require.Empty(t, got[len(got)-1].Author)
	require.NotEmpty(t, got[len(got)-1].Name, "recorded with the owner's name, as SendMessage records them")
}

// continuedWithMember is a general chat holding a member's message and a
// reply, continued in a project.
func (e *continueAuthorsEnv) continuedWithMember(t *testing.T) string {
	t.Helper()
	e.say(t, db.MessageAuthor{UserID: continueMember, Name: "Sam"}, pb.MessageRole_MESSAGE_ROLE_USER, "from sam")
	e.say(t, db.MessageAuthor{}, pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "the reply")
	return e.continueInProject(t, e.ctx, uuid.NewString()).GetId()
}

// Only the owner's own words are stamped: a system message sent in the same
// start is nobody's, and a retry of the send writes neither again.
func TestStartChatStampsOnlyTheOwnersMessageOnce(t *testing.T) {
	e := newContinueAuthorsEnv(t)
	chatID := e.continuedWithMember(t)
	clientID := uuid.NewString()
	send := func() error {
		_, err := e.start(t, func(r *pb.StartChatRequest) {
			r.ChatId, r.ProjectId, r.ClientMessageId = &chatID, "", &clientID
			r.Messages = []*pb.InputMessage{
				{Role: pb.MessageRole_MESSAGE_ROLE_SYSTEM, Content: "a note"},
				{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "carry on"},
			}
		})
		return err
	}
	before := len(e.copied(t, chatID))
	require.NoError(t, send())

	got := e.copied(t, chatID)
	require.Len(t, got, before+2)
	note, message := got[before], got[before+1]
	require.Equal(t, copiedMessage{Role: pb.MessageRole_MESSAGE_ROLE_SYSTEM, Text: "a note"}, note)
	require.Equal(t, "carry on", message.Text)
	require.Empty(t, message.Author)
	require.NotEmpty(t, message.Name)

	_ = send() // answered or refused as a repeat; either way nothing is written
	require.Equal(t, got, e.copied(t, chatID), "one message, with one stamp")
	require.Len(t, e.temporal.inputs, 1)
}

// A run that sends the first message into a pending session, through
// RunService, is not the owner: the message is the run's, and the member's
// turn stands.
func TestStartRunInAPendingSessionByAnAgentIsNotTheOwnersTurn(t *testing.T) {
	e := newContinueAuthorsEnv(t)
	chatID := e.continuedWithMember(t)
	svc, err := run.New(run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{}, Repo: rowreads.WithRepo(e.repo),
		RunLists:  store.NewRunListExtStore(e.repo.ORM()),
		Workflows: store.NewWorkflowExtStore(e.repo.ORM()),
		ChatRows:  store.NewChatExtStore(e.repo.ORM()),
		ChatViews: store.NewChatsWithActivityExtStore(e.repo.ORM()),
		Chats:     e.svc,
		StartKeys: runstart.New(runstart.Deps{Store: store.NewRunStartKeyExtStore(e.repo.ORM())}),
	})
	require.NoError(t, err)
	ctx := db.WithMessageOrigin(e.ctx, db.MessageOrigin{ThreadID: e.sourceID, Kind: core.AgentMessageKindRunMessage})

	_, err = svc.StartRun(ctx, connect.NewRequest(&pb.StartRunRequest{
		SessionId: chatID,
		Workflow:  "builtin://agent",
		Messages:  []*pb.InputMessage{{Role: pb.MessageRole_MESSAGE_ROLE_USER, Content: "from a run"}},
		Inputs:    map[string]*structpb.Value{"model": mustStructValue(t, map[string]interface{}{"id": "mock"})},
	}))
	require.NoError(t, err)

	got := e.copied(t, chatID)
	require.Equal(t, copiedMessage{Role: pb.MessageRole_MESSAGE_ROLE_USER, Text: "from a run"}, got[len(got)-1])
	author, stamped := e.latestTurn(t, chatID)
	require.True(t, stamped)
	require.Equal(t, continueMember, author)
}

// A brand-new chat's first owner message establishes verified consent too,
// even though there is no preceding member's turn to end.
func TestStartChatNewChatsFirstMessageIsOwnerVerified(t *testing.T) {
	e := newContinueAuthorsEnv(t)
	resp, err := e.start(t, nil)
	require.NoError(t, err)

	chatID := resp.Msg.GetChat().GetId()
	msgs, err := rowreads.Of(e.repo).ListMessages(e.ctx, chatID, db.MessageListOptions{Thread: &chatID})
	require.NoError(t, err)
	require.NotEmpty(t, msgs)
	for _, m := range msgs {
		require.Nil(t, m.AuthorUserID)
		require.NotNil(t, m.AuthorName)
		require.NotEmpty(t, *m.AuthorName)
		require.NotNil(t, m.SentAt)
		require.NotNil(t, m.OwnerVerified)
		require.True(t, *m.OwnerVerified)
	}
	author, stamped := e.latestTurn(t, chatID)
	require.True(t, stamped)
	require.Empty(t, author)
}

// newOrgBranchEnv is newBranchContinueEnv with its chat in an org, so its
// members' turns fund and its owner's sends are stamped.
func newOrgBranchEnv(t *testing.T) *branchContinueEnv {
	t.Helper()
	e := newBranchContinueEnv(t)
	resolver := orgs.New(moveOrgSource{})
	e.svc.deps.Orgs = resolver
	e.ctx = authz.WithMembership(e.ctx, resolver)
	_, err := e.repo.ORM().Exec(e.ctx, `UPDATE projects SET org_id = $1 WHERE id = $2`, continueOrg, e.projectID)
	require.NoError(t, err)
	_, err = e.repo.ORM().Exec(e.ctx, `UPDATE chats SET org_id = $1 WHERE id = $2`, continueOrg, e.sourceID)
	require.NoError(t, err)
	e.waitForMachine(t)
	return e
}

// idleBranchOnAMembersTurn is the branch "Continue without machine" leaves
// idle because the last message is a member's.
func (e *branchContinueEnv) idleBranchOnAMembersTurn(t *testing.T) string {
	t.Helper()
	e.say(t, e.ctx, pb.MessageRole_MESSAGE_ROLE_ASSISTANT, "hi")
	last := e.say(t, e.asMember(), pb.MessageRole_MESSAGE_ROLE_USER, "from sam")
	resp, err := e.continueWithoutMachine(e.ctx, last)
	require.NoError(t, err)
	require.Equal(t, pb.WorkflowState_WORKFLOW_STATE_PENDING, resp.GetChat().GetWorkflowState())
	require.Empty(t, e.temporal.runsFor(resp.GetChat().GetId()))
	return resp.GetChat().GetId()
}

// ownRows is the messages stored in the chat itself, without what it inherits.
func (e *branchContinueEnv) ownRows(t *testing.T, chatID string) []*db.Message {
	t.Helper()
	var own []*db.Message
	for _, m := range e.transcript(t, chatID) {
		if m.ChatID == chatID {
			own = append(own, m)
		}
	}
	return own
}

// A branch left idle on a member's turn is started by the owner's first
// message, through StartChat: that message is the owner's turn, and ends the
// member's span where the branch holds a member's turn of its own.
func TestStartChatInAnIdleBranchIsTheOwnersTurn(t *testing.T) {
	for _, tc := range []struct {
		name          string
		turnInBranch  bool
		authorBefore  string
		stampedBefore bool
	}{
		{name: "the member's turn is inherited"}, // it stays the source chat's row
		{name: "a member's turn is in the branch", turnInBranch: true, authorBefore: branchMember, stampedBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newOrgBranchEnv(t)
			branchID := e.idleBranchOnAMembersTurn(t)
			if tc.turnInBranch {
				_, err := e.svc.deps.Writer.SaveMessageToThread(e.asMember(), branchID, branchID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "from sam, here", &branchID, nil, nil)
				require.NoError(t, err)
			}
			author, stamped, err := store.LatestHumanTurnAuthor(e.ctx, e.repo.ORM(), branchID)
			require.NoError(t, err)
			require.Equal(t, tc.stampedBefore, stamped)
			require.Equal(t, tc.authorBefore, author)

			_, err = e.start(t, func(r *pb.StartChatRequest) {
				r.ChatId, r.ProjectId = &branchID, ""
				r.Messages[0].Content = "carry on"
			})
			require.NoError(t, err)

			require.Len(t, e.temporal.runsFor(branchID), 1)
			own := e.ownRows(t, branchID)
			sent := own[len(own)-1]
			require.Nil(t, sent.AuthorUserID)
			require.NotNil(t, sent.AuthorName, "the owner's first message is stamped as theirs")
			require.NotNil(t, sent.SentAt)
			author, stamped, err = store.LatestHumanTurnAuthor(e.ctx, e.repo.ORM(), branchID)
			require.NoError(t, err)
			require.True(t, stamped)
			require.Empty(t, author, "and is the branch's latest turn")
			texts := e.userTexts(t, branchID)
			require.Contains(t, texts, "from sam")
			require.Equal(t, "carry on", texts[len(texts)-1])
		})
	}
}

// A branch that starts by itself saves nothing and stamps nothing: nobody
// typed, so it is no one's new turn.
func TestStartOnHeldMessageStampsNothing(t *testing.T) {
	t.Run("on the owner's unanswered message", func(t *testing.T) {
		e := newOrgBranchEnv(t)
		resp, err := e.continueWithoutMachine(e.ctx, e.lastMessageID(t))
		require.NoError(t, err)
		branchID := resp.GetChat().GetId()
		require.Len(t, e.temporal.runsFor(branchID), 1, "it started by itself")
		require.Equal(t, []string{"hello"}, e.userTexts(t, branchID))
		for _, m := range e.ownRows(t, branchID) {
			require.Nil(t, m.AuthorUserID)
			require.Nil(t, m.AuthorName)
			require.Nil(t, m.SentAt)
		}
		_, stamped, err := store.LatestHumanTurnAuthor(e.ctx, e.repo.ORM(), branchID)
		require.NoError(t, err)
		require.False(t, stamped)
	})
	// BranchChat no longer starts one on a member's turn; were it to, the
	// start alone must not turn that into the owner's.
	t.Run("called on a branch holding a member's turn", func(t *testing.T) {
		e := newOrgBranchEnv(t)
		branchID := e.idleBranchOnAMembersTurn(t)
		_, err := e.svc.deps.Writer.SaveMessageToThread(e.asMember(), branchID, branchID, int32(pb.MessageRole_MESSAGE_ROLE_USER), "from sam, here", &branchID, nil, nil)
		require.NoError(t, err)
		before := e.ownRows(t, branchID)
		branch, err := store.GetChat(e.ctx, e.repo.ORM(), branchID)
		require.NoError(t, err)

		_, err = e.svc.startOnHeldMessage(e.ctx, "test-user", branch)
		require.NoError(t, err)

		require.Len(t, e.temporal.runsFor(branchID), 1)
		require.Equal(t, len(before), len(e.ownRows(t, branchID)), "no message is saved")
		author, stamped, err := store.LatestHumanTurnAuthor(e.ctx, e.repo.ORM(), branchID)
		require.NoError(t, err)
		require.True(t, stamped)
		require.Equal(t, branchMember, author, "the member's span stands")
	})
}
