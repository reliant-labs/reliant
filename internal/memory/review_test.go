// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
)

func date(s string) memory.Date {
	d, err := memory.ParseDate(s)
	if err != nil {
		panic(err)
	}
	return d
}

func dptr(s string) *memory.Date { d := date(s); return &d }

// ReviewDue is a pure function of the settings, the last day shown and the
// pauses (§5.6). 2026-12-14 is a Monday.
func TestReviewDue(t *testing.T) {
	on := memory.UserSettings{ReviewEnabled: true, ReviewWeekday: time.Monday, UnusedDays: 45, MaxItems: 7}
	with := func(last string) memory.UserSettings {
		s := on
		if last != "" {
			s.ReviewLastShow = dptr(last)
		}
		return s
	}
	cases := []struct {
		name        string
		st          memory.UserSettings
		today       string
		pauses      []memory.ReviewPause
		due         bool
		reason      string
		pausedSince string
	}{
		{name: "turned off", st: memory.UserSettings{ReviewEnabled: false, ReviewWeekday: time.Monday}, today: "2026-12-14", reason: "disabled"},
		{name: "never shown, on its weekday", st: on, today: "2026-12-14", due: true},
		{name: "never shown, another day", st: on, today: "2026-12-15", reason: "not_due"},
		{name: "shown 3 days ago", st: with("2026-12-11"), today: "2026-12-14", reason: "not_due"},
		{name: "shown a week ago, on its weekday", st: with("2026-12-07"), today: "2026-12-14", due: true},
		{name: "shown 6 days ago, on its weekday: spacing wins", st: with("2026-12-08"), today: "2026-12-14", reason: "not_due"},
		{name: "8 days, not its weekday", st: with("2026-12-07"), today: "2026-12-15", reason: "not_due"},
		{name: "9 days: catch up on any day", st: with("2026-12-07"), today: "2026-12-16", due: true},
		{name: "a pause covering today", st: on, today: "2026-12-28",
			pauses: []memory.ReviewPause{{From: date("2026-12-22"), Until: date("2027-01-02")}}, reason: "paused_until:2027-01-02"},
		{name: "a pause already over", st: on, today: "2027-01-04",
			pauses: []memory.ReviewPause{{From: date("2026-12-22"), Until: date("2027-01-02")}}, due: true},
		{name: "a pause not yet begun", st: on, today: "2026-12-14",
			pauses: []memory.ReviewPause{{From: date("2026-12-22"), Until: date("2027-01-02")}}, due: true},
		{name: "a long pause says when the cap ends it", st: on, today: "2026-12-14",
			pauses: []memory.ReviewPause{{From: date("2026-12-01"), Until: date("2027-03-01")}}, reason: "paused_until:2026-12-30"},
		{name: "an open-ended pause is capped at 30 days", st: on, today: "2027-01-04",
			pauses: []memory.ReviewPause{{From: date("2026-12-01")}}, due: true, pausedSince: "2026-12-01"},
		{name: "a capped pause still waits for its weekday", st: on, today: "2027-01-05",
			pauses: []memory.ReviewPause{{From: date("2026-12-01")}}, reason: "not_due"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			due, reason, since := memory.ReviewDue(tc.st, date(tc.today), tc.pauses)
			require.Equal(t, tc.due, due)
			require.Equal(t, tc.reason, reason)
			if tc.pausedSince == "" {
				require.Nil(t, since)
			} else {
				require.NotNil(t, since)
				require.Equal(t, tc.pausedSince, since.String())
			}
		})
	}
}

