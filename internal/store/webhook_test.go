// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"testing"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// seedWebhookRun is seedRunLogRun in org orgID.
func seedWebhookRun(t *testing.T, env *storetest.Env, orgID, chatID, root string) {
	t.Helper()
	seedRunLogRun(t, env, chatID, root)
	if _, err := env.SQL.ExecContext(context.Background(), `UPDATE chats SET org_id = $2 WHERE id = $1`, chatID, orgID); err != nil {
		t.Fatalf("put the chat in its org: %v", err)
	}
}

func seedWebhookEndpoint(t *testing.T, env *storetest.Env, id, orgID string, types ...core.RunLogEventType) *core.WebhookEndpoint {
	t.Helper()
	ep := &core.WebhookEndpoint{
		ID: id, OrgID: orgID, CreatedBy: storetest.SeedUserID, URL: "https://hooks.example.com/" + id,
		EventTypes: types, Enabled: true, CreatedAt: runLogNow, UpdatedAt: runLogNow,
	}
	secret := &core.WebhookEndpointSecret{ID: id + "-s1", EndpointID: id, OrgID: orgID, SecretSealed: []byte("sealed-1"), CreatedAt: runLogNow}
	if err := store.InsertWebhookEndpoint(context.Background(), env.ORM, ep, secret); err != nil {
		t.Fatalf("InsertWebhookEndpoint: %v", err)
	}
	return ep
}

