// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// newWaitChat is a committed chat waits can belong to.
func newWaitChat(t *testing.T, env *storetest.Env, id string) {
	t.Helper()
	now := time.Now().UTC()
	if err := store.CreateChat(context.Background(), env.ORM, &store.Chat{
		ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}); err != nil {
		t.Fatalf("seed chat %s: %v", id, err)
	}
}

// openWait is an open wait in chatID, due at due.
func openWait(id, chatID, orgID, toolCall string, due time.Time) *core.Wait {
	return &core.Wait{
		ID: id, OrgID: orgID, UserID: storetest.SeedUserID, ChatID: chatID, ThreadID: chatID + "-main",
		ToolCallID: toolCall, Title: "PR #1 merged", Mode: core.WaitModeAny,
		Conditions: json.RawMessage(`[{"timeAt":{"at":"2026-12-20T00:00:00Z"}}]`),
		ResumeNote: "rebase", Deadline: due.Add(72 * time.Hour), State: core.WaitOpen,
		NextCheckAt: &due, ActingIdentity: "app", Automation: "auto-1", Unattended: true,
	}
}

func mustInsertWait(t *testing.T, env *storetest.Env, w *core.Wait, watches ...core.WaitWatch) *core.Wait {
	t.Helper()
	got, created, err := store.InsertWait(context.Background(), env.ORM, w, watches)
	if err != nil {
		t.Fatalf("insert wait %s: %v", w.ID, err)
	}
	if !created {
		t.Fatalf("insert wait %s: not created", w.ID)
	}
	return got
}

func TestInsertWaitIsIdempotentPerToolCall(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	due := time.Now().Add(time.Hour).UTC().Truncate(time.Microsecond)
	watch := core.WaitWatch{Provider: "github", Resource: "42", Family: "pull_request"}

	first := mustInsertWait(t, env, openWait("w_1", "chat-1", "org-1", "call-1", due), watch)
	if first.State != core.WaitOpen || first.Outcome != "" || first.CreatedAt.IsZero() ||
		string(first.LeafState) != "[]" || !first.Unattended || first.ActingIdentity != "app" ||
		first.NextCheckAt == nil || !first.NextCheckAt.Equal(due) {
		t.Fatalf("stored wait = %+v", first)
	}

	// A retried tool call carries a fresh id; the chat's existing wait wins.
	again, created, err := store.InsertWait(ctx, env.ORM, openWait("w_2", "chat-1", "org-1", "call-1", due),
		[]core.WaitWatch{{Provider: "github", Resource: "99", Family: "push"}})
	if err != nil {
		t.Fatal(err)
	}
	if created || again.ID != "w_1" {
		t.Fatalf("retry: created=%v id=%s, want the existing w_1", created, again.ID)
	}
	if w, err := store.GetWait(ctx, env.ORM, "w_2"); err != nil || w != nil {
		t.Fatalf("w_2 = %+v, %v; want none", w, err)
	}
	watches, err := store.ListWaitWatches(ctx, env.ORM, "w_1")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(watches, []core.WaitWatch{watch}) {
		t.Fatalf("watches = %+v, want only the first call's", watches)
	}
}

func TestInsertWaitAlreadyMetAtRegistration(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	newWaitChat(t, env, "chat-1")
	now := time.Now().UTC()
	w := openWait("w_1", "chat-1", "org-1", "call-1", now)
	w.State, w.Outcome, w.NextCheckAt = core.WaitDelivered, core.WaitOutcomeMet, nil
	w.OutcomeDetail = json.RawMessage(`{"met_at_registration":true}`)
	w.ResolvedAt, w.DeliveredAt = &now, &now

	got := mustInsertWait(t, env, w)
	if got.State != core.WaitDelivered || got.Outcome != core.WaitOutcomeMet || got.DeliveredAt == nil {
		t.Fatalf("stored = %+v", got)
	}
	// History only: the scanner never claims it.
	claimed, err := store.ClaimDueWaits(context.Background(), env.ORM, 10)
	if err != nil || len(claimed) != 0 {
		t.Fatalf("claimed %v, %v; want none", claimed, err)
	}
}

