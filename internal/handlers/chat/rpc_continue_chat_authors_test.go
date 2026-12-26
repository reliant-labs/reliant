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
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/pkg/config"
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

// A brand-new chat's first message is stored without a stamp, in an org too:
// nothing precedes it for the owner's turn to end.
func TestStartChatNewChatsFirstMessageStaysUnstamped(t *testing.T) {
	e := newContinueAuthorsEnv(t)
	resp, err := e.start(t, nil)
	require.NoError(t, err)

	chatID := resp.Msg.GetChat().GetId()
	msgs, err := rowreads.Of(e.repo).ListMessages(e.ctx, chatID, db.MessageListOptions{Thread: &chatID})
	require.NoError(t, err)
	require.NotEmpty(t, msgs)
	for _, m := range msgs {
		require.Nil(t, m.AuthorUserID)
		require.Nil(t, m.AuthorName)
		require.Nil(t, m.SentAt)
	}
	_, stamped := e.latestTurn(t, chatID)
	require.False(t, stamped)
}
