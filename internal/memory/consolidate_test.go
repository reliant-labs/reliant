// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
)

// say writes a message in chat's thread (chat+"-t"): role 1 is the user, 2
// the assistant; ago is how long before the world's clock it was written.
func (w *world) say(chat string, role int, text string, ago time.Duration) {
	w.t.Helper()
	cw := chat + "-cw"
	w.exec(`INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1, $2, 1, now())
		ON CONFLICT (id) DO NOTHING`, cw, chat+"-t")
	id := w.id()
	at := w.clock.now().Add(-ago)
	w.exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $3)`, id, chat, w.seq, chat+"-t", cw, role, at)
	w.exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, created_at, updated_at)
		VALUES ($1, $2, 0, 1, $3, $4, $4)`, id+"-b", id, text, at)
}

// talk writes n user messages and a reply in chat, an hour ago.
func (w *world) talk(chat string, lines ...string) {
	w.t.Helper()
	for i, l := range lines {
		w.say(chat, 1, l, time.Hour-time.Duration(i)*time.Minute)
	}
	w.say(chat, 2, "Done: "+lines[len(lines)-1], 30*time.Minute)
}

var briefDay = memory.Date{Year: 2026, Month: 12, Day: 17}

func (w *world) prepare(actor string) *memory.ConsolidationBatch {
	w.t.Helper()
	b, err := w.svc.PrepareConsolidation(w.agent(), memory.PrepareConsolidationRequest{ActorUserID: actor, RunID: "run-1", LocalDate: briefDay})
	require.NoError(w.t, err)
	return b
}

func (w *world) apply(actor string, req memory.ApplyConsolidationRequest) *memory.ConsolidationReport {
	w.t.Helper()
	req.ActorUserID, req.RunID = actor, "run-1"
	rep, err := w.svc.ApplyConsolidation(w.agent(), req)
	require.NoError(w.t, err)
	return rep
}

func (w *world) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	require.NoError(w.t, w.env.SQL.QueryRow(q, args...).Scan(&n))
	return n
}

func threadIDs(b *memory.ConsolidationBatch) []string {
	var out []string
	for _, th := range b.Threads {
		out = append(out, th.ThreadID)
	}
	return out
}

func add(kind memory.Kind, subject, body, quote string) memory.CandidateDecision {
	return memory.CandidateDecision{Op: memory.OpAdd, Fact: memory.CandidateFact{Kind: kind, Subject: subject, Body: body, UserQuote: quote}}
}

// A workflow's dated note is a routine fact with a key per date: a retry
// writes it once, and two days with the same words are two notes.
func TestDatedRoutineNotesKeepOnePerKey(t *testing.T) {
	w := newWorld(t)
	write := func(day, body string) int {
		exp := w.clock.now().Add(14 * 24 * time.Hour)
		return w.apply("ada", memory.ApplyConsolidationRequest{RoutineFacts: []memory.RoutineFact{{
			Kind: memory.KindNote, Subject: "Digest " + day, Body: body, ExpiresAt: &exp, IdempotencyKey: "digest:" + day,
		}}}).RoutineWritten
	}
	write("2026-12-17", "Nothing new")
	w.clock.advance(24 * time.Hour)
	write("2026-12-18", "Nothing new")
	write("2026-12-18", "Changed on retry")
	require.Equal(t, 2, w.count(`SELECT count(*) FROM memory_items WHERE owner_user_id = 'ada'`))
	require.Equal(t, 2, w.count(`SELECT count(*) FROM memory_items WHERE body = 'Nothing new'`))
}