// The review lists only what this person can act on, in its fixed order,
// capped, with totals for "and N more".
func TestReviewCandidates(t *testing.T) {
	w := newWorld(t)
	ctx := w.person()
	w.orgs.set("orv", "ada", "member")
	w.project("prv", "ada", "orv", false, "")
	a1 := w.fact(fact{scope: "user", owner: "ada", subject: "Conflict A"})
	b1 := w.fact(fact{scope: "user", owner: "ada", subject: "Conflict B"})
	w.exec(`INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by, detail) VALUES ('flag-c', 'conflict', $1, $2, 'consolidator', 'A says 15, B says 16')`, a1, b1)
	a2 := w.fact(fact{scope: "user", owner: "ada", subject: "Dup A"})
	b2 := w.fact(fact{scope: "user", owner: "ada", subject: "Dup B"})
	w.exec(`INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by) VALUES ('flag-d', 'duplicate', $1, $2, 'consolidator')`, a2, b2)
	stale := w.fact(fact{scope: "project", owner: "ada", project: "prv", subject: "Billing rounds half up"})
	w.exec(`INSERT INTO memory_citations (id, memory_id, ref_kind, ref, verification) VALUES ('cite-s', $1, 'code', '{"repo_key":"github.com/acme/api","path":"api/billing.go","line_start":40,"line_end":52}', 'stale')`, stale)
	unused := w.fact(fact{scope: "user", owner: "ada", subject: "Old unused fact"})
	w.exec(`UPDATE memory_items SET created_at = now() - interval '60 days' WHERE id = $1`, unused)
	pinned := w.fact(fact{scope: "user", owner: "ada", subject: "Old pinned fact"})
	w.exec(`UPDATE memory_items SET created_at = now() - interval '60 days', pinned = true WHERE id = $1`, pinned)
	proposal := w.fact(fact{scope: "org", owner: "ada", org: "orv", status: "candidate", subject: "Org proposal"})
	bobs := w.fact(fact{scope: "user", owner: "bob", subject: "Bob's old fact"})
	w.exec(`UPDATE memory_items SET created_at = now() - interval '60 days' WHERE id = $1`, bobs)

	set, err := w.svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada", LocalDate: memory.DateOf(time.Now()), Force: true})
	require.NoError(t, err)
	require.True(t, set.Due)
	var keys []string
	for _, it := range set.Items {
		keys = append(keys, it.Key)
	}
	require.Equal(t, []string{
		"memrev:conflict:flag-c", "memrev:stale_citation:" + stale, "memrev:duplicate:flag-d",
		"memrev:unused:" + unused, "memrev:proposal:" + proposal,
	}, keys)
	require.Equal(t, "A says 15, B says 16", set.Items[0].Detail)
	require.Equal(t, []string{"Conflict A", "Conflict B"}, []string{set.Items[0].Facts[0].Subject, set.Items[0].Facts[1].Subject})
	require.Equal(t, "Cites api/billing.go:40-52, which changed.", set.Items[1].Detail)
	require.Equal(t, []memory.ReviewAction{memory.ReviewMerge, memory.ReviewKeepBoth}, set.Items[2].Actions)

	capped, err := w.svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada", LocalDate: memory.DateOf(time.Now()), Force: true, MaxItems: 2})
	require.NoError(t, err)
	require.Len(t, capped.Items, 2)
	require.Equal(t, map[memory.ReviewKind]int{memory.ReviewConflict: 1, memory.ReviewStaleCitation: 1, memory.ReviewDuplicate: 1,
		memory.ReviewUnused: 1, memory.ReviewProposal: 1}, capped.Totals)

	// Not due: nothing is gathered.
	notDue, err := w.svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada", LocalDate: date("2026-12-15")})
	require.NoError(t, err)
	require.False(t, notDue.Due)
	require.Equal(t, "not_due", notDue.SkipReason)
	require.Empty(t, notDue.Items)

	// A pause fact in the routine namespace silences a due day.
	_, err = w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "ada", ByPerson: true, Source: memory.SourceWorkflow, Namespace: memory.NamespaceRoutine,
		Scope: memory.ScopeUser, Kind: memory.KindPreference, Tags: []string{memory.ReviewPauseTag}, Subject: "Pause the review", Body: "Holidays",
		ValidFrom: ptr(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC)), ValidTo: ptr(time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC))})
	require.NoError(t, err)
	paused, err := w.svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada", LocalDate: date("2026-12-14")})
	require.NoError(t, err)
	require.False(t, paused.Due)
	require.Equal(t, "paused_until:2027-01-02", paused.SkipReason)
}

func ptr[T any](v T) *T { return &v }

