// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

// A chat member's own queued and undelivered messages (control-plane
// docs/design/chat-collaboration.md §6.3): they read theirs alone, may dismiss
// or send again one that was never delivered, and nothing else.

// mail puts a human message of author's ("" the owner) in the chat's mailbox.
func (f *collabFixture) mail(t *testing.T, author, body string, status core.AgentMessageStatus, mutate ...func(*db.AgentMessage)) string {
	t.Helper()
	m := &db.AgentMessage{
		ID: uuid.NewString(), ChatID: f.chatID, FromThreadID: f.chatID, ToThreadID: f.chatID,
		Kind: core.AgentMessageKindHumanMessage, Body: body, Status: status, CreatedAt: time.Now(),
	}
	if author != "" {
		name := collabNames[author]
		m.AuthorUserID, m.AuthorName = &author, &name
	}
	for _, change := range mutate {
		change(m)
	}
	require.NoError(t, store.EnqueueAgentMessage(context.Background(), f.repo.ORM(), m))
	return m.ID
}

func (f *collabFixture) list(userID string) (*reliantv1.ListQueuedAgentMessagesResponse, error) {
	resp, err := f.service().ListQueuedAgentMessages(f.as(userID), connect.NewRequest(&reliantv1.ListQueuedAgentMessagesRequest{ChatId: f.chatID, ThreadId: f.chatID}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (f *collabFixture) mustList(t *testing.T, userID string) (queued, undelivered []string) {
	t.Helper()
	resp, err := f.list(userID)
	require.NoError(t, err)
	bodies := func(rows []*reliantv1.QueuedAgentMessage) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.GetBody())
		}
		return out
	}
	return bodies(resp.GetMessages()), bodies(resp.GetUndelivered())
}

func (f *collabFixture) cancel(userID, id string) (*reliantv1.CancelQueuedAgentMessageResponse, error) {
	resp, err := f.service().CancelQueuedAgentMessage(f.as(userID), connect.NewRequest(&reliantv1.CancelQueuedAgentMessageRequest{ChatId: f.chatID, MessageId: id}))
	if err != nil {
		return nil, err
	}
	return resp.Msg, nil
}

func (f *collabFixture) row(t *testing.T, id string) *db.AgentMessage {
	t.Helper()
	row, err := store.GetAgentMessage(context.Background(), f.repo.ORM(), id)
	require.NoError(t, err)
	return row
}

// sideThread is a sub-agent's thread of the chat.
func (f *collabFixture) sideThread(t *testing.T) string {
	t.Helper()
	id := uuid.NewString()
	_, err := store.InsertThread(context.Background(), f.repo.ORM(), &db.Thread{ID: id, ChatID: f.chatID, Origin: db.ThreadOriginSpawn, Status: db.ThreadStatusRunning, CreatedAt: time.Now()})
	require.NoError(t, err)
	return id
}

func (f *collabFixture) revoke(t *testing.T, userID string) {
	t.Helper()
	_, err := f.repo.ORM().Exec(context.Background(), `DELETE FROM chat_members WHERE chat_id = $1 AND user_id = $2`, f.chatID, userID)
	require.NoError(t, err)
}

const (
	mailQueued      = core.AgentMessageStatusQueued
	mailUndelivered = core.AgentMessageStatusUndelivered
)