func TestWaitsTableRefusesInconsistentRows(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	newWaitChat(t, env, "chat-1")
	due := time.Now().UTC()
	for name, mutate := range map[string]func(*core.Wait){
		"open with an outcome":     func(w *core.Wait) { w.Outcome = core.WaitOutcomeMet },
		"resolved without outcome": func(w *core.Wait) { w.State = core.WaitResolved },
		"delivered without time":   func(w *core.Wait) { w.State, w.Outcome, w.NextCheckAt = core.WaitDelivered, core.WaitOutcomeMet, nil },
		"cancelled but scheduled":  func(w *core.Wait) { w.State, w.Outcome = core.WaitCancelled, core.WaitOutcomeCancelled },
		"unknown state":            func(w *core.Wait) { w.State = "sleeping" },
		"unknown mode":             func(w *core.Wait) { w.Mode = "some" },
	} {
		w := openWait("w_"+name, "chat-1", "org-1", name, due)
		mutate(w)
		if _, _, err := store.InsertWait(context.Background(), env.ORM, w, nil); err == nil {
			t.Errorf("%s: inserted, want a constraint violation", name)
		}
	}
}

func TestClaimDueWaitsSkipsLockedRows(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	past := time.Now().Add(-time.Minute).UTC()
	for i := range 4 {
		mustInsertWait(t, env, openWait(fmt.Sprintf("w_%d", i), "chat-1", "org-1", fmt.Sprintf("call-%d", i),
			past.Add(time.Duration(i)*time.Second)))
	}
	mustInsertWait(t, env, openWait("w_later", "chat-1", "org-1", "call-later", time.Now().Add(time.Hour)))

	claimedA := make(chan []string, 1)
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			rows, err := store.ClaimDueWaits(ctx, env.ORM, 2)
			if err != nil {
				claimedA <- nil
				return err
			}
			claimedA <- waitIDs(rows)
			<-release
			return nil
		})
	}()
	a := <-claimedA
	if !slices.Equal(a, []string{"w_0", "w_1"}) {
		close(release)
		t.Fatalf("first scan claimed %v, want the two earliest due", a)
	}

	var b []string
	err := env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		rows, err := store.ClaimDueWaits(ctx, env.ORM, 10)
		b = waitIDs(rows)
		return err
	})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(b, []string{"w_2", "w_3"}) {
		t.Fatalf("second scan claimed %v, want the due rows the first did not lock (and not w_later)", b)
	}
}

// An open wait with no next check is due at once: it is claimed ahead of the
// ones due at a time, and an event leaves it there.
func TestClaimDueWaitsTakesAnUnscheduledWaitFirst(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	past := time.Now().Add(-time.Minute).UTC()
	pr := core.WaitWatch{Provider: "github", Resource: "42", Family: "pull_request"}
	mustInsertWait(t, env, openWait("w_due", "chat-1", "org-1", "call-1", past))
	unscheduled := openWait("w_unscheduled", "chat-1", "org-1", "call-2", past)
	unscheduled.NextCheckAt = nil
	mustInsertWait(t, env, unscheduled, pr)

	if n, err := store.NudgeWaitsByWatch(ctx, env.ORM, "github", "42", "pull_request"); err != nil || n != 0 {
		t.Fatalf("nudged %d, %v; want none, it is already due", n, err)
	}
	for limit, want := range map[int][]string{1: {"w_unscheduled"}, 10: {"w_unscheduled", "w_due"}} {
		claimed, err := store.ClaimDueWaits(ctx, env.ORM, limit)
		if err != nil {
			t.Fatal(err)
		}
		if got := waitIDs(claimed); !slices.Equal(got, want) {
			t.Errorf("limit %d claimed %v, want %v", limit, got, want)
		}
	}
}

