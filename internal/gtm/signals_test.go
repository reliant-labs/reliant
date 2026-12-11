// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *fixture) activeMonitor(t *testing.T) SignalMonitor {
	t.Helper()
	m, err := f.svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{
		Name: "Deploys", BriefMD: "People asking where to deploy a Go app.",
		Queries: map[string][]string{SignalQueryHN: {`"deploy my app"`}}, MinScore: ptr(0.6), Status: SignalMonitorActive,
	})
	require.NoError(t, err)
	return m
}

func hnSignal(id string, score float64) SignalInput {
	return SignalInput{
		Source: SignalSourceHN, ExternalID: "hn:" + id, URL: "https://news.ycombinator.com/item?id=" + id,
		Kind: "story", WhereLabel: "Hacker News", Author: "pg", Title: "Where do I deploy a Go app?",
		Excerpt: "Looking for somewhere simple.", Score: score, Fit: true, Why: "Asks for a host.",
		DraftMD: "Sure! Try us.", DraftKind: SignalDraftReply,
	}
}

func TestSignalMonitorRules(t *testing.T) {
	t.Run("an agent's monitor starts PAUSED; only a person turns it on", func(t *testing.T) {
		f := newFixture(t)
		m, err := f.svc.UpsertSignalMonitor(ctx(), agent, UpsertSignalMonitorInput{
			Name: "  Deploys  ", Queries: map[string][]string{SignalQueryHN: {"deploy", " deploy ", ""}, SignalQueryLobsters: {"Go"}},
		})
		require.NoError(t, err)
		assert.Equal(t, SignalMonitorPaused, m.Status)
		assert.Equal(t, "Deploys", m.Name)
		assert.Equal(t, map[string][]string{SignalQueryHN: {"deploy"}, SignalQueryLobsters: {"go"}}, m.Queries)
		assert.InDelta(t, DefaultSignalMinScore, m.MinScore, 1e-9)
		assert.Equal(t, WrittenByAgent, m.CreatedByKind)

		_, err = f.svc.UpsertSignalMonitor(ctx(), agent, UpsertSignalMonitorInput{Name: "On", Status: SignalMonitorActive})
		require.ErrorIs(t, err, ErrPersonOnly)
		_, err = f.svc.UpsertSignalMonitor(ctx(), agent, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: m.Revision, Name: "On", Status: SignalMonitorActive})
		require.ErrorIs(t, err, ErrPersonOnly)

		// The agent edits its own PAUSED monitor; the status is kept.
		edited, err := f.svc.UpsertSignalMonitor(ctx(), agent, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: m.Revision, Name: "Deploys 2"})
		require.NoError(t, err)
		assert.Equal(t, SignalMonitorPaused, edited.Status)
		assert.Equal(t, int32(2), edited.Revision)

		on, err := f.svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: edited.Revision, Name: "Deploys 2", Status: SignalMonitorActive})
		require.NoError(t, err)
		assert.Equal(t, SignalMonitorActive, on.Status)
		// An edit with no status keeps it on.
		kept, err := f.svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: on.Revision, Name: "Deploys 3"})
		require.NoError(t, err)
		assert.Equal(t, SignalMonitorActive, kept.Status)
		_, err = f.svc.UpsertSignalMonitor(ctx(), agent, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: kept.Revision, Name: "Mine now"})
		require.ErrorIs(t, err, ErrPersonOnly)
		_, err = f.svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: on.Revision, Name: "Stale"})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)

		require.Error(t, f.svc.DeleteSignalMonitor(ctx(), agent, m.ID))
		require.NoError(t, f.svc.DeleteSignalMonitor(ctx(), person, m.ID))
		list, err := f.svc.ListSignalMonitors(ctx(), person, ListSignalMonitorsInput{})
		require.NoError(t, err)
		assert.Empty(t, list)
	})
	t.Run("a person's PAUSED monitor is not the agent's to edit", func(t *testing.T) {
		f := newFixture(t)
		m, err := f.svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{Name: "Mine"})
		require.NoError(t, err)
		assert.Equal(t, SignalMonitorPaused, m.Status)
		_, err = f.svc.UpsertSignalMonitor(ctx(), agent, UpsertSignalMonitorInput{ID: m.ID, ExpectedRevision: m.Revision, Name: "Ours"})
		require.ErrorIs(t, err, ErrPersonOnly)
	})
	t.Run("fields are checked", func(t *testing.T) {
		f := newFixture(t)
		for name, in := range map[string]UpsertSignalMonitorInput{
			"name":         {Name: " "},
			"source":       {Name: "x", Queries: map[string][]string{"reddit": {"deploy"}}},
			"tag":          {Name: "x", Queries: map[string][]string{SignalQueryLobsters: {"not a tag"}}},
			"too many":     {Name: "x", Queries: map[string][]string{SignalQueryHN: strings.Split("a b c d e f g h i j k", " ")}},
			"min score":    {Name: "x", MinScore: ptr(1.5)},
			"campaign":     {Name: "x", CampaignID: "nope"},
			"status":       {Name: "x", Status: "ON"},
			"long a brief": {Name: "x", BriefMD: strings.Repeat("a", maxSignalBrief+1)},
		} {
			_, err := f.svc.UpsertSignalMonitor(ctx(), person, in)
			require.Error(t, err, name)
		}
	})
	t.Run("another org cannot see a monitor", func(t *testing.T) {
		f := newFixture(t)
		m := f.activeMonitor(t)
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		list, err := f.svc.ListSignalMonitors(ctx(), other, ListSignalMonitorsInput{})
		require.NoError(t, err)
		assert.Empty(t, list)
		require.ErrorIs(t, f.svc.DeleteSignalMonitor(ctx(), other, m.ID), ErrNotFound)
	})
}

