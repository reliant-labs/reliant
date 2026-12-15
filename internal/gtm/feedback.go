// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// Learning capture: what people change in the drafts agents write.
//
// When an agent saves an item's content (CreateItem, or an UpdateItem that
// changes its subject or body), the item keeps a snapshot of it:
// agent_body_md, agent_subject, agent_saved_at, and the style_version it was
// drafted under. When a person then acts on an item that has a snapshot,
// the same transaction writes a gtm_draft_feedback row per act:
//
//   - EDIT: the person changed the subject or body. Measured from what the
//     agent wrote (the snapshot), not from the previous person's edit, so a
//     second edit says how far the text now is from the agent's draft.
//   - REJECT: the person sent it back from REVIEW to DRAFT.
//   - APPROVED_AS_IS / APPROVED_AFTER_EDIT: the person approved it, and the
//     approved text is (distance 0) or is not the agent's.
//
// Who acted is the Actor's kind, never a request field: an agent's save
// snapshots and never writes feedback; only a person's act is measured. An
// approval by an auto-approve rule is no person's and writes none.
//
// Proposing style rules from the feedback, and style versions, are a later
// change (N10): currentStyleVersion is its hook.

// DraftFeedbackKind is one person act on an agent-drafted item.
type DraftFeedbackKind string

// DraftFeedbackKind values (GtmDraftFeedbackKind value names).
const (
	FeedbackEdit              DraftFeedbackKind = "GTM_DRAFT_FEEDBACK_KIND_EDIT"
	FeedbackReject            DraftFeedbackKind = "GTM_DRAFT_FEEDBACK_KIND_REJECT"
	FeedbackApprovedAsIs      DraftFeedbackKind = "GTM_DRAFT_FEEDBACK_KIND_APPROVED_AS_IS"
	FeedbackApprovedAfterEdit DraftFeedbackKind = "GTM_DRAFT_FEEDBACK_KIND_APPROVED_AFTER_EDIT"
)

const (
	// MaxFeedbackTextLen bounds each text a feedback row keeps and measures
	// (runes): a longer one is cut before it is diffed.
	MaxFeedbackTextLen = 20000
	// MaxFeedbackReasonLen bounds a person's reason.
	MaxFeedbackReasonLen = 2000
)

// currentStyleVersion is the org's style version an agent drafts under: 0
// until style versions exist (N10 reads gtm_style_versions here).
func (s *service) currentStyleVersion(context.Context, string) (int32, error) { return 0, nil }

// snapshotAgentDraft records row's content as the agent's draft when an
// agent saves it; a person's save leaves the snapshot alone.
func (s *service) snapshotAgentDraft(ctx context.Context, actor Actor, row *store.GtmItem) error {
	if actor.Person() {
		return nil
	}
	version, err := s.currentStyleVersion(ctx, actor.OrgID)
	if err != nil {
		return err
	}
	now := s.now()
	row.AgentBodyMd, row.AgentSubject, row.AgentSavedAt, row.StyleVersion = row.BodyMd, row.EmailSubject, &now, version
	return nil
}