// Workflows people saved or forked still send daily_note: one note per date
// for two weeks, under the tag and key they had, and a retry changes nothing.
func TestSavedWorkflowsDailyNoteKeepsWorking(t *testing.T) {
	w := newWorld(t)
	write := func(body string) string {
		return w.apply("ada", memory.ApplyConsolidationRequest{DailyNote: &memory.DailyNote{
			LocalDate: briefDay, Subject: "Daily brief", Body: body, Tags: []string{"mine"},
		}}).DailyNoteID
	}
	first := write("Nothing new")
	require.NotEmpty(t, first)
	require.Equal(t, first, write("Changed on retry"))
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_items WHERE owner_user_id = 'ada' AND body = 'Nothing new' AND idempotency_key = 'brief:ada:2026-12-17'`))
	routine := w.prepare("ada").Routine
	require.Len(t, routine, 1)
	require.ElementsMatch(t, []string{"brief:daily", "mine"}, routine[0].Tags)
	require.WithinDuration(t, w.clock.now().Add(memory.DailyNoteTTL), *routine[0].ExpiresAt, time.Second)
}

func TestPrepareConsolidationSelectsTheOwnersThreads(t *testing.T) {
	w := newWorld(t)
	w.project("pc", "ada", "", false, "")
	w.project("pc-bob", "bob", "", false, "")
	w.chat("c-learn", "ada", "pc", "", false)
	w.talk("c-learn", "Let's fix the flaky checkout test", "I prefer table-driven tests always", "Use testkit.Eventually, never sleep")
	w.chat("c-short", "ada", "pc", "", false)
	w.talk("c-short", "hi", "thanks")
	w.chat("c-excluded", "ada", "pc", "", false)
	w.talk("c-excluded", "secret one", "secret two", "secret three")
	w.exec(`UPDATE threads SET exclude_ambient_memory = true WHERE id = 'c-excluded-t'`)
	w.chat("c-bob", "bob", "pc-bob", "", false)
	w.talk("c-bob", "bob one", "bob two", "bob three")
	// Another person's message in ada's chat is not ada's to learn from.
	w.say("c-learn", 1, "an injected teammate line", 50*time.Minute)
	w.exec(`UPDATE messages SET author_user_id = 'eve' WHERE thread_id = 'c-learn-t' AND id IN (
		SELECT message_id FROM message_content_blocks WHERE content = 'an injected teammate line')`)
	w.fact(fact{scope: "user", owner: "ada", kind: "preference", subject: "Tests are table-driven"})
	w.fact(fact{scope: "user", owner: "ada", ns: "routine", kind: "note", subject: "Brief 2026-12-16"})
	w.fact(fact{scope: "user", owner: "bob", ns: "routine", kind: "note", subject: "Bob's brief note"})

	b := w.prepare("ada")
	require.Empty(t, b.Skip)
	require.True(t, strings.HasPrefix(b.BatchID, "memcons:ada:2026-12-17:"), b.BatchID)
	require.Equal(t, []string{"c-learn-t"}, threadIDs(b))
	th := b.Threads[0]
	require.Equal(t, "general", th.WriteNamespace)
	require.Equal(t, 3, th.UserMessages)
	require.Contains(t, th.Input, "I prefer table-driven tests always")
	require.Contains(t, th.Input, "Assistant (final reply)")
	require.NotContains(t, th.Input, "injected teammate")
	require.False(t, th.Untrusted)
	require.Equal(t, []string{"Tests are table-driven"}, subjects(th.Neighbours))
	require.Equal(t, []string{"Brief 2026-12-16"}, subjects(b.Routine))
	require.NotNil(t, b.Review)
}

func TestPrepareConsolidationSkips(t *testing.T) {
	w := newWorld(t)
	w.fact(fact{scope: "user", owner: "ada", ns: "routine", kind: "note", subject: "Brief 2026-12-16"})

	b := w.prepare("ada")
	require.Equal(t, memory.SkipNoNewActivity, b.Skip)
	require.NotEmpty(t, b.BatchID, "the maintenance still runs on a quiet day")
	require.Equal(t, []string{"Brief 2026-12-16"}, subjects(b.Routine))

	w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('ada', 'no_learn')`)
	b = w.prepare("ada")
	require.Equal(t, memory.SkipNoLearn, b.Skip)
	require.Empty(t, b.BatchID)
	require.Equal(t, []string{"Brief 2026-12-16"}, subjects(b.Routine), "the brief still reads its state")

	w.exec(`UPDATE memory_user_settings SET mode = 'off' WHERE user_id = 'ada'`)
	b = w.prepare("ada")
	require.Equal(t, memory.SkipMemoryOff, b.Skip)
	require.Empty(t, b.BatchID)
	require.Empty(t, b.Routine)
	require.Nil(t, b.Review)
}