func TestResolveWaitHasOneWinner(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	mustInsertWait(t, env, openWait("w_1", "chat-1", "org-1", "call-1", time.Now().UTC()))

	const racers = 6
	var wg sync.WaitGroup
	results := make(chan *core.Wait, racers)
	errs := make(chan error, racers)
	for i := range racers {
		wg.Go(func() {
			var (
				w   *core.Wait
				err error
			)
			if i%3 == 2 { // a cancel races the resolvers too
				w, err = store.CancelWait(ctx, env.ORM, "w_1", "user", "no longer needed")
			} else {
				w, err = store.ResolveWait(ctx, env.ORM, "w_1", core.WaitOutcomeMet, json.RawMessage(`{"met":[0]}`))
			}
			results <- w
			errs <- err
		})
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var winners []*core.Wait
	for w := range results {
		if w != nil {
			winners = append(winners, w)
		}
	}
	if len(winners) != 1 {
		t.Fatalf("%d transitions won, want exactly one", len(winners))
	}
	got, err := store.GetWait(ctx, env.ORM, "w_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != winners[0].State || got.Outcome != winners[0].Outcome || got.NextCheckAt != nil || got.ResolvedAt == nil {
		t.Fatalf("stored %+v, winner %+v", got, winners[0])
	}
}

func TestWaitDeliveryLifecycle(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	mustInsertWait(t, env, openWait("w_1", "chat-1", "org-1", "call-1", time.Now().UTC()))
	mustInsertWait(t, env, openWait("w_open", "chat-1", "org-1", "call-2", time.Now().UTC()))

	if ok, err := store.MarkWaitDelivered(ctx, env.ORM, "w_1", "msg-1"); err != nil || ok {
		t.Fatalf("deliver an open wait = %v, %v; want refused", ok, err)
	}
	resolved, err := store.ResolveWait(ctx, env.ORM, "w_1", core.WaitOutcomeTimedOut, nil)
	if err != nil || resolved == nil || resolved.State != core.WaitResolved || resolved.Outcome != core.WaitOutcomeTimedOut {
		t.Fatalf("resolve = %+v, %v", resolved, err)
	}
	undelivered := func() []string {
		t.Helper()
		rows, err := store.ListUndeliveredWaits(ctx, env.ORM, 10)
		if err != nil {
			t.Fatal(err)
		}
		return waitIDs(rows)
	}
	if got := undelivered(); !slices.Equal(got, []string{"w_1"}) {
		t.Fatalf("undelivered = %v, want w_1 at once", got)
	}

	// A failed delivery waits for its retry time.
	if ok, err := store.DeferWaitDelivery(ctx, env.ORM, "w_1", time.Now().Add(time.Hour), "temporal down"); err != nil || !ok {
		t.Fatalf("defer = %v, %v", ok, err)
	}
	if got := undelivered(); len(got) != 0 {
		t.Fatalf("undelivered = %v, want none before the retry time", got)
	}
	if ok, err := store.DeferWaitDelivery(ctx, env.ORM, "w_1", time.Now().Add(-time.Second), "temporal down"); err != nil || !ok {
		t.Fatalf("defer = %v, %v", ok, err)
	}
	if got := undelivered(); !slices.Equal(got, []string{"w_1"}) {
		t.Fatalf("undelivered = %v, want w_1 once its retry is due", got)
	}

	if ok, err := store.MarkWaitDelivered(ctx, env.ORM, "w_1", "msg-1"); err != nil || !ok {
		t.Fatalf("deliver = %v, %v", ok, err)
	}
	if ok, err := store.MarkWaitDelivered(ctx, env.ORM, "w_1", "msg-2"); err != nil || ok {
		t.Fatalf("deliver twice = %v, %v; want refused", ok, err)
	}
	got, err := store.GetWait(ctx, env.ORM, "w_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != core.WaitDelivered || got.DeliveredMessageID != "msg-1" || got.DeliveredAt == nil ||
		got.DeliverAttempts != 2 || got.NextCheckAt != nil {
		t.Fatalf("delivered = %+v", got)
	}
	if got := undelivered(); len(got) != 0 {
		t.Fatalf("undelivered = %v after delivery", got)
	}
}

func TestRecordWaitCheckOnlyTouchesOpenWaits(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	mustInsertWait(t, env, openWait("w_1", "chat-1", "org-1", "call-1", time.Now().UTC()))
	next := time.Now().Add(15 * time.Minute).UTC().Truncate(time.Microsecond)

	ok, err := store.RecordWaitCheck(ctx, env.ORM, "w_1", core.WaitCheck{
		LeafState: json.RawMessage(`[{"met":false,"etag":"W/\"1\""}]`), NextCheckAt: next,
		LastError: "rate limited", Degraded: "github_reconnect_needed",
	})
	if err != nil || !ok {
		t.Fatalf("record = %v, %v", ok, err)
	}
	got, err := store.GetWait(ctx, env.ORM, "w_1")
	if err != nil {
		t.Fatal(err)
	}
	if got.CheckCount != 1 || got.LastCheckedAt == nil || !got.NextCheckAt.Equal(next) ||
		got.LastError != "rate limited" || got.Degraded != "github_reconnect_needed" {
		t.Fatalf("checked = %+v", got)
	}
	var leaves []map[string]any
	if err := json.Unmarshal(got.LeafState, &leaves); err != nil || len(leaves) != 1 || leaves[0]["etag"] != `W/"1"` {
		t.Fatalf("leaf state = %s (%v)", got.LeafState, err)
	}

	// A clean check clears the error and the degradation.
	if _, err := store.RecordWaitCheck(ctx, env.ORM, "w_1", core.WaitCheck{NextCheckAt: next}); err != nil {
		t.Fatal(err)
	}
	if got, _ = store.GetWait(ctx, env.ORM, "w_1"); got.LastError != "" || got.Degraded != "" || got.CheckCount != 2 {
		t.Fatalf("after a clean check = %+v", got)
	}

	if _, err := store.CancelWait(ctx, env.ORM, "w_1", "agent", "done"); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.RecordWaitCheck(ctx, env.ORM, "w_1", core.WaitCheck{NextCheckAt: next}); err != nil || ok {
		t.Fatalf("record on a cancelled wait = %v, %v; want refused", ok, err)
	}
}

func TestNudgeWaitsByWatchMovesOnlyOpenMatchingWaits(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	later := time.Now().Add(time.Hour).UTC()
	pr := core.WaitWatch{Provider: "github", Resource: "42", Family: "pull_request"}

	mustInsertWait(t, env, openWait("w_match", "chat-1", "org-1", "c1", later), pr)
	mustInsertWait(t, env, openWait("w_other_repo", "chat-1", "org-1", "c2", later),
		core.WaitWatch{Provider: "github", Resource: "43", Family: "pull_request"})
	mustInsertWait(t, env, openWait("w_other_family", "chat-1", "org-1", "c3", later),
		core.WaitWatch{Provider: "github", Resource: "42", Family: "push"})
	mustInsertWait(t, env, openWait("w_cancelled", "chat-1", "org-1", "c4", later), pr)
	if _, err := store.CancelWait(ctx, env.ORM, "w_cancelled", "user", ""); err != nil {
		t.Fatal(err)
	}
	mustInsertWait(t, env, openWait("w_resolved", "chat-1", "org-1", "c5", later), pr)
	if _, err := store.ResolveWait(ctx, env.ORM, "w_resolved", core.WaitOutcomeMet, nil); err != nil {
		t.Fatal(err)
	}
	pastDue := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond)
	mustInsertWait(t, env, openWait("w_already_due", "chat-1", "org-1", "c6", pastDue), pr)

	n, err := store.NudgeWaitsByWatch(ctx, env.ORM, "github", "42", "pull_request")
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("nudged %d, want only w_match", n)
	}
	for id, wantDue := range map[string]bool{"w_match": true, "w_other_repo": false, "w_other_family": false} {
		w, err := store.GetWait(ctx, env.ORM, id)
		if err != nil {
			t.Fatal(err)
		}
		if due := !w.NextCheckAt.After(time.Now()); due != wantDue {
			t.Errorf("%s due=%v, want %v", id, due, wantDue)
		}
	}
	if w, _ := store.GetWait(ctx, env.ORM, "w_already_due"); !w.NextCheckAt.Equal(pastDue) {
		t.Errorf("an already due wait moved: %v", w.NextCheckAt)
	}
	for _, id := range []string{"w_cancelled", "w_resolved"} {
		if w, _ := store.GetWait(ctx, env.ORM, id); w.NextCheckAt != nil || w.State == core.WaitOpen {
			t.Errorf("%s was touched: %+v", id, w)
		}
	}
	// Twice is the same as once.
	if n, err := store.NudgeWaitsByWatch(ctx, env.ORM, "github", "42", "pull_request"); err != nil || n != 0 {
		t.Fatalf("second nudge = %d, %v", n, err)
	}
}

