// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

var (
	itemFormats  = []ItemFormat{FormatShortPost, FormatLongPost, FormatEmail, FormatColdOutreach, FormatVideo, FormatMediaPitch, FormatAd, FormatOther, FormatDeck}
	itemStatuses = []ItemStatus{ItemDraft, ItemReview, ItemApproved, ItemScheduled, ItemSent, ItemPublished, ItemPaused}
)

const (
	maxEmailSubjectLen = 500
	maxApprovalHashLen = 200
	maxGmailIDLen      = 200
)

// agentEditable is an item an agent may edit whole: one no person has
// approved.
func agentEditable(st ItemStatus) bool { return st == ItemDraft || st == ItemReview }

// ListItems lists the org's items; a scheduled range makes it the calendar.
func (s *service) ListItems(ctx context.Context, actor Actor, in ListItemsInput) (ListItemsResult, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ListItemsResult{}, err
	}
	limit, offset, err := page(in.PageSize, in.PageToken, DefaultItemPageSize, MaxItemPageSize)
	if err != nil {
		return ListItemsResult{}, err
	}
	if in.Format != "" && !slices.Contains(itemFormats, in.Format) {
		return ListItemsResult{}, invalid("format", "unknown format")
	}
	if in.Status != "" && !slices.Contains(itemStatuses, in.Status) {
		return ListItemsResult{}, invalid("status", "unknown status")
	}
	from, to := utcPtr(in.ScheduledFrom), utcPtr(in.ScheduledTo)
	if from != nil && to != nil && !from.Before(*to) {
		return ListItemsResult{}, invalid("scheduled_to", "must be after scheduled_from")
	}
	var heldBefore *time.Time
	if in.SendInDoubt {
		heldBefore = ptr(s.inDoubtBefore())
	}
	var notReviewers []string
	if in.ForMe {
		if notReviewers, err = s.othersReviewing(ctx, actor); err != nil {
			return ListItemsResult{}, err
		}
	}
	rows, err := s.store.ListItems(ctx, ItemFilter{
		OrgID: actor.OrgID, CampaignID: in.CampaignID, ChannelID: in.ChannelID, Format: in.Format, Status: in.Status,
		ScheduledFrom: from, ScheduledTo: to, DueBefore: utcPtr(in.DueBefore), FollowUpOf: in.FollowUpOf,
		NeedsResponse: in.NeedsResponse, ContactID: in.ContactID, EventID: in.EventID, HeldBefore: heldBefore, NotReviewers: notReviewers,
		Limit: limit, Offset: offset,
	})
	if err != nil {
		return ListItemsResult{}, err
	}
	rows, next := nextToken(rows, limit, offset)
	return ListItemsResult{Items: itemsFromRows(rows), NextPageToken: next}, nil
}

// GetItem returns one of the org's items.
func (s *service) GetItem(ctx context.Context, actor Actor, in GetItemInput) (Item, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, err
	}
	if err := checkID("id", in.ID); err != nil {
		return Item{}, err
	}
	row, err := s.store.GetItem(ctx, actor.OrgID, in.ID)
	if err != nil {
		return Item{}, s.notFound(ctx, err, "item", in.ID)
	}
	out := itemFromRow(row)
	s.readItemLinks(ctx, &out)
	// An email is sent, never published: only a post has publications.
	if !out.Format.EmailType() {
		if out.LatestPublication, err = s.latestPublication(ctx, actor.OrgID, row.ID); err != nil {
			return Item{}, err
		}
	}
	return out, nil
}