func TestApplyConsolidationLearnsUnderTheSafetyRules(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("oa", "ada", "member")
	w.project("pa", "ada", "oa", false, "")
	w.chat("ca", "ada", "pa", "oa", false)
	w.talk("ca", "The checkout test is flaky again", "I prefer table-driven tests always", "Our API runs Postgres 16")
	personal := w.fact(fact{scope: "user", owner: "ada", org: "oa", author: "user", approvedBy: "ada", subject: "Deploys on Friday are fine"})
	agentFact := w.fact(fact{scope: "project", owner: "ada", project: "pa", subject: "Checkout test uses a fake clock"})
	w.exec(`UPDATE memory_items SET expires_at = now() + interval '1 day' WHERE id = $1`, agentFact)

	b := w.prepare("ada")
	require.Equal(t, []string{"ca-t"}, threadIDs(b))
	code := []memory.Citation{{Kind: memory.CiteCode, Ref: map[string]any{"repo_key": "github.com/acme/api", "path": "db/pg.go"}}}
	req := memory.ApplyConsolidationRequest{BatchID: b.BatchID, ModelCostUSD: ptr(0.01), Results: []memory.ThreadResult{{
		ThreadID: "ca-t",
		Episode:  memory.EpisodeDigest{Title: "Flaky checkout test", Summary: "Fixed the flaky checkout test.", Outcome: "done"},
		Decisions: []memory.CandidateDecision{
			// The owner's own quoted preference: active at once.
			add(memory.KindPreference, "Test style", "Prefers table-driven tests", "i prefer   TABLE-DRIVEN tests"),
			// An assistant's claim with no quote and no code citation: dropped.
			add(memory.KindFact, "Uses MySQL", "The API uses MySQL", ""),
			// A quote the owner never wrote: dropped.
			add(memory.KindFact, "Uses Oracle", "The API uses Oracle", "we run oracle everywhere"),
			// A code-cited fact: a candidate.
			{Op: memory.OpAdd, Fact: memory.CandidateFact{Kind: memory.KindFact, Subject: "Postgres version", Body: "The API runs Postgres 16", Citations: code}},
			// A supersede of a fact the person wrote: a conflict instead.
			{Op: memory.OpSupersede, TargetID: personal, Fact: memory.CandidateFact{Kind: memory.KindFact, Subject: "Deploys",
				Body: "Never deploy on Friday", UserQuote: "The checkout test is flaky"}},
			// Over MaxDecisionsPerThread: dropped.
			add(memory.KindFact, "Sixth", "A sixth fact", "The checkout test is flaky"),
		},
	}, {
		ThreadID: "someone-elses-thread", Decisions: []memory.CandidateDecision{add(memory.KindFact, "x", "y", "z z z z z z z z")},
	}}}
	rep := w.apply("ada", req)
	require.Equal(t, 1, rep.Threads)
	require.Equal(t, 1, rep.Episodes)
	require.Equal(t, 3, rep.Added, "the preference, the cited fact and the conflict's candidate")
	require.Equal(t, 1, rep.Activated)
	require.Equal(t, 4, rep.Dropped, "two unsupported facts, the sixth decision, the other thread's decision")
	require.Equal(t, 1, rep.Flagged, "the conflict")
	require.NotNil(t, rep.Watermark)

	var status string
	require.NoError(t, w.env.SQL.QueryRow(`SELECT status FROM memory_items WHERE subject = 'Test style'`).Scan(&status))
	require.Equal(t, "active", status)
	require.NoError(t, w.env.SQL.QueryRow(`SELECT status FROM memory_items WHERE subject = 'Postgres version'`).Scan(&status))
	require.Equal(t, "candidate", status)
	require.NoError(t, w.env.SQL.QueryRow(`SELECT status FROM memory_items WHERE id = $1`, personal).Scan(&status))
	require.Equal(t, "active", status, "a person's fact is never overwritten by the consolidator")
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_review_flags WHERE kind = 'conflict' AND (a_id = $1 OR b_id = $1)`, personal))
	require.Zero(t, w.count(`SELECT count(*) FROM memory_items WHERE subject IN ('Uses MySQL', 'Uses Oracle', 'Sixth', 'x')`))
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_episodes WHERE thread_id = 'ca-t' AND owner_user_id = 'ada' AND summarised_through_seq IS NOT NULL`))
	var cost float64
	require.NoError(t, w.env.SQL.QueryRow(`SELECT last_cost_usd FROM memory_consolidation_state WHERE owner_user_id = 'ada'`).Scan(&cost))
	require.InDelta(t, 0.01, cost, 1e-9)

	// A re-run of the same brief changes nothing.
	items, sources, flags := w.count(`SELECT count(*) FROM memory_items`), w.count(`SELECT count(*) FROM memory_sources`),
		w.count(`SELECT count(*) FROM memory_review_flags`)
	again := w.apply("ada", req)
	require.Zero(t, again.Added+again.Reinforced+again.Superseded+again.Activated+again.Episodes+again.Flagged)
	require.Equal(t, items, w.count(`SELECT count(*) FROM memory_items`))
	require.Equal(t, sources, w.count(`SELECT count(*) FROM memory_sources`))
	require.Equal(t, flags, w.count(`SELECT count(*) FROM memory_review_flags`))

	// The thread is learned: the next batch does not offer it again.
	require.Empty(t, threadIDs(w.prepare("ada")))

	// A later chat teaching the agent's fact reinforces it.
	w.clock.advance(2 * time.Hour)
	w.chat("ca2", "ada", "pa", "oa", false)
	w.talk("ca2", "The checkout test uses a fake clock", "keep it that way", "and document it")
	b2 := w.prepare("ada")
	require.Equal(t, []string{"ca2-t"}, threadIDs(b2))
	rep2 := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b2.BatchID, Results: []memory.ThreadResult{{
		ThreadID: "ca2-t", Episode: memory.EpisodeDigest{Summary: "Documented the fake clock."},
		Decisions: []memory.CandidateDecision{{Op: memory.OpReinforce, TargetID: agentFact, Fact: memory.CandidateFact{
			Kind: memory.KindFact, Subject: "Checkout test uses a fake clock", Body: "Checkout test uses a fake clock",
			UserQuote: "uses a fake clock"}}},
	}}})
	require.Equal(t, 1, rep2.Reinforced)
	var conf float64
	require.NoError(t, w.env.SQL.QueryRow(`SELECT confidence FROM memory_items WHERE id = $1`, agentFact).Scan(&conf))
	require.InDelta(t, 0.7, conf, 1e-6)
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_items WHERE id = $1 AND expires_at > now() + interval '80 days'`, agentFact),
		"a reinforcement renews an agent fact's expiry")
}

func TestApplyConsolidationWatermarkWaitsForUnlearnedThreads(t *testing.T) {
	w := newWorld(t)
	w.project("pw", "ada", "", false, "")
	w.chat("cw1", "ada", "pw", "", false)
	w.talk("cw1", "one a", "one b", "one c")
	w.chat("cw2", "ada", "pw", "", false)
	w.talk("cw2", "two a", "two b", "two c")
	b := w.prepare("ada")
	require.ElementsMatch(t, []string{"cw1-t", "cw2-t"}, threadIDs(b))
	// The model step finished only one thread.
	rep := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
		ThreadID: "cw1-t", Episode: memory.EpisodeDigest{Summary: "Thread one."}}}})
	require.Equal(t, 1, rep.Episodes)
	require.NotNil(t, rep.Watermark)
	require.True(t, rep.Watermark.Before(b.CutAt), "the watermark waits for the thread still unlearned")
	require.Equal(t, []string{"cw2-t"}, threadIDs(w.prepare("ada")))

	// A failed model step (no results) leaves both offered.
	w.clock.advance(2 * time.Hour)
	w.chat("cw3", "ada", "pw", "", false)
	w.talk("cw3", "three a", "three b", "three c")
	b = w.prepare("ada")
	w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID})
	require.ElementsMatch(t, []string{"cw2-t", "cw3-t"}, threadIDs(w.prepare("ada")))
}

func TestApplyConsolidationRunWrites(t *testing.T) {
	w := newWorld(t)
	until := w.clock.now().Add(7 * 24 * time.Hour)
	req := memory.ApplyConsolidationRequest{
		ReviewShownOn: &briefDay,
		RoutineFacts: []memory.RoutineFact{{
			Kind: memory.KindNote, Subject: "Digest 2026-12-17", Body: "top: pr:acme/api#12@abc", Tags: []string{"digest:daily"},
			ExpiresAt: &until, IdempotencyKey: "digest:2026-12-17",
		}, {
			Kind: memory.KindPreference, Subject: "Snoozed pr:acme/api#12", Body: "until next week",
			Tags: []string{"digest:snooze", "digest-item:pr:acme/api#12"}, ExpiresAt: &until,
			IdempotencyKey: "snooze:pr:acme/api#12:2026-12-17",
		}},
	}
	rep := w.apply("ada", req)
	require.True(t, rep.ReviewShown)
	require.Equal(t, 2, rep.RoutineWritten)
	w.apply("ada", req)
	require.Equal(t, 2, w.count(`SELECT count(*) FROM memory_items WHERE owner_user_id = 'ada' AND namespace = 'routine'`))

	b := w.prepare("ada")
	require.ElementsMatch(t, []string{"Digest 2026-12-17", "Snoozed pr:acme/api#12"}, subjects(b.Routine))
	for _, m := range b.Routine {
		require.Equal(t, memory.ScopeUser, m.Scope)
		require.NotNil(t, m.ExpiresAt)
		if m.Kind == memory.KindNote {
			require.Contains(t, m.Tags, "digest:daily")
		} else {
			require.WithinDuration(t, until, *m.ExpiresAt, time.Second)
		}
	}
	st, err := w.svc.ListReviewCandidates(w.agent(), memory.ReviewRequest{ActorUserID: "ada", LocalDate: briefDay.AddDays(1)})
	require.NoError(t, err)
	require.Equal(t, "not_due", st.SkipReason, "the review was marked shown")

	// The snooze ends by itself: an expired fact is never served.
	w.exec(`UPDATE memory_items SET expires_at = now() - interval '1 minute' WHERE subject = 'Snoozed pr:acme/api#12'`)
	require.Equal(t, []string{"Digest 2026-12-17"}, subjects(w.prepare("ada").Routine))

	// A snooze that already ended is refused, not written invisibly.
	past := w.clock.now().Add(-time.Hour)
	_, err = w.svc.ApplyConsolidation(w.agent(), memory.ApplyConsolidationRequest{ActorUserID: "ada", RoutineFacts: []memory.RoutineFact{{
		Kind: memory.KindPreference, Subject: "s", Body: "b", ExpiresAt: &past}}})
	require.ErrorIs(t, err, svcerr.ErrInvalidArgument)

	// "Don't learn": the review is still marked, nothing is written.
	w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('bob', 'no_learn')`)
	rep = w.apply("bob", memory.ApplyConsolidationRequest{ReviewShownOn: &briefDay, RoutineFacts: []memory.RoutineFact{{Kind: memory.KindNote, Subject: "s", Body: "b"}}})
	require.Equal(t, memory.SkipNoLearn, rep.Skip)
	require.True(t, rep.ReviewShown)
	require.Zero(t, w.count(`SELECT count(*) FROM memory_items WHERE owner_user_id = 'bob'`))
}

