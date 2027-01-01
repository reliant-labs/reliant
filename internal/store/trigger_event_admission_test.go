// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// admissionEvent is a pending webhook firing of trg-adm created at.
func admissionEvent(id, dedupeKey string, at time.Time) *core.TriggerEvent {
	ev := newStoreTriggerEvent(id, "trg-adm", core.TriggerEventPending, at)
	ev.Kind, ev.DedupeKey = core.TriggerEventKindWebhook, dedupeKey
	return ev
}

func admissionEnv(t *testing.T, triggerIDs ...string) *storetest.Env {
	t.Helper()
	env := storetest.New(t)
	at := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	for _, id := range append([]string{"trg-adm"}, triggerIDs...) {
		if err := store.InsertTrigger(context.Background(), env.ORM, newStoreTrigger(id, id, at)); err != nil {
			t.Fatalf("InsertTrigger(%s): %v", id, err)
		}
	}
	return env
}

func TestTriggerEventsAdmittedIndex(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	var valid bool
	var keys, predicate string
	err := env.SQL.QueryRowContext(context.Background(), `SELECT i.indisvalid,
		pg_get_indexdef(i.indexrelid, 1, true) || ',' || pg_get_indexdef(i.indexrelid, 2, true),
		pg_get_expr(i.indpred, i.indrelid)
		FROM pg_index i WHERE i.indexrelid = 'idx_trigger_events_trigger_admitted'::regclass
		AND i.indrelid = 'trigger_events'::regclass AND i.indnkeyatts = 2 AND i.indnatts = 2`).Scan(&valid, &keys, &predicate)
	if err != nil {
		t.Fatal(err)
	}
	if !valid || keys != "trigger_id,created_at" || predicate != "((outcome = ANY (ARRAY['pending'::text, 'launched'::text])) AND (trigger_id IS NOT NULL))" {
		t.Fatalf("unexpected admitted index: valid=%v keys=%s predicate=%s", valid, keys, predicate)
	}
}

