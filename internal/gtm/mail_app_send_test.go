// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A person who sent an approved email from their own mail app marks it sent:
// it becomes SENT from the mail app, under the approved text's hash, with no
// Gmail message, and nothing is sent from Reliant.
func TestMarkItemEmailSent(t *testing.T) {
	t.Run("an approved email becomes SENT from the mail app", func(t *testing.T) {
		f := newFixture(t)
		it := f.emailItem(t, ItemApproved)
		got, err := f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, got.Status)
		assert.Equal(t, SendMailApp, got.SentVia)
		assert.Equal(t, person.UserID, got.SentBy)
		require.NotNil(t, got.SentAt)
		assert.Empty(t, got.GmailMessageID, "no Gmail message")
		assert.Empty(t, got.GmailThreadID)
		assert.Equal(t, ApprovalHash(it), got.ApprovalHash, "bound to the approved text it was opened with")
		assert.Zero(t, f.email.CallCount("Send"), "nothing is sent from Reliant")

		_, err = f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: got.Revision})
		require.ErrorIs(t, err, ErrAlreadySent)
	})
	t.Run("a Gmail send records GMAIL", func(t *testing.T) {
		f := newFixture(t)
		it := f.emailItem(t, ItemApproved)
		f.email.SendFunc = sendsAs("gmail-1")
		got, err := f.svc.SendItemEmail(ctx(), agent, f.send(it))
		require.NoError(t, err)
		assert.Equal(t, SendGmail, got.SentVia)
	})
	t.Run("only a person marks it, only an approved email at the revision opened", func(t *testing.T) {
		f := newFixture(t)
		it := f.emailItem(t, ItemApproved)
		_, err := f.svc.MarkItemEmailSent(ctx(), agent, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)

		_, err = f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision + 1})
		require.ErrorIs(t, err, ErrRevisionConflict, "an edit since it was opened")

		review := f.emailItem(t, ItemReview)
		_, err = f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: review.ID, ExpectedRevision: review.Revision})
		require.ErrorIs(t, err, ErrNotApproved)

		post, err := f.svc.CreateItem(context.Background(), person, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: "Hi"})
		require.NoError(t, err)
		_, err = f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: post.ID, ExpectedRevision: post.Revision})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
	t.Run("a Gmail send in doubt is resolved, not marked", func(t *testing.T) {
		f := newFixture(t)
		it := f.emailItem(t, ItemApproved)
		f.email.SendFunc = func(context.Context, Actor, EmailRun, EmailMessage) (SendResult, error) {
			return SendResult{}, context.DeadlineExceeded
		}
		_, err := f.svc.SendItemEmail(ctx(), agent, f.send(it))
		require.ErrorIs(t, err, ErrSendInDoubt)
		_, err = f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision})
		require.ErrorIs(t, err, ErrSendInDoubt)
	})
}
