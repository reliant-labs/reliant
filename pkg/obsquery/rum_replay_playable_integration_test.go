//go:build integration

package obsquery_test

// Whether a session's replay can be played, and how long its recording is,
// against a real ClickHouse holding the hosted browser tables (control-plane
// tenant schema v44: rum_replay.EventType, stamped by the landing view from an
// event's first chunk). A recording whose only full snapshot lost a chunk (the
// tab closed mid-upload) has a replay but nothing a player can draw; a row
// stored before the column existed falls back to HasReplay; a crawler's session
// is left out of the list on request.
//
//	go test -tags integration -run 'RumReplayPlayable' ./pkg/obsquery/

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/obsquery"
)

func TestRumReplayPlayableAndRecordingSpan(t *testing.T) {
	c := startClickHouse(t)
	ctx := context.Background()
	rumHostedDB(t, c, "rp")
	run := rumRunner(c)
	base := time.Date(2026, 10, 19, 10, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return base.Add(time.Duration(ms) * time.Millisecond) }
	meta := func(ms int) string {
		return `{"type":4,"data":{"href":"http://127.0.0.1:43185/","width":1280,"height":720},"timestamp":` + fmt.Sprint(at(ms).UnixMilli()) + `}`
	}
	inc := func(ms int) string {
		return fmt.Sprintf(`{"type":3,"data":{"source":1,"positions":[{"x":1,"y":2,"id":9,"timeOffset":0}]},"timestamp":%d}`, at(ms).UnixMilli())
	}
	// put records one event, every chunk of it except those in drop.
	var lines []string
	put := func(sess string, idx, ms int, text string, drop ...int) {
		parts := splitEvent(text, chunkBytes)
		for i, p := range parts {
			if !slices.Contains(drop, i+1) {
				lines = append(lines, chunkLine(sess, "env-prod", chunkRow{at(ms), idx, i + 1, len(parts), p}))
			}
		}
	}
	const (
		whole  = "e1000000000000000000000000000001" // meta, a whole snapshot, increments
		lost   = "e1000000000000000000000000000002" // meta, a snapshot missing its 2nd chunk, increments
		legacy = "e1000000000000000000000000000003" // stored before EventType: like lost, typed unknown
	)
	put(whole, 1, 0, meta(0))
	put(whole, 2, 10, snapshotText(at(10).UnixMilli()))
	put(whole, 3, 5000, inc(5000))
	put(lost, 1, 60_000, meta(60_000))
	put(lost, 2, 60_010, snapshotText(at(60_010).UnixMilli()), 2)
	put(lost, 3, 62_000, inc(62_000))
	rumInsert(t, c, "rp", "otel_logs", strings.Join(lines, "\n"))
	// The legacy session's rows go straight into rum_replay, as rows stored before
	// the landing view stamped EventType are: the column's DEFAULT, unknown.
	snap := splitEvent(snapshotText(at(120_010).UnixMilli()), chunkBytes)
	var raw []string
	for _, r := range []chunkRow{{at(120_000), 1, 1, 1, meta(120_000)}, {at(120_010), 2, 1, len(snap), snap[0]}, {at(120_010), 2, 3, len(snap), snap[2]}} {
		b, _ := json.Marshal(map[string]any{
			"Timestamp": r.ts.Format("2006-01-02 15:04:05.000000000"), "SessionId": legacy, "ServiceName": "reliant-web",
			"ServiceVersion": "3f9c0e", "EnvId": "env-prod", "EventIndex": r.idx, "Chunk": r.chunk, "TotalChunks": r.total, "Body": r.body,
		})
		raw = append(raw, string(b))
	}
	rumInsert(t, c, "rp", "rum_replay", strings.Join(raw, "\n"))

	typed := rumScopeOf("rp", "env-prod")
	typed.ReplayEventType = true
	old := rumScopeOf("rp", "env-prod")

	get := func(sc obsquery.Scope, id string) obsquery.SessionSummary {
		t.Helper()
		s, err := obsquery.GetSession(ctx, run, obsquery.SessionLookup{Scope: sc, SessionID: id})
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		return s
	}
	for _, tc := range []struct {
		id                 string
		sc                 obsquery.Scope
		playable           bool
		started, ended, ms int
	}{
		{whole, typed, true, 0, 5000, 5000},
		{lost, typed, false, 60_000, 62_000, 2000},
		{legacy, typed, true, 120_000, 120_010, 10}, // unknown type: HasReplay decides
		{whole, old, true, 0, 5000, 5000},
		{lost, old, true, 60_000, 62_000, 2000}, // without the column: HasReplay, as before
	} {
		s := get(tc.sc, tc.id)
		if !s.HasReplay || s.ReplayPlayable != tc.playable {
			t.Errorf("%s (typed %v): has_replay %v, playable %v, want playable %v", tc.id[:6]+tc.id[29:], tc.sc.ReplayEventType, s.HasReplay, s.ReplayPlayable, tc.playable)
		}
		if !s.ReplayStarted.Equal(at(tc.started)) || !s.ReplayEnded.Equal(at(tc.ended)) || s.ReplayDuration() != time.Duration(tc.ms)*time.Millisecond {
			t.Errorf("%s: recording %s..%s (%s), want %s..%s", tc.id, s.ReplayStarted, s.ReplayEnded, s.ReplayDuration(), at(tc.started), at(tc.ended))
		}
	}

	list := func(q obsquery.SessionQuery) []string {
		t.Helper()
		p, err := obsquery.ListSessions(ctx, run, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range p.Sessions {
			out = append(out, s.SessionID[29:])
			if s.SessionID == lost && s.ReplayPlayable == q.Scope.ReplayEventType {
				t.Errorf("list: the lost session's playable = %v (typed %v)", s.ReplayPlayable, q.Scope.ReplayEventType)
			}
			if s.ReplayStarted.IsZero() {
				t.Errorf("list: %s has no recording span", s.SessionID)
			}
		}
		return out
	}
	if got := list(obsquery.SessionQuery{Scope: typed}); fmt.Sprint(got) != "[003 002 001]" {
		t.Errorf("list = %v", got)
	}
	if got := list(obsquery.SessionQuery{Scope: typed, ReplayPlayable: true}); fmt.Sprint(got) != "[003 001]" {
		t.Errorf("playable = %v, want the whole and the legacy session", got)
	}
	if got := list(obsquery.SessionQuery{Scope: typed, ReplayPlayable: true, Limit: 1}); fmt.Sprint(got) != "[003]" {
		t.Errorf("playable page of 1 = %v", got)
	}
	if got := list(obsquery.SessionQuery{Scope: old, ReplayPlayable: true}); fmt.Sprint(got) != "[003 002 001]" {
		t.Errorf("playable without the column = %v, want every replay (HasReplay)", got)
	}
	if got := list(obsquery.SessionQuery{Scope: typed, HasReplay: true}); fmt.Sprint(got) != "[003 002 001]" {
		t.Errorf("has_replay = %v: its meaning did not change", got)
	}
}

// A session without replay has no recording, and a crawler's session is left
// out of the list on request, by the client the platform stamped.
func TestRumReplayPlayableNoRecordingAndBots(t *testing.T) {
	c := startClickHouse(t)
	ctx := context.Background()
	rumHostedDB(t, c, "rb")
	bot := strings.ReplaceAll(rumFixture(t, "traces.jsonl"), `"rum.sessionId":"`+rumPlainSession+`"`,
		`"rum.sessionId":"`+rumPlainSession+`","user_agent.name":"Googlebot","user_agent.version":"2.1","os.name":"Android","reliant.device.type":"bot"`)
	rumInsert(t, c, "rb", "otel_traces", bot)
	rumInsert(t, c, "rb", "otel_logs", rumFixture(t, "logs.jsonl"))
	run := rumRunner(c)
	sc := rumScopeOf("rb", "env-prod")
	sc.SessionClient, sc.ReplayEventType = true, true

	s, err := obsquery.GetSession(ctx, run, obsquery.SessionLookup{Scope: sc, SessionID: rumPlainSession})
	if err != nil {
		t.Fatal(err)
	}
	if s.HasReplay || s.ReplayPlayable || !s.ReplayStarted.IsZero() || !s.ReplayEnded.IsZero() || s.Client.DeviceType != "bot" {
		t.Errorf("a session without replay = %+v", s)
	}
	r, err := obsquery.GetSession(ctx, run, obsquery.SessionLookup{Scope: sc, SessionID: rumReplaySession})
	if err != nil {
		t.Fatal(err)
	}
	if !r.ReplayPlayable || r.ReplayStarted.IsZero() || r.ReplayEnded.Before(r.ReplayStarted) {
		t.Errorf("the captured replay = playable %v, %s..%s", r.ReplayPlayable, r.ReplayStarted, r.ReplayEnded)
	}

	ids := func(q obsquery.SessionQuery) []string {
		t.Helper()
		p, err := obsquery.ListSessions(ctx, run, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range p.Sessions {
			out = append(out, s.SessionID[:6])
		}
		return out
	}
	if got := ids(obsquery.SessionQuery{Scope: sc}); fmt.Sprint(got) != "[072af6 91b955]" {
		t.Errorf("every session = %v", got)
	}
	if got := ids(obsquery.SessionQuery{Scope: sc, ExcludeBots: true}); fmt.Sprint(got) != "[91b955]" {
		t.Errorf("without bots = %v", got)
	}
	if got := ids(obsquery.SessionQuery{Scope: sc, DeviceType: "bot"}); fmt.Sprint(got) != "[072af6]" {
		t.Errorf("only bots = %v", got)
	}
}
