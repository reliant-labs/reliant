// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/store"
)

// The weekly review's defaults (owner decision O5), for a person with no
// memory_user_settings row. The table's column DEFAULTs say the same; change
// both together.
const (
	DefaultReviewWeekday    = time.Monday
	DefaultReviewUnusedDays = 45
	DefaultReviewMaxItems   = 7
	// ReviewPauseCap is the longest one pause fact silences the review: a
	// forgotten "skip the review over the holidays" cannot silence pruning
	// for good.
	ReviewPauseCap = 30
	// ReviewSpacingDays is the least time between two reviews, and
	// ReviewCatchUpDays the most: a brief that does not run on the chosen
	// weekday catches up after this many days.
	ReviewSpacingDays = 7
	ReviewCatchUpDays = 9
	// ReviewPauseTag marks a routine-namespace fact that pauses the review
	// for its validity window.
	ReviewPauseTag = "memory-review:pause"
	// ReviewKeepRenewal is how far a person's "keep" pushes an
	// agent-written fact's expiry.
	ReviewKeepRenewal = 90 * 24 * time.Hour
)

// Mode is a person's memory switch.
type Mode string

// The modes.
const (
	ModeOn Mode = "on"
	// ModeOff: no memory read or written; recall answers nothing.
	ModeOff Mode = "off"
	// ModeNoLearn: memory is read, and only the person's own writes land.
	ModeNoLearn Mode = "no_learn"
)

// UserSettings is a person's memory switches.
type UserSettings struct {
	Mode           Mode
	ReviewEnabled  bool
	ReviewWeekday  time.Weekday
	UnusedDays     int
	MaxItems       int
	ReviewLastShow *Date
}

func defaultUserSettings() UserSettings {
	return UserSettings{Mode: ModeOn, ReviewEnabled: true, ReviewWeekday: DefaultReviewWeekday,
		UnusedDays: DefaultReviewUnusedDays, MaxItems: DefaultReviewMaxItems}
}

func (s *service) userSettings(ctx context.Context, userID string) (UserSettings, error) {
	row, err := store.GetMemoryUserSettingByID(ctx, s.deps.DB, userID)
	if svcerr.IsNotFound(err) {
		return defaultUserSettings(), nil
	}
	if err != nil {
		return UserSettings{}, err
	}
	out := defaultUserSettings()
	if row.Mode != "" {
		out.Mode = Mode(row.Mode)
	}
	if row.ReviewEnabled != nil {
		out.ReviewEnabled = *row.ReviewEnabled
	}
	if row.ReviewWeekday != nil {
		out.ReviewWeekday = time.Weekday(*row.ReviewWeekday)
	}
	if row.ReviewUnusedDays > 0 {
		out.UnusedDays = int(row.ReviewUnusedDays)
	}
	if row.ReviewMaxItems > 0 {
		out.MaxItems = int(row.ReviewMaxItems)
	}
	if row.ReviewLastShownOn != nil {
		d := DateOf(*row.ReviewLastShownOn)
		out.ReviewLastShow = &d
	}
	return out, nil
}

// Date is a calendar day with no time zone: the person's local date, as the
// caller (the brief, in its trigger's time zone) knows it.
type Date struct {
	Year  int
	Month time.Month
	Day   int
}

// DateOf is t's calendar day in t's own location.
func DateOf(t time.Time) Date {
	y, m, d := t.Date()
	return Date{y, m, d}
}

// ParseDate reads YYYY-MM-DD.
func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return Date{}, err
	}
	return DateOf(t), nil
}

// Time is midnight UTC of d.
func (d Date) Time() time.Time { return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, time.UTC) }

// IsZero reports the zero Date.
func (d Date) IsZero() bool { return d == Date{} }

// String is YYYY-MM-DD.
func (d Date) String() string { return d.Time().Format(time.DateOnly) }

// Weekday is d's day of the week.
func (d Date) Weekday() time.Weekday { return d.Time().Weekday() }

