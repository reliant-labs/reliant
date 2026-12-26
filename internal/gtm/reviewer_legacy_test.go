package gtm

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentAssignsNonEmailReviewer(t *testing.T) {
	for _, status := range []ItemStatus{ItemDraft, ItemReview} {
		for _, email := range []bool{false, true} {
			f := newFixture(t)
			f.svc.(*service).members = &orgPeople{live: []string{alice.UserID, bob.UserID}}
			it := mustCreate(t, f.svc, alice, CreateItemInput{Format: FormatShortPost, Title: "Post"})
			f.store.items[it.ID].Status = string(status)
			in := UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, ReviewerUserID: &bob.UserID}
			if email {
				in.Format = ptr(FormatEmail)
				in.EmailTo = ptr([]string{"a@example.com"})
				in.EmailSubject = ptr("News")
			}
			got, err := f.svc.UpdateItem(ctx(), bobsAgent, in)
			if email {
				require.ErrorIs(t, err, ErrPersonOnly)
			} else {
				require.NoError(t, err)
				require.Equal(t, bob.UserID, got.ReviewerUserID)
			}
		}
	}
}

// These rows represent emails saved before reviewer assignment existed. Old
// request shapes remain usable; legacy eligibility is not inferred from NULL.
func TestLegacyEmailRelease(t *testing.T) {
	for _, route := range []string{"approve", "card", "send", "mark", "auto", "auto from review"} {
		t.Run(route, func(t *testing.T) {
			f, _, it := releaseFixture(t)
			row := f.store.items[it.ID]
			row.ReviewerUserID, row.ReviewerEnforced = nil, false
			if route == "approve" || route == "auto from review" {
				row.Status = string(ItemReview)
			}
			var err error
			switch route {
			case "approve":
				_, err = f.svc.UpdateItem(ctx(), bob, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
			case "card":
				err = f.svc.CheckReviewer(ctx(), bob, it.ID)
			case "mark":
				_, err = f.svc.MarkItemEmailSent(ctx(), bob, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision})
			case "send":
				_, err = f.svc.SendItemEmail(ctx(), bob, f.send(it))
			default:
				f.emailRule(t, func(s *AutoRuleSettings) { s.SendFromReview = route == "auto from review" })
				current := itemFromRow(row)
				_, err = f.svc.EvaluateAutoSend(ctx(), bobsAgent, EvaluateAutoSendInput{ItemID: it.ID, ExpectedRevision: it.Revision, ConnectionID: autoConn, SenderAddress: autoSender, CardHash: ApprovalHash(current) + ".sender", Run: autoRunFor("call-1")})
				require.NoError(t, err)
				_, err = f.svc.SendItemEmail(ctx(), bobsAgent, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(current), Run: autoRunFor("call-1"), Auto: &AutoSendInput{SenderAddress: autoSender}})
			}
			require.NoError(t, err)
		})
	}
}

func TestCreateEmailReviewerContract(t *testing.T) {
	for _, aware := range []bool{false, true} {
		for _, followUp := range []bool{false, true} {
			f, _, parent := releaseFixture(t)
			in := emailInput("new email")
			in.ReviewerEnforced = aware
			creator := alice
			if followUp {
				creator = bobsAgent
				in.FollowUpOfItemID = parent.ID
				in.FollowUpAfterDays = 3
			}
			it := mustCreate(t, f.svc, creator, in)
			require.Equal(t, alice.UserID, it.ReviewerUserID)
			require.Equal(t, aware, it.ReviewerEnforced)
			err := f.svc.CheckReviewer(ctx(), bob, it.ID)
			if aware {
				require.ErrorIs(t, err, ErrNotReviewer)
				_, err = f.svc.UpdateItem(ctx(), bob, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
				require.ErrorIs(t, err, ErrNotReviewer)
			} else {
				require.NoError(t, err, "legacy create requests retain authorization")
			}
		}
	}
}

func TestReviewerOptInIsSticky(t *testing.T) {
	f, _, it := releaseFixture(t)
	row := f.store.items[it.ID]
	row.ReviewerUserID, row.ReviewerEnforced = nil, false
	got, err := f.svc.UpdateItem(ctx(), bob, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, ReviewerUserID: &bob.UserID})
	require.NoError(t, err)
	require.True(t, got.ReviewerEnforced)
	require.Equal(t, ItemReview, got.Status)
	got, err = f.svc.UpdateItem(ctx(), bob, UpdateItemInput{ID: it.ID, ExpectedRevision: got.Revision, ReviewerUserID: ptr("")})
	require.NoError(t, err)
	require.True(t, got.ReviewerEnforced)
	_, err = f.svc.UpdateItem(ctx(), bob, UpdateItemInput{ID: it.ID, ExpectedRevision: got.Revision, Status: ptr(ItemApproved)})
	require.ErrorIs(t, err, ErrNotReviewer)
}
