package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// A renewed token's predecessor stays for a while, and everything that is meant
// to end access ends it at once.
func TestPreviousWebhookToken(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	check := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	creds := func(id string) *core.TriggerWebhookCredentials {
		t.Helper()
		c, err := store.GetTriggerWebhookCredentials(ctx, env.ORM, id)
		check("GetTriggerWebhookCredentials", err)
		return c
	}
	stage := func(id, token string, keep bool) {
		t.Helper()
		_, err := store.StageTriggerWebhookPendingToken(ctx, env.ORM, id, []byte(token), []byte("sealed"), keep)
		check("stage", err)
	}
	promote := func(id, token string) {
		t.Helper()
		check("promote", store.PromoteTriggerWebhookPendingToken(ctx, env.ORM, id, []byte(token)))
	}
	previous := func(id, want string) {
		t.Helper()
		c := creds(id)
		if string(c.PreviousTokenHash) != want || (c.PreviousTokenUntil != nil) != (want != "") {
			t.Fatalf("previous token = %q until %v, want %q", c.PreviousTokenHash, c.PreviousTokenUntil, want)
		}
	}
	// renewed is a trigger whose token "one" was just renewed to "two".
	renewed := func(id string) {
		t.Helper()
		alertingStoreTrigger(t, env, id)
		check("set the first token", store.SetTriggerWebhookTokenHash(ctx, env.ORM, id, []byte("one")))
		stage(id, "two", true)
		previous(id, "")
		promote(id, "two")
		previous(id, "one")
	}

	renewed("pt-renewed")
	if store.WebhookPreviousTokenGrace >= 5*time.Minute {
		t.Fatalf("WebhookPreviousTokenGrace = %v, want under five minutes", store.WebhookPreviousTokenGrace)
	}
	if left := time.Until(*creds("pt-renewed").PreviousTokenUntil); left <= store.WebhookPreviousTokenGrace-time.Minute || left > store.WebhookPreviousTokenGrace+time.Minute {
		t.Fatalf("the previous token works for %v, want %v", left, store.WebhookPreviousTokenGrace)
	}
	promote("pt-renewed", "two")
	previous("pt-renewed", "one")
	stage("pt-renewed", "three", true)
	promote("pt-renewed", "three")
	previous("pt-renewed", "two") // only ever one

	// A rotation ends it before the new token is handed over, and ends the one
	// it replaces.
	renewed("pt-rotated")
	stage("pt-rotated", "three", false)
	previous("pt-rotated", "")
	promote("pt-rotated", "three")
	previous("pt-rotated", "")

	// Also one that finds a renewal's token pending, and whoever promotes that.
	alertingStoreTrigger(t, env, "pt-pending")
	check("set the first token", store.SetTriggerWebhookTokenHash(ctx, env.ORM, "pt-pending", []byte("one")))
	stage("pt-pending", "two", true)
	stage("pt-pending", "two", false)
	stage("pt-pending", "two", true)
	promote("pt-pending", "two")
	previous("pt-pending", "")
	if string(creds("pt-pending").TokenHash) != "two" {
		t.Fatalf("token = %q, want the pending one", creds("pt-pending").TokenHash)
	}

	// The first token has no predecessor.
	alertingStoreTrigger(t, env, "pt-first")
	stage("pt-first", "one", true)
	promote("pt-first", "one")
	previous("pt-first", "")

	for name, end := range map[string]func(id string) error{
		"pt-replaced":     func(id string) error { return store.SetTriggerWebhookTokenHash(ctx, env.ORM, id, []byte("x")) },
		"pt-switched-off": func(id string) error { return store.SetTriggerEnabled(ctx, env.ORM, id, false) },
		"pt-paused":       func(id string) error { return store.PauseTrigger(ctx, env.ORM, id, core.TriggerPausedNoOrgAccount) },
		"pt-edited-off": func(id string) error {
			tr, err := store.GetTrigger(ctx, env.ORM, id)
			if err != nil {
				return err
			}
			tr.Enabled = false
			return store.ReplaceTrigger(ctx, env.ORM, tr)
		},
		"pt-adopted": func(id string) error {
			tr, err := store.GetTrigger(ctx, env.ORM, id)
			if err != nil {
				return err
			}
			tr.Enabled = false
			return store.AdoptTrigger(ctx, env.ORM, tr)
		},
	} {
		renewed(name)
		check(name, end(name))
		previous(name, "")
	}

	// An edit that leaves it on, and turning on what is on, keep it.
	renewed("pt-edited")
	tr, err := store.GetTrigger(ctx, env.ORM, "pt-edited")
	check("GetTrigger", err)
	check("ReplaceTrigger", store.ReplaceTrigger(ctx, env.ORM, tr))
	check("SetTriggerEnabled", store.SetTriggerEnabled(ctx, env.ORM, "pt-edited", true))
	previous("pt-edited", "one")

	// Switched off while the new token was handed over: nothing stays.
	alertingStoreTrigger(t, env, "pt-off-meanwhile")
	check("set the first token", store.SetTriggerWebhookTokenHash(ctx, env.ORM, "pt-off-meanwhile", []byte("one")))
	stage("pt-off-meanwhile", "two", true)
	check("SetTriggerEnabled", store.SetTriggerEnabled(ctx, env.ORM, "pt-off-meanwhile", false))
	promote("pt-off-meanwhile", "two")
	previous("pt-off-meanwhile", "")
}
