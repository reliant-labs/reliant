// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
)

// ours is a follow-up's thread: a reply to our first email.
var ours = gtm.EmailThread{ThreadID: "18c2f4a1b9e3d7f0", InReplyTo: "<ours@mail.gmail.com>", References: "<ours@mail.gmail.com>"}

// inThread is founder sending a reply in ours.
func inThread(th gtm.EmailThread) email.Account {
	a := founder
	a.Thread = th
	return a
}

// A reply in thread moves the delivery hash to v4, which binds the thread,
// the message it replies to and the References chain; with no thread the
// v2 and v3 hashes are unchanged (TestCardHash_BindsTheAlias pins both).
// The v4 value is pinned to what Python's hashlib computes over
// ("gtm-delivery-v4", "gtm-render-v3", connection id, address, "" (no
// alias), thread id, In-Reply-To, References).
func TestCardHash_BindsTheThread(t *testing.T) {
	h := email.CardHash(approvedEmail(), inThread(ours))
	item, v4, ok := strings.Cut(h, ".")
	require.True(t, ok)
	assert.Equal(t, gtm.ApprovalHash(approvedEmail()), item, "the item part is the same")
	assert.Equal(t, "3b2e7eb233eaffcfa2f81db7650d035b261559678907187d0fdc5a5d6507074e", v4)
	assert.Len(t, h, 129)
	assert.NotEqual(t, email.CardHash(approvedEmail(), founder), h, "no v2 card is a reply's")
	aliasedReply := inThread(ours)
	aliasedReply.FromAddress = alias
	assert.NotEqual(t, email.CardHash(approvedEmail(), aliased), email.CardHash(approvedEmail(), aliasedReply), "no v3 card is a reply's")

	for name, th := range map[string]gtm.EmailThread{
		"another thread":      {ThreadID: "18c2f4a1b9e3d7f1", InReplyTo: ours.InReplyTo, References: ours.References},
		"a newer message":     {ThreadID: ours.ThreadID, InReplyTo: "<ann@example.com>", References: ours.References},
		"another chain":       {ThreadID: ours.ThreadID, InReplyTo: ours.InReplyTo, References: ours.References + " <ann@example.com>"},
		"the thread, no more": {ThreadID: ours.ThreadID},
	} {
		assert.NotEqual(t, h, email.CardHash(approvedEmail(), inThread(th)), name)
	}
	// Field boundaries are length-prefixed: moving bytes between fields is
	// another hash.
	shifted := gtm.EmailThread{ThreadID: ours.ThreadID + "<", InReplyTo: strings.TrimPrefix(ours.InReplyTo, "<"), References: ours.References}
	assert.NotEqual(t, h, email.CardHash(approvedEmail(), inThread(shifted)))
}

// The card says it is a reply in a thread, and names the thread and the
// message in its technical lines.
func TestBuildCard_ShowsTheThread(t *testing.T) {
	card, err := email.BuildCard(approvedEmail(), nil, inThread(ours))
	require.NoError(t, err)
	assert.Contains(t, card.Title, "\nThread: a reply in the Gmail thread of an earlier email, to its newest message\nApproval needed:")
	assert.Contains(t, card.Title, "\nGmail thread: 18c2f4a1b9e3d7f0\nIn reply to: <ours@mail.gmail.com>\nApproval hash: "+card.Hash)
	plain, err := email.BuildCard(approvedEmail(), nil, founder)
	require.NoError(t, err)
	assert.NotContains(t, plain.Title, "Thread")
}

// threadItems is the service with the thread a follow-up resolves to set
// by the test.
type threadItems struct {
	email.Items
	thread gtm.EmailThread
	err    error
}

func (i *threadItems) ResolveEmailThread(context.Context, gtm.Actor, gtm.ResolveEmailThreadInput) (gtm.EmailThread, error) {
	return i.thread, i.err
}

