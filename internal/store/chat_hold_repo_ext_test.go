// Copyright (c) 2027 Reliant Labs
package store_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

func holdChat(t *testing.T, env *storetest.Env, chat, reason string, ended bool) {
	t.Helper()
	execOrFatal(t, env, `INSERT INTO chat_holds (chat_id, reason, ended_at) VALUES ($1, $2, CASE WHEN $3::boolean THEN now() END)
		ON CONFLICT (chat_id, reason) DO UPDATE SET ended_at = EXCLUDED.ended_at`, chat, reason, ended)
}

// A chat is held for each of its rows, the reasons that still apply first, and
// a run is held when its chat is: a sub-agent's run as well, and a root run
// whose row is missing by the id it shares with its chat.
func TestChatHolds_ReadByChatAndByRun(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, id := range []string{"chat-held", "chat-free"} {
		newWaitChat(t, env, id)
	}
	convWorkflow(t, env, "root-run", "chat-held", core.WorkflowStateActive, 0)
	holdChat(t, env, "chat-held", "first", true)
	holdChat(t, env, "chat-held", "second", false)
	want := []core.ChatHold{{Reason: "second"}, {Reason: "first", Ended: true}}
	for id, read := range map[string]func() ([]core.ChatHold, error){
		"chat":              func() ([]core.ChatHold, error) { return store.ListChatHolds(ctx, env.ORM, "chat-held") },
		"run":               func() ([]core.ChatHold, error) { return store.ListRunHolds(ctx, env.ORM, "root-run") },
		"run without a row": func() ([]core.ChatHold, error) { return store.ListRunHolds(ctx, env.ORM, "chat-held") },
	} {
		if got, err := read(); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, %v; want %+v", id, got, err, want)
		}
	}
	for _, read := range []func(context.Context, string) ([]core.ChatHold, error){store.NewWorkflowExtStore(env.ORM).ListChatHolds, store.NewWorkflowExtStore(env.ORM).ListRunHolds} {
		if got, err := read(ctx, "chat-free"); err != nil || len(got) != 0 {
			t.Errorf("a free chat is held for %+v, %v", got, err)
		}
	}
}

// Releasing ends the hold only once every reason has ended, for that chat.
func TestChatHolds_ReleasedOnlyOnceAllHaveEnded(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, id := range []string{"chat-1", "chat-2"} {
		newWaitChat(t, env, id)
		holdChat(t, env, id, "first", true)
		holdChat(t, env, id, "second", false)
	}
	release := func(want int) {
		t.Helper()
		if err := store.ReleaseEndedChatHolds(ctx, env.ORM, "chat-1"); err != nil {
			t.Fatal(err)
		}
		if got, err := store.ListChatHolds(ctx, env.ORM, "chat-1"); err != nil || len(got) != want {
			t.Fatalf("%+v, %v; want %d", got, err, want)
		}
	}
	release(2)
	holdChat(t, env, "chat-1", "second", true)
	release(0)
	if got, err := store.ListChatHolds(ctx, env.ORM, "chat-2"); err != nil || len(got) != 2 {
		t.Fatalf("the other chat: %+v, %v", got, err)
	}
}

// A reason that applies again while the chat is being released keeps it held.
func TestChatHolds_ReleaseLosesToAReasonThatComesBack(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	newWaitChat(t, env, "chat-1")
	holdChat(t, env, "chat-1", "only", true)
	tx, err := env.SQL.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE chat_holds SET ended_at = NULL WHERE chat_id = 'chat-1'`); err != nil {
		t.Fatal(err)
	}
	released := make(chan error, 1)
	go func() { released <- store.ReleaseEndedChatHolds(ctx, env.ORM, "chat-1") }()
	testkit.Eventually(t, "the release to wait for the update", func() bool { return lockWaiters(t, env) > 0 })
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-released; err != nil {
		t.Fatal(err)
	}
	if got, err := store.ListChatHolds(ctx, env.ORM, "chat-1"); err != nil || len(got) != 1 || got[0].Ended {
		t.Fatalf("%+v, %v; want the reason that applies again", got, err)
	}
}

// The sweeps leave held chats out, so that they don't fill a batch: a held
// chat's rows come first here, and a limit of one still finds the other's.
func TestChatHolds_SweepsLeaveHeldChatsOut(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, id := range []string{"chat-held", "chat-free"} {
		newWaitChat(t, env, id)
		convWorkflow(t, env, "run-"+id, id, core.WorkflowStateStopped, core.StopReasonPaused)
		for _, mark := range []func() (bool, error){
			func() (bool, error) { return store.SetChatQueuedForMachine(ctx, env.ORM, id, true) },
			func() (bool, error) { return store.SetChatPausedForMachine(ctx, env.ORM, id, true) },
		} {
			if _, err := mark(); err != nil {
				t.Fatal(err)
			}
		}
		mustInsertWait(t, env, openWait("w-"+id, id, "org-1", "call-"+id, time.Now().UTC()))
		if _, err := store.ResolveWait(ctx, env.ORM, "w-"+id, core.WaitOutcomeTimedOut, nil); err != nil {
			t.Fatal(err)
		}
	}
	holdChat(t, env, "chat-held", "some_reason", true)

	queued, err := store.ListChatsQueuedForMachine(ctx, env.ORM, "", 1)
	if err != nil || len(queued) != 1 || queued[0].ChatID != "chat-free" {
		t.Errorf("queued = %+v, %v", queued, err)
	}
	paused, err := store.ListChatsPausedForMachine(ctx, env.ORM, "", 1)
	if err != nil || len(paused) != 1 || paused[0].ChatID != "chat-free" {
		t.Errorf("paused = %+v, %v", paused, err)
	}
	waits, err := store.ListUndeliveredWaits(ctx, env.ORM, 1)
	if err != nil || len(waits) != 1 || waits[0].ChatID != "chat-free" {
		t.Errorf("waits = %+v, %v", waits, err)
	}
}

// Deleting a chat takes its rows, and no other chat's.
func TestChatHolds_GoWithTheirChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for _, c := range []string{"chat-deleted", "chat-kept"} {
		seedProjectWithChat(t, env, "proj-"+c, c)
		holdChat(t, env, c, "some_reason", false)
	}
	if err := store.RemoveChat(ctx, env.ORM, "chat-deleted"); err != nil {
		t.Fatal(err)
	}
	assertNoRowOfChat(t, env, "chat-deleted", true)
	if got, err := store.ListChatHolds(ctx, env.ORM, "chat-kept"); err != nil || len(got) != 1 {
		t.Fatalf("the kept chat: %+v, %v", got, err)
	}
}