func TestListQueuedAgentMessages_AMemberReadsTheirOwnAlone(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	side := f.sideThread(t)
	hidden := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
	toSide := func(m *db.AgentMessage) { m.ToThreadID = side }

	f.mail(t, collabReply, "dana queued", mailQueued)
	f.mail(t, collabReply, "dana queued to a sub-agent", mailQueued, toSide)
	f.mail(t, collabReply, "dana undelivered", mailUndelivered)
	f.mail(t, collabReply, "dana's answer", mailQueued, func(m *db.AgentMessage) { m.DisplayStyle = &hidden })
	f.mail(t, collabReply, "dana's unread answer", mailUndelivered, func(m *db.AgentMessage) { m.DisplayStyle = &hidden })
	f.mail(t, collabManage, "sam queued", mailQueued)
	f.mail(t, collabManage, "sam undelivered", mailUndelivered)
	f.mail(t, "", "alex queued", mailQueued)
	f.mail(t, "", "alex undelivered", mailUndelivered)
	f.mail(t, "", "an agent's", mailQueued, func(m *db.AgentMessage) { m.Kind = core.AgentMessageKindMessage })

	queued, undelivered := f.mustList(t, collabReply)
	assert.Equal(t, []string{"dana queued", "dana queued to a sub-agent"}, queued)
	assert.Equal(t, []string{"dana undelivered"}, undelivered)
	queued, undelivered = f.mustList(t, collabManage)
	assert.Equal(t, []string{"sam queued"}, queued, "manage adds nothing here")
	assert.Equal(t, []string{"sam undelivered"}, undelivered)

	resp, err := f.list(collabReply)
	require.NoError(t, err)
	assert.Equal(t, side, resp.GetMessages()[1].GetThreadId(), "a member's row names its thread")
	assert.Equal(t, collabReply, resp.GetUndelivered()[0].GetAuthorUserId())

	// The owner's answer is what it was: the thread's whole queue, no more.
	owner, err := f.list(collabOwner)
	require.NoError(t, err)
	queued, undelivered = f.mustList(t, collabOwner)
	assert.Equal(t, []string{"dana queued", "sam queued", "alex queued", "an agent's"}, queued)
	assert.Empty(t, undelivered)
	for _, m := range owner.GetMessages() {
		assert.Nil(t, m.ThreadId)
	}

	f.revoke(t, collabReply)
	for _, who := range []string{collabReply, collabView, collabOrgPeer, collabOutsider} {
		_, err := f.list(who)
		assert.True(t, svcerr.IsNotFound(err), "%s: %v", who, err)
	}
	f.deps.Collaboration = &configv1.ChatCollaborationConfig{}
	_, err = f.list(collabManage)
	assert.True(t, svcerr.IsNotFound(err), "with the gate off a member is nobody: %v", err)
	_, err = f.list(collabOwner)
	assert.NoError(t, err)
}

func TestListQueuedAgentMessages_AMembersUndeliveredAreTheNewest(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	base := time.Now().Add(-time.Hour)
	for i := range 52 {
		f.mail(t, collabReply, fmt.Sprintf("m%02d", i), mailUndelivered, func(m *db.AgentMessage) { m.CreatedAt = base.Add(time.Duration(i) * time.Second) })
	}
	_, undelivered := f.mustList(t, collabReply)
	require.Len(t, undelivered, 50)
	assert.Equal(t, "m02", undelivered[0], "in send order, the oldest two left out")
	assert.Equal(t, "m51", undelivered[49])
}

// Dismissing: a member's own undelivered row, and nothing else. Every other id
// is answered exactly as one that does not exist, and left untouched.
func TestCancelQueuedAgentMessage_AMemberDismissesOnlyTheirOwnUndelivered(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	_, missing := f.cancel(collabReply, uuid.NewString())
	require.Error(t, missing)
	hidden := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)

	refused := map[string]string{
		"another member's":    f.mail(t, collabManage, "sam", mailUndelivered),
		"the owner's":         f.mail(t, "", "alex", mailUndelivered),
		"their own, queued":   f.mail(t, collabReply, "still waiting", mailQueued),
		"their hidden answer": f.mail(t, collabReply, "answer", mailUndelivered, func(m *db.AgentMessage) { m.DisplayStyle = &hidden }),
	}
	requireRefused := func(who, name, id string) {
		t.Helper()
		before := f.row(t, id)
		_, err := f.cancel(who, id)
		require.Error(t, err, name)
		assert.Equal(t, svcerr.ToConnect(missing).Code(), svcerr.ToConnect(err).Code(), name)
		assert.Equal(t, svcerr.ToConnect(missing).Message(), svcerr.ToConnect(err).Message(), name)
		assert.Equal(t, before, f.row(t, id), "%s is untouched", name)
	}
	for name, id := range refused {
		requireRefused(collabReply, name, id)
	}
	mine := f.mail(t, collabReply, "mine", mailUndelivered)
	requireRefused(collabView, "a viewer", mine)

	resp, err := f.cancel(collabReply, mine)
	require.NoError(t, err)
	assert.True(t, resp.GetSuccess())
	assert.Nil(t, f.row(t, mine))
	_, err = f.cancel(collabReply, mine)
	assert.True(t, svcerr.IsNotFound(err), "%v", err)

	last := f.mail(t, collabReply, "after leaving", mailUndelivered)
	f.revoke(t, collabReply)
	requireRefused(collabReply, "a lost grant", last)
}