func TestSaveSignals(t *testing.T) {
	t.Run("stores NEW and BELOW_THRESHOLD, dedupes, and forces HN talking points", func(t *testing.T) {
		f := newFixture(t)
		m := f.activeMonitor(t)
		low := hnSignal("2", 0.3)
		res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{
			MonitorID: m.ID, RunID: "run-1", CandidateIDs: []string{"hn:1", "hn:2"},
			Signals: []SignalInput{hnSignal("1", 0.9), low},
		})
		require.NoError(t, err)
		require.Len(t, res.NewIDs, 1)
		assert.Equal(t, 1, res.BelowThreshold)
		assert.Zero(t, res.Duplicates)
		assert.Empty(t, res.Refused)

		got, err := f.svc.GetSignal(ctx(), person, res.NewIDs[0])
		require.NoError(t, err)
		assert.Equal(t, SignalNew, got.Status)
		assert.Equal(t, SignalDraftTalkingPoints, got.DraftKind, "an HN draft is always talking points")
		assert.Equal(t, m.ID, got.MonitorID)
		assert.Equal(t, "run-1", got.RunID)
		assert.Equal(t, WrittenByAgent, got.CreatedByKind)

		stored, err := f.store.FindSignal(ctx(), orgA, SignalSourceHN, "hn:2")
		require.NoError(t, err)
		assert.Equal(t, string(SignalBelowThreshold), stored.Status)
		assert.Empty(t, stored.Title+stored.Excerpt+stored.Author+stored.DraftMd+stored.Why, "a below-threshold row is stripped")
		assert.Equal(t, low.URL, stored.URL)

		again, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{MonitorID: m.ID, Signals: []SignalInput{hnSignal("1", 0.9), low}})
		require.NoError(t, err)
		assert.Equal(t, 2, again.Duplicates, "a retried save stores nothing")
		assert.Empty(t, again.NewIDs)

		fresh, err := f.svc.FilterNewSignals(ctx(), agent, FilterNewSignalsInput{Source: SignalSourceHN, ExternalIDs: []string{"hn:1", "hn:2", "hn:3", "hn:3", "bad id"}})
		require.NoError(t, err)
		assert.Equal(t, []string{"hn:3"}, fresh, "ranked ones, below threshold included, are seen")
	})
	t.Run("each signal's own monitor sets its threshold", func(t *testing.T) {
		f := newFixture(t)
		loose := f.activeMonitor(t)
		strict, err := f.svc.UpsertSignalMonitor(ctx(), person, UpsertSignalMonitorInput{Name: "Strict", MinScore: ptr(0.9)})
		require.NoError(t, err)
		a, b := hnSignal("1", 0.8), hnSignal("2", 0.8)
		b.MonitorID = strict.ID
		res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{MonitorID: loose.ID, Signals: []SignalInput{a, b}})
		require.NoError(t, err)
		assert.Len(t, res.NewIDs, 1)
		assert.Equal(t, 1, res.BelowThreshold)
		got, err := f.store.FindSignal(ctx(), orgA, SignalSourceHN, "hn:2")
		require.NoError(t, err)
		assert.Equal(t, strict.ID, deref(got.MonitorID))
	})
	t.Run("a draft the claims check blocks is blanked", func(t *testing.T) {
		f := newFixture(t)
		claim := hnSignal("1", 0.9)
		claim.DraftMD = "- acme.dev deploys are 10x faster than Heroku and cost $0 forever"
		plain := hnSignal("2", 0.9)
		plain.DraftMD = "- ask which database they use"
		res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{claim, plain}})
		require.NoError(t, err)
		require.Len(t, res.NewIDs, 2)
		blocked, err := f.store.FindSignal(ctx(), orgA, SignalSourceHN, "hn:1")
		require.NoError(t, err)
		assert.Empty(t, blocked.DraftMd)
		assert.Contains(t, blocked.Why, signalDraftBlocked)
		kept, err := f.store.FindSignal(ctx(), orgA, SignalSourceHN, "hn:2")
		require.NoError(t, err)
		assert.Equal(t, plain.DraftMD, kept.DraftMd)
	})
	t.Run("refuses each bad signal on its own", func(t *testing.T) {
		f := newFixture(t)
		invented := hnSignal("9", 0.9)
		manual := hnSignal("4", 0.9)
		manual.Source = SignalSourceManual
		badScore := hnSignal("5", 1.5)
		plainHTTP := hnSignal("6", 0.9)
		plainHTTP.URL = "http://news.ycombinator.com/item?id=6"
		res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{
			CandidateIDs: []string{"hn:1", "hn:4", "hn:5", "hn:6"},
			Signals:      []SignalInput{hnSignal("1", 0.9), invented, manual, badScore, plainHTTP, hnSignal("1", 0.8)},
		})
		require.NoError(t, err)
		assert.Len(t, res.NewIDs, 1)
		require.Len(t, res.Refused, 5)
		assert.Equal(t, "hn:9", res.Refused[0].ExternalID)
		assert.Contains(t, res.Refused[0].Reason, "candidates")
		assert.Contains(t, res.Refused[4].Reason, "twice")
	})
	t.Run("long and NUL text is cut to fit; a missing monitor is a link error", func(t *testing.T) {
		f := newFixture(t)
		long := hnSignal("1", 0.9)
		long.Source, long.ExternalID = SignalSourceLobsters, "lobsters:abc"
		long.Title = strings.Repeat("t", maxSignalTitle+50) + "\x00"
		long.Excerpt = strings.Repeat("é", maxSignalExcerpt+1)
		res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{long}})
		require.NoError(t, err)
		require.Len(t, res.NewIDs, 1)
		got, err := f.svc.GetSignal(ctx(), person, res.NewIDs[0])
		require.NoError(t, err)
		assert.Equal(t, maxSignalTitle, len([]rune(got.Title)))
		assert.True(t, strings.HasSuffix(got.Title, "…"))
		assert.Equal(t, maxSignalExcerpt, len([]rune(got.Excerpt)))
		assert.Equal(t, SignalDraftReply, got.DraftKind, "not HN: the draft is a reply")

		_, err = f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{MonitorID: "nope", Signals: []SignalInput{hnSignal("2", 0.9)}})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		_, err = f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{})
		require.Error(t, err)
	})
}