// CreateItem creates a DRAFT or REVIEW item, for a person and an agent
// alike: no item is born approved.
func (s *service) CreateItem(ctx context.Context, actor Actor, in CreateItemInput) (Item, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, err
	}
	if !slices.Contains(itemFormats, in.Format) {
		return Item{}, invalid("format", "required")
	}
	if in.Format.EmailType() {
		in.EmailSubject, in.BodyMD = NormalizeEmailText(in.EmailSubject), NormalizeEmailText(in.BodyMD)
	}
	status := in.Status
	switch status {
	case "":
		status = ItemDraft
	case ItemDraft, ItemReview:
	default:
		return Item{}, invalid("status", "an item is created DRAFT or REVIEW")
	}
	if err := firstErr(
		checkLen("title", in.Title, 1, MaxTitleLen),
		checkLen("body_md", in.BodyMD, 0, MaxBodyLen),
		checkSubject(in.EmailSubject),
		checkRecipients(in.EmailTo),
		checkEmailFields(in.Format, in.EmailTo, in.EmailSubject),
		checkPublishPRURL(in.Format, in.PublishPRURL),
		checkLen("idempotency_key", strings.TrimSpace(in.IdempotencyKey), 0, MaxIdempotencyKeyLen),
	); err != nil {
		return Item{}, err
	}
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	if in.FollowUpOfItemID == "" && in.FollowUpAfterDays != 0 {
		return Item{}, invalid("follow_up_after_days", "only a follow-up (follow_up_of_item_id) has days")
	}
	if in.UTMTagging == "" {
		in.UTMTagging = UTMTaggingAuto
	}
	if err := checkUTMTagging("utm_tagging", in.UTMTagging); err != nil {
		return Item{}, err
	}
	reviewer, err := s.newReviewer(ctx, actor, in)
	if err != nil {
		return Item{}, err
	}
	createdChat, createdWorkflow := s.draftedIn(ctx, actor)
	now := s.now()
	var out Item
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		if in.IdempotencyKey != "" {
			held, err := s.store.FindItemByIdempotencyKey(ctx, actor.OrgID, in.IdempotencyKey)
			switch {
			case err == nil:
				out = itemFromRow(held)
				out.Existing = true
				return nil
			case !errors.Is(err, ErrNotFound):
				return err
			}
		}
		if err := firstErr(
			s.checkCampaignLink(ctx, actor.OrgID, in.CampaignID),
			s.checkChannelLink(ctx, actor.OrgID, in.ChannelID),
			s.checkEventLink(ctx, actor.OrgID, in.EventID),
		); err != nil {
			return err
		}
		row := &store.GtmItem{
			// Assigned here, not by the insert: utm_content names it.
			ID:           ulid.Make().String(),
			OrgID:        actor.OrgID,
			CampaignID:   strPtrOrNil(in.CampaignID),
			Format:       string(in.Format),
			ChannelID:    strPtrOrNil(in.ChannelID),
			Title:        in.Title,
			BodyMd:       in.BodyMD,
			Status:       string(status),
			ScheduledAt:  utcPtr(in.ScheduledAt),
			EmailTo:      slices.Clone(in.EmailTo),
			EmailSubject: in.EmailSubject,
			Revision:     1,
			CreatedAt:    now,
			UpdatedAt:    now,
			ContactID:    strPtrOrNil(in.ContactID),
			PublishPrURL: strPtrOrNil(in.PublishPRURL),
			UtmTagging:   string(in.UTMTagging),
			EventID:      strPtrOrNil(in.EventID),
			// Never rewritten: an update leaves it (itemUpdateCols).
			IdempotencyKey:   in.IdempotencyKey,
			ReviewerUserID:   strPtrOrNil(reviewer),
			ReviewerEnforced: in.ReviewerEnforced || in.ReviewerUserID != nil,
			// Never rewritten either: who drafted it stays who drafted it.
			CreatedChatID:     createdChat,
			CreatedWorkflowID: createdWorkflow,
		}
		if err := setFollowUp(row, strPtrOrNil(in.FollowUpOfItemID), &in.FollowUpAfterDays, in.InThread); err != nil {
			return err
		}
		// A follow-up's link, date and (in thread) subject, and what it
		// takes from its first email: before the contact fills recipients.
		parent, err := s.applyFollowUp(ctx, actor.OrgID, row, followUpSave{dated: in.ScheduledAt != nil, subject: &in.EmailSubject})
		if err != nil {
			return err
		}
		if parent != nil {
			inheritFollowUp(row, parent)
			if err := s.checkChannelLink(ctx, actor.OrgID, deref(row.ChannelID)); err != nil {
				return err
			}
		}
		// The contact it is for: the org's, not suppressed for an email, and
		// the email's recipient when it names none.
		if err := s.itemContact(ctx, actor.OrgID, row, false); err != nil {
			return err
		}
		// Before the agent's snapshot and any auto-approval: the tagged
		// body is the one reviewed and approved.
		linkNote, domains, err := s.tagItem(ctx, row, nil)
		if err != nil {
			return err
		}
		if err := checkLen("body_md", row.BodyMd, 0, MaxBodyLen); err != nil {
			return err
		}
		if err := s.snapshotAgentDraft(ctx, actor, row); err != nil {
			return err
		}
		// An ITEM_APPROVE rule approves an item created in REVIEW, in this
		// transaction.
		auto, err := s.autoApprove(ctx, row)
		if err != nil {
			return err
		}
		if err := s.store.CreateItem(ctx, row); err != nil {
			return err
		}
		if err := s.requeue(ctx, actor.UserID, nil, row); err != nil {
			return err
		}
		if err := s.recordAutoApprove(ctx, auto, row.ID); err != nil {
			return err
		}
		note, err := s.draftedForContact(ctx, actor, row)
		if err != nil {
			return err
		}
		out = itemFromRow(row)
		out.ContactNote = note
		itemLinks(&out, row.BodyMd, domains, linkNote)
		return nil
	})
	return out, err
}

