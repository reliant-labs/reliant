// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// reviewNotes is the tail #4603's templates append to every voice-passed
// draft.
const reviewNotes = "\n\n---\n\n" + ReviewNotesHeading + "\n\n- Voice passes: drafted by claude-sonnet-5; critique by gpt-5; edit by gemini-3."

func TestUnfinishedMarkers(t *testing.T) {
	assert.Nil(t, UnfinishedMarkers("Launch week", "We shipped it", "Hi Ann,\n\nWe shipped it. [1] and [Founders] are not placeholders.\n\n## Sources\n\nA plain heading."), "a clean item has none")

	got := UnfinishedMarkers("Investor update, [FOUNDER: month]", "",
		"[FOUNDER: the one or two sentences that matter most]\n\n| Cash | [FOUNDER] | [FOUNDER] |\n\nThanks,\n[FOUNDER …\n\n---\n\n"+SourcesHeading+"\n\n- x\n\n### review notes (DELETE this section before it goes out)\n\n"+DeckReviewNotesHeading)
	want := []UnfinishedMarker{
		{UnfinishedFounderPlaceholder, "title", 1, "[FOUNDER: month]"},
		{UnfinishedFounderPlaceholder, "body_md", 1, "[FOUNDER: the one or two sentences that matter most]"},
		{UnfinishedFounderPlaceholder, "body_md", 3, "[FOUNDER]"},
		{UnfinishedFounderPlaceholder, "body_md", 3, "[FOUNDER]"},
		{UnfinishedFounderPlaceholder, "body_md", 6, "[FOUNDER …"},
		{UnfinishedSources, "body_md", 10, SourcesHeading},
		{UnfinishedReviewNotes, "body_md", 14, ReviewNotesHeading},
		{UnfinishedReviewNotes, "body_md", 16, DeckReviewNotesHeading},
	}
	assert.Equal(t, want, got, "each marker with its field and line; a heading matched on its words, any level or case")

	sub := UnfinishedMarkers("", "Update from [FOUNDER: your name]", "")
	require.Len(t, sub, 1)
	assert.Equal(t, "email_subject", sub[0].Field)

	long := UnfinishedMarkers("", "", "[FOUNDER: "+strings.Repeat("x", 200)+"]")
	require.Len(t, long, 1)
	assert.Len(t, []rune(long[0].Text), maxMarkerText, "a placeholder's text is clipped")
}

// Notes an agent words itself, which no template heading matches.
const (
	headingNotes = "Hi Sam,\n\nA short hello.\n\n## Notes (delete before sending)\n\n- Checked the pricing page."
	bracketNotes = "Hi Sam,\n\nA short hello.\n\n[NOTES FOR THE REVIEWER, delete everything from this line before sending]\nWhy Sam: runs a bakery."
)

func TestUnfinishedMarkers_ReviewerNotesInAnyWording(t *testing.T) {
	assert.Equal(t, []UnfinishedMarker{{UnfinishedReviewNotes, "body_md", 5, "## Notes (delete before sending)"}}, UnfinishedMarkers("", "", headingNotes))
	assert.Equal(t, []UnfinishedMarker{{UnfinishedReviewNotes, "body_md", 5, "[NOTES FOR THE REVIEWER, delete everything from this line before sending]"}}, UnfinishedMarkers("", "", bracketNotes))

	for _, line := range []string{
		"## Notes for the reviewer (delete before publishing)",
		"### Reviewer notes",
		"**Reviewer's note:** the price is from the docs.",
		"> Note to the reviewer: check the date.",
		"Note for the reviewer - check the date.",
		"Comments for approvers:",
		"[Internal note: ask Ann first]",
		"[INTERNAL ONLY]",
		"<!-- internal notes: ask Ann first -->",
		"**Why this person** (remove this section before it goes out)",
		"## Evidence, strip before posting",
		"--- delete everything below this line before sending ---",
		"Please remove this paragraph before publishing.",
		"(cut this before sharing)",
		"Context (not part of the email)",
		"Do not send this section.",
		"- Delete these notes prior to sending",
		"## Notes for the reviewer: DELETE THIS SECTION before you activate the share link",
		"**Import note (2026-01-02):** from the old calendar.",
		"**Claims check (check_gtm_claims, 2026-01-02): BLOCKING.** One number has no source.",
	} {
		m := UnfinishedMarkers("", "", line)
		if assert.Len(t, m, 1, line) {
			assert.Equal(t, UnfinishedReviewNotes, m[0].Kind, line)
		}
	}
}