func TestCancelChatWaitsKeepsTheOriginalOutcome(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	newWaitChat(t, env, "chat-2")
	now := time.Now().UTC()
	mustInsertWait(t, env, openWait("w_open", "chat-1", "org-1", "c1", now))
	mustInsertWait(t, env, openWait("w_resolved", "chat-1", "org-1", "c2", now))
	if _, err := store.ResolveWait(ctx, env.ORM, "w_resolved", core.WaitOutcomeMet, json.RawMessage(`{"met":[0]}`)); err != nil {
		t.Fatal(err)
	}
	mustInsertWait(t, env, openWait("w_delivered", "chat-1", "org-1", "c3", now))
	if _, err := store.ResolveWait(ctx, env.ORM, "w_delivered", core.WaitOutcomeMet, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.MarkWaitDelivered(ctx, env.ORM, "w_delivered", "m"); err != nil {
		t.Fatal(err)
	}
	mustInsertWait(t, env, openWait("w_other_chat", "chat-2", "org-1", "c4", now))

	n, err := store.CancelChatWaits(ctx, env.ORM, "chat-1", "chat_archived", "the chat was archived")
	if err != nil || n != 2 {
		t.Fatalf("cancelled %d, %v; want the open and the resolved wait", n, err)
	}
	resolved, _ := store.GetWait(ctx, env.ORM, "w_resolved")
	var detail map[string]any
	if err := json.Unmarshal(resolved.OutcomeDetail, &detail); err != nil {
		t.Fatal(err)
	}
	if resolved.State != core.WaitCancelled || resolved.Outcome != core.WaitOutcomeCancelled ||
		detail["by"] != "chat_archived" || detail["original_outcome"] != "met" || detail["original_detail"] == nil {
		t.Fatalf("resolved wait after archive = %+v detail %v", resolved, detail)
	}
	for id, want := range map[string]core.WaitState{"w_open": core.WaitCancelled, "w_delivered": core.WaitDelivered, "w_other_chat": core.WaitOpen} {
		if w, _ := store.GetWait(ctx, env.ORM, id); w.State != want {
			t.Errorf("%s state %s, want %s", id, w.State, want)
		}
	}
}

func TestListAndCountWaits(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	newWaitChat(t, env, "chat-2")
	newWaitChat(t, env, "chat-3")
	now := time.Now().UTC()
	mustInsertWait(t, env, openWait("w_a", "chat-1", "org-1", "c1", now))
	mustInsertWait(t, env, openWait("w_b", "chat-1", "org-1", "c2", now))
	mustInsertWait(t, env, openWait("w_c", "chat-1", "org-1", "c3", now))
	if _, err := store.CancelWait(ctx, env.ORM, "w_c", "agent", ""); err != nil {
		t.Fatal(err)
	}
	mustInsertWait(t, env, openWait("w_d", "chat-2", "org-1", "c4", now))
	other := openWait("w_e", "chat-3", "org-2", "c5", now)
	other.UserID = "someone-else"
	mustInsertWait(t, env, other)

	counts, err := store.CountOpenWaits(ctx, env.ORM, "chat-1", "org-1")
	if err != nil {
		t.Fatal(err)
	}
	if counts != (core.OpenWaitCounts{Chat: 2, Org: 3}) {
		t.Fatalf("counts = %+v, want chat 2 org 3", counts)
	}

	list := func(f core.WaitListFilter) []string {
		t.Helper()
		rows, err := store.ListWaits(ctx, env.ORM, f)
		if err != nil {
			t.Fatal(err)
		}
		return waitIDs(rows)
	}
	sortedIDs := func(ids []string) []string { slices.Sort(ids); return ids }

	if got := sortedIDs(list(core.WaitListFilter{ChatID: "chat-1"})); !slices.Equal(got, []string{"w_a", "w_b", "w_c"}) {
		t.Fatalf("chat-1 = %v", got)
	}
	if got := sortedIDs(list(core.WaitListFilter{ChatID: "chat-1", States: []core.WaitState{core.WaitOpen}})); !slices.Equal(got, []string{"w_a", "w_b"}) {
		t.Fatalf("chat-1 open = %v", got)
	}
	if got := sortedIDs(list(core.WaitListFilter{UserID: storetest.SeedUserID})); !slices.Equal(got, []string{"w_a", "w_b", "w_c", "w_d"}) {
		t.Fatalf("the seed user's = %v", got)
	}

	// Pages walk the whole list once, newest first.
	var paged []string
	f := core.WaitListFilter{UserID: storetest.SeedUserID, Limit: 3}
	for {
		rows, err := store.ListWaits(ctx, env.ORM, f)
		if err != nil {
			t.Fatal(err)
		}
		paged = append(paged, waitIDs(rows)...)
		if len(rows) < f.Limit {
			break
		}
		last := rows[len(rows)-1]
		f.After = &core.WaitCursor{CreatedAt: last.CreatedAt, ID: last.ID}
	}
	if got := sortedIDs(slices.Clone(paged)); !slices.Equal(got, []string{"w_a", "w_b", "w_c", "w_d"}) {
		t.Fatalf("paged = %v", paged)
	}

	if _, err := store.ListWaits(ctx, env.ORM, core.WaitListFilter{}); err == nil {
		t.Fatal("an unscoped list succeeded")
	}
}

func waitIDs(rows []*core.Wait) []string {
	ids := make([]string, len(rows))
	for i, w := range rows {
		ids[i] = w.ID
	}
	return ids
}