// itemFeedback is what an UpdateItem teaches, decided from the row before
// (prev) and after the caller's fields and status are applied (row), and
// before any auto-approval: for an agent that changed the content, a new
// snapshot on row; for a person acting on an agent-drafted item, the
// feedback rows to write (recordFeedback) once the item is.
func (s *service) itemFeedback(ctx context.Context, actor Actor, prev, row *store.GtmItem, reason *string) ([]*store.GtmDraftFeedback, error) {
	changed := draftText(prev.EmailSubject, prev.BodyMd) != draftText(row.EmailSubject, row.BodyMd)
	if !actor.Person() {
		if reason != nil {
			return nil, personOnly("give feedback on a draft")
		}
		if changed {
			return nil, s.snapshotAgentDraft(ctx, actor, row)
		}
		return nil, nil
	}
	if row.AgentSavedAt == nil {
		return nil, nil
	}
	agentText := draftText(row.AgentSubject, row.AgentBodyMd)
	personText := draftText(row.EmailSubject, row.BodyMd)
	var kinds []DraftFeedbackKind
	if changed {
		kinds = append(kinds, FeedbackEdit)
	}
	from, to := ItemStatus(prev.Status), ItemStatus(row.Status)
	switch {
	case to == ItemApproved && (from != ItemApproved || changed):
		if personText == agentText {
			kinds = append(kinds, FeedbackApprovedAsIs)
		} else {
			kinds = append(kinds, FeedbackApprovedAfterEdit)
		}
	case from == ItemReview && to == ItemDraft:
		kinds = append(kinds, FeedbackReject)
	}
	if len(kinds) == 0 {
		return nil, nil
	}
	// Every kind but REJECT measures the person's text against the agent's:
	// measured once, here, however many kinds this act is.
	before, edited := cutRunes(agentText, MaxFeedbackTextLen), cutRunes(personText, MaxFeedbackTextLen)
	editD, editNorm := 0, 0.0
	if slices.ContainsFunc(kinds, func(k DraftFeedbackKind) bool { return k != FeedbackReject }) {
		editD, editNorm = wordDistance(before, edited)
	}
	out := make([]*store.GtmDraftFeedback, 0, len(kinds))
	now := s.now()
	for _, k := range kinds {
		after, d, norm := edited, editD, editNorm
		if k == FeedbackReject {
			after, d, norm = "", 0, 0
		}
		out = append(out, &store.GtmDraftFeedback{
			ID:           ulid.Make().String(),
			OrgID:        row.OrgID,
			ItemID:       row.ID,
			CampaignID:   row.CampaignID,
			ChannelID:    row.ChannelID,
			Format:       row.Format,
			AngleID:      row.AngleID,
			Kind:         string(k),
			BeforeMd:     before,
			AfterMd:      after,
			Reason:       deref(reason),
			Distance:     int32(min(d, 1<<31-1)), //nolint:gosec // bounded above
			DistanceNorm: norm,
			StyleVersion: row.StyleVersion,
			CreatedBy:    actor.UserID,
			CreatedAt:    now,
		})
	}
	return out, nil
}

// recordFeedback writes rows, in the caller's transaction.
func (s *service) recordFeedback(ctx context.Context, rows []*store.GtmDraftFeedback) error {
	for _, r := range rows {
		if err := s.store.CreateDraftFeedback(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// draftText is an item's subject and body as one text: what an agent drafts
// and a person edits.
func draftText(subject, body string) string {
	if subject == "" {
		return body
	}
	return subject + "\n\n" + body
}

// cutRunes is s cut to at most n runes.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// wordDistance is the word-level Levenshtein distance between a and b (each
// cut to MaxFeedbackTextLen runes; words split on Unicode white space), and
// that distance over the longer text's word count: 0 for equal texts, 1 for
// texts with no word in common in place. Both are 0 when both are empty.
//
// The common leading and trailing words are dropped first, so a local edit
// of a long text costs little; the rest is the usual two-row dynamic
// program, at most MaxFeedbackTextLen/2 words a side.
func wordDistance(a, b string) (int, float64) {
	wa := strings.Fields(cutRunes(a, MaxFeedbackTextLen))
	wb := strings.Fields(cutRunes(b, MaxFeedbackTextLen))
	longest := max(len(wa), len(wb))
	if longest == 0 {
		return 0, 0
	}
	for len(wa) > 0 && len(wb) > 0 && wa[0] == wb[0] {
		wa, wb = wa[1:], wb[1:]
	}
	for len(wa) > 0 && len(wb) > 0 && wa[len(wa)-1] == wb[len(wb)-1] {
		wa, wb = wa[:len(wa)-1], wb[:len(wb)-1]
	}
	if len(wa) < len(wb) {
		wa, wb = wb, wa
	}
	prev := make([]int, len(wb)+1)
	cur := make([]int, len(wb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(wa); i++ {
		cur[0] = i
		for j := 1; j <= len(wb); j++ {
			sub := prev[j-1]
			if wa[i-1] != wb[j-1] {
				sub++
			}
			cur[j] = min(sub, prev[j]+1, cur[j-1]+1)
		}
		prev, cur = cur, prev
	}
	d := prev[len(wb)]
	return d, float64(d) / float64(longest)
}