// UpdateItem changes an item's fields and moves its status along the
// lifecycle (checkTransition). An agent touches DRAFT and REVIEW items only.
// A content change to an APPROVED or SCHEDULED item drops it to REVIEW; a
// date alone does not, so a person may date an APPROVED email and it stays
// APPROVED; a new reviewer on an APPROVED email does. A SENT item is final.
func (s *service) UpdateItem(ctx context.Context, actor Actor, in UpdateItemInput) (Item, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, err
	}
	if err := firstErr(checkID("id", in.ID), checkRevision(in.ExpectedRevision), checkItemUpdate(in)); err != nil {
		return Item{}, err
	}
	if in.ReviewerUserID != nil {
		if err := s.checkReviewer(ctx, actor, *in.ReviewerUserID); err != nil {
			return Item{}, err
		}
	}
	linked, err := s.agentLinkReviewer(ctx, actor, in)
	if err != nil {
		return Item{}, err
	}
	var out Item
	err = s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, actor.OrgID, in.ID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ID)
		}
		cur := ItemStatus(row.Status)
		if cur == ItemSent {
			return ErrSentIsFinal
		}
		// A held item (a send started and not recorded) is frozen, for a
		// person too: changing it mid-send would let a second send out. Only
		// ResolveInDoubtSend lifts the hold.
		if held(row) {
			return s.inDoubt(row)
		}
		if row.Revision != in.ExpectedRevision {
			return conflict(in.ID, in.ExpectedRevision, row.Revision)
		}
		if !actor.Person() && !agentEditable(cur) && !publishPRURLOnly(in) {
			return personOnly("change an item that is " + statusWord(cur))
		}
		if in.PublishedURL != nil && !actor.Person() {
			return personOnly("record where an item was published")
		}
		before, prev := itemContent(row), *row
		if err := s.applyItemUpdate(ctx, actor.OrgID, row, in); err != nil {
			return err
		}
		if err := agentReviewer(actor, &prev, row, linked); err != nil {
			return err
		}
		// A follow-up's date and (in thread) subject follow from its first
		// email on every save.
		if _, err := s.applyFollowUp(ctx, actor.OrgID, row, followUpSave{dated: in.ScheduledAt != nil || in.ClearScheduledAt, subject: in.EmailSubject}); err != nil {
			return err
		}
		if err := checkPublishPRURL(ItemFormat(row.Format), deref(row.PublishPrURL)); err != nil {
			return err
		}
		// Before the content compare: a contact's address filled in as the
		// recipient is a content change like any other.
		if err := s.itemContact(ctx, actor.OrgID, row, in.Status != nil && *in.Status == ItemPaused); err != nil {
			return err
		}
		// After every field is applied, so a format change to an email
		// normalizes the body it keeps too. A row stored untrimmed before
		// is trimmed by any save, which is a content change like any other.
		if ItemFormat(row.Format).EmailType() {
			row.EmailSubject, row.BodyMd = NormalizeEmailText(row.EmailSubject), NormalizeEmailText(row.BodyMd)
		}
		// Changed content needs a new review: an approved (or scheduled)
		// item drops back to REVIEW, and any status asked for moves from there.
		from := cur
		if itemContent(row) != before && (cur == ItemApproved || cur == ItemScheduled) {
			from = ItemReview
			row.Status = string(ItemReview)
		}
		// Whoever approved an email approved it as its reviewer; a new one
		// has not.
		if cur == ItemApproved && ItemFormat(row.Format).EmailType() && deref(row.ReviewerUserID) != deref(prev.ReviewerUserID) {
			from = ItemReview
			row.Status = string(ItemReview)
		}
		if in.Status != nil && *in.Status != from {
			if err := checkTransition(actor.Person(), ItemFormat(row.Format), from, *in.Status); err != nil {
				return err
			}
			// Its reviewer before this save too: taking an email over and
			// approving it are two steps, so what it would leave from is
			// shown in between.
			if *in.Status == ItemApproved {
				if err := firstErr(onlyReviewer(actor, &prev, row.Format), onlyReviewer(actor, row, row.Format)); err != nil {
					return err
				}
			}
			// Approving, scheduling or marking it published is letting it
			// out: never with a template's review notes or placeholders
			// still in it.
			if *in.Status == ItemApproved || *in.Status == ItemScheduled || *in.Status == ItemPublished {
				if err := refuseUnfinished(row.ID, row.Title, row.EmailSubject, row.BodyMd, statusVerb(*in.Status)); err != nil {
					return err
				}
			}
			row.Status = string(*in.Status)
		}
		if ItemFormat(row.Format).EmailType() && (ItemStatus(row.Status) == ItemScheduled || ItemStatus(row.Status) == ItemPublished) {
			return &TransitionError{From: cur, To: ItemStatus(row.Status), Reason: "an email is never scheduled or published; it stays APPROVED until it is sent"}
		}
		if err := checkEmailFields(ItemFormat(row.Format), row.EmailTo, row.EmailSubject); err != nil {
			return err
		}
		if err := s.checkPublishedURL(ctx, actor.OrgID, row, cur); err != nil {
			return err
		}
		if ItemStatus(row.Status) == ItemScheduled && row.ScheduledAt == nil {
			if cur == ItemScheduled {
				// Un-scheduling is not a date edit: there is no SCHEDULED ->
				// APPROVED, so it is PAUSED -> DRAFT and approve again.
				return &TransitionError{From: cur, To: ItemScheduled,
					Reason: "a scheduled item keeps its date; to take it off the calendar, pause it, return it to draft and approve it again"}
			}
			return invalid("scheduled_at", "a scheduled item needs a date")
		}
		// Tag the links of an item this save leaves in DRAFT or REVIEW, one
		// that was there or whose content it changed: never an approved
		// item's (relinking its campaign does not retag it), and never at
		// approval, so a person approves only tags they saw. Before the
		// feedback snapshot and any auto-approval.
		var linkNote string
		var domains []string
		if agentEditable(ItemStatus(row.Status)) && (agentEditable(cur) || itemContent(row) != before) {
			if linkNote, domains, err = s.tagItem(ctx, row, &prev); err != nil {
				return err
			}
			if err := checkLen("body_md", row.BodyMd, 0, MaxBodyLen); err != nil {
				return err
			}
		}
		// What this change teaches (feedback.go): before any auto-approval,
		// which is no person's act.
		feedback, err := s.itemFeedback(ctx, actor, &prev, row, in.FeedbackReason)
		if err != nil {
			return err
		}
		// An ITEM_APPROVE rule approves an item this write puts in REVIEW,
		// or whose content it changes while there, in this transaction. A
		// person sending an approved item back to REVIEW unchanged is not
		// approved again.
		var auto *store.GtmAutoAction
		if ItemStatus(row.Status) == ItemReview && (cur != ItemReview || itemContent(row) != before) {
			if auto, err = s.autoApprove(ctx, row); err != nil {
				return err
			}
		}
		if out, err = s.writeItemAs(ctx, actor.UserID, actor.OrgID, row, in.ExpectedRevision); err != nil {
			return err
		}
		if domains == nil {
			s.readItemLinks(ctx, &out)
		} else {
			itemLinks(&out, out.BodyMD, domains, linkNote)
		}
		if out.ContactNote, err = s.draftedForContact(ctx, actor, row); err != nil {
			return err
		}
		if err := s.recordFeedback(ctx, feedback); err != nil {
			return err
		}
		return s.recordAutoApprove(ctx, auto, row.ID)
	})
	return out, s.explainReviewer(ctx, actor, err)
}