// What an email or a post may well say to its own reader.
func TestUnfinishedMarkers_LeavesOrdinaryTextAlone(t *testing.T) {
	for _, line := range []string{
		"## Release notes",
		"## Notes",
		"**Note:** prices exclude tax.",
		"Note to editors: Acme was founded in 2019.",
		"## A note to founders",
		"Notes for reviewers are underrated.",
		"## Review notes are a team habit",
		"Internal tools deserve care.",
		"## Internal comments in your codebase",
		"Remove the old config before publishing the package.",
		"Delete this file before you publish.",
		"## Delete unused branches before you post a release",
		"## What to remove before sending a cold email",
		"We delete your data before sharing any report.",
		"You can remove a row before sending the form.",
		"Your code review notes land in the pull request.",
		"[Review notes](https://example.com/notes) from the last sprint.",
		"Reply \"unsubscribe\" and we stop.",
		"- Delete the branch",
		"Import notes from Evernote in one click.",
		"## Import notes from Evernote",
		"Claims check out: every number has a source.",
	} {
		assert.Empty(t, UnfinishedMarkers(line, line, line), line)
	}
}

// The refusal says which line to remove, and quotes none of the draft.
func TestUnfinishedDraftError_ReviewerNoteLine(t *testing.T) {
	err := refuseUnfinished("it-1", "T", "", bracketNotes, "approve it")
	require.ErrorIs(t, err, ErrUnfinishedDraft)
	assert.Contains(t, err.Error(), "a note to the reviewer (body_md, line 5)")
	assert.NotContains(t, err.Error(), "NOTES FOR THE REVIEWER")
}

// Every path that lets an item out refuses a note in an agent's own words.
func TestUnfinished_ReviewerNotesOnEveryPath(t *testing.T) {
	for name, body := range map[string]string{"heading": headingNotes, "bracketed line": bracketNotes} {
		t.Run(name, func(t *testing.T) {
			t.Run("approve", func(t *testing.T) {
				f := newFixture(t)
				it := f.leaveMarkers(t, f.mail(t, FormatColdOutreach, ItemReview, ""), body)
				_, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
				requireUnfinished(t, err, "approve it")
			})
			t.Run("auto-approve rule", func(t *testing.T) {
				f := newFixture(t)
				_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove,
					Settings: AutoRuleSettings{Name: "Posts", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatLongPost}}})
				require.NoError(t, err)
				it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatLongPost, Title: "Post", BodyMD: body, Status: ItemReview})
				require.NoError(t, err)
				assert.Equal(t, ItemReview, it.Status)
			})
			t.Run("send by card", func(t *testing.T) {
				f := newFixture(t)
				it := f.leaveMarkers(t, f.mail(t, FormatEmail, ItemApproved, ""), body)
				_, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"}})
				requireUnfinished(t, err, "send it")
				assert.Zero(t, f.email.CallCount("Send"))
			})
			t.Run("auto-send rule, from approved and from review", func(t *testing.T) {
				for _, st := range []ItemStatus{ItemApproved, ItemReview} {
					f := newFixture(t)
					f.emailRule(t, func(r *AutoRuleSettings) { r.SendFromReview = true })
					it := f.leaveMarkers(t, f.mail(t, FormatEmail, st, ""), body)
					_, err := f.evaluate(it, "c1")
					assert.Contains(t, refusal(t, err).Reason, "review notes")
					_, err = f.autoSend(it, "c1")
					requireUnfinished(t, err, "send it")
					assert.Zero(t, f.email.CallCount("Send"))
				}
			})
			t.Run("a due follow-up", func(t *testing.T) {
				f := newFixture(t)
				first := f.mail(t, FormatEmail, ItemApproved, "")
				_, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: first.ID, ExpectedRevision: first.Revision, ApprovalHash: ApprovalHash(first), Run: EmailRun{RunID: "run-1"}})
				require.NoError(t, err)
				f.emailRule(t, func(r *AutoRuleSettings) { r.SendFromReview = true })
				off := false
				fu, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Nudge", EmailSubject: "Again", BodyMD: body,
					FollowUpOfItemID: first.ID, FollowUpAfterDays: 3, InThread: &off, Status: ItemReview})
				require.NoError(t, err)
				f.advance(4 * 24 * time.Hour)
				_, err = f.evaluate(fu, "c2")
				assert.Contains(t, refusal(t, err).Reason, "review notes")
				_, err = f.autoSend(fu, "c2")
				requireUnfinished(t, err, "send it")
				assert.Equal(t, 1, f.email.CallCount("Send"), "only the first email went out")
			})
			t.Run("publish to the blog", func(t *testing.T) {
				f, host := blogFixture(t)
				setUpBlog(t, f, host)
				it := f.leaveMarkers(t, f.post(t, FormatLongPost, "blog", ItemApproved), body)
				_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
				requireUnfinished(t, err, "publish it")
			})
			t.Run("create its ad", func(t *testing.T) {
				f, calls, _ := adsFixture(t)
				setCaps(t, f)
				it := adItem(t, f, ItemReview)
				ad, err := f.svc.SaveAdDraft(ctx(), agent, metaDraft(it.ID))
				require.NoError(t, err)
				f.leaveMarkers(t, it, body)
				got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
				require.NoError(t, err)
				row, err := f.store.GetAdSpec(ctx(), orgA, ad.ID)
				require.NoError(t, err)
				item, err := f.store.GetItem(ctx(), orgA, got.ID)
				require.NoError(t, err)
				caps, err := f.svc.(*service).adCaps(ctx(), orgA)
				require.NoError(t, err)
				press := f.svc.(*service).adPress(row, item, caps)
				_, err = f.svc.CreateAdPaused(ctx(), person, AdPressInput{AdID: ad.ID, ExpectedHash: press.Hash})
				requireUnfinished(t, err, "create its ad")
				assert.Empty(t, calls.called(metaCreate))
				assert.Equal(t, string(ItemReview), f.store.items[it.ID].Status, "the press approved nothing")
			})
		})
	}
}