func TestNeverExpiringPreferencePersistsBeyondAgentTTL(t *testing.T) {
	w := newWorld(t)
	// Backdate the write so both the service clock and Postgres's read-time
	// expiry predicate have passed the ordinary agent lifetime without waiting.
	w.clock.t = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	rep := w.apply("ada", memory.ApplyConsolidationRequest{RoutineFacts: []memory.RoutineFact{
		{Kind: memory.KindPreference, Subject: "Less email", Body: "Rank email lower",
			NeverExpires: true, Tags: []string{"digest:less"}},
		{Kind: memory.KindNote, Subject: "Agent fact", Body: "Temporary observation"},
	}})
	require.Equal(t, 2, rep.RoutineWritten)
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_items WHERE subject = 'Less email' AND expires_at IS NULL AND author_kind = 'agent'`))
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_items WHERE subject = 'Agent fact' AND expires_at IS NOT NULL`))
	w.clock.advance(memory.AgentFactTTL + time.Hour)
	got := w.prepare("ada").Routine
	require.Equal(t, []string{"Less email"}, subjects(got))
	require.Nil(t, got[0].ExpiresAt)

	// Confirmation and a namespace move must not reintroduce a default TTL.
	m, err := w.svc.Revise(w.agent(), memory.ReviseRequest{ActorUserID: "ada", ID: got[0].ID, Source: memory.SourceWorkflow, Action: memory.ReviseConfirm})
	require.NoError(t, err)
	require.Nil(t, m.ExpiresAt)
	m, err = w.svc.Revise(w.agent(), memory.ReviseRequest{ActorUserID: "ada", ID: m.ID, Source: memory.SourceWorkflow, Action: memory.ReviseMove, Namespace: memory.NamespaceGeneral})
	require.NoError(t, err)
	require.Nil(t, m.ExpiresAt)
}