// The owner's cancel: a member's visible message is kept as undelivered, so
// the member learns of it; every other is deleted. The owner is told the same.
func TestCancelQueuedAgentMessage_TheOwnerWithdrawsAMembersMessage(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	hidden := int32(reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN)
	members := f.mail(t, collabReply, "from dana", mailQueued)
	others := []string{
		f.mail(t, "", "from alex", mailQueued),
		f.mail(t, collabReply, "an answer", mailQueued, func(m *db.AgentMessage) { m.DisplayStyle = &hidden }),
		f.mail(t, "", "from an agent", mailQueued, func(m *db.AgentMessage) { m.Kind = core.AgentMessageKindMessage }),
	}

	first, err := f.cancel(collabOwner, members)
	require.NoError(t, err)
	assert.True(t, first.GetSuccess())
	require.NotNil(t, f.row(t, members))
	assert.Equal(t, mailUndelivered, f.row(t, members).Status)
	_, undelivered := f.mustList(t, collabReply)
	assert.Equal(t, []string{"from dana"}, undelivered)
	for _, id := range others {
		resp, err := f.cancel(collabOwner, id)
		require.NoError(t, err)
		assert.Equal(t, first.GetMessage(), resp.GetMessage(), "the owner's receipt does not say whose it was")
		assert.Nil(t, f.row(t, id))
	}
	queued, undelivered := f.mustList(t, collabOwner)
	assert.Empty(t, queued)
	assert.Empty(t, undelivered)

	// The agent never sees it: no later send of the owner's or the member's
	// brings the row back, and a drain finds nothing to claim.
	_, err = f.service().SendMessage(f.as(collabOwner), f.reply("carry on", ""))
	require.NoError(t, err)
	_, err = f.service().SendMessage(f.as(collabReply), f.reply("something else", ""))
	require.NoError(t, err)
	assert.Equal(t, mailUndelivered, f.row(t, members).Status)
	claimed, err := store.MarkAgentMessagesDelivered(context.Background(), f.repo.ORM(), []string{members}, time.Now(), "")
	require.NoError(t, err)
	assert.Empty(t, claimed)

	again, err := f.cancel(collabOwner, members)
	require.NoError(t, err)
	assert.False(t, again.GetSuccess())
}

// The withdrawal and the drain race for the row: exactly one has it.
func TestCancelQueuedAgentMessage_TheOwnersWithdrawalRacesTheDrain(t *testing.T) {
	f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
	for range 12 {
		id := f.mail(t, collabReply, "contested", mailQueued)
		var withdrawn bool
		var claimed []string
		var errs [2]error
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Go(func() {
			<-start
			withdrawn, _, errs[0] = store.WithdrawQueuedAgentMessage(context.Background(), f.repo.ORM(), id, f.chatID)
		})
		wg.Go(func() {
			<-start
			claimed, errs[1] = store.MarkAgentMessagesDelivered(context.Background(), f.repo.ORM(), []string{id}, time.Now(), "")
		})
		close(start)
		wg.Wait()
		require.NoError(t, errs[0])
		require.NoError(t, errs[1])
		require.NotEqual(t, withdrawn, len(claimed) == 1, "one winner")
		want := core.AgentMessageStatusDelivered
		if withdrawn {
			want = mailUndelivered
		}
		require.Equal(t, want, f.row(t, id).Status)
	}
}

