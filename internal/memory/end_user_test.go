// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/serveraction"
)

// forEndUser attributes chat to an end user of the app's org.
func (w *world) forEndUser(chat, endUser string) {
	w.exec(`INSERT INTO engine_end_users (id, org_id, external_id) VALUES ($1, 'o1', $1) ON CONFLICT DO NOTHING`, endUser)
	w.exec(`UPDATE chats SET end_user_id = $2 WHERE id = $1`, chat, endUser)
}

// appAccount is an app's account with a fact of each scope, its own chat
// ("own") and an end user's chat ("theirs").
func appAccount(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.orgs.set("o1", "app", "owner")
	w.project("p", "app", "o1", false, "")
	w.chat("own", "app", "p", "o1", false)
	w.chat("theirs", "app", "p", "o1", false)
	// The app's own runs carry its app id; only the end user's chat names one.
	w.exec(`UPDATE chats SET engine_app_id = 'app' WHERE user_id = 'app'`)
	w.forEndUser("theirs", "eu-a")
	w.fact(fact{scope: "user", owner: "app", kind: "preference", subject: "Release notes are terse"})
	w.fact(fact{scope: "project", owner: "app", project: "p", subject: "Release train runs nightly"})
	w.fact(fact{scope: "org", owner: "app", org: "o1", approvedBy: "app", subject: "Release owner is the on-call"})
	return w
}

var appFacts = []string{"Release notes are terse", "Release owner is the on-call", "Release train runs nightly"}

func TestAnEndUsersRunHasNoSharedMemory(t *testing.T) {
	w := appAccount(t)
	ctx := w.agent()

	require.Equal(t, appFacts, w.recall(ctx, "app", "own", "release"), "the app's own run is as before")
	require.NotEmpty(t, w.core("app", "own", "cw-own", nil).Text)
	require.Empty(t, w.recall(ctx, "app", "theirs", "release"))
	require.Empty(t, w.core("app", "theirs", "cw-theirs", nil).Text)
	require.Zero(t, w.count(`SELECT count(*) FROM memory_uses WHERE chat_id = 'theirs'`))

	voice, err := w.svc.CoreFacts(ctx, memory.ScopeRequest{ActorUserID: "app", ChatID: "theirs", ThreadID: "theirs-t"})
	require.NoError(t, err)
	require.Empty(t, voice)

	before := w.count(`SELECT count(*) FROM memory_items`)
	_, err = w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "app", ChatID: "theirs", ThreadID: "theirs-t",
		Scope: memory.ScopeProject, Kind: memory.KindFact, Subject: "New fact", Body: "Written in an end user chat"})
	require.ErrorContains(t, err, "an end user's run has no shared memory")
	require.Equal(t, before, w.count(`SELECT count(*) FROM memory_items`))

	listed, err := w.svc.ListMemories(w.person(), memory.ListRequest{ActorUserID: "app"})
	require.NoError(t, err)
	require.Len(t, listed.Memories, 3, "the account's own memory page is as before")
	_, err = w.svc.Revise(ctx, memory.ReviseRequest{ActorUserID: "app", ChatID: "theirs", ThreadID: "theirs-t",
		ID: listed.Memories[0].ID, Action: memory.ReviseRetire})
	require.ErrorContains(t, err, "an end user's run has no shared memory")
	require.Equal(t, 3, w.count(`SELECT count(*) FROM memory_items WHERE status = 'active'`))
}

// A block recorded for a context window is not sent again once the chat is an
// end user's.
func TestARecordedCoreBlockIsNotSentToAnEndUsersRun(t *testing.T) {
	w := appAccount(t)
	w.chat("later", "app", "p", "o1", false)
	require.NotEmpty(t, w.core("app", "later", "cw", nil).Text)
	w.forEndUser("later", "eu-a")
	require.Empty(t, w.core("app", "later", "cw", nil).Text)
}

// Deleting the end user changes nothing about their chats: no recall, no
// block, and nothing is learned from them.
func TestADeletedEndUsersChatStaysWithoutSharedMemory(t *testing.T) {
	w := appAccount(t)
	w.talk("theirs", "Please ship it", "Use the staging database", "And tell me when done")
	w.clock.advance(time.Minute)
	w.exec(`DELETE FROM engine_end_users WHERE id = 'eu-a'`)

	require.Empty(t, w.recall(w.agent(), "app", "theirs", "release"))
	require.Empty(t, w.core("app", "theirs", "cw-theirs", nil).Text)
	require.Empty(t, w.prepare("app").Threads)
}

