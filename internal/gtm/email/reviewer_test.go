// Copyright (c) 2026 Reliant Labs

package email_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/store"
)

var teammate = gtm.Actor{UserID: "user-2", OrgID: tenantZero, Kind: gtm.ActorAgent, ChatID: "chat-2"}

// Someone else's chat gets no card, attended or not, for an email user-1
// reviews; nor does a card user-1 approved send it from there. The channel's
// org mailbox changes nothing: it is still only the reviewer's to send.
func TestOnlyTheReviewersChatSends(t *testing.T) {
	for name, channels := range map[string][]store.GtmChannel{
		"the sender's own mailbox": nil,
		"an org mailbox":           {gmailChannel("ch-1", "conn-org")},
	} {
		t.Run(name, func(t *testing.T) {
			it := approvedEmail()
			if channels != nil {
				it.ChannelID = "ch-1"
			}
			sender := &recordingEmail{}
			f := newFixture(t, it, sender, channels...)
			f.items.row.ReviewerEnforced = true
			for _, unattended := range []bool{false, true} {
				_, err := f.approver.PrepareFor(context.Background(), teammate, sendReq, unattended, sendRun)
				require.ErrorIs(t, err, gtm.ErrNotReviewer)
			}
			card, err := f.approver.Prepare(context.Background(), agent, sendReq, false)
			require.NoError(t, err)
			_, err = f.approver.Execute(approvedCtx(card.Hash), teammate, sendReq, sendRun)
			require.ErrorIs(t, err, gtm.ErrNotReviewer)
			assert.Zero(t, sender.count())

			_, err = f.approver.Execute(approvedCtx(card.Hash), agent, sendReq, sendRun)
			require.NoError(t, err)
			require.Equal(t, 1, sender.count())
			if channels != nil {
				assert.Equal(t, "conn-org", sender.runs[0].ConnectionID, "the channel's mailbox, whoever approves")
			}
		})
	}
}

// What the approval rested on changes before the send.
func TestSendRechecksTheReviewer(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(f *fixture)
		want   error
	}{
		"another reviewer": {func(f *fixture) {
			f.items.mu.Lock()
			defer f.items.mu.Unlock()
			other := "user-2"
			f.items.row.ReviewerUserID = &other
		}, gtm.ErrNotReviewer},
		"no reviewer": {func(f *fixture) {
			f.items.mu.Lock()
			defer f.items.mu.Unlock()
			f.items.row.ReviewerUserID = nil
		}, gtm.ErrNotReviewer},
		"their Gmail is disconnected": {func(f *fixture) {
			f.conns.mu.Lock()
			defer f.conns.mu.Unlock()
			f.conns.user["conn-default"].Status = core.ConnectionStatusRevoked
		}, email.ErrNoGmailAccount},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &recordingEmail{}
			f := newFixture(t, approvedEmail(), sender)
			f.items.row.ReviewerEnforced = true
			card, err := f.approver.Prepare(context.Background(), agent, sendReq, false)
			require.NoError(t, err)
			tc.change(f)
			_, err = f.approver.Execute(approvedCtx(card.Hash), agent, sendReq, sendRun)
			require.ErrorIs(t, err, tc.want)
			assert.Zero(t, sender.count(), "and never from another mailbox")
		})
	}
	assert.Contains(t, email.ErrNoGmailAccount.Error(), "assign the email to someone whose Gmail is connected")
}