func TestUpdateSignal(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{hnSignal("1", 0.9)}})
	require.NoError(t, err)
	sig, err := f.svc.GetSignal(ctx(), person, res.NewIDs[0])
	require.NoError(t, err)

	_, err = f.svc.UpdateSignal(ctx(), agent, UpdateSignalInput{ID: sig.ID, ExpectedRevision: sig.Revision, Status: SignalDismissed})
	require.ErrorIs(t, err, ErrPersonOnly)
	_, err = f.svc.UpdateSignal(ctx(), person, UpdateSignalInput{ID: sig.ID, ExpectedRevision: sig.Revision, Status: SignalReplied})
	var v *ValidationError
	require.ErrorAs(t, err, &v)
	assert.Equal(t, "replied_url", v.Field)
	_, err = f.svc.UpdateSignal(ctx(), person, UpdateSignalInput{ID: sig.ID, ExpectedRevision: sig.Revision, Status: SignalBelowThreshold})
	require.ErrorAs(t, err, &v)

	replied, err := f.svc.UpdateSignal(ctx(), person, UpdateSignalInput{
		ID: sig.ID, ExpectedRevision: sig.Revision, Status: SignalReplied, RepliedURL: "https://news.ycombinator.com/item?id=77",
	})
	require.NoError(t, err)
	assert.Equal(t, SignalReplied, replied.Status)
	assert.Equal(t, person.UserID, replied.DecidedBy)
	require.NotNil(t, replied.DecidedAt)

	reopened, err := f.svc.UpdateSignal(ctx(), person, UpdateSignalInput{ID: sig.ID, ExpectedRevision: replied.Revision, Status: SignalNew})
	require.NoError(t, err)
	assert.Empty(t, reopened.RepliedURL)
	assert.Empty(t, reopened.DecidedBy)

	dismissed, err := f.svc.UpdateSignal(ctx(), person, UpdateSignalInput{ID: sig.ID, ExpectedRevision: reopened.Revision, Status: SignalDismissed, DismissReason: "Not our audience"})
	require.NoError(t, err)
	assert.Equal(t, "Not our audience", dismissed.DismissReason)

	// An agent links; a link to a row the org lacks is refused.
	_, err = f.svc.UpdateSignal(ctx(), agent, UpdateSignalInput{ID: sig.ID, ExpectedRevision: dismissed.Revision, ItemID: ptr("nope")})
	var link *LinkError
	require.ErrorAs(t, err, &link)
	it := f.emailItem(t, ItemDraft)
	linked, err := f.svc.UpdateSignal(ctx(), agent, UpdateSignalInput{ID: sig.ID, ExpectedRevision: dismissed.Revision, ItemID: &it.ID})
	require.NoError(t, err)
	assert.Equal(t, it.ID, linked.ItemID)
	assert.Equal(t, SignalDismissed, linked.Status, "a link keeps the status")
	cleared, err := f.svc.UpdateSignal(ctx(), person, UpdateSignalInput{ID: sig.ID, ExpectedRevision: linked.Revision, ItemID: ptr("")})
	require.NoError(t, err)
	assert.Empty(t, cleared.ItemID)

	other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
	_, err = f.svc.GetSignal(ctx(), other, sig.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestCreateSignalAndList(t *testing.T) {
	f := newFixture(t)
	in := CreateSignalInput{URL: "https://www.reddit.com/r/golang/comments/abc/where_to_deploy/", Title: "Where to deploy?", WhereLabel: "r/golang"}
	first, err := f.svc.CreateSignal(ctx(), person, in)
	require.NoError(t, err)
	assert.True(t, first.Created)
	assert.Equal(t, SignalSourceManual, first.Signal.Source)
	assert.Nil(t, first.Signal.Score)
	again, err := f.svc.CreateSignal(ctx(), agent, in)
	require.NoError(t, err)
	assert.False(t, again.Created)
	assert.Equal(t, first.Signal.ID, again.Signal.ID)
	_, err = f.svc.CreateSignal(ctx(), person, CreateSignalInput{URL: "http://example.com"})
	require.Error(t, err)

	_, err = f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{hnSignal("1", 0.9), hnSignal("2", 0.7), hnSignal("3", 0.1)}})
	require.NoError(t, err)
	list, err := f.svc.ListSignals(ctx(), person, ListSignalsInput{PageSize: 2})
	require.NoError(t, err)
	require.Len(t, list.Signals, 2)
	assert.NotEmpty(t, list.NextPageToken)
	assert.EqualValues(t, 3, list.NewCount, "two saved NEW and the paste")
	assert.Equal(t, "hn:1", list.Signals[0].ExternalID, "best first")
	rest, err := f.svc.ListSignals(ctx(), person, ListSignalsInput{PageSize: 2, PageToken: list.NextPageToken})
	require.NoError(t, err)
	require.Len(t, rest.Signals, 1)
	assert.Equal(t, SignalSourceManual, rest.Signals[0].Source, "unscored last; below threshold not listed by default")

	n, err := f.svc.MarkSignalsDigested(ctx(), agent, []string{list.Signals[0].ID})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
	undigested, err := f.svc.ListSignals(ctx(), person, ListSignalsInput{Statuses: []SignalStatus{SignalNew}, Undigested: true})
	require.NoError(t, err)
	assert.Len(t, undigested.Signals, 2)
}

func TestSignalRetention(t *testing.T) {
	f := newFixture(t)
	res, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{hnSignal("1", 0.9), hnSignal("2", 0.1)}})
	require.NoError(t, err)
	f.advance(SignalNewTTL + time.Hour)
	// The next save sweeps first: the old NEW one expires, the old
	// below-threshold one is gone, so hn:2 is new again.
	again, err := f.svc.SaveSignals(ctx(), agent, SaveSignalsInput{Signals: []SignalInput{hnSignal("3", 0.9)}})
	require.NoError(t, err)
	require.Len(t, again.NewIDs, 1)
	got, err := f.svc.GetSignal(ctx(), person, res.NewIDs[0])
	require.NoError(t, err)
	assert.Equal(t, SignalDismissed, got.Status)
	assert.Equal(t, SignalExpiredReason, got.DismissReason)
	fresh, err := f.svc.FilterNewSignals(ctx(), agent, FilterNewSignalsInput{Source: SignalSourceHN, ExternalIDs: []string{"hn:1", "hn:2"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"hn:2"}, fresh)
}
