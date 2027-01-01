package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func alertingStoreTrigger(t *testing.T, env *storetest.Env, id string) {
	t.Helper()
	tr := newStoreTrigger(id, id, time.Now().UTC().Truncate(time.Microsecond))
	tr.Kind, tr.Config = core.TriggerKindWebhook, json.RawMessage(`{"source":"alerting"}`)
	if err := store.InsertTrigger(context.Background(), env.ORM, tr); err != nil {
		t.Fatalf("InsertTrigger(%s): %v", id, err)
	}
}

func TestRecordAlertConnection(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	alertingStoreTrigger(t, env, "al-a")

	clock := func() time.Time {
		t.Helper()
		now, err := store.AlertConnectionClock(ctx, env.ORM)
		if err != nil {
			t.Fatalf("AlertConnectionClock: %v", err)
		}
		return now
	}
	record := func(id string, started time.Time, failure string) core.AlertConnectionWrite {
		t.Helper()
		w, err := store.RecordAlertConnection(ctx, env.ORM, id, started, failure)
		if err != nil {
			t.Fatalf("RecordAlertConnection(%s): %v", id, err)
		}
		return w
	}
	get := func(id string) *core.TriggerRegistration {
		t.Helper()
		reg, err := store.GetTriggerRegistration(ctx, env.ORM, id)
		if errors.Is(err, core.ErrTriggerRegistrationNotFound) {
			return nil
		}
		if err != nil {
			t.Fatalf("GetTriggerRegistration(%s): %v", id, err)
		}
		return reg
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := env.SQL.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}

	// A repeat keeps the start of the failure; only a change moves it.
	if w := record("al-a", clock(), "first"); w.Before != nil || w.After == nil || w.After.Status != core.TriggerRegistrationError {
		t.Fatalf("first failure = %+v", w)
	}
	old := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	exec(`UPDATE trigger_registrations SET status_since = $1 WHERE trigger_id = 'al-a'`, old)
	w := record("al-a", clock(), "second")
	if reg := get("al-a"); !reg.StatusSince.Equal(old) || reg.StatusDetail != "second" || w.Before == nil || !w.Before.Since.Equal(old) || !w.After.Since.Equal(old) {
		t.Fatalf("repeated failure = %+v, write %+v: want the start of the failure kept", reg, w)
	}

	// Attempts are ordered by when they began, not by when they ended.
	older := clock()
	newer := clock()
	record("al-a", newer, "")
	worked := get("al-a")
	if worked.Status != core.TriggerRegistrationActive || worked.StatusDetail != "" || worked.StatusSince.Equal(old) {
		t.Fatalf("after a connection that worked = %+v", worked)
	}
	if w := record("al-a", older, "late"); w.After != nil {
		t.Fatalf("an older attempt was recorded: %+v", w)
	}
	sameValue(t, "the newer result", get("al-a"), worked)
	record("al-a", clock(), "broke again")
	if reg := get("al-a"); reg.Status != core.TriggerRegistrationError || reg.StatusSince.Equal(old) {
		t.Fatalf("a new failure = %+v, want a new start", reg)
	}

	// Nothing is recorded for a trigger that alerts are not connected to.
	for _, id := range []string{"al-off", "al-plain"} {
		alertingStoreTrigger(t, env, id)
	}
	exec(`UPDATE triggers SET enabled = false WHERE id = 'al-off'`)
	exec(`UPDATE triggers SET config = '{}' WHERE id = 'al-plain'`)
	for _, id := range []string{"al-off", "al-plain", "al-gone"} {
		if w := record(id, clock(), "x"); w.After != nil || get(id) != nil {
			t.Fatalf("%s: recorded %+v", id, w)
		}
	}

	// A trigger that was polled before starts afresh.
	alertingStoreTrigger(t, env, "al-polled")
	polled := time.Now().UTC().Add(time.Hour)
	if err := store.UpsertTriggerRegistration(ctx, env.ORM, &core.TriggerRegistration{TriggerID: "al-polled", Provider: "gmail",
		RegistrationID: "conn", Cursor: "c1", LastPolledAt: &polled, Status: core.TriggerRegistrationError, StatusDetail: "503",
		LastGapAt: &polled, LastGapDetail: "gap"}); err != nil {
		t.Fatalf("UpsertTriggerRegistration: %v", err)
	}
	exec(`UPDATE trigger_registrations SET status_since = $1 WHERE trigger_id = 'al-polled'`, old)
	if w := record("al-polled", clock(), "x"); w.Before != nil || w.After == nil {
		t.Fatalf("over a polled registration = %+v", w)
	}
	if reg := get("al-polled"); reg.Provider != core.TriggerProviderAlerts || reg.Cursor != "" || reg.RegistrationID != "" ||
		reg.LastGapAt != nil || reg.LastGapDetail != "" || reg.StatusSince.Equal(old) {
		t.Fatalf("over a polled registration = %+v", reg)
	}
}

func TestForgetAndListAlertConnections(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now, err := store.AlertConnectionClock(ctx, env.ORM)
	if err != nil {
		t.Fatalf("AlertConnectionClock: %v", err)
	}
	for _, id := range []string{"al-failed", "al-works", "al-off", "al-plain", "al-moved", "al-polled"} {
		alertingStoreTrigger(t, env, id)
		failure := "x"
		if id == "al-works" {
			failure = ""
		}
		if _, err := store.RecordAlertConnection(ctx, env.ORM, id, now, failure); err != nil {
			t.Fatalf("RecordAlertConnection(%s): %v", id, err)
		}
	}
	// A polled trigger's state is not touched, on or off.
	if err := store.UpsertTriggerRegistration(ctx, env.ORM, &core.TriggerRegistration{TriggerID: "al-polled", Provider: "gmail",
		Cursor: "c1", Status: core.TriggerRegistrationError, StatusDetail: "503"}); err != nil {
		t.Fatalf("UpsertTriggerRegistration: %v", err)
	}
	for _, q := range []string{
		`UPDATE triggers SET enabled = false WHERE id IN ('al-off', 'al-polled')`,
		`UPDATE triggers SET config = '{}' WHERE id = 'al-plain'`,
		`UPDATE triggers SET kind = 'integration', config = '{"integration":"reliant_cloud"}' WHERE id IN ('al-moved', 'al-polled')`,
	} {
		if _, err := env.SQL.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	if err := store.ForgetAlertConnections(ctx, env.ORM); err != nil {
		t.Fatalf("ForgetAlertConnections: %v", err)
	}
	var left []string
	for _, id := range []string{"al-failed", "al-works", "al-off", "al-plain", "al-moved", "al-polled"} {
		if _, err := store.GetTriggerRegistration(ctx, env.ORM, id); err == nil {
			left = append(left, id)
		}
	}
	if want := []string{"al-failed", "al-works", "al-polled"}; !slices.Equal(left, want) {
		t.Fatalf("left = %v, want %v", left, want)
	}
	failed, err := store.ListFailedAlertConnections(ctx, env.ORM)
	if err != nil || !slices.Equal(failed, []string{"al-failed"}) {
		t.Fatalf("ListFailedAlertConnections = %v, %v", failed, err)
	}
}