// Sending an undelivered message again is an ordinary send named for the old
// row, so every repeat of it is the one message.
func TestSendMessage_AMemberSendsAnUndeliveredMessageAgain(t *testing.T) {
	const text = "please check the logs"

	t.Run("twice at once", func(t *testing.T) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
		old := f.mail(t, collabReply, text, mailUndelivered)
		var ids [2]string
		var errs [2]error
		var wg sync.WaitGroup
		for i := range ids {
			wg.Go(func() {
				resp, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
				if errs[i] = err; err == nil {
					ids[i] = resp.Msg.GetMessageId()
				}
			})
		}
		wg.Wait()
		// One may be refused while the other holds the chat (the client says to
		// try again); it is never a second message.
		for i := range ids {
			if errs[i] != nil {
				require.True(t, svcerr.IsUnavailable(errs[i]), "%v", errs[i])
				resp, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
				require.NoError(t, err)
				ids[i] = resp.Msg.GetMessageId()
			}
		}
		assert.Equal(t, ids[0], ids[1])
		assert.Equal(t, memberMessageID(collabReply, old), ids[0])
		queued, undelivered := f.mustList(t, collabReply)
		assert.Equal(t, []string{text}, queued)
		assert.Empty(t, undelivered, "the old one is gone")
	})

	t.Run("again after it was accepted but the old row stayed", func(t *testing.T) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
		old := f.mail(t, collabReply, text, mailUndelivered)
		row := f.row(t, old)
		first, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		require.NoError(t, store.EnqueueAgentMessage(context.Background(), f.repo.ORM(), row))

		second, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		assert.Equal(t, first.Msg.GetMessageId(), second.Msg.GetMessageId())
		queued, undelivered := f.mustList(t, collabReply)
		assert.Equal(t, []string{text}, queued)
		assert.Empty(t, undelivered)

		// And once the agent has read it, too.
		_, err = store.MarkAgentMessagesDelivered(context.Background(), f.repo.ORM(), []string{first.Msg.GetMessageId()}, time.Now(), "")
		require.NoError(t, err)
		require.NoError(t, store.EnqueueAgentMessage(context.Background(), f.repo.ORM(), row))
		third, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		assert.Equal(t, first.Msg.GetMessageId(), third.Msg.GetMessageId())
		queued, undelivered = f.mustList(t, collabReply)
		assert.Empty(t, queued)
		assert.Empty(t, undelivered)
	})

	t.Run("one that is itself never delivered", func(t *testing.T) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
		old := f.mail(t, collabReply, text, mailUndelivered)
		first, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		_, err = store.MarkQueuedAgentMessagesUndeliveredForThread(context.Background(), f.repo.ORM(), f.chatID)
		require.NoError(t, err)
		_, undelivered := f.mustList(t, collabReply)
		assert.Equal(t, []string{text}, undelivered)

		// A tab still showing the first one, then this tab's own.
		stale, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		assert.Equal(t, first.Msg.GetMessageId(), stale.Msg.GetMessageId())
		_, err = store.MarkQueuedAgentMessagesUndeliveredForThread(context.Background(), f.repo.ORM(), f.chatID)
		require.NoError(t, err)
		second, err := f.service().SendMessage(f.as(collabReply), f.reply(text, first.Msg.GetMessageId()))
		require.NoError(t, err)
		assert.NotEqual(t, first.Msg.GetMessageId(), second.Msg.GetMessageId())
		queued, undelivered := f.mustList(t, collabReply)
		assert.Equal(t, []string{text}, queued)
		assert.Empty(t, undelivered)
	})

	// The first click goes to the sub-agent it was for, which ends; the next,
	// or another tab's, to the main conversation. Or the other way round.
	for _, order := range []struct {
		name        string
		first, next func(main, side string) string
	}{
		{"to a sub-agent, then the main conversation", func(_, side string) string { return side }, func(main, _ string) string { return main }},
		{"to the main conversation, then a sub-agent", func(main, _ string) string { return main }, func(_, side string) string { return side }},
	} {
		for _, ended := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s (first one ended: %v)", order.name, ended), func(t *testing.T) {
				f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
				side := f.sideThread(t)
				first, next := order.first(f.chatID, side), order.next(f.chatID, side)
				old := f.mail(t, collabReply, text, mailUndelivered, func(m *db.AgentMessage) { m.ToThreadID = side })
				send := func(thread string) string {
					t.Helper()
					req := f.reply(text, old)
					req.Msg.TargetThread = &thread
					resp, err := f.service().SendMessage(f.as(collabReply), req)
					require.NoError(t, err)
					return resp.Msg.GetMessageId()
				}
				id := send(first)
				require.Equal(t, first, f.row(t, id).ToThreadID)
				want := first // still waiting there: the repeat adds nothing
				if ended {
					_, err := store.MarkQueuedAgentMessagesUndeliveredForThread(context.Background(), f.repo.ORM(), first)
					require.NoError(t, err)
					want = next
				}
				assert.Equal(t, id, send(next))
				assert.Equal(t, want, f.row(t, id).ToThreadID)
				queued, undelivered := f.mustList(t, collabReply)
				assert.Equal(t, []string{text}, queued)
				assert.Empty(t, undelivered)
				assert.Empty(t, f.userMessages(t))
			})
		}
	}

	t.Run("into a chat whose run ended", func(t *testing.T) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
		old := f.mail(t, collabReply, text, mailUndelivered)
		_, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		msgs := f.userMessages(t)
		require.Len(t, msgs, 1)
		assert.Equal(t, collabReply, ptrValue(msgs[0].AuthorUserID))
		assert.Nil(t, f.row(t, old))
	})

	t.Run("one that is itself never delivered, into a chat whose run ended", func(t *testing.T) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Completed())
		old := f.mail(t, collabReply, text, mailUndelivered)
		resent := f.mail(t, collabReply, text, mailUndelivered, func(m *db.AgentMessage) { m.ID = memberMessageID(collabReply, old) })
		resp, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
		require.NoError(t, err)
		assert.Equal(t, resent, resp.Msg.GetMessageId())
		require.Len(t, f.userMessages(t), 1, "saved, not answered with the row no agent read")
		assert.Nil(t, f.row(t, old))
		assert.Nil(t, f.row(t, resent))
	})

	t.Run("another member's id takes nothing of theirs", func(t *testing.T) {
		f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
		sams := f.mail(t, collabManage, text, mailUndelivered)
		_, err := f.service().SendMessage(f.as(collabReply), f.reply(text, sams))
		require.NoError(t, err)
		assert.NotNil(t, f.row(t, sams))
		queued, _ := f.mustList(t, collabReply)
		assert.Equal(t, []string{text}, queued)
	})
}

