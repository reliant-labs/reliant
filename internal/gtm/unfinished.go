// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// The headings the drafting seed templates (workflow_templates.go,
// workflow_voice.go) write into a saved item for a person to delete before
// it goes out. The templates build them from these constants, and the
// guard below looks for the same text, so the two cannot drift apart.
const (
	// ReviewNotesHeading opens the review notes every voice-passed draft
	// ends with: which model wrote, critiqued and edited it.
	ReviewNotesHeading = "## Review notes (delete this section before it goes out)"
	// DeckReviewNotesHeading opens a deck's last slide of review notes.
	DeckReviewNotesHeading = "## Review notes (delete this slide before presenting)"
	// SourcesHeading opens the investor update's Sources section: where
	// each metric came from, for the founder to check and delete.
	SourcesHeading = "## Sources (delete this section before sending)"
	// FounderPlaceholder opens a placeholder only the founder fills:
	// "[FOUNDER]", "[FOUNDER: your name]", "[FOUNDER …]".
	FounderPlaceholder = "[FOUNDER"
)

// UnfinishedMarkerKind is what a marker left in a draft is.
type UnfinishedMarkerKind string

// Unfinished marker kinds.
const (
	// UnfinishedReviewNotes is a review-notes heading (ReviewNotesHeading,
	// DeckReviewNotesHeading).
	UnfinishedReviewNotes UnfinishedMarkerKind = "GTM_UNFINISHED_MARKER_KIND_REVIEW_NOTES"
	// UnfinishedSources is the investor update's Sources heading
	// (SourcesHeading).
	UnfinishedSources UnfinishedMarkerKind = "GTM_UNFINISHED_MARKER_KIND_SOURCES"
	// UnfinishedFounderPlaceholder is an unfilled [FOUNDER] placeholder.
	UnfinishedFounderPlaceholder UnfinishedMarkerKind = "GTM_UNFINISHED_MARKER_KIND_FOUNDER_PLACEHOLDER"
)

// UnfinishedMarker is one marker found in an item: what it is, the field
// it is in (title, email_subject or body_md), its 1-based line there and
// its text as found (a placeholder clipped to maxMarkerText runes).
type UnfinishedMarker struct {
	Kind  UnfinishedMarkerKind
	Field string
	Line  int
	Text  string
}

const (
	maxMarkerText = 80
	// maxListedMarkers bounds the markers a refusal names; the rest are
	// counted.
	maxListedMarkers = 10
)

var (
	// headingMarkers are matched on their words, case-insensitively and
	// whatever the heading level, so a person who turned "##" into "###"
	// or bold still sees them.
	headingMarkers = []struct {
		kind UnfinishedMarkerKind
		text string
	}{
		{UnfinishedReviewNotes, ReviewNotesHeading},
		{UnfinishedReviewNotes, DeckReviewNotesHeading},
		{UnfinishedSources, SourcesHeading},
	}
	// founderRE is a placeholder: "[FOUNDER" then "]", white space or a
	// colon, so "[FOUNDERS]" is not one.
	founderRE = regexp.MustCompile(regexp.QuoteMeta(FounderPlaceholder) + `(?:\]|[\s:])`)
)

// UnfinishedMarkers is every marker a drafting template left in an item's
// title, email subject or body that a person must delete or fill before
// it goes out, in field and line order; nil for none.
func UnfinishedMarkers(title, subject, body string) []UnfinishedMarker {
	var out []UnfinishedMarker
	for _, f := range []struct{ name, text string }{{"title", title}, {"email_subject", subject}, {"body_md", body}} {
		if f.text == "" {
			continue
		}
		for i, line := range strings.Split(f.text, "\n") {
			out = append(out, lineMarkers(f.name, i+1, line)...)
		}
	}
	return out
}