func checkItemUpdate(in UpdateItemInput) error {
	if in.Format != nil && !slices.Contains(itemFormats, *in.Format) {
		return invalid("format", "unknown format")
	}
	if in.Status != nil {
		if !slices.Contains(itemStatuses, *in.Status) {
			return invalid("status", "unknown status")
		}
		if *in.Status == ItemSent {
			return invalid("status", "SENT is written only when the approved email is sent")
		}
	}
	checks := []error{}
	if in.Title != nil {
		checks = append(checks, checkLen("title", *in.Title, 1, MaxTitleLen))
	}
	if in.BodyMD != nil {
		checks = append(checks, checkLen("body_md", *in.BodyMD, 0, MaxBodyLen))
	}
	if in.PublishedURL != nil && *in.PublishedURL != "" {
		checks = append(checks, checkURL("published_url", *in.PublishedURL))
	}
	if in.EmailSubject != nil {
		checks = append(checks, checkSubject(*in.EmailSubject))
	}
	if in.EmailTo != nil {
		checks = append(checks, checkRecipients(*in.EmailTo))
	}
	if in.FeedbackReason != nil {
		checks = append(checks, checkLen("feedback_reason", *in.FeedbackReason, 0, MaxFeedbackReasonLen))
	}
	if in.FollowUpAfterDays != nil && (*in.FollowUpAfterDays < 1 || *in.FollowUpAfterDays > MaxFollowUpDays) {
		checks = append(checks, invalid("follow_up_after_days", "1 to 60"))
	}
	if in.PublishPRURL != nil {
		checks = append(checks, checkURL("publish_pr_url", *in.PublishPRURL))
	}
	if in.UTMTagging != nil {
		checks = append(checks, checkUTMTagging("utm_tagging", *in.UTMTagging))
	}
	return firstErr(checks...)
}