// Sending again meets every check of a first send, and a refusal leaves the
// undelivered message where it was.
func TestSendMessage_ARefusedResendKeepsTheUndeliveredMessage(t *testing.T) {
	const text = "please check the logs"
	for _, tc := range []struct {
		name   string
		refuse func(*testing.T, *collabFixture)
		is     func(error) bool
		reason string
	}{
		{"access removed", func(t *testing.T, f *collabFixture) { f.revoke(t, collabReply) }, svcerr.IsNotFound, ""},
		{"collaboration off", func(_ *testing.T, f *collabFixture) { f.deps.Collaboration = &configv1.ChatCollaborationConfig{} }, svcerr.IsNotFound, ""},
		{"personally funded", func(_ *testing.T, f *collabFixture) {
			f.deps.PersonPicks = &MockPersonPicks{ChatPersonPickDriverFunc: func(context.Context, string, string) (string, error) { return "codex", nil }}
		}, svcerr.IsFailedPrecondition, errreason.ChatPersonallyFunded},
		{"a full queue", func(t *testing.T, f *collabFixture) { f.fillMemberQueue(t, maxQueuedPerMember) }, svcerr.IsResourceExhausted, errreason.ReplyQueueFull},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCollabFixture(t, core.TriggerEventKindChatStart, db.Active())
			old := f.mail(t, collabReply, text, mailUndelivered)
			tc.refuse(t, f)
			before := len(f.queued(t))
			_, err := f.service().SendMessage(f.as(collabReply), f.reply(text, old))
			require.Error(t, err)
			assert.True(t, tc.is(err), "%v", err)
			reason, _ := svcerr.ReasonOf(err)
			assert.Equal(t, tc.reason, reason)
			require.NotNil(t, f.row(t, old))
			assert.Equal(t, mailUndelivered, f.row(t, old).Status)
			assert.Len(t, f.queued(t), before)

			// Nor does a tab still showing the first one take away the resend
			// that was itself never delivered.
			resent := f.mail(t, collabReply, text, mailUndelivered, func(m *db.AgentMessage) { m.ID = memberMessageID(collabReply, old) })
			_, err = f.service().SendMessage(f.as(collabReply), f.reply(text, old))
			require.Error(t, err)
			require.NotNil(t, f.row(t, resent))
			assert.Equal(t, mailUndelivered, f.row(t, resent).Status)
		})
	}
}