// TestAdmitTriggerEventRules: each step admits one event against the rows the
// steps before it recorded; the table is the rule set, in Postgres.
func TestAdmitTriggerEventRules(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	limit := core.TriggerEventAdmission{MaxRuns: 2, Window: 10 * time.Minute}
	type step struct {
		id, key string
		min     int // minutes after base
		outcome core.TriggerEventOutcome
		adm     core.TriggerEventAdmission
		// want is the stored row's outcome, key and detail prefix; created
		// false means it is an existing row (a redelivery).
		wantOutcome core.TriggerEventOutcome
		wantKey     string
		wantDetail  string
		created     bool
		wantID      string // the row returned, when not this step's
	}
	for _, tc := range []struct {
		name  string
		steps []step
	}{
		{name: "rate limit slides and skips under the delivery key", steps: []step{
			{id: "a", key: "k-a", min: 0, adm: limit, wantOutcome: core.TriggerEventPending, wantKey: "k-a", created: true},
			{id: "b", key: "k-b", min: 1, adm: limit, wantOutcome: core.TriggerEventPending, wantKey: "k-b", created: true},
			{id: "c", key: "k-c", min: 2, adm: limit, wantOutcome: core.TriggerEventSkipped, wantKey: "k-c", wantDetail: core.TriggerSkipRateLimited, created: true},
			{id: "c2", key: "k-c", min: 3, adm: limit, wantOutcome: core.TriggerEventSkipped, wantKey: "k-c", created: false, wantID: "c"},
			{id: "d", key: "k-d", min: 11, adm: limit, wantOutcome: core.TriggerEventPending, wantKey: "k-d", created: true},
			{id: "e", key: "k-e", min: 12, adm: limit, wantOutcome: core.TriggerEventPending, wantKey: "k-e", created: true},
			{id: "f", key: "k-f", min: 13, adm: limit, wantOutcome: core.TriggerEventSkipped, wantKey: "k-f", wantDetail: core.TriggerSkipRateLimited, created: true},
		}},
		{name: "settled events neither count nor claim the declared key", steps: []step{
			{id: "s", key: "dk-1", min: 0, outcome: core.TriggerEventSkipped, adm: core.TriggerEventAdmission{DeliveryKey: "d-s", MaxRuns: 1, Window: time.Hour},
				wantOutcome: core.TriggerEventSkipped, wantKey: "d-s", created: true},
			{id: "p", key: "dk-1", min: 1, adm: core.TriggerEventAdmission{DeliveryKey: "d-p", MaxRuns: 1, Window: time.Hour},
				wantOutcome: core.TriggerEventPending, wantKey: "dk-1", created: true},
		}},
		{name: "a declared key is one run; repeats skip under their delivery keys", steps: []step{
			{id: "x1", key: "dk-x", min: 0, adm: core.TriggerEventAdmission{DeliveryKey: "d-x1"}, wantOutcome: core.TriggerEventPending, wantKey: "dk-x", created: true},
			{id: "x1-replay", key: "dk-changed", min: 1, adm: core.TriggerEventAdmission{DeliveryKey: "d-x1"}, wantOutcome: core.TriggerEventPending, wantKey: "dk-x", wantID: "x1"},
			{id: "x2", key: "dk-x", min: 1, adm: core.TriggerEventAdmission{DeliveryKey: "d-x2"}, wantOutcome: core.TriggerEventSkipped, wantKey: "d-x2", wantDetail: core.DeduplicatedDetail("x1"), created: true},
			{id: "x3", key: "dk-x", min: 2, adm: core.TriggerEventAdmission{DeliveryKey: "d-x2"}, wantOutcome: core.TriggerEventSkipped, wantKey: "d-x2", created: false, wantID: "x2"},
			{id: "y1", key: "dk-y", min: 3, adm: core.TriggerEventAdmission{DeliveryKey: "d-y1"}, wantOutcome: core.TriggerEventPending, wantKey: "dk-y", created: true},
		}},
		{name: "a rate-limited event does not claim its declared key", steps: []step{
			{id: "r1", key: "dk-1", min: 0, adm: core.TriggerEventAdmission{DeliveryKey: "d-r1", MaxRuns: 1, Window: 10 * time.Minute}, wantOutcome: core.TriggerEventPending, wantKey: "dk-1", created: true},
			{id: "r2", key: "dk-2", min: 1, adm: core.TriggerEventAdmission{DeliveryKey: "d-r2", MaxRuns: 1, Window: 10 * time.Minute}, wantOutcome: core.TriggerEventSkipped, wantKey: "d-r2", wantDetail: core.TriggerSkipRateLimited, created: true},
			{id: "r2-replay", key: "dk-2", min: 11, adm: core.TriggerEventAdmission{DeliveryKey: "d-r2", MaxRuns: 1, Window: 10 * time.Minute}, wantOutcome: core.TriggerEventSkipped, wantKey: "d-r2", wantID: "r2", wantDetail: core.TriggerSkipRateLimited},
			{id: "r3", key: "dk-2", min: 11, adm: core.TriggerEventAdmission{DeliveryKey: "d-r3", MaxRuns: 1, Window: 10 * time.Minute}, wantOutcome: core.TriggerEventPending, wantKey: "dk-2", created: true},
		}},
		{name: "no admission is the plain insert-if-absent", steps: []step{
			{id: "n1", key: "k-n", min: 0, wantOutcome: core.TriggerEventPending, wantKey: "k-n", created: true},
			{id: "n2", key: "k-n", min: 1, wantOutcome: core.TriggerEventPending, wantKey: "k-n", created: false, wantID: "n1"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := admissionEnv(t)
			ctx := context.Background()
			for _, st := range tc.steps {
				ev := admissionEvent(st.id, st.key, base.Add(time.Duration(st.min)*time.Minute))
				if st.outcome != "" {
					ev.Outcome, ev.OutcomeDetail = st.outcome, "filter did not match: false"
				}
				stored, created, err := store.AdmitTriggerEvent(ctx, env.ORM, ev, st.adm)
				if err != nil {
					t.Fatalf("%s: AdmitTriggerEvent: %v", st.id, err)
				}
				wantID := st.id
				if st.wantID != "" {
					wantID = st.wantID
				}
				if created != st.created || stored.ID != wantID || stored.Outcome != st.wantOutcome || stored.DedupeKey != st.wantKey ||
					!strings.HasPrefix(stored.OutcomeDetail, st.wantDetail) {
					t.Fatalf("%s: got id=%s created=%v outcome=%s key=%s detail=%q; want id=%s created=%v outcome=%s key=%s detail %q…",
						st.id, stored.ID, created, stored.Outcome, stored.DedupeKey, stored.OutcomeDetail,
						wantID, st.created, st.wantOutcome, st.wantKey, st.wantDetail)
				}
				if st.created {
					got, err := store.GetTriggerEventByDedupe(ctx, env.ORM, ev.Kind, st.wantKey)
					if err != nil || got.ID != st.id || got.Outcome != st.wantOutcome {
						t.Fatalf("%s: the row as stored = %+v, %v", st.id, got, err)
					}
				}
			}
		})
	}
}

// TestAdmitTriggerEventConcurrently: a storm of events for one trigger, from
// many connections at once (as many server replicas would), admits exactly
// the rate limit's runs and exactly one run per declared key, and records
// every other event skipped. A second trigger admitting at the same time is
// counted on its own.
func TestAdmitTriggerEventConcurrently(t *testing.T) {
	t.Parallel()
	env := admissionEnv(t, "trg-adm-other")
	ctx := context.Background()
	at := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name        string
		events      int
		declaredKey func(i int) string // "" admits under the delivery key alone
		adm         core.TriggerEventAdmission
		wantPending int
		wantPrefix  string
	}{
		{name: "rate limit", events: 24, adm: core.TriggerEventAdmission{MaxRuns: 5, Window: time.Hour},
			wantPending: 5, wantPrefix: core.TriggerSkipRateLimited},
		{name: "dedupe", events: 24, declaredKey: func(int) string { return "storm:dk" },
			wantPending: 1, wantPrefix: core.TriggerSkipDeduplicated},
		{name: "dedupe then limit", events: 24, declaredKey: func(i int) string { return fmt.Sprintf("storm:issue-%d", i%6) },
			adm: core.TriggerEventAdmission{MaxRuns: 4, Window: time.Hour}, wantPending: 4},
	} {
		triggerID := "trg-adm"
		if tc.name == "dedupe" {
			triggerID = "trg-adm-other"
		}
		var wg sync.WaitGroup
		errs := make(chan error, tc.events)
		for i := range tc.events {
			wg.Add(1)
			go func() {
				defer wg.Done()
				delivery := fmt.Sprintf("%s:%s:delivery-%d", triggerID, tc.name, i)
				ev := admissionEvent(fmt.Sprintf("%s-%d", strings.ReplaceAll(tc.name, " ", "-"), i), delivery, at)
				ev.TriggerID = &triggerID
				adm := tc.adm
				if tc.declaredKey != nil {
					adm.DeliveryKey, ev.DedupeKey = delivery, triggerID+":"+tc.declaredKey(i)
				}
				if _, _, err := store.AdmitTriggerEvent(ctx, env.ORM, ev, adm); err != nil {
					errs <- err
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("%s: AdmitTriggerEvent: %v", tc.name, err)
		}
		var pending, skipped, prefixed int
		if err := env.SQL.QueryRowContext(ctx, `SELECT
				count(*) FILTER (WHERE outcome = 'pending'),
				count(*) FILTER (WHERE outcome = 'skipped'),
				count(*) FILTER (WHERE outcome = 'skipped' AND outcome_detail LIKE $3 || ':%')
			FROM trigger_events WHERE trigger_id = $1 AND id LIKE $2 || '-%'`,
			triggerID, strings.ReplaceAll(tc.name, " ", "-"), tc.wantPrefix).Scan(&pending, &skipped, &prefixed); err != nil {
			t.Fatalf("%s: count: %v", tc.name, err)
		}
		if pending != tc.wantPending || pending+skipped != tc.events {
			t.Fatalf("%s: %d pending, %d skipped; want %d pending of %d recorded", tc.name, pending, skipped, tc.wantPending, tc.events)
		}
		if tc.wantPrefix != "" && prefixed != skipped {
			t.Fatalf("%s: %d of %d skips say %q", tc.name, prefixed, skipped, tc.wantPrefix)
		}
		// The rate limit's window is shared across this test's storms of
		// one trigger, so the next storm on it starts a window later.
		at = at.Add(2 * time.Hour)
	}
}

// An event accepted before its trigger's project moved to another org, and
// recorded after it, is skipped when it came through what the move left behind.
func TestAdmitTriggerEventAfterAMove(t *testing.T) {
	t.Parallel()
	env := admissionEnv(t, "trg-src")
	ctx := context.Background()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := env.SQL.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO connections (id, owner_kind, user_id, integration_id, auth_kind, name, status)
		VALUES ('conn-a', 'user', $1, 'slack', 'api_key', 'a', 'active')`, storetest.SeedUserID)
	org, moved, conn := "org-a", "org-b", "conn-a"
	const through, plain = `{"installation":"42"}`, `{}`
	for i, tc := range []struct {
		name, config string
		org, conn    *string // the trigger's now
		read         core.TriggerEventSource
		skipped      bool
	}{
		{"its connection was cleared", plain, &moved, nil, core.TriggerEventSource{OrgID: &org, ConnectionID: &conn}, true},
		{"it listens through the old org's installation", through, &moved, nil, core.TriggerEventSource{OrgID: &org, InstallationBacked: true}, true},
		{"its installation was cleared after moving", plain, &moved, nil, core.TriggerEventSource{OrgID: &org, InstallationBacked: true}, true},
		{"it had no org", through, &moved, nil, core.TriggerEventSource{InstallationBacked: true}, true},
		{"its own connection stayed", plain, &moved, &conn, core.TriggerEventSource{OrgID: &org, ConnectionID: &conn}, false},
		{"it did not move", through, &org, nil, core.TriggerEventSource{OrgID: &org, InstallationBacked: true}, false},
		{"its installation was cleared in the same org", plain, &org, nil, core.TriggerEventSource{OrgID: &org, InstallationBacked: true}, false},
		{"its connection was changed in the same org", plain, &org, nil, core.TriggerEventSource{OrgID: &org, ConnectionID: &conn}, false},
	} {
		exec(`UPDATE triggers SET org_id = $1, connection_id = $2, config = $3::jsonb WHERE id = 'trg-src'`, tc.org, tc.conn, tc.config)
		ev := newStoreTriggerEvent(fmt.Sprintf("src-%d", i), "trg-src", core.TriggerEventPending, time.Now().UTC())
		stored, created, err := store.AdmitTriggerEvent(ctx, env.ORM, ev, core.TriggerEventAdmission{Source: &tc.read})
		if err != nil || !created {
			t.Fatalf("%s: created = %v, %v", tc.name, created, err)
		}
		if got := stored.Outcome == core.TriggerEventSkipped; got != tc.skipped || got && stored.OutcomeDetail != core.TriggerEventOrgMovedDetail {
			t.Errorf("%s: %s %q, want skipped %v", tc.name, stored.Outcome, stored.OutcomeDetail, tc.skipped)
		}
	}

	// A move that has written the trigger but not committed: the event waits for
	// it, and is skipped.
	exec(`UPDATE triggers SET org_id = $1, connection_id = $2, config = '{}' WHERE id = 'trg-src'`, org, conn)
	tx, err := env.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE triggers SET org_id = $1, connection_id = NULL WHERE id = 'trg-src'`, moved); err != nil {
		t.Fatal(err)
	}
	type result struct {
		ev  *core.TriggerEvent
		err error
	}
	done := make(chan result, 1)
	go func() {
		ev, _, err := store.AdmitTriggerEvent(ctx, env.ORM, newStoreTriggerEvent("src-race", "trg-src", core.TriggerEventPending, time.Now().UTC()),
			core.TriggerEventAdmission{Source: &core.TriggerEventSource{OrgID: &org, ConnectionID: &conn}})
		done <- result{ev, err}
	}()
	testkit.Eventually(t, "the event to wait for the move", func() bool {
		var waiting int
		err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock' AND query LIKE '%FOR SHARE%'`).Scan(&waiting)
		return err == nil && waiting == 1
	})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := testkit.Receive(t, "the event's admission", done); got.err != nil || got.ev.Outcome != core.TriggerEventSkipped {
		t.Fatalf("after the move committed: %+v, %v; want skipped", got.ev, got.err)
	}
}