// itemContent is what an approval approves: title, body_md, format,
// channel_id, email_to and email_subject. A link to a campaign or an
// event, the date and published_url are not content.
func itemContent(r *store.GtmItem) string {
	return strings.Join([]string{r.Format, r.Title, r.BodyMd, deref(r.ChannelID), r.EmailSubject, strings.Join(r.EmailTo, "\x00")}, "\x01")
}

func statusWord(st ItemStatus) string { return statusName(string(st), "GTM_ITEM_STATUS_") }

// statusVerb is the act of moving an item to st, for a refusal's "then …
// again": "approve it", "schedule it", "mark it published".
func statusVerb(st ItemStatus) string {
	switch st {
	case ItemScheduled:
		return "schedule it"
	case ItemPublished:
		return "mark it published"
	}
	return "approve it"
}

// statusName is an enum value name in words: "GTM_ITEM_STATUS_APPROVED" is
// "approved".
func statusName(v, prefix string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(v, prefix), "_", " "))
}

// checkTransition is the item lifecycle. An agent moves between DRAFT and
// REVIEW only. A person also approves a DRAFT or REVIEW item; schedules an
// APPROVED one; marks an APPROVED or SCHEDULED one PUBLISHED (a manual
// marker: GTM never publishes); pauses anything; and returns a PAUSED item
// to DRAFT. An email is never SCHEDULED or PUBLISHED, and SENT is never
// written here (nor reached: a SENT item is final before this is asked).
//
// A move no one may make is a *TransitionError (FailedPrecondition); one only
// a person may make, asked by an agent, is a *PersonOnlyError
// (PermissionDenied).
func checkTransition(person bool, format ItemFormat, from, to ItemStatus) error {
	draftish := from == ItemDraft || from == ItemReview
	if draftish && (to == ItemDraft || to == ItemReview) {
		return nil
	}
	email := format.EmailType()
	var personMay bool
	switch {
	case to == ItemApproved && draftish:
		personMay = true
	case to == ItemScheduled && from == ItemApproved && !email:
		personMay = true
	case to == ItemPublished && (from == ItemApproved || from == ItemScheduled) && !email:
		personMay = true
	case to == ItemPaused && from != ItemSent:
		personMay = true
	case to == ItemDraft && from == ItemPaused:
		personMay = true
	}
	switch {
	case !personMay:
		reason := ""
		if email && (to == ItemScheduled || to == ItemPublished) {
			reason = "an email is never scheduled or published; it stays APPROVED until it is sent"
		}
		return &TransitionError{From: from, To: to, Reason: reason}
	case !person && to == ItemApproved:
		return personOnly("approve an item")
	case !person:
		return personOnly("set an item's status to " + statusWord(to))
	}
	return nil
}