func TestMemoryStepsFailInAnEndUsersRun(t *testing.T) {
	w := appAccount(t)
	d, err := serveraction.NewDispatcher(serveraction.Config{
		Groups: serveraction.DefaultGroups(), Handlers: memory.ServerActions(w.svc),
		Resolver: runAs{principal: serveraction.Principal{UserID: "app"}, provenance: serveraction.Provenance{
			WorkflowRef: "builtin://daily-brief", Source: serveraction.SourceBuiltin, Trigger: "schedule"}},
	})
	require.NoError(t, err)
	before := w.count(`SELECT count(*) FROM memory_items`)
	for uses, params := range map[string]map[string]any{
		serveraction.MemoryRecall:               {"query": "release"},
		serveraction.MemoryRemember:             {"scope": "project", "subject": "New fact", "body": "Written in an end user chat"},
		serveraction.MemoryPrepareConsolidation: {"local_date": "2026-12-17"},
		serveraction.MemoryApplyConsolidation:   {},
	} {
		out := d.Dispatch(w.agent(), serveraction.Call{Uses: uses,
			Invocation: serveraction.Invocation{ChatID: "theirs", ThreadID: "theirs-t"}, Params: params})
		require.NotNil(t, out.Err, uses)
		require.Equal(t, serveraction.CodePermissionDenied, out.Err.Code, "%s: %s", uses, out.Err.Message)
		require.Contains(t, out.Err.Message, "an end user's run", uses)
	}
	require.Equal(t, before, w.count(`SELECT count(*) FROM memory_items`))

	out := d.Dispatch(w.agent(), serveraction.Call{Uses: serveraction.MemoryRecall,
		Invocation: serveraction.Invocation{ChatID: "own", ThreadID: "own-t"}, Params: map[string]any{"query": "release"}})
	require.Nil(t, out.Err, "the app's own run is as before")
}

// Nothing is learned from an end user's chat, with or without the app's id on
// it, while the account's other chats are learned from as before.
func TestNothingIsLearnedFromAnEndUsersChat(t *testing.T) {
	w := appAccount(t)
	w.chat("person", "app", "p", "o1", false)
	w.chat("asks", "app", "p", "o1", false)
	w.forEndUser("asks", "eu-b")
	lines := []string{"Please ship it", "Use the staging database", "And tell me when done"}
	w.talk("theirs", lines...)
	w.talk("asks", lines...)
	w.talk("person", lines...)
	w.clock.advance(time.Minute)

	var learned []string
	for _, th := range w.prepare("app").Threads {
		learned = append(learned, th.ChatID)
	}
	require.Equal(t, []string{"person"}, learned)
}

// startedFromEndUserRun records that chat's run was started from an end user's
// run.
func (w *world) startedFromEndUserRun(chat, owner string) {
	w.exec(`INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id, payload)
		VALUES ($1, $2, 'agent.start_run', $1, now(), 'launched', $3, '{"end_user_run": true}')`, w.id(), owner, chat)
}

func TestARunStartedFromAnEndUsersRunHasNoSharedMemory(t *testing.T) {
	w := appAccount(t)
	ctx := w.agent()
	w.chat("started", "app", "p", "o1", false)
	require.Equal(t, appFacts, w.recall(ctx, "app", "started", "release"), "an ordinary chat first")

	w.startedFromEndUserRun("started", "app")
	require.Empty(t, w.recall(ctx, "app", "started", "release"))
	require.Empty(t, w.core("app", "started", "cw-started", nil).Text)
	_, err := w.svc.Remember(ctx, memory.RememberRequest{ActorUserID: "app", ChatID: "started", ThreadID: "started-t",
		Scope: memory.ScopeProject, Kind: memory.KindFact, Subject: "New fact", Body: "Written in a run started from an end user's"})
	require.ErrorIs(t, err, memory.ErrEndUserRun)
}

// Nothing is learned from such a chat.
func TestNothingIsLearnedFromARunStartedFromAnEndUsersRun(t *testing.T) {
	w := newWorld(t)
	w.project("pc", "ada", "", false, "")
	for _, id := range []string{"c-own", "c-started"} {
		w.chat(id, "ada", "pc", "", false)
		w.talk(id, "I prefer table-driven tests always", "Use testkit.Eventually, never sleep", "Keep the diff small")
	}
	w.startedFromEndUserRun("c-started", "ada")

	require.Equal(t, []string{"c-own-t"}, threadIDs(w.prepare("ada")))
}

// A memory read that cannot tell whether the chat has an end user fails, and
// does not quote the database.
func TestAnEndUserCheckThatCannotBeReadDoesNotQuoteTheDatabase(t *testing.T) {
	w := appAccount(t)
	w.chat("c", "app", "p", "o1", false)
	// The check alone reads launch events.
	w.exec(`ALTER TABLE trigger_events RENAME TO trigger_events_away`)

	_, err := w.svc.ScopeFor(w.agent(), memory.ScopeRequest{ActorUserID: "app", ChatID: "c"})

	require.Error(t, err)
	for layer := err; layer != nil; layer = errors.Unwrap(layer) {
		assert.NotContains(t, layer.Error(), "trigger_events")
	}
}
