// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestShareTokensIn(t *testing.T) {
	a, b := strings.Repeat("A", 22), strings.Repeat("b", 21)+"_"
	body := "Read it: " + testShareOrigin + "/s/" + a + ".\nAgain <" + strings.ToUpper(testShareOrigin) + "/s/" + a + ">\n" +
		"[deck](" + testShareOrigin + "/s/" + b + ") and https://elsewhere.example/s/" + strings.Repeat("C", 22) + " and " + testShareOrigin + "/s/short"
	assert.Equal(t, []string{a, b, "short"}, ShareTokensIn(testShareOrigin, body), "distinct, in order, this origin's only")
	assert.True(t, ValidShareToken(a))
	assert.False(t, ValidShareToken("short"))
	assert.Nil(t, ShareTokensIn("", body), "no origin, no links")
}

// An approved email that names share links: the person's card activates
// its DRAFT links with the send, an auto-send never does, and a revoked or
// unknown link stops the send.
func TestEmailActivatesItsShareLinks(t *testing.T) {
	ctx := context.Background()
	newSender := func(t *testing.T) (*shareFixture, *MockEmail) {
		f := newShareFixture(t, testShareOrigin)
		em := &MockEmail{SendFunc: sendsAs("gmail-share")}
		f.svc.(*service).email = em
		return f, em
	}
	mail := func(t *testing.T, f *shareFixture, body string) Item {
		t.Helper()
		it, err := f.svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatEmail, Title: "November update", BodyMD: body, EmailTo: []string{"jane@acme.example"}, EmailSubject: "November"})
		require.NoError(t, err)
		it, err = f.svc.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		return it
	}
	send := func(f *shareFixture, it Item) (Item, error) {
		return f.svc.SendItemEmail(ctx, agent, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"}})
	}

	t.Run("the card's send activates the DRAFT link in its body, as the approving owner", func(t *testing.T) {
		f, em := newSender(t)
		memo := f.item(t, "The November update.")
		link, err := f.svc.CreateShareLink(ctx, agent, CreateShareLinkInput{ItemID: memo.ID})
		require.NoError(t, err)
		it := mail(t, f, "Jane, this month's update: "+link.URL)
		sent, err := send(f, it)
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Equal(t, 1, em.CallCount("Send"))

		row, err := f.st.GetShareLink(ctx, orgA, link.ID)
		require.NoError(t, err)
		assert.Equal(t, string(ShareLinkActive), row.Status)
		assert.Equal(t, agent.UserID, row.ActivatedBy, "the owner whose card sent it")
		got, err := f.open(tokenOf(t, link.URL), ShareViewPage, ShareClientBrowser)
		require.NoError(t, err)
		assert.Equal(t, "The November update.", got.BodyMD)
	})

	t.Run("an auto-send rule never covers an email naming a DRAFT link", func(t *testing.T) {
		f, em := newSender(t)
		link, err := f.svc.CreateShareLink(ctx, agent, CreateShareLinkInput{ItemID: f.item(t, "memo").ID})
		require.NoError(t, err)
		it := mail(t, f, "See "+link.URL)
		_, err = f.svc.EvaluateAutoSend(ctx, agent, EvaluateAutoSendInput{
			ItemID: it.ID, ExpectedRevision: it.Revision, CardHash: ApprovalHash(it) + ".x",
			Run: EmailRun{RunID: "run-1", ToolCallID: "call-1"},
		})
		var refused *AutoRefusalError
		require.ErrorAs(t, err, &refused)
		assert.Contains(t, refused.Reason, "share links")

		_, err = f.svc.SendItemEmail(ctx, agent, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it),
			Run: EmailRun{RunID: "run-1"}, Auto: &AutoSendInput{SenderAddress: "me@reliant.test"}})
		require.ErrorAs(t, err, &refused)
		assert.Zero(t, em.CallCount("Send"))
		row, err := f.st.GetShareLink(ctx, orgA, link.ID)
		require.NoError(t, err)
		assert.Equal(t, string(ShareLinkDraft), row.Status)
	})

	t.Run("a revoked or unknown link stops the send, and nothing is activated", func(t *testing.T) {
		f, em := newSender(t)
		memo := f.item(t, "memo")
		draft, err := f.svc.CreateShareLink(ctx, agent, CreateShareLinkInput{ItemID: memo.ID})
		require.NoError(t, err)
		gone, err := f.svc.CreateShareLink(ctx, person, CreateShareLinkInput{ItemID: memo.ID})
		require.NoError(t, err)
		_, err = f.svc.RevokeShareLink(ctx, person, ShareLinkRef{ID: gone.ID, ExpectedRevision: gone.Revision})
		require.NoError(t, err)

		for name, body := range map[string]string{
			"revoked":   draft.URL + " and " + gone.URL,
			"unknown":   draft.URL + " and " + testShareOrigin + "/s/" + strings.Repeat("A", 22),
			"malformed": draft.URL + " and " + testShareOrigin + "/s/nope",
		} {
			t.Run(name, func(t *testing.T) {
				_, err := send(f, mail(t, f, body))
				require.ErrorIs(t, err, ErrShareLinkNotSendable)
			})
		}
		assert.Zero(t, em.CallCount("Send"))
		row, err := f.st.GetShareLink(ctx, orgA, draft.ID)
		require.NoError(t, err)
		assert.Equal(t, string(ShareLinkDraft), row.Status, "a refused send activates nothing")
	})

	t.Run("an email with no share links sends as before", func(t *testing.T) {
		f, em := newSender(t)
		_, err := send(f, mail(t, f, "No links here: https://acme.example/s/"+strings.Repeat("A", 22)))
		require.NoError(t, err)
		assert.Equal(t, 1, em.CallCount("Send"))
	})
}
