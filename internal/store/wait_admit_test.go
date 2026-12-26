// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func TestAdmitWaitPreservesInitialErrors(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-error")
	for i, degraded := range []string{"", "github_reconnect_needed"} {
		call := fmt.Sprintf("error-%d", i)
		w := openWait("w_"+call, "chat-error", "org-1", call, time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC))
		w.LastError = "GitHub temporarily unavailable"
		w.Degraded = degraded
		adm, err := store.AdmitWait(ctx, env.ORM, w, nil, core.WaitCaps{})
		if err != nil {
			t.Fatal(err)
		}
		if !adm.Created || adm.Wait.LastError != w.LastError || adm.Wait.Degraded != w.Degraded {
			t.Fatalf("admission lost initial status: %+v", adm)
		}
		got, err := store.GetWaitByToolCall(ctx, env.ORM, w.ChatID, call)
		if err != nil {
			t.Fatal(err)
		}
		if got == nil || got.LastError != w.LastError || got.Degraded != w.Degraded {
			t.Fatalf("readback lost initial status: %+v", got)
		}
	}
}

func TestAdmitWaitHoldsTheCaps(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	newWaitChat(t, env, "chat-2")
	due := time.Now().Add(time.Hour).UTC()
	caps := core.WaitCaps{PerChat: 2, PerOrg: 3}
	admit := func(id, chat, call string) core.WaitAdmission {
		t.Helper()
		got, err := store.AdmitWait(ctx, env.ORM, openWait(id, chat, "org-1", call, due),
			[]core.WaitWatch{{Provider: "github", Resource: "42", Family: "push"}}, caps)
		if err != nil {
			t.Fatalf("admit %s: %v", id, err)
		}
		return got
	}

	if a := admit("w_1", "chat-1", "c1"); !a.Created || a.Wait.ID != "w_1" || a.Exceeded != "" {
		t.Fatalf("first: %+v", a)
	}
	admit("w_2", "chat-1", "c2")
	if a := admit("w_3", "chat-1", "c3"); a.Exceeded != core.WaitCapChat || a.Limit != 2 || a.Wait != nil {
		t.Fatalf("third in chat-1: %+v, want refused at the chat cap", a)
	}
	// A retried tool call is the wait it already stored, even at the cap.
	if a := admit("w_x", "chat-1", "c1"); a.Created || a.Exceeded != "" || a.Wait == nil || a.Wait.ID != "w_1" {
		t.Fatalf("retry: %+v", a)
	}
	admit("w_4", "chat-2", "c4")
	if a := admit("w_5", "chat-2", "c5"); a.Exceeded != core.WaitCapOrg || a.Limit != 3 {
		t.Fatalf("fourth in org-1: %+v, want refused at the org cap", a)
	}
	// A cancelled wait frees its slot.
	if _, err := store.CancelWait(ctx, env.ORM, "w_2", "agent", ""); err != nil {
		t.Fatal(err)
	}
	if a := admit("w_6", "chat-1", "c6"); !a.Created {
		t.Fatalf("after a cancel: %+v", a)
	}
	watches, err := store.ListWaitWatches(ctx, env.ORM, "w_6")
	if err != nil || len(watches) != 1 {
		t.Fatalf("watches = %v, %v", watches, err)
	}
}

// Concurrent registrations in one org are serialized by its advisory lock:
// however they interleave, the cap is never passed.
func TestAdmitWaitIsSerializedPerOrg(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chats, perChat = 4, 3
	for c := range chats {
		newWaitChat(t, env, fmt.Sprintf("chat-%d", c))
	}
	due := time.Now().Add(time.Hour).UTC()
	caps := core.WaitCaps{PerChat: 10, PerOrg: 5}
	var wg sync.WaitGroup
	var mu sync.Mutex
	admitted := 0
	for c := range chats {
		for i := range perChat {
			wg.Add(1)
			go func() {
				defer wg.Done()
				id := fmt.Sprintf("w_%d_%d", c, i)
				a, err := store.AdmitWait(ctx, env.ORM, openWait(id, fmt.Sprintf("chat-%d", c), "org-1", id, due), nil, caps)
				if err != nil {
					t.Errorf("admit %s: %v", id, err)
					return
				}
				if a.Created {
					mu.Lock()
					admitted++
					mu.Unlock()
				}
			}()
		}
	}
	wg.Wait()
	counts, err := store.CountOpenWaits(ctx, env.ORM, "chat-0", "org-1")
	if err != nil {
		t.Fatal(err)
	}
	if admitted != caps.PerOrg || counts.Org != caps.PerOrg {
		t.Fatalf("admitted %d, open %d; want exactly the cap %d", admitted, counts.Org, caps.PerOrg)
	}
}

// A wait whose registration meets its chat's archive is refused: admission
// waits for the archive's row lock, then reads the chat archived. Without the
// lock it would store an open wait the archive never saw, which would later
// resume a chat the user put away.
func TestAdmitWaitRefusesAChatBeingArchived(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	due := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	type answer struct {
		adm core.WaitAdmission
		err error
	}
	answered := make(chan answer, 1)
	err := env.ORM.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		if err := store.UpdateChatState(txCtx, env.ORM, "chat-1", core.ChatStateArchived, nil, due); err != nil {
			return err
		}
		if _, err := store.CancelChatWaits(txCtx, env.ORM, "chat-1", core.WaitCancelledByChatArchived, ""); err != nil {
			return err
		}
		go func() {
			adm, err := store.AdmitWait(ctx, env.ORM, openWait("w_1", "chat-1", "org-1", "c1", due), nil, core.WaitCaps{})
			answered <- answer{adm, err}
		}()
		testkit.Eventually(t, "the admission to wait for the archive", func() bool {
			var waiting int
			if err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
				WHERE NOT l.granted AND a.datname = current_database()`).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			return waiting > 0
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := testkit.Receive(t, "the admission's answer", answered)
	if got.err != nil {
		t.Fatal(got.err)
	}
	if !got.adm.Archived || got.adm.Created || got.adm.Wait != nil {
		t.Fatalf("admission = %+v, want refused as archived", got.adm)
	}
	counts, err := store.CountOpenWaits(ctx, env.ORM, "chat-1", "org-1")
	if err != nil {
		t.Fatal(err)
	}
	if counts.Chat != 0 {
		t.Fatalf("%d open waits in an archived chat", counts.Chat)
	}
}