func TestUnfinishedDraftError_NamesEachMarkerAndWhere(t *testing.T) {
	err := refuseUnfinished("it-1", "T", "", "Hi [FOUNDER: name]\n"+ReviewNotesHeading, "approve it")
	var ue *UnfinishedDraftError
	require.ErrorAs(t, err, &ue)
	require.ErrorIs(t, err, ErrUnfinishedDraft)
	msg := err.Error()
	assert.Contains(t, msg, "item it-1")
	assert.Contains(t, msg, "an unfilled [FOUNDER] placeholder (body_md, line 1)")
	assert.Contains(t, msg, `the heading "`+ReviewNotesHeading+`" (body_md, line 2)`)
	assert.Contains(t, msg, "then approve it again")
	assert.NotContains(t, msg, "name]", "never a placeholder's own words")
	assert.NoError(t, refuseUnfinished("it-1", "T", "S", "Clean", "approve it"))
}

// The templates write their delete-before-it-goes-out headings from the
// constants the guard matches, so a reworded heading cannot slip past it.
func TestTemplatesWriteTheGuardedHeadings(t *testing.T) {
	assert.Contains(t, voiceReviewNotes("['x']"), ReviewNotesHeading)
	heading := regexp.MustCompile(`#+ *(?i:review notes|sources) *\(delete[^)]*\)`)
	seen := map[string]bool{}
	for _, d := range DefaultWorkflowTemplates() {
		for _, h := range heading.FindAllString(d.Definition, -1) {
			assert.Contains(t, []string{ReviewNotesHeading, DeckReviewNotesHeading, SourcesHeading}, h, "%s writes a heading the guard does not know", d.Key)
			seen[h] = true
			assert.NotEmpty(t, UnfinishedMarkers("", "", h), "%s: %s", d.Key, h)
		}
	}
	assert.True(t, seen[ReviewNotesHeading], "the drafting templates write review notes")
	assert.True(t, seen[DeckReviewNotesHeading], "the deck writer writes a review notes slide")
	assert.True(t, seen[SourcesHeading], "the investor update writes its Sources section")
}