func outboxKeys(t *testing.T, env *storetest.Env) map[int64]string {
	t.Helper()
	rows, err := env.SQL.QueryContext(context.Background(), `SELECT seq, event_type FROM webhook_outbox ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var seq int64
		var typ string
		if err := rows.Scan(&seq, &typ); err != nil {
			t.Fatal(err)
		}
		out[seq] = typ
	}
	return out
}

// The projection writes a webhook outbox row in the same statement as the run
// event, only for an org with an enabled endpoint whose filter admits the
// type, under the same seq; a dropped repeat writes neither.
func TestWebhookOutbox_ProjectionEnqueuesAdmittedEventsOnly(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ws := reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS
	node := reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION

	// Org A has no endpoint yet: nothing is enqueued.
	seedWebhookRun(t, env, "org-a", "chat-wh-a", "wf-wh-a")
	appendRunLogUpdate(t, env, "chat-wh-a", ws, "wf-wh-a", runLogStatus("wf-wh-a", "", "started"))
	if got := outboxKeys(t, env); len(got) != 0 {
		t.Fatalf("an org with no endpoint enqueued %v", got)
	}

	// An endpoint for run.* lifecycle ends only; another org's endpoint.
	seedWebhookEndpoint(t, env, "whe-a", "org-a", core.RunLogRunCompleted, core.RunLogRunFailed)
	seedWebhookEndpoint(t, env, "whe-b", "org-b")
	appendRunLogUpdate(t, env, "chat-wh-a", node, "wf-wh-a:n1", `{"node_id":"n1","node_type":"agent","status":2,"workflow_id":"wf-wh-a"}`)
	appendRunLogUpdate(t, env, "chat-wh-a", ws, "wf-wh-a", runLogStatus("wf-wh-a", "", "completed"))
	appendRunLogUpdate(t, env, "chat-wh-a", ws, "wf-wh-a", runLogStatus("wf-wh-a", "", "completed")) // a repeat: dropped

	events := listRunLog(t, env, "wf-wh-a")
	if len(events) != 3 {
		t.Fatalf("run log = %d events, want 3 (started, node.started, completed)", len(events))
	}
	got := outboxKeys(t, env)
	if len(got) != 1 || got[3] != string(core.RunLogRunCompleted) {
		t.Fatalf("outbox = %v, want only seq 3 run.completed", got)
	}

	// Disabled, the endpoint enqueues nothing.
	ep, err := store.LoadWebhookEndpoint(context.Background(), env.ORM, "whe-a")
	if err != nil {
		t.Fatal(err)
	}
	ep.Enabled, ep.DisabledReason = false, core.WebhookDisabledByUser
	if err := store.SaveWebhookEndpoint(context.Background(), env.ORM, ep); err != nil {
		t.Fatal(err)
	}
	seedWebhookRun(t, env, "org-a", "chat-wh-a2", "wf-wh-a2")
	appendRunLogUpdate(t, env, "chat-wh-a2", ws, "wf-wh-a2", runLogStatus("wf-wh-a2", "", "completed"))
	if got := outboxKeys(t, env); len(got) != 1 {
		t.Fatalf("a disabled endpoint enqueued: outbox = %v", got)
	}
}

func TestWebhookOutbox_ClaimLeasesAndDeletes(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedWebhookEndpoint(t, env, "whe-c", "org-c")
	seedWebhookRun(t, env, "org-c", "chat-wh-c", "wf-wh-c")
	appendRunLogUpdate(t, env, "chat-wh-c", reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS, "wf-wh-c", runLogStatus("wf-wh-c", "", "started"))

	now := time.Now().UTC()
	rows, err := store.ClaimWebhookOutbox(ctx, env.ORM, now, now.Add(time.Minute), 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("claim = %v, %v; want one row", rows, err)
	}
	if r := rows[0]; r.RunID != "wf-wh-c" || r.Seq != 1 || r.OrgID != "org-c" || r.EventType != core.RunLogRunStarted {
		t.Fatalf("claimed %+v", r)
	}
	if again, err := store.ClaimWebhookOutbox(ctx, env.ORM, now, now.Add(time.Minute), 10); err != nil || len(again) != 0 {
		t.Fatalf("a leased row was claimed again: %v, %v", again, err)
	}
	if after, err := store.ClaimWebhookOutbox(ctx, env.ORM, now.Add(2*time.Minute), now.Add(3*time.Minute), 10); err != nil || len(after) != 1 {
		t.Fatalf("a row whose lease expired was not claimable: %v, %v", after, err)
	}
	if err := store.DeleteWebhookOutboxRow(ctx, env.ORM, "wf-wh-c", 1); err != nil {
		t.Fatal(err)
	}
	if got := outboxKeys(t, env); len(got) != 0 {
		t.Fatalf("outbox after delete = %v", got)
	}
}

// A rotation keeps the replaced secret until the overlap ends, and a second
// rotation inside the overlap retires the oldest at once: never more than two.
func TestWebhookEndpointSecrets_RotationKeepsAtMostTwo(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedWebhookEndpoint(t, env, "whe-r", "org-r")
	now := runLogNow.Add(time.Hour)
	active := func(at time.Time) []string {
		t.Helper()
		secrets, err := store.ListActiveWebhookEndpointSecrets(ctx, env.ORM, "whe-r", at)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, s := range secrets {
			ids = append(ids, s.ID)
		}
		return ids
	}
	rotate := func(id string, at, until time.Time) {
		t.Helper()
		s := &core.WebhookEndpointSecret{ID: id, EndpointID: "whe-r", OrgID: "org-r", SecretSealed: []byte(id)}
		if err := store.RotateWebhookEndpointSecret(ctx, env.ORM, s, until, at); err != nil {
			t.Fatal(err)
		}
	}
	rotate("whe-r-s2", now, now.Add(24*time.Hour))
	if got := active(now.Add(time.Minute)); len(got) != 2 || got[0] != "whe-r-s2" || got[1] != "whe-r-s1" {
		t.Fatalf("after a rotation, active = %v, want [s2 s1]", got)
	}
	if got := active(now.Add(25 * time.Hour)); len(got) != 1 || got[0] != "whe-r-s2" {
		t.Fatalf("after the overlap, active = %v, want [s2]", got)
	}
	rotate("whe-r-s3", now.Add(time.Hour), now.Add(25*time.Hour))
	if got := active(now.Add(time.Hour + time.Minute)); len(got) != 2 || got[0] != "whe-r-s3" || got[1] != "whe-r-s2" {
		t.Fatalf("after a second rotation, active = %v, want [s3 s2]", got)
	}
	rotate("whe-r-s4", now.Add(2*time.Hour), now.Add(2*time.Hour)) // overlap 0: a leaked secret
	if got := active(now.Add(2*time.Hour + time.Minute)); len(got) != 1 || got[0] != "whe-r-s4" {
		t.Fatalf("after a rotation with no overlap, active = %v, want [s4]", got)
	}
}

func TestWebhookDeliveries_LogAttemptsAndRedeliver(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedWebhookEndpoint(t, env, "whe-d", "org-d")
	id := core.WebhookDeliveryID("whe-d", "wf-1", 7)
	d := &core.WebhookDelivery{ID: id, EndpointID: "whe-d", OrgID: "org-d", RunID: "wf-1", Seq: 7, EventType: core.RunLogRunCompleted, CreatedAt: runLogNow}
	for i, want := range []bool{true, false} {
		created, err := store.EnsureWebhookDelivery(ctx, env.ORM, d)
		if err != nil || created != want {
			t.Fatalf("EnsureWebhookDelivery #%d = %v, %v; want created=%v", i+1, created, err, want)
		}
	}
	code := 500
	for i := 1; i <= 2; i++ {
		n, err := store.RecordWebhookDeliveryAttempt(ctx, env.ORM, core.WebhookDeliveryAttempt{
			DeliveryID: id, AttemptedAt: runLogNow.Add(time.Duration(i) * time.Minute), StatusCode: &code, LatencyMs: 12, Error: "the endpoint answered 500",
		})
		if err != nil || n != i {
			t.Fatalf("attempt %d numbered %d, %v", i, n, err)
		}
	}
	if err := store.FailWebhookDelivery(ctx, env.ORM, id, "retries exhausted", runLogNow.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadWebhookDelivery(ctx, env.ORM, id)
	if err != nil || got.Status != core.WebhookDeliveryFailed || got.Attempts != 2 || got.LastStatusCode == nil || *got.LastStatusCode != 500 {
		t.Fatalf("after two failures and settling: %+v, %v", got, err)
	}
	if err := store.ReopenWebhookDelivery(ctx, env.ORM, id); err != nil {
		t.Fatal(err)
	}
<<<<<<< HEAD
	ok := 204
	if n, err := store.RecordWebhookDeliveryAttempt(ctx, env.ORM, core.WebhookDeliveryAttempt{
		DeliveryID: id, AttemptedAt: runLogNow.Add(2 * time.Hour), StatusCode: &ok, Succeeded: true,
=======
	// An activity from the previous workflow cannot settle the reopened delivery.
	if _, err := store.RecordWebhookDeliveryAttempt(ctx, env.ORM, core.WebhookDeliveryAttempt{
		DeliveryID: id, DispatchGeneration: 0, AttemptedAt: runLogNow, Succeeded: true,
	}); !errors.Is(err, core.ErrWebhookDeliveryNotFound) {
		t.Fatalf("stale generation attempt = %v", err)
	}
	if err := store.FailWebhookDeliveryGeneration(ctx, env.ORM, id, 0, "stale", runLogNow); err != nil {
		t.Fatal(err)
	}
	if err := store.AckWebhookDispatch(ctx, env.ORM, id, 0); err != nil {
		t.Fatal(err)
	}
	got, err = store.LoadWebhookDelivery(ctx, env.ORM, id)
	if err != nil || got.Status != core.WebhookDeliveryPending || got.DispatchGeneration != 1 || !got.DispatchPending || got.Attempts != 2 {
		t.Fatalf("stale writes changed reopened delivery: %+v, %v", got, err)
	}
	if err := store.AckWebhookDispatch(ctx, env.ORM, id, 1); err != nil {
		t.Fatal(err)
	}
	intents, err := store.ListWebhookDispatches(ctx, env.ORM, 10)
	if err != nil || len(intents) != 0 {
		t.Fatalf("acknowledged dispatch remains: %+v, %v", intents, err)
	}
	ok := 204
	if n, err := store.RecordWebhookDeliveryAttempt(ctx, env.ORM, core.WebhookDeliveryAttempt{
		DeliveryID: id, DispatchGeneration: 1, AttemptedAt: runLogNow.Add(2 * time.Hour), StatusCode: &ok, Succeeded: true,
>>>>>>> refs/remotes/origin/main
	}); err != nil || n != 3 {
		t.Fatalf("the redelivery's attempt numbered %d, %v; want 3", n, err)
	}
	got, _ = store.LoadWebhookDelivery(ctx, env.ORM, id)
	if got.Status != core.WebhookDeliverySucceeded || got.CompletedAt == nil {
		t.Fatalf("after a successful redelivery: %+v", got)
	}
	attempts, err := store.ListWebhookDeliveryAttempts(ctx, env.ORM, []string{id}, 2)
	if err != nil || len(attempts) != 2 || attempts[0].Attempt != 3 || !attempts[0].Succeeded || attempts[1].Attempt != 2 {
		t.Fatalf("latest two attempts = %+v, %v", attempts, err)
	}
	if _, err := store.RecordWebhookDeliveryAttempt(ctx, env.ORM, core.WebhookDeliveryAttempt{DeliveryID: "missing", AttemptedAt: runLogNow}); !errors.Is(err, core.ErrWebhookDeliveryNotFound) {
		t.Fatalf("an attempt of a missing delivery = %v", err)
	}

	// Paging: newest first, resuming after the cursor.
	for seq := int64(1); seq <= 3; seq++ {
		if _, err := store.EnsureWebhookDelivery(ctx, env.ORM, &core.WebhookDelivery{
			ID: core.WebhookDeliveryID("whe-d", "wf-2", seq), EndpointID: "whe-d", OrgID: "org-d", RunID: "wf-2", Seq: seq,
			EventType: core.RunLogNodeStarted, CreatedAt: runLogNow.Add(time.Duration(seq) * time.Hour),
		}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.ListWebhookDeliveriesForEndpoint(ctx, env.ORM, "whe-d", "", time.Time{}, "", 2)
	if err != nil || len(page) != 2 || page[0].Seq != 3 || page[1].Seq != 2 {
		t.Fatalf("first page = %v, %v", page, err)
	}
	rest, err := store.ListWebhookDeliveriesForEndpoint(ctx, env.ORM, "whe-d", "", page[1].CreatedAt, page[1].ID, 10)
	if err != nil || len(rest) != 2 || rest[0].Seq != 1 || rest[1].ID != id {
		t.Fatalf("second page = %v, %v", rest, err)
	}
	pending, err := store.ListWebhookDeliveriesForEndpoint(ctx, env.ORM, "whe-d", core.WebhookDeliveryPending, time.Time{}, "", 10)
	if err != nil || len(pending) != 3 {
		t.Fatalf("pending = %d, %v; want 3", len(pending), err)
	}

	// Deleting the endpoint deletes its log.
	if err := store.RemoveWebhookEndpoint(ctx, env.ORM, "whe-d"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadWebhookDelivery(ctx, env.ORM, id); !errors.Is(err, core.ErrWebhookDeliveryNotFound) {
		t.Fatalf("a deleted endpoint's delivery = %v", err)
	}
}

// An endpoint is disabled only when its failure streak started at or before
// the cutoff, once; a success ends the streak.
func TestWebhookEndpoint_DisableFailing(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedWebhookEndpoint(t, env, "whe-f", "org-f")
	t0 := runLogNow
	if err := store.MarkWebhookEndpointAttempt(ctx, env.ORM, "whe-f", false, t0); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkWebhookEndpointAttempt(ctx, env.ORM, "whe-f", false, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	ep, _ := store.LoadWebhookEndpoint(ctx, env.ORM, "whe-f")
	if ep.FailingSince == nil || !ep.FailingSince.Equal(t0) {
		t.Fatalf("failing_since = %v, want the first failure %v", ep.FailingSince, t0)
	}
	if got, err := store.DisableFailingWebhookEndpoint(ctx, env.ORM, "whe-f", t0.Add(-time.Minute), t0.Add(2*time.Hour)); err != nil || got != nil {
		t.Fatalf("disabled a streak younger than the cutoff: %v, %v", got, err)
	}
	if err := store.MarkWebhookEndpointAttempt(ctx, env.ORM, "whe-f", true, t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.DisableFailingWebhookEndpoint(ctx, env.ORM, "whe-f", t0.Add(4*time.Hour), t0.Add(4*time.Hour)); got != nil {
		t.Fatal("disabled an endpoint whose last attempt succeeded")
	}
	_ = store.MarkWebhookEndpointAttempt(ctx, env.ORM, "whe-f", false, t0.Add(5*time.Hour))
	got, err := store.DisableFailingWebhookEndpoint(ctx, env.ORM, "whe-f", t0.Add(80*time.Hour), t0.Add(80*time.Hour))
	if err != nil || got == nil || got.Enabled || got.DisabledReason != core.WebhookDisabledFailing {
		t.Fatalf("a 75-hour streak was not disabled: %+v, %v", got, err)
	}
	if again, _ := store.DisableFailingWebhookEndpoint(ctx, env.ORM, "whe-f", t0.Add(80*time.Hour), t0.Add(81*time.Hour)); again != nil {
		t.Fatal("an endpoint was disabled twice")
	}
}