func (s *service) applyItemUpdate(ctx context.Context, orgID string, row *store.GtmItem, in UpdateItemInput) error {
	if in.Format != nil {
		row.Format = string(*in.Format)
	}
	if in.Title != nil {
		row.Title = *in.Title
	}
	if in.BodyMD != nil {
		row.BodyMd = *in.BodyMD
	}
	if in.ChannelID != nil {
		if err := s.checkChannelLink(ctx, orgID, *in.ChannelID); err != nil {
			return err
		}
		row.ChannelID = strPtrOrNil(*in.ChannelID)
	}
	if in.PublishedURL != nil {
		row.PublishedURL = strPtrOrNil(*in.PublishedURL)
	}
	if in.CampaignID != nil {
		if err := s.checkCampaignLink(ctx, orgID, *in.CampaignID); err != nil {
			return err
		}
		row.CampaignID = strPtrOrNil(*in.CampaignID)
	}
	switch {
	case in.ClearScheduledAt:
		row.ScheduledAt = nil
	case in.ScheduledAt != nil:
		row.ScheduledAt = utcPtr(in.ScheduledAt)
	}
	if in.EmailTo != nil {
		row.EmailTo = slices.Clone(*in.EmailTo)
	}
	if in.EmailSubject != nil {
		row.EmailSubject = *in.EmailSubject
	}
	if in.ContactID != nil {
		// itemContact checks the link, in the same transaction.
		row.ContactID = strPtrOrNil(*in.ContactID)
	}
	if in.PublishPRURL != nil {
		row.PublishPrURL = strPtrOrNil(*in.PublishPRURL)
	}
	if in.ReviewerUserID != nil {
		row.ReviewerUserID = strPtrOrNil(*in.ReviewerUserID)
		row.ReviewerEnforced = true
	}
	if in.UTMTagging != nil {
		row.UtmTagging = string(*in.UTMTagging)
	}
	if in.EventID != nil {
		if err := s.checkEventLink(ctx, orgID, *in.EventID); err != nil {
			return err
		}
		row.EventID = strPtrOrNil(*in.EventID)
	}
	link := row.FollowUpOfItemID
	if in.FollowUpOfItemID != nil {
		link = strPtrOrNil(*in.FollowUpOfItemID)
	}
	// applyFollowUp checks the link, in the same transaction.
	return setFollowUp(row, link, in.FollowUpAfterDays, in.InThread)
}

// setFollowUp writes a follow-up's link, days (nil: kept) and in_thread
// (nil: kept; true on a new row) onto row.
func setFollowUp(row *store.GtmItem, link *string, days *int32, thread *bool) error {
	row.FollowUpOfItemID = link
	if days != nil {
		switch {
		case *days == 0:
			row.FollowUpAfterDays = nil
		case *days < 1 || *days > MaxFollowUpDays:
			return invalid("follow_up_after_days", "1 to 60")
		default:
			d := int16(*days) //nolint:gosec // 1..60, checked above
			row.FollowUpAfterDays = &d
		}
	}
	switch {
	case thread != nil:
		v := *thread
		row.InThread = &v
	case row.InThread == nil:
		v := true
		row.InThread = &v
	}
	return nil
}