// leaveMarkers writes body onto an item as stored, as a release before the
// guard could have approved it: the paths past approval check again.
func (f *fixture) leaveMarkers(t *testing.T, it Item, body string) Item {
	t.Helper()
	f.store.items[it.ID].BodyMd = body
	got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
	require.NoError(t, err)
	require.NotEmpty(t, got.UnfinishedMarkers, "every read carries the markers")
	return got
}

func requireUnfinished(t *testing.T, err error, action string) {
	t.Helper()
	var ue *UnfinishedDraftError
	require.ErrorAs(t, err, &ue)
	require.ErrorIs(t, err, ErrUnfinishedDraft)
	assert.Equal(t, action, ue.Action)
}

func TestUnfinished_ApproveAndScheduleRefused(t *testing.T) {
	f := newFixture(t)
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatLongPost, Title: "Post", BodyMD: "A post." + reviewNotes, Status: ItemReview})
	require.NoError(t, err)
	require.Len(t, it.UnfinishedMarkers, 1)

	_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(ItemApproved)})
	requireUnfinished(t, err, "approve it")
	_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: ptr("A post. [FOUNDER]"), Status: ptr(ItemApproved)})
	requireUnfinished(t, err, "approve it")
	assert.Equal(t, string(ItemReview), f.store.items[it.ID].Status, "nothing changed")

	// The person deletes the notes: a clean item is approved.
	ok, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: ptr("A post."), Status: ptr(ItemApproved)})
	require.NoError(t, err)
	assert.Equal(t, ItemApproved, ok.Status)
	assert.Empty(t, ok.UnfinishedMarkers)

	// One approved before the guard is not scheduled, nor marked published.
	old := f.leaveMarkers(t, ok, "A post. [FOUNDER: a date]")
	_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: old.ID, ExpectedRevision: old.Revision, Status: ptr(ItemScheduled), ScheduledAt: ptr(t0.AddDate(0, 0, 1))})
	requireUnfinished(t, err, "schedule it")
	_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: old.ID, ExpectedRevision: old.Revision, Status: ptr(ItemPublished), PublishedURL: ptr("https://example.com/p")})
	requireUnfinished(t, err, "mark it published")
}

func TestUnfinished_AutoApproveLeavesItInReview(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove,
		Settings: AutoRuleSettings{Name: "Posts", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatLongPost}}})
	require.NoError(t, err)
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatLongPost, Title: "Post", BodyMD: "A post." + reviewNotes, Status: ItemReview})
	require.NoError(t, err)
	assert.Equal(t, ItemReview, it.Status, "no rule approves a draft with review notes")
	it, err = f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: ptr("Thanks, [FOUNDER: your name]")})
	require.NoError(t, err)
	assert.Equal(t, ItemReview, it.Status, "nor one with a placeholder")
	assert.Empty(t, f.store.auto.actions)

	clean, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatLongPost, Title: "Post", BodyMD: "A post.", Status: ItemReview})
	require.NoError(t, err)
	assert.Equal(t, ItemApproved, clean.Status, "a clean one still is")
}

func TestUnfinished_SendRefused(t *testing.T) {
	t.Run("card", func(t *testing.T) {
		f := newFixture(t)
		it := f.leaveMarkers(t, f.mail(t, FormatEmail, ItemApproved, ""), "Hello"+reviewNotes)
		_, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"}})
		requireUnfinished(t, err, "send it")
		assert.Zero(t, f.email.CallCount("Send"))
		assert.Empty(t, f.store.items[it.ID].ApprovalHash, "no hold was taken")
	})
	t.Run("auto-send rule", func(t *testing.T) {
		f := newFixture(t)
		f.emailRule(t, nil)
		it := f.leaveMarkers(t, f.mail(t, FormatEmail, ItemApproved, ""), "Hi [FOUNDER: first name],\n\nHello")
		_, err := f.evaluate(it, "c1")
		assert.Contains(t, refusal(t, err).Reason, "placeholder")
		_, err = f.autoSend(it, "c1")
		requireUnfinished(t, err, "send it")
		assert.Zero(t, f.email.CallCount("Send"))
	})
	t.Run("a clean email goes out", func(t *testing.T) {
		f := newFixture(t)
		it := f.mail(t, FormatEmail, ItemApproved, "")
		sent, err := f.svc.SendItemEmail(ctx(), person, SendItemEmailInput{ItemID: it.ID, ExpectedRevision: it.Revision, ApprovalHash: ApprovalHash(it), Run: EmailRun{RunID: "run-1"}})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
	})
}