// MarshalJSON writes d as "YYYY-MM-DD" ("" for the zero Date).
func (d Date) MarshalJSON() ([]byte, error) {
	if d.IsZero() {
		return []byte(`""`), nil
	}
	return []byte(`"` + d.String() + `"`), nil
}

// UnmarshalJSON reads "YYYY-MM-DD"; "" and null are the zero Date.
func (d *Date) UnmarshalJSON(b []byte) error {
	var s string
	if string(b) == "null" {
		*d = Date{}
		return nil
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s == "" {
		*d = Date{}
		return nil
	}
	v, err := ParseDate(s)
	if err != nil {
		return fmt.Errorf("a date is YYYY-MM-DD: %w", err)
	}
	*d = v
	return nil
}

// AddDays is d moved n days.
func (d Date) AddDays(n int) Date { return DateOf(d.Time().AddDate(0, 0, n)) }

// DaysSince is the whole days from e to d (negative when e is later).
func (d Date) DaysSince(e Date) int { return int(d.Time().Sub(e.Time()).Hours() / 24) }

// Before reports d before e.
func (d Date) Before(e Date) bool { return d.Time().Before(e.Time()) }

// ReviewPause is one pause fact's window, inclusive.
type ReviewPause struct {
	From Date
	// Until is the last paused day; zero for a pause with no end (the cap
	// still ends it).
	Until Date
}

// ReviewDue decides whether the weekly review is due on today (§5.6): a pure
// function of the settings, the last day it was shown and the pauses, so a
// table pins it. reason is "" when due, else "disabled", "not_due" or
// "paused_until:YYYY-MM-DD". pausedSince is set when a pause covered today but
// had run ReviewPauseCap days already, so the review shows anyway with a
// "paused since" line.
func ReviewDue(st UserSettings, today Date, pauses []ReviewPause) (due bool, reason string, pausedSince *Date) {
	if !st.ReviewEnabled {
		return false, "disabled", nil
	}
	for _, p := range pauses {
		if today.Before(p.From) || (!p.Until.IsZero() && p.Until.Before(today)) {
			continue
		}
		if today.DaysSince(p.From) < ReviewPauseCap {
			until := p.From.AddDays(ReviewPauseCap - 1)
			if !p.Until.IsZero() && p.Until.Before(until) {
				until = p.Until
			}
			return false, "paused_until:" + until.String(), nil
		}
		from := p.From
		pausedSince = &from
	}
	if st.ReviewLastShow != nil {
		since := today.DaysSince(*st.ReviewLastShow)
		if since < ReviewSpacingDays {
			return false, "not_due", nil
		}
		if since >= ReviewCatchUpDays {
			return true, "", pausedSince
		}
	}
	if today.Weekday() != st.ReviewWeekday {
		return false, "not_due", nil
	}
	return true, "", pausedSince
}

// ReviewKind is one sort of review item, in the order a review shows them.
type ReviewKind string

// The review kinds, in display order.
const (
	ReviewConflict      ReviewKind = "conflict"
	ReviewStaleCitation ReviewKind = "stale_citation"
	ReviewDuplicate     ReviewKind = "duplicate"
	ReviewUnused        ReviewKind = "unused"
	ReviewProposal      ReviewKind = "proposal"
)

var reviewOrder = []ReviewKind{ReviewConflict, ReviewStaleCitation, ReviewDuplicate, ReviewUnused, ReviewProposal}

// ReviewAction is a person's decision on a review item.
type ReviewAction string

// The decisions.
const (
	ReviewKeep     ReviewAction = "keep"
	ReviewRetire   ReviewAction = "retire"
	ReviewEdit     ReviewAction = "edit"
	ReviewKeepA    ReviewAction = "keep_a"
	ReviewKeepB    ReviewAction = "keep_b"
	ReviewKeepBoth ReviewAction = "keep_both"
	ReviewMerge    ReviewAction = "merge"
	ReviewApprove  ReviewAction = "approve"
	ReviewReject   ReviewAction = "reject"
)

// reviewActions is what each kind offers.
var reviewActions = map[ReviewKind][]ReviewAction{
	ReviewConflict:      {ReviewKeepA, ReviewKeepB, ReviewKeepBoth, ReviewEdit},
	ReviewStaleCitation: {ReviewKeep, ReviewRetire, ReviewEdit},
	ReviewDuplicate:     {ReviewMerge, ReviewKeepBoth},
	ReviewUnused:        {ReviewKeep, ReviewRetire, ReviewEdit},
	ReviewProposal:      {ReviewApprove, ReviewReject, ReviewEdit},
}

// ReviewRequest asks for the weekly review of ActorUserID on LocalDate.
type ReviewRequest struct {
	ActorUserID string
	LocalDate   Date
	// Force ignores whether it is due (the Memory page's Review tab).
	Force bool
	// MaxItems 0 = the person's setting.
	MaxItems int
}

// ReviewSet is the review: whether it is due and its capped, ordered items.
type ReviewSet struct {
	Due        bool   `json:"due"`
	SkipReason string `json:"skip_reason,omitempty"`
	// PausedSince is set when a pause was overridden by the 30-day cap.
	PausedSince *Date              `json:"paused_since,omitempty"`
	Items       []ReviewItem       `json:"items"`
	Totals      map[ReviewKind]int `json:"totals"`
}

// ReviewItem is one thing for the person to decide.
type ReviewItem struct {
	// Key is stable, "memrev:<kind>:<memory or flag id>": the brief's item_key.
	Key  string     `json:"key"`
	Kind ReviewKind `json:"kind"`
	// Facts is one fact, or two (A then B) for a conflict or duplicate.
	Facts   []*Memory      `json:"facts"`
	Detail  string         `json:"detail"`
	Actions []ReviewAction `json:"actions"`
}

// ResolveReviewRequest applies one decision to one review item.
type ResolveReviewRequest struct {
	ActorUserID string
	ItemKey     string
	Action      ReviewAction
	// NewSubject and NewBody are the edit's text; "" keeps that part.
	NewSubject string
	NewBody    string
	// Source is where the person decided: brief, user_ui or voice.
	Source SourceKind
	// ChatID is the brief chat, for provenance.
	ChatID string
}

// ResolveReviewResult is the item's facts as they are now. Changed is false
// when the decision had already been applied (a second click, a re-run).
type ResolveReviewResult struct {
	Facts   []*Memory
	Changed bool
}

func reviewKey(kind ReviewKind, id string) string { return "memrev:" + string(kind) + ":" + id }

func parseReviewKey(key string) (ReviewKind, string, error) {
	parts := strings.SplitN(key, ":", 3)
	if len(parts) != 3 || parts[0] != "memrev" || parts[2] == "" {
		return "", "", svcerr.InvalidArgument("not a memory review item key")
	}
	kind := ReviewKind(parts[1])
	if _, ok := reviewActions[kind]; !ok {
		return "", "", svcerr.InvalidArgument("not a memory review item kind")
	}
	return kind, parts[2], nil
}

// pausesFor reads the actor's active review pauses: routine-namespace facts
// tagged ReviewPauseTag, each window from valid_from (else when written) to
// valid_to.
func (s *service) pausesFor(ctx context.Context, scope ReadScope) ([]ReviewPause, error) {
	hits, err := store.SearchMemoryItems(ctx, s.deps.DB, scope.WithNamespaces([]string{NamespaceRoutine}, false),
		store.MemorySearch{Tags: []string{ReviewPauseTag}, Statuses: []string{string(StatusActive)}, OwnerOnly: true, Limit: 50})
	if err != nil {
		return nil, err
	}
	out := make([]ReviewPause, 0, len(hits))
	for _, h := range hits {
		p := ReviewPause{From: DateOf(h.CreatedAt.UTC())}
		if h.ValidFrom != nil {
			p.From = DateOf(h.ValidFrom.UTC())
		}
		if h.ValidTo != nil {
			p.Until = DateOf(h.ValidTo.UTC())
		}
		out = append(out, p)
	}
	return out, nil
}

// ListReviewCandidates is the weekly memory review (§5.6): whether it is due
// on req.LocalDate, and what the person should look at, capped and ordered.
// It only reads.
func (s *service) ListReviewCandidates(ctx context.Context, req ReviewRequest) (*ReviewSet, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" || req.LocalDate.IsZero() {
		return nil, svcerr.InvalidArgument("actor_user_id and local_date are required")
	}
	st, err := s.userSettings(ctx, actor)
	if err != nil {
		return nil, err
	}
	if st.Mode == ModeOff {
		return &ReviewSet{SkipReason: "disabled"}, nil
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, Review: true})
	if err != nil {
		return nil, err
	}
	pauses, err := s.pausesFor(ctx, scope)
	if err != nil {
		return nil, err
	}
	due, reason, pausedSince := ReviewDue(st, req.LocalDate, pauses)
	set := &ReviewSet{Due: due || req.Force, SkipReason: reason, PausedSince: pausedSince}
	if req.Force {
		set.SkipReason = ""
	}
	if !set.Due {
		return set, nil
	}
	maxItems := req.MaxItems
	if maxItems <= 0 {
		maxItems = st.MaxItems
	}
	all, err := s.reviewItems(ctx, actor, scope, st)
	if err != nil {
		return nil, err
	}
	set.Totals = map[ReviewKind]int{}
	for _, it := range all {
		set.Totals[it.Kind]++
	}
	set.Items = all[:min(maxItems, len(all))]
	return set, nil
}