// The card binds the thread Prepare resolved; one approved for another
// thread, or before a reply moved the thread on, or with no thread (a v2
// card) is stale, and nothing is sent.
func TestExecute_AThreadChangedAfterTheCardIsStale(t *testing.T) {
	newer := ours
	newer.InReplyTo, newer.References = "<ann@example.com>", ours.References+" <ann@example.com>"
	for name, tc := range map[string]struct{ card, now gtm.EmailThread }{
		"a reply arrived since":  {ours, newer},
		"v2 card, a reply now":   {gtm.EmailThread{}, ours},
		"a reply card, none now": {ours, gtm.EmailThread{}},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &recordingEmail{}
			f := newFixture(t, approvedEmail(), sender)
			items := &threadItems{Items: f.svc, thread: tc.now}
			approver := email.NewApprover(items, email.NewConnectionAccounts(f.conns))
			card, err := approver.Prepare(context.Background(), agent, sendReq, false)
			require.NoError(t, err)
			assert.Equal(t, email.CardHash(approvedEmail(), inThread(tc.now)), card.Hash, "Prepare binds the thread as it is")

			_, err = approver.Execute(approvedCtx(email.CardHash(approvedEmail(), inThread(tc.card))), agent, sendReq, sendRun)
			require.ErrorIs(t, err, email.ErrCardStale)
			assert.Zero(t, sender.count())
		})
	}
	t.Run("a thread that cannot be resolved is no card", func(t *testing.T) {
		f := newFixture(t, approvedEmail(), &recordingEmail{})
		approver := email.NewApprover(&threadItems{Items: f.svc, err: gtm.ErrThreadMailbox}, email.NewConnectionAccounts(f.conns))
		_, err := approver.Prepare(context.Background(), agent, sendReq, false)
		require.ErrorIs(t, err, gtm.ErrThreadMailbox)
	})
	t.Run("the approved thread goes to the service, which checks it again", func(t *testing.T) {
		sender := &recordingEmail{}
		f := newFixture(t, approvedEmail(), sender)
		approver := email.NewApprover(&threadItems{Items: f.svc, thread: ours}, email.NewConnectionAccounts(f.conns))
		card, err := approver.Prepare(context.Background(), agent, sendReq, false)
		require.NoError(t, err)
		// The stored item is no follow-up: the hold resolves no thread, so
		// a card bound to one is refused there, independently.
		_, err = approver.Execute(approvedCtx(card.Hash), agent, sendReq, sendRun)
		require.ErrorIs(t, err, gtm.ErrApprovalMismatch)
		assert.Zero(t, sender.count())
	})
}

// A reply goes to Gmail with its thread and reply headers, under a subject
// that already opens with "Re:" (so the executor leaves it as approved).
func TestGmailSend_InThread(t *testing.T) {
	msg := testMessage
	msg.Subject = "Re: Launch week"
	msg.ThreadID, msg.InReplyTo, msg.References = ours.ThreadID, ours.InReplyTo, "<a@x.example> "+ours.InReplyTo
	exec := &fakeExecutor{}
	_, err := newGmail(t, &fakeSource{}, exec).Send(context.Background(), agent, testRun, msg)
	require.NoError(t, err)
	p := exec.calls[0].Params
	assert.Equal(t, ours.ThreadID, p["thread_id"])
	assert.Equal(t, ours.InReplyTo, p["in_reply_to"])
	assert.Equal(t, msg.References, p["references"])
	assert.Equal(t, "Re: Launch week", p["subject"])

	plain := &fakeExecutor{}
	_, err = newGmail(t, &fakeSource{}, plain).Send(context.Background(), agent, testRun, testMessage)
	require.NoError(t, err)
	assert.NotContains(t, plain.calls[0].Params, "thread_id")
	assert.NotContains(t, plain.calls[0].Params, "in_reply_to")

	for name, bad := range map[string]func(*gtm.EmailMessage){
		"no Re:":        func(m *gtm.EmailMessage) { m.Subject = "Launch week" },
		"no thread":     func(m *gtm.EmailMessage) { m.ThreadID = "" },
		"no reply-to":   func(m *gtm.EmailMessage) { m.InReplyTo = "" },
		"bad reply-to":  func(m *gtm.EmailMessage) { m.InReplyTo = "not-an-id" },
		"bad reference": func(m *gtm.EmailMessage) { m.References = "<ok@x.example> nope" },
	} {
		t.Run(name, func(t *testing.T) {
			m := msg
			bad(&m)
			exec := &fakeExecutor{}
			_, err := newGmail(t, &fakeSource{}, exec).Send(context.Background(), agent, testRun, m)
			require.ErrorIs(t, err, gtm.ErrEmailNotSent, "refused before anything is posted")
			assert.Empty(t, exec.calls)
		})
	}
}