func TestUnfinished_PublicationRefused(t *testing.T) {
	t.Run("compose record", func(t *testing.T) {
		f := newFixture(t)
		it := f.leaveMarkers(t, f.post(t, FormatShortPost, "linkedin", ItemApproved), "Post\n\n"+ReviewNotesHeading)
		_, _, err := f.svc.RecordItemPublication(ctx(), person, RecordItemPublicationInput{
			ItemID: it.ID, ChannelID: f.channel(t, "linkedin").ID, PostURL: "https://www.linkedin.com/feed/update/urn:li:activity:7/",
		})
		requireUnfinished(t, err, "record the publication")
		assert.Equal(t, string(ItemApproved), f.store.items[it.ID].Status)
	})
	t.Run("blog", func(t *testing.T) {
		f, host := blogFixture(t)
		setUpBlog(t, f, host)
		it := f.leaveMarkers(t, f.post(t, FormatLongPost, "blog", ItemApproved), "Post\n\n[FOUNDER: a quote]")
		_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		requireUnfinished(t, err, "publish it")
		assert.NotContains(t, host.sites[orgA], "item/index.html")
	})
	t.Run("a blog post held before the guard is released when its time comes, never published", func(t *testing.T) {
		f, host := blogFixture(t)
		setUpBlog(t, f, host)
		it := f.post(t, FormatLongPost, "blog", ItemScheduled)
		later := f.now.Add(24 * time.Hour)
		f.store.items[it.ID].ScheduledAt = &later
		// As a release before the guard pressed it: the text with its
		// review notes, and the hold's hash over exactly that text.
		f.store.items[it.ID].BodyMd = "Post" + reviewNotes
		_, _, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		requireUnfinished(t, err, "publish it")
		f.store.items[it.ID].BodyMd = "Post"
		_, held, _, err := f.svc.PublishItemToBlog(ctx(), person, PublishItemToBlogInput{ItemID: it.ID})
		require.NoError(t, err)
		require.Equal(t, PublicationHeld, held.Status)
		row := f.store.items[it.ID]
		row.BodyMd = "Post" + reviewNotes
		f.store.pubs[held.ID].ApprovalHash = hostedBlogHash(row.ID, row.Revision, row.Title, row.BodyMd)

		f.advance(25 * time.Hour)
		run, err := f.svc.RunBlogPublisher(ctx(), agent)
		require.NoError(t, err)
		assert.Empty(t, run.Published)
		require.Len(t, run.Released, 1)
		assert.Equal(t, PublicationNotPublished, PublicationStatus(f.store.pubs[held.ID].Status))
		assert.Equal(t, blogErrUnfinished, f.store.pubs[held.ID].FailureCode)
		assert.NotContains(t, host.sites[orgA], "item/index.html")
	})
}

func TestUnfinished_ShareLinkActivationRefused(t *testing.T) {
	c := context.Background()
	f := newShareFixture(t, testShareOrigin)
	it := f.item(t, "Deck\n\n---\n\n"+DeckReviewNotesHeading+"\n\n- notes")

	_, err := f.svc.CreateShareLink(c, person, CreateShareLinkInput{ItemID: it.ID, Activate: true})
	requireUnfinished(t, err, "activate the link")

	draft, err := f.svc.CreateShareLink(c, agent, CreateShareLinkInput{ItemID: it.ID})
	require.NoError(t, err, "a DRAFT link shows nothing, so it may be made")
	_, err = f.svc.ActivateShareLink(c, person, ShareLinkRef{ID: draft.ID, ExpectedRevision: draft.Revision})
	requireUnfinished(t, err, "activate the link")

	clean := f.item(t, "Deck")
	live, err := f.svc.CreateShareLink(c, person, CreateShareLinkInput{ItemID: clean.ID, Activate: true})
	require.NoError(t, err)
	assert.Equal(t, ShareLinkActive, live.Status)
}