// publishPRURLOnly reports an update that records publish_pr_url and
// nothing else: an agent's on an item past review (a blog publisher's).
func publishPRURLOnly(in UpdateItemInput) bool {
	return in.PublishPRURL != nil && in.Format == nil && in.Title == nil && in.BodyMD == nil && in.ChannelID == nil &&
		in.CampaignID == nil && in.ScheduledAt == nil && !in.ClearScheduledAt && in.EmailTo == nil && in.EmailSubject == nil &&
		in.Status == nil && in.PublishedURL == nil && in.ContactID == nil && in.FeedbackReason == nil &&
		in.FollowUpOfItemID == nil && in.FollowUpAfterDays == nil && in.InThread == nil && in.UTMTagging == nil && in.EventID == nil &&
		in.ReviewerUserID == nil
}

// checkPublishPRURL keeps a pull request off emails: it is a blog
// publisher's, for a post.
func checkPublishPRURL(format ItemFormat, url string) error {
	if url == "" {
		return nil
	}
	if format.EmailType() {
		return invalid("publish_pr_url", "an email has no pull request; it is a post's (a blog publisher's)")
	}
	return checkURL("publish_pr_url", url)
}

// checkEmailFields keeps recipients and a subject on emails only.
func checkEmailFields(format ItemFormat, to []string, subject string) error {
	if !format.EmailType() && (len(to) > 0 || subject != "") {
		return invalid("email_to", "only an email-type item has recipients and a subject")
	}
	return nil
}

// checkPublishedURL is the PUBLISHED rule for a MANUAL channel: an item
// marked PUBLISHED there carries the URL a person recorded, set in the same
// UpdateItem or before; one whose URL is cleared while PUBLISHED is refused
// alike.
func (s *service) checkPublishedURL(ctx context.Context, orgID string, row *store.GtmItem, from ItemStatus) error {
	if ItemStatus(row.Status) != ItemPublished || deref(row.PublishedURL) != "" || row.ChannelID == nil {
		return nil
	}
	ch, err := s.store.GetChannel(ctx, orgID, *row.ChannelID)
	if err != nil {
		return s.notFound(ctx, err, "channel", *row.ChannelID)
	}
	if ChannelMode(ch.Mode) == ChannelManual {
		return &TransitionError{From: from, To: ItemPublished,
			Reason: "an item on a manual channel needs its published URL: record where it went out"}
	}
	return nil
}

// checkEventLink is a link to an event of the org, or none.
func (s *service) checkEventLink(ctx context.Context, orgID, id string) error {
	if id == "" {
		return nil
	}
	if _, err := s.store.GetEvent(ctx, orgID, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return &LinkError{Field: "event_id", ID: id}
		}
		return err
	}
	return nil
}

// writeItem writes row at expected and reads back what was stored. Every
// change of an item goes through it, bar a send's hold and its release, so
// the reviewer's queue follows (requeue).
func (s *service) writeItem(ctx context.Context, orgID string, row *store.GtmItem, expected int32) (Item, error) {
	return s.writeItemAs(ctx, "", orgID, row, expected)
}

// writeItemAs is writeItem for a write that may change the reviewer, by the
// person actor.
func (s *service) writeItemAs(ctx context.Context, actor, orgID string, row *store.GtmItem, expected int32) (Item, error) {
	was, err := s.store.GetItem(ctx, orgID, row.ID)
	if err != nil {
		return Item{}, s.notFound(ctx, err, "item", row.ID)
	}
	row.UpdatedAt = s.now()
	if err := s.requeue(ctx, actor, was, row); err != nil {
		return Item{}, err
	}
	if err := s.store.UpdateItem(ctx, row, expected); err != nil {
		return Item{}, s.writeErr(err, row.ID, expected, func() (int32, error) {
			cur, err := s.store.GetItem(ctx, orgID, row.ID)
			if err != nil {
				return 0, err
			}
			return cur.Revision, nil
		})
	}
	stored, err := s.store.GetItem(ctx, orgID, row.ID)
	if err != nil {
		return Item{}, s.notFound(ctx, err, "item", row.ID)
	}
	return itemFromRow(stored), nil
}