// Every review decision is idempotent: the second click changes nothing and
// returns the facts as they are.
func TestResolveReviewIsIdempotent(t *testing.T) {
	w := newWorld(t)
	ctx := w.person()
	w.orgs.set("orr", "ada", "member")
	w.project("prr", "ada", "orr", false, "")
	resolve := func(key string, action memory.ReviewAction, body string) *memory.ResolveReviewResult {
		t.Helper()
		res, err := w.svc.ResolveReview(ctx, memory.ResolveReviewRequest{ActorUserID: "ada", ItemKey: key, Action: action, NewBody: body, Source: memory.SourceWorkflow})
		require.NoError(t, err)
		return res
	}
	status := func(id string) string {
		var s string
		require.NoError(t, w.env.SQL.QueryRow(`SELECT status FROM memory_items WHERE id = $1`, id).Scan(&s))
		return s
	}
	twice := func(key string, action memory.ReviewAction, body string) (*memory.ResolveReviewResult, *memory.ResolveReviewResult) {
		first := resolve(key, action, body)
		second := resolve(key, action, body)
		require.True(t, first.Changed, "%s %s: the first decision applies", key, action)
		require.False(t, second.Changed, "%s %s: the second changes nothing", key, action)
		return first, second
	}

	keep := w.fact(fact{scope: "user", owner: "ada", subject: "Keep me"})
	twice("memrev:unused:"+keep, memory.ReviewKeep, "")
	require.Equal(t, "active", status(keep))

	retire := w.fact(fact{scope: "user", owner: "ada", subject: "Retire me"})
	twice("memrev:unused:"+retire, memory.ReviewRetire, "")
	require.Equal(t, "retired", status(retire))

	edit := w.fact(fact{scope: "user", owner: "ada", subject: "Edit me", body: "old text"})
	first, _ := twice("memrev:unused:"+edit, memory.ReviewEdit, "new text")
	require.Equal(t, "superseded", status(edit))
	require.Equal(t, "new text", first.Facts[0].Body)

	stale := w.fact(fact{scope: "user", owner: "ada", subject: "Stale"})
	w.exec(`INSERT INTO memory_citations (id, memory_id, ref_kind, ref, verification) VALUES ('cs', $1, 'code', '{"repo_key":"r","path":"p.go"}', 'stale')`, stale)
	twice("memrev:stale_citation:"+stale, memory.ReviewKeep, "")
	var verification string
	require.NoError(t, w.env.SQL.QueryRow(`SELECT verification FROM memory_citations WHERE id = 'cs'`).Scan(&verification))
	require.Equal(t, "unverifiable", verification)

	approve := w.fact(fact{scope: "org", owner: "ada", org: "orr", status: "candidate", subject: "Approve me"})
	twice("memrev:proposal:"+approve, memory.ReviewApprove, "")
	require.Equal(t, "active", status(approve))
	reject := w.fact(fact{scope: "org", owner: "ada", org: "orr", status: "candidate", subject: "Reject me"})
	twice("memrev:proposal:"+reject, memory.ReviewReject, "")
	require.Equal(t, "rejected", status(reject))

	flag := func(kind string) (string, string, string) {
		a := w.fact(fact{scope: "user", owner: "ada", subject: kind + " A " + w.id()})
		b := w.fact(fact{scope: "user", owner: "ada", subject: kind + " B " + w.id()})
		id := "flag-" + w.id()
		w.exec(`INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by) VALUES ($1, $2, $3, $4, 'consolidator')`, id, kind, a, b)
		return id, a, b
	}
	id, a, b := flag("conflict")
	twice("memrev:conflict:"+id, memory.ReviewKeepA, "")
	require.Equal(t, "active", status(a))
	require.Equal(t, "retired", status(b))
	id, a, b = flag("conflict")
	twice("memrev:conflict:"+id, memory.ReviewKeepB, "")
	require.Equal(t, "retired", status(a))
	require.Equal(t, "active", status(b))
	id, a, b = flag("conflict")
	twice("memrev:conflict:"+id, memory.ReviewKeepBoth, "")
	require.Equal(t, "active", status(a))
	require.Equal(t, "active", status(b))
	id, a, b = flag("conflict")
	twice("memrev:conflict:"+id, memory.ReviewEdit, "reconciled")
	require.Equal(t, "superseded", status(a))
	require.Equal(t, "retired", status(b))
	id, a, b = flag("duplicate")
	w.exec(`UPDATE memory_items SET created_at = now() - interval '1 day' WHERE id = $1`, b)
	w.exec(`INSERT INTO memory_sources (id, memory_id, source_kind) VALUES ('src-a', $1, 'chat')`, a)
	twice("memrev:duplicate:"+id, memory.ReviewMerge, "")
	require.Equal(t, "retired", status(a), "the newer one goes")
	require.Equal(t, "active", status(b), "the older one stays")
	var moved int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FROM memory_sources WHERE memory_id = $1 AND source_kind = 'chat'`, b).Scan(&moved))
	require.Equal(t, 1, moved, "the merge keeps the retired fact's provenance")
	id, _, _ = flag("duplicate")
	twice("memrev:duplicate:"+id, memory.ReviewKeepBoth, "")

	// A decision the item does not offer is refused.
	_, err := w.svc.ResolveReview(ctx, memory.ResolveReviewRequest{ActorUserID: "ada", ItemKey: "memrev:unused:" + keep, Action: memory.ReviewMerge})
	require.Error(t, err)
	// Someone else's fact is not theirs to decide on.
	bobs := w.fact(fact{scope: "user", owner: "bob", subject: "Bob's"})
	_, err = w.svc.ResolveReview(ctx, memory.ResolveReviewRequest{ActorUserID: "ada", ItemKey: "memrev:unused:" + bobs, Action: memory.ReviewRetire})
	require.Error(t, err)
	require.Equal(t, "active", status(bobs))
}

// MarkReviewShown records the day the review reached the person, and never
// moves back.
func TestMarkReviewShownNeverMovesBack(t *testing.T) {
	w := newWorld(t)
	ctx := w.person()
	shown := func() string {
		var d time.Time
		require.NoError(t, w.env.SQL.QueryRow(`SELECT review_last_shown_on FROM memory_user_settings WHERE user_id = 'ada'`).Scan(&d))
		return d.Format(time.DateOnly)
	}
	require.NoError(t, w.svc.MarkReviewShown(ctx, "ada", date("2026-12-14")))
	require.Equal(t, "2026-12-14", shown())
	require.NoError(t, w.svc.MarkReviewShown(ctx, "ada", date("2026-12-07")))
	require.Equal(t, "2026-12-14", shown())
	require.NoError(t, w.svc.MarkReviewShown(ctx, "ada", date("2026-12-14")))
	require.NoError(t, w.svc.MarkReviewShown(ctx, "ada", date("2026-12-21")))
	require.Equal(t, "2026-12-21", shown())
	// The next week's review is spaced from it.
	set, err := w.svc.ListReviewCandidates(ctx, memory.ReviewRequest{ActorUserID: "ada", LocalDate: date("2026-12-21")})
	require.NoError(t, err)
	require.False(t, set.Due)
}