// reviewItems gathers every review item in display order; a fact already
// shown by an earlier item is not shown again.
func (s *service) reviewItems(ctx context.Context, actor string, scope ReadScope, st UserSettings) ([]ReviewItem, error) {
	seen := map[string]bool{}
	byKind := map[ReviewKind][]ReviewItem{}
	add := func(kind ReviewKind, key, detail string, facts ...*Memory) {
		for _, f := range facts {
			if seen[f.ID] {
				return
			}
		}
		for _, f := range facts {
			seen[f.ID] = true
		}
		byKind[kind] = append(byKind[kind], ReviewItem{Key: key, Kind: kind, Facts: facts, Detail: detail,
			Actions: slices.Clone(reviewActions[kind])})
	}

	// Flags: both facts readable on the person's own surfaces, and at least
	// one of them theirs or a proposal they may approve.
	own, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor})
	if err != nil {
		return nil, err
	}
	own = own.WithNamespaces(nil, true)
	flags, err := store.ListOpenMemoryReviewFlags(ctx, s.deps.DB, own, 200)
	if err != nil {
		return nil, err
	}
	for _, f := range flags {
		a, errA := store.GetMemoryItemScoped(ctx, s.deps.DB, own, f.AID)
		b, errB := store.GetMemoryItemScoped(ctx, s.deps.DB, own, f.BID)
		if errA != nil || errB != nil {
			continue
		}
		if !reviewable(ctx, scope, a) && !reviewable(ctx, scope, b) {
			continue
		}
		kind := ReviewKind(f.Kind)
		detail := "These two facts disagree."
		if kind == ReviewDuplicate {
			detail = "These two facts say the same thing."
		}
		if f.Detail != nil && *f.Detail != "" {
			detail = *f.Detail
		}
		add(kind, reviewKey(kind, f.ID), detail, toMemory(a), toMemory(b))
	}

	stale, err := store.ListStaleCitedMemoryItems(ctx, s.deps.DB, scope, 200)
	if err != nil {
		return nil, err
	}
	staleMems := toMemories(stale)
	if err := s.attachCitations(ctx, scope, staleMems); err != nil {
		return nil, err
	}
	for _, m := range staleMems {
		add(ReviewStaleCitation, reviewKey(ReviewStaleCitation, m.ID), staleDetail(m), m)
	}

	now := s.now()
	unused, err := store.ListUnusedMemoryItems(ctx, s.deps.DB, scope, now.Add(-time.Duration(st.UnusedDays)*24*time.Hour), 200)
	if err != nil {
		return nil, err
	}
	for _, row := range unused {
		m := toMemory(row)
		last := m.CreatedAt
		if m.LastUsedAt != nil {
			last = *m.LastUsedAt
		}
		add(ReviewUnused, reviewKey(ReviewUnused, m.ID), fmt.Sprintf("Not used in %d days.", int(now.Sub(last).Hours()/24)), m)
	}

	proposals, err := store.ListMemoryProposals(ctx, s.deps.DB, scope, 200)
	if err != nil {
		return nil, err
	}
	for _, row := range proposals {
		m := toMemory(row)
		detail := "Proposed to your organization; approve it to share it with every member."
		if m.Scope != ScopeOrg {
			detail = "Only you can see this; promote it so your team sees it too."
		}
		add(ReviewProposal, reviewKey(ReviewProposal, m.ID), detail, m)
	}

	var out []ReviewItem
	for _, k := range reviewOrder {
		out = append(out, byKind[k]...)
	}
	return out, nil
}