func lineMarkers(field string, n int, line string) []UnfinishedMarker {
	var out []UnfinishedMarker
	lower := strings.ToLower(line)
	for _, h := range headingMarkers {
		if strings.Contains(lower, strings.ToLower(strings.TrimLeft(h.text, "# "))) {
			out = append(out, UnfinishedMarker{Kind: h.kind, Field: field, Line: n, Text: h.text})
		}
	}
	for _, loc := range founderRE.FindAllStringIndex(line, -1) {
		text := line[loc[0]:]
		if end := strings.IndexByte(text, ']'); end >= 0 {
			text = text[:end+1]
		}
		if r := []rune(text); len(r) > maxMarkerText {
			text = string(r[:maxMarkerText-1]) + "…"
		}
		out = append(out, UnfinishedMarker{Kind: UnfinishedFounderPlaceholder, Field: field, Line: n, Text: text})
	}
	return out
}

// ErrUnfinishedDraft is an approval, send, share or publication of an item
// that still has review notes, the investor update's Sources section or a
// [FOUNDER] placeholder in it (FailedPrecondition). *UnfinishedDraftError
// names each marker and where it is.
var ErrUnfinishedDraft = svcerr.FailedPrecondition("the item still has text a person must delete or fill before it goes out")

// UnfinishedDraftError is ErrUnfinishedDraft for one item: what was asked
// (Action, e.g. "approve it") and the markers found.
type UnfinishedDraftError struct {
	ItemID  string
	Action  string
	Markers []UnfinishedMarker
}

// Error implements error.
func (e *UnfinishedDraftError) Error() string {
	return ErrUnfinishedDraft.Error() + ": " + e.CallerDetail()
}

// Unwrap returns ErrUnfinishedDraft.
func (e *UnfinishedDraftError) Unwrap() error { return ErrUnfinishedDraft }

// CallerDetail implements CallerDetailError: each marker by kind and place,
// never a placeholder's own words (a heading is the template's fixed text).
func (e *UnfinishedDraftError) CallerDetail() string {
	parts := make([]string, 0, min(len(e.Markers), maxListedMarkers)+1)
	for i, m := range e.Markers {
		if i == maxListedMarkers {
			parts = append(parts, fmt.Sprintf("and %d more", len(e.Markers)-maxListedMarkers))
			break
		}
		parts = append(parts, m.describe())
	}
	return fmt.Sprintf("item %s has %s. Delete the notes and sections, fill each placeholder, save it, then %s again; nothing was done",
		e.ItemID, strings.Join(parts, "; "), e.Action)
}

func (m UnfinishedMarker) describe() string {
	where := fmt.Sprintf("(%s, line %d)", m.Field, m.Line)
	switch m.Kind {
	case UnfinishedReviewNotes, UnfinishedSources:
		return fmt.Sprintf("the heading %q %s", m.Text, where)
	default:
		return "an unfilled " + FounderPlaceholder + "] placeholder " + where
	}
}

// unfinishedNote is the auto-send refusal's reason for such an item.
const unfinishedNote = "it still has review notes, a section to delete before sending or a " + FounderPlaceholder + "] placeholder, which a person must remove or fill first"

// refuseUnfinished is the guard every path that lets an item out calls:
// approving, scheduling or marking it published (by a person, or an
// ITEM_APPROVE rule's approval), sending it (card or auto-send), activating
// a share link of it, recording a compose publication and publishing it to
// the blog (a press, and a held post when its time comes).
func refuseUnfinished(id, title, subject, body, action string) error {
	if m := UnfinishedMarkers(title, subject, body); len(m) > 0 {
		return &UnfinishedDraftError{ItemID: id, Action: action, Markers: m}
	}
	return nil
}

// RefuseUnfinishedItem is refuseUnfinished for an Item read through the
// service: the send_gtm_email card's check before it shows a card.
func RefuseUnfinishedItem(it Item, action string) error {
	return refuseUnfinished(it.ID, it.Title, it.EmailSubject, it.BodyMD, action)
}
