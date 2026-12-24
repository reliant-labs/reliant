package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A launch run's end moves its automation in the Inbox when it failed, or when
// it succeeded and the last firing before it that ended either way had failed.
func TestLaunchRunMovesInbox(t *testing.T) {
	t.Parallel()
	type firing struct {
		outcome            core.TriggerEventOutcome
		status, runOutcome string
	}
	ok := firing{core.TriggerEventLaunched, core.TriggerRunCompleted, core.RunOutcomeSucceeded}
	failed := firing{core.TriggerEventLaunched, core.TriggerRunFailed, ""}
	handled := firing{core.TriggerEventLaunched, core.TriggerRunCompleted, core.RunOutcomeFailureHandled}
	declined := firing{core.TriggerEventLaunched, core.TriggerRunCompleted, core.RunOutcomeSkipped}
	skipped := firing{core.TriggerEventSkipped, "", ""}
	unlaunched := firing{core.TriggerEventFailed, "", ""}
	live := firing{core.TriggerEventLaunched, "", ""}
	cancelled := firing{core.TriggerEventLaunched, core.TriggerRunCancelled, ""}

	env := storetest.New(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	for name, tc := range map[string]struct {
		before []firing // oldest first
		run    firing
		want   bool
	}{
		"first-success":      {nil, ok, false},
		"first-failure":      {nil, failed, true},
		"another-failure":    {[]firing{failed}, failed, true},
		"another-success":    {[]firing{failed, ok}, ok, false},
		"recovers":           {[]firing{ok, failed}, ok, true},
		"recovers-launch":    {[]firing{unlaunched}, ok, true},
		"recovers-handled":   {[]firing{handled}, ok, true},
		"recovers-past-skip": {[]firing{failed, skipped, declined, live, cancelled}, ok, true},
		"handled-is-failure": {[]firing{ok}, handled, true},
		"declines":           {[]firing{failed}, declined, false},
		"cancelled":          {[]firing{failed}, cancelled, false},
	} {
		trigger, chat := "trg-"+name, "chat-"+name
		if err := store.InsertTrigger(ctx, env.ORM, newStoreTrigger(trigger, name, base)); err != nil {
			t.Fatalf("InsertTrigger(%s): %v", name, err)
		}
		seedChat(t, env, chat)
		// One more firing after the run's own: a later failure is not its past.
		all := append(append([]firing{}, tc.before...), tc.run, failed)
		for i, f := range all {
			id := trigger + "-" + string(rune('a'+i))
			if created, err := store.InsertTriggerEventIfAbsent(ctx, env.ORM, newStoreTriggerEvent(id, trigger, f.outcome, base.Add(time.Duration(i)*time.Minute))); err != nil || !created {
				t.Fatalf("InsertTriggerEventIfAbsent(%s) = %v, %v", id, created, err)
			}
			var chatID any
			if i == len(tc.before) {
				chatID = chat
			}
			if _, err := env.SQL.ExecContext(ctx, `UPDATE trigger_events SET run_status = NULLIF($1, ''), run_outcome = NULLIF($2, ''), chat_id = $3 WHERE id = $4`,
				f.status, f.runOutcome, chatID, id); err != nil {
				t.Fatalf("set run of %s: %v", id, err)
			}
		}
		user, moves, err := store.LaunchRunMovesInbox(ctx, env.ORM, chat)
		if err != nil || user != storetest.SeedUserID || moves != tc.want {
			t.Errorf("%s: LaunchRunMovesInbox = %q, %v, %v; want %q, %v", name, user, moves, err, storetest.SeedUserID, tc.want)
		}
	}

	if user, moves, err := store.LaunchRunMovesInbox(ctx, env.ORM, "chat-none"); user != "" || moves || err != nil {
		t.Errorf("a chat no trigger launched: %q, %v, %v; want none", user, moves, err)
	}
}