// "Continue without machine" leaves a member's queued message with the source
// chat (#5265). Once that run has ended, the member is shown it was not
// delivered.
func TestContinueWithoutMachineLeftoverIsShownAsUndelivered(t *testing.T) {
	e := newBranchContinueEnv(t)
	e.ctx = authz.WithMembership(e.ctx, collabMembers{})
	e.svc.deps.Collaboration = &configv1.ChatCollaborationConfig{Enabled: true}
	exec := func(q string, args ...any) {
		_, err := e.repo.ORM().Exec(e.ctx, q, args...)
		require.NoError(t, err)
	}
	exec(`UPDATE projects SET org_id = $1 WHERE id = $2`, collabOrg, e.projectID)
	exec(`UPDATE chats SET org_id = $1 WHERE id = $2`, collabOrg, e.sourceID)
	exec(`INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ($1, $2, 'reply', 'test-user')`, e.sourceID, branchMember)
	e.waitForMachine(t)
	answered := e.say(t, e.ctx, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "hi")
	e.queueAs(t, e.asMember(), "from sam")
	_, err := e.continueWithoutMachine(e.ctx, answered)
	require.NoError(t, err)

	sam := (&collabFixture{repo: e.repo}).as(branchMember)
	list := func() *reliantv1.ListQueuedAgentMessagesResponse {
		resp, err := e.svc.ListQueuedAgentMessages(sam, connect.NewRequest(&reliantv1.ListQueuedAgentMessagesRequest{ChatId: e.sourceID, ThreadId: e.sourceID}))
		require.NoError(t, err)
		return resp.Msg
	}
	require.Len(t, list().GetMessages(), 1, "still queued until the abandoned run ends")

	// The run's end, through the one writer of a thread's terminal status.
	mailbox := agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(e.repo.ORM()), Announcer: chatupdates.Over(e.repo)})
	ended := handlers.NewThreadStatusActivity(handlers.ThreadStatusDeps{Store: rowreads.WithRepo(e.repo), Mailbox: mailbox})
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(ended.Execute)
	_, err = env.ExecuteActivity(ended.Execute, handlers.ThreadStatusInput{ChatID: e.sourceID, ThreadID: e.sourceID, Status: "cancelled"})
	require.NoError(t, err)

	got := list()
	assert.Empty(t, got.GetMessages())
	require.Len(t, got.GetUndelivered(), 1)
	assert.Equal(t, "from sam", got.GetUndelivered()[0].GetBody())
}