// reviewable reports a fact the review is about: the person's own, or a
// proposal of an org they administer.
func reviewable(ctx context.Context, scope ReadScope, m *store.MemoryItem) bool {
	if authz.CanAccessPersonal(ctx, scope.Actor(), m.OwnerUserID) {
		return true
	}
	return m.Scope == string(ScopeOrg) && m.Status == string(StatusCandidate) && m.OrgID != nil && scope.Administers(*m.OrgID)
}

func staleDetail(m *Memory) string {
	for _, c := range m.Citations {
		if c.Verification != "stale" {
			continue
		}
		path, _ := c.Ref["path"].(string)
		if start, ok := asInt(c.Ref["line_start"]); ok {
			end, _ := asInt(c.Ref["line_end"])
			return fmt.Sprintf("Cites %s:%d-%d, which changed.", path, start, end)
		}
		if path != "" {
			return fmt.Sprintf("Cites %s, which changed.", path)
		}
	}
	return "Its cited source changed."
}

// ResolveReview applies one person's decision to one review item (§5.6).
// Every decision is idempotent: one already applied changes nothing and
// returns the facts as they are. Every change is recorded as a source of
// kind review on the fact it kept or changed.
func (s *service) ResolveReview(ctx context.Context, req ResolveReviewRequest) (*ResolveReviewResult, error) {
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" {
		return nil, svcerr.InvalidArgument("actor_user_id is required")
	}
	kind, id, err := parseReviewKey(req.ItemKey)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(reviewActions[kind], req.Action) {
		return nil, svcerr.InvalidArgument(fmt.Sprintf("%s is not a decision on a %s item", req.Action, kind))
	}
	src := req.Source
	if src == "" {
		src = SourceReview
	}
	st, err := s.userSettings(ctx, actor)
	if err != nil {
		return nil, err
	}
	r := reviser{s: s, actor: actor, chatID: req.ChatID, byPerson: true, source: SourceReview, via: src, unusedDays: st.UnusedDays}
	if err := r.init(ctx); err != nil {
		return nil, err
	}
	switch kind {
	case ReviewConflict, ReviewDuplicate:
		return r.resolveFlag(ctx, kind, id, req)
	default:
		return r.resolveFact(ctx, kind, id, req)
	}
}

// MarkReviewShown records that the review for localDate reached the person.
// It is idempotent and never moves back.
func (s *service) MarkReviewShown(ctx context.Context, actorUserID string, localDate Date) error {
	if s.deps.DB == nil {
		return ErrUnavailable
	}
	actor := trimmed(actorUserID)
	if actor == "" || localDate.IsZero() {
		return svcerr.InvalidArgument("actor_user_id and local_date are required")
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, Review: true})
	if err != nil {
		return err
	}
	return store.MarkMemoryReviewShown(ctx, s.deps.DB, scope, localDate.Time())
}