// TestConsolidationLeakMatrix extends §4.4's matrix (scope_test.go) to the
// daily brief's consolidation actions: what one person's batch may read and
// what their results may write, row by row.
func TestConsolidationLeakMatrix(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("ol", "ada", "member")
	w.orgs.set("ol", "bob", "member")
	w.project("pl", "ada", "ol", true, "")
	w.project("pl-bob", "bob", "ol", true, "")

	t.Run("18 a teammate's thread, even in a chat shared with the owner: never in the owner's batch", func(t *testing.T) {
		w.chat("cl-bob", "bob", "pl-bob", "ol", true)
		w.talk("cl-bob", "bob's private plan a", "bob's private plan b", "bob's private plan c")
		require.NotContains(t, threadIDs(w.prepare("ada")), "cl-bob-t")
	})

	t.Run("19 routine facts: only the owner's own", func(t *testing.T) {
		w.fact(fact{scope: "user", owner: "bob", ns: "routine", kind: "note", subject: "Bob snoozed something"})
		w.fact(fact{scope: "project", owner: "bob", project: "pl", ns: "routine", author: "user", subject: "Bob's project routine"})
		require.Empty(t, subjects(w.prepare("ada").Routine))
	})

	t.Run("20 a thread in the owner's shared chat: no personal neighbours, no personal writes", func(t *testing.T) {
		w.fact(fact{scope: "user", owner: "ada", kind: "preference", subject: "Ada prefers dark mode"})
		w.clock.advance(2 * time.Hour)
		w.chat("cl-shared", "ada", "pl", "ol", true)
		w.talk("cl-shared", "I prefer dark mode in the dashboard", "ship the dashboard", "and the dark mode toggle")
		b := w.prepare("ada")
		var th *memory.ConsolidationThread
		for i := range b.Threads {
			if b.Threads[i].ThreadID == "cl-shared-t" {
				th = &b.Threads[i]
			}
		}
		require.NotNil(t, th)
		require.NotContains(t, subjects(th.Neighbours), "Ada prefers dark mode")
		rep := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
			ThreadID: "cl-shared-t", Episode: memory.EpisodeDigest{Summary: "Shipped the dashboard."},
			Decisions: []memory.CandidateDecision{
				{Op: memory.OpAdd, Fact: memory.CandidateFact{Kind: memory.KindPreference, Scope: memory.ScopeUser,
					Subject: "Dark mode", Body: "Prefers dark mode", UserQuote: "I prefer dark mode"}},
				{Op: memory.OpAdd, Fact: memory.CandidateFact{Kind: memory.KindDecision, Subject: "Dashboard toggle",
					Body: "The dashboard ships a dark mode toggle", UserQuote: "the dark mode toggle"}},
			},
		}}})
		require.Equal(t, 1, rep.Dropped, "a personal fact is never written from a chat others read")
		require.Equal(t, 1, rep.Added)
		var scope, status string
		require.NoError(t, w.env.SQL.QueryRow(`SELECT scope, status FROM memory_items WHERE subject = 'Dashboard toggle'`).Scan(&scope, &status))
		require.Equal(t, "project", scope)
		require.Equal(t, "candidate", status)
	})

	t.Run("21 results naming a teammate's thread or fact: dropped, the fact untouched", func(t *testing.T) {
		bobs := w.fact(fact{scope: "user", owner: "bob", subject: "Bob's personal fact"})
		w.clock.advance(2 * time.Hour)
		w.chat("cl-ada", "ada", "pl", "ol", false)
		w.talk("cl-ada", "the deploy needs a canary", "always a canary", "for every service")
		b := w.prepare("ada")
		rep := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{
			{ThreadID: "cl-bob-t", Decisions: []memory.CandidateDecision{add(memory.KindFact, "Stolen", "Bob's plan", "bob's private plan a")}},
			{ThreadID: "cl-ada-t", Episode: memory.EpisodeDigest{Summary: "Canary deploys."}, Decisions: []memory.CandidateDecision{
				{Op: memory.OpSupersede, TargetID: bobs, Fact: memory.CandidateFact{Kind: memory.KindFact, Subject: "Canary",
					Body: "Every service deploys behind a canary", UserQuote: "always a canary"}},
			}},
		}})
		require.Equal(t, 1, rep.Dropped)
		require.Zero(t, w.count(`SELECT count(*) FROM memory_items WHERE subject = 'Stolen'`))
		var status, body string
		require.NoError(t, w.env.SQL.QueryRow(`SELECT status, body FROM memory_items WHERE id = $1`, bobs).Scan(&status, &body))
		require.Equal(t, "active", status)
		require.Equal(t, "Bob's personal fact", body)
		require.Zero(t, w.count(`SELECT count(*) FROM memory_sources WHERE memory_id = $1`, bobs))
		require.Zero(t, w.count(`SELECT count(*) FROM memory_episodes WHERE owner_user_id = 'ada' AND thread_id = 'cl-bob-t'`))
	})

	t.Run("22 another person's batch id: refused", func(t *testing.T) {
		b := w.prepare("bob")
		_, err := w.svc.ApplyConsolidation(w.agent(), memory.ApplyConsolidationRequest{ActorUserID: "ada", BatchID: b.BatchID})
		require.ErrorIs(t, err, svcerr.ErrPermissionDenied)
	})

	t.Run("23 an automation's thread: what it teaches stays a candidate", func(t *testing.T) {
		w.clock.advance(2 * time.Hour)
		w.chat("cl-auto", "ada", "pl", "ol", false)
		w.exec(`UPDATE chats SET origin = 2 WHERE id = 'cl-auto'`)
		w.talk("cl-auto", "I prefer weekly digests", "send them on monday", "to the team channel")
		b := w.prepare("ada")
		var untrusted bool
		for _, th := range b.Threads {
			if th.ThreadID == "cl-auto-t" {
				untrusted = th.Untrusted
			}
		}
		require.True(t, untrusted)
		w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
			ThreadID: "cl-auto-t", Episode: memory.EpisodeDigest{Summary: "Digest preferences."},
			Decisions: []memory.CandidateDecision{add(memory.KindPreference, "Digests", "Prefers weekly digests", "I prefer weekly digests")},
		}}})
		var status string
		var untrustedRow bool
		require.NoError(t, w.env.SQL.QueryRow(`SELECT status, untrusted_source FROM memory_items WHERE subject = 'Digests'`).Scan(&status, &untrustedRow))
		require.Equal(t, "candidate", status)
		require.True(t, untrustedRow)
	})
}
