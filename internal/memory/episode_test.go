// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
)

// toolCall writes one tool call of thread (a thread of chat) and its result,
// ago before the world's clock; failed marks the result an error.
func (w *world) toolCall(chat, thread, name string, input map[string]any, result string, failed bool, ago time.Duration) {
	w.t.Helper()
	cw := thread + "-cw"
	w.exec(`INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1, $2, 1, now())
		ON CONFLICT (id) DO NOTHING`, cw, thread)
	in, err := json.Marshal(input)
	require.NoError(w.t, err)
	at := w.clock.now().Add(-ago)
	call := w.id()
	w.exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		VALUES ($1, $2, $3, $4, $5, 2, $6, $6, $3)`, call, chat, w.seq, thread, cw, at)
	res := w.id()
	w.exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, tool_name, tool_input, tool_call_id, created_at, updated_at)
		VALUES ($1, $2, 0, 2, $3, $4, $5, $6, $6)`, call+"-b", call, name, string(in), call+"-tc", at)
	w.exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		VALUES ($1, $2, $3, $4, $5, 4, $6, $6, $3)`, res, chat, w.seq, thread, cw, at)
	w.exec(`INSERT INTO message_content_blocks (id, message_id, "position", block_type, content, tool_call_id, is_error, created_at, updated_at)
		VALUES ($1, $2, 0, 3, $3, $4, $5, $6, $6)`, res+"-b", res, result, call+"-tc", failed, at)
}

// compact records a compaction summary in chat's thread, before its
// messages.
func (w *world) compact(chat, summary string) {
	w.t.Helper()
	w.say(chat, 3, summary, 2*time.Hour)
	w.exec(`UPDATE context_windows SET compaction_summary_message_id = (
		SELECT b.message_id FROM message_content_blocks b WHERE b.content = $2) WHERE id = $1`, chat+"-cw", summary)
}

func (w *world) episodes(actor, query string) []*memory.Episode {
	w.t.Helper()
	res, err := w.svc.Recall(w.person(), memory.RecallRequest{ActorUserID: actor, Query: query, IncludeEpisodes: true})
	require.NoError(w.t, err)
	return res.Episodes
}

func TestEpisodesComeFromTheBriefsConsolidation(t *testing.T) {
	w := newWorld(t)
	w.orgs.set("oe", "ada", "member")
	w.orgs.set("oe", "bob", "member")
	w.project("pe", "ada", "oe", true, "")
	w.project("pe-bob", "bob", "oe", false, "") // how bob's own surfaces know his org
	w.chat("ce", "ada", "pe", "oe", false)
	w.compact("ce", "The person wants the flaky checkout test fixed before Friday.")
	w.talk("ce", "Fix the flaky checkout test", "Retry the payment mock", "Ship it to staging")
	w.toolCall("ce", "ce-t", "edit", map[string]any{"file_path": "internal/checkout/pay.go"}, "ok", false, 50*time.Minute)
	w.toolCall("ce", "ce-t", "write", map[string]any{"file_path": "internal/checkout/broken.go"}, "denied", true, 49*time.Minute)
	w.toolCall("ce", "ce-t", "shell", map[string]any{"command": "gh pr create --fill"},
		"https://github.com/acme/api/pull/12\n", false, 48*time.Minute)
	w.toolCall("ce", "ce-t", "shell", map[string]any{"command": "cd api && reliant forge env deploy staging"}, "deployed", false, 47*time.Minute)
	// A sub-agent the thread spawned: what it touched is the thread's too.
	w.exec(`INSERT INTO threads (id, chat_id, origin, parent_thread_id, created_at) VALUES ('ce-sub', 'ce', 'spawn', 'ce-t', now())`)
	w.toolCall("ce", "ce-sub", "edit", map[string]any{"file_path": "internal/checkout/pay_test.go"}, "ok", false, 46*time.Minute)

	// Preparing reads only: no episode exists until the brief applies its digest.
	b := w.prepare("ada")
	require.Equal(t, []string{"ce-t"}, threadIDs(b))
	th := b.Threads[0]
	require.False(t, th.EpisodeOnly)
	require.True(t, th.Episode.Compacted, "the digest reuses the compaction summary")
	require.Contains(t, th.Input, "flaky checkout test fixed before Friday")
	require.Equal(t, []memory.EpisodeRef{
		{Kind: memory.RefFile, Ref: "internal/checkout/pay_test.go"},
		{Kind: memory.RefFile, Ref: "internal/checkout/pay.go"},
		{Kind: memory.RefPR, Ref: "https://github.com/acme/api/pull/12"},
		{Kind: memory.RefDeploy, Ref: "staging"},
	}, th.Episode.Refs, "a failed write touched nothing")
	require.Zero(t, w.count(`SELECT count(*) FROM memory_episodes`))
	require.Empty(t, w.episodes("ada", "checkout"))

	req := memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
		ThreadID: "ce-t",
		Episode: memory.EpisodeDigest{
			Title: "Flaky checkout test", Goal: "Fix the flaky checkout test", Summary: "Retried the payment mock and deployed to staging.",
			Outcome: "partial", OpenEnds: []string{"  Promote to prod  ", ""},
			Refs: []any{"https://github.com/acme/api/pull/12", "https://github.com/acme/api/issues/3",
				map[string]any{"kind": "pr", "ref": "not a link"}, 42.0},
		},
	}}}
	rep := w.apply("ada", req)
	require.Equal(t, 1, rep.Episodes)

	got := w.episodes("ada", "checkout")
	require.Len(t, got, 1)
	e := got[0]
	require.NotEmpty(t, e.ID)
	require.Equal(t, "ce", e.ChatID, "the chat that opens it")
	require.Equal(t, "ce-t", e.ThreadID)
	require.Equal(t, "Fix the flaky checkout test", e.Goal)
	require.Equal(t, "partial", e.Outcome)
	require.Equal(t, []string{"Promote to prod"}, e.OpenEnds)
	require.Equal(t, []memory.EpisodeRef{
		{Kind: memory.RefFile, Ref: "internal/checkout/pay_test.go"},
		{Kind: memory.RefFile, Ref: "internal/checkout/pay.go"},
		{Kind: memory.RefPR, Ref: "https://github.com/acme/api/pull/12"},
		{Kind: memory.RefDeploy, Ref: "staging"},
		{Kind: memory.RefIssue, Ref: "https://github.com/acme/api/issues/3"},
		{Kind: memory.RefOther, Ref: "not a link"},
	}, e.Refs, "the thread's own refs first; a model's link is kinded by its shape")
	res, err := w.svc.Recall(w.person(), memory.RecallRequest{ActorUserID: "ada", Query: "checkout"})
	require.NoError(t, err)
	require.Empty(t, res.Episodes, "only with include_episodes")

	// Idempotent: the same brief applied again writes nothing, and the next
	// brief does not offer the thread again.
	again := w.apply("ada", req)
	require.Zero(t, again.Episodes)
	require.Equal(t, 1, w.count(`SELECT count(*) FROM memory_episodes`))
	require.Empty(t, threadIDs(w.prepare("ada")))

	// Exactly as visible as its chat: private to ada, then her org's once shared.
	require.Empty(t, w.episodes("bob", "checkout"))
	w.share("ce")
	shared := w.episodes("bob", "checkout")
	require.Len(t, shared, 1)
	require.Equal(t, e.ID, shared[0].ID)
	w.orgs.set("oe", "bob", "")
	require.Empty(t, w.episodes("bob", "checkout"), "a person who left the org no longer sees it")
}

func TestEpisodeReferencesPruneExcludedSubtrees(t *testing.T) {
	w := newWorld(t)
	w.project("pp", "ada", "", false, "")
	w.chat("cp", "ada", "pp", "", false)
	w.talk("cp", "Fix checkout", "Check the payment mock", "Ship the fix")
	w.toolCall("cp", "cp-t", "edit", map[string]any{"file_path": "checkout.go"}, "ok", false, time.Hour)
	w.exec(`INSERT INTO threads (id, chat_id, origin, parent_thread_id, exclude_ambient_memory, created_at)
		VALUES ('cp-excluded', 'cp', 'spawn', 'cp-t', true, now()),
		       ('cp-grandchild', 'cp', 'spawn', 'cp-excluded', false, now()),
		       ('cp-sibling', 'cp', 'spawn', 'cp-t', false, now())`)
	for _, thread := range []string{"cp-excluded", "cp-grandchild"} {
		w.toolCall("cp", thread, "edit", map[string]any{"file_path": thread + ".go"}, "ok", false, 50*time.Minute)
		w.toolCall("cp", thread, "shell", map[string]any{"command": "reliant forge env deploy " + thread},
			"https://github.com/acme/"+thread+"/pull/99", false, 49*time.Minute)
		// PRs in plain messages must be pruned too, not just tool results.
		w.exec(`INSERT INTO message_content_blocks (id, message_id, position, block_type, content, created_at, updated_at)
			SELECT $1, id, 1, 1, $2, created_at, updated_at FROM messages WHERE thread_id = $3 ORDER BY seq LIMIT 1`,
			thread+"-pr", "https://github.com/acme/"+thread+"/pull/100", thread)
	}
	w.toolCall("cp", "cp-sibling", "edit", map[string]any{"file_path": "checkout_test.go"}, "ok", false, 45*time.Minute)

	b := w.prepare("ada")
	require.Equal(t, []string{"cp-t"}, threadIDs(b))
	want := []memory.EpisodeRef{
		{Kind: memory.RefFile, Ref: "checkout_test.go"},
		{Kind: memory.RefFile, Ref: "checkout.go"},
	}
	require.Equal(t, want, b.Threads[0].Episode.Refs)
	prepared, err := json.Marshal(b.Threads[0])
	require.NoError(t, err)
	for _, excluded := range []string{"cp-excluded", "cp-grandchild"} {
		require.NotContains(t, string(prepared), excluded, "excluded refs must not reach the model")
	}

	rep := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
		ThreadID: "cp-t", Episode: memory.EpisodeDigest{Title: "Checkout fix", Summary: "Fixed checkout", Outcome: "done"},
	}}})
	require.Equal(t, 1, rep.Episodes)
	got := w.episodes("ada", "checkout")
	require.Len(t, got, 1)
	require.Equal(t, want, got[0].Refs, "Apply must also prune excluded subtrees when recollecting refs")
	var stored string
	require.NoError(t, w.env.SQL.QueryRow(`SELECT refs::text FROM memory_episodes WHERE thread_id = 'cp-t'`).Scan(&stored))
	for _, excluded := range []string{"cp-excluded", "cp-grandchild"} {
		require.NotContains(t, stored, excluded)
	}
}

// fill adds n empty messages to thread, ago in the past, after every message
// already written.
func (w *world) fill(chat, thread string, n int, ago time.Duration) {
	w.t.Helper()
	w.exec(`INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		SELECT $2 || '-fill-' || s, $1, s, $2, $2 || '-cw', 2, $3, $3, s FROM generate_series($4::int + 1, $4::int + $5::int) s`,
		chat, thread, w.clock.now().Add(-ago), w.seq, n)
	w.seq += n
}

// Refs come from a thread's newest messages: a long thread is not read whole.
func TestEpisodeReferencesComeFromTheNewestMessages(t *testing.T) {
	w := newWorld(t)
	w.project("pl", "ada", "", false, "")
	w.chat("cl", "ada", "pl", "", false)
	w.talk("cl", "Fix checkout", "Check the payment mock", "Ship the fix")
	w.toolCall("cl", "cl-t", "edit", map[string]any{"file_path": "old.go"}, "https://github.com/acme/api/pull/1", false, 5*time.Hour)
	w.fill("cl", "cl-t", 1000, 4*time.Hour)
	w.toolCall("cl", "cl-t", "edit", map[string]any{"file_path": "new.go"}, "https://github.com/acme/api/pull/2", false, 3*time.Hour)

	b := w.prepare("ada")
	require.Equal(t, []string{"cl-t"}, threadIDs(b))
	require.Equal(t, []memory.EpisodeRef{
		{Kind: memory.RefFile, Ref: "new.go"},
		{Kind: memory.RefPR, Ref: "https://github.com/acme/api/pull/2"},
	}, b.Threads[0].Episode.Refs)
}

func TestEpisodeReferencesSurvivePostCutMessages(t *testing.T) {
	for _, writes := range []string{"parent", "subagent", "both"} {
		t.Run(writes, func(t *testing.T) {
			w := newWorld(t)
			w.clock.t = time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
			w.project("pc", "ada", "", false, "")
			w.chat("cc", "ada", "pc", "", false)
			w.talk("cc", "Fix checkout", "Check the payment mock", "Ship the fix")
			w.exec(`INSERT INTO threads (id, chat_id, origin, parent_thread_id, created_at)
				VALUES ('cc-sub', 'cc', 'spawn', 'cc-t', now())`)
			w.toolCall("cc", "cc-t", "edit", map[string]any{"file_path": "checkout.go"}, "ok", false, time.Hour)
			w.toolCall("cc", "cc-sub", "edit", map[string]any{"file_path": "checkout_test.go"},
				"https://github.com/acme/api/pull/12", false, 30*time.Minute)
			b := w.prepare("ada")
			require.Equal(t, []string{"cc-t"}, threadIDs(b))
			want := []memory.EpisodeRef{
				{Kind: memory.RefFile, Ref: "checkout_test.go"},
				{Kind: memory.RefFile, Ref: "checkout.go"},
				{Kind: memory.RefPR, Ref: "https://github.com/acme/api/pull/12"},
			}
			require.Equal(t, want, b.Threads[0].Episode.Refs)
			w.clock.advance(time.Hour)
			if writes != "subagent" {
				w.fill("cc", "cc-t", 1001, 0)
			}
			if writes != "parent" {
				w.fill("cc", "cc-sub", 1001, 0)
			}
			w.toolCall("cc", "cc-sub", "edit", map[string]any{"file_path": "post-cut.go"},
				"https://github.com/acme/api/pull/13", false, 0)
			rep := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
				ThreadID: "cc-t", Episode: memory.EpisodeDigest{Title: "Checkout fix", Summary: "Fixed checkout", Outcome: "done"},
			}}})
			require.Equal(t, 1, rep.Episodes)
			got := w.episodes("ada", "checkout")
			require.Len(t, got, 1)
			require.Equal(t, want, got[0].Refs)
		})
	}
}

// The newest messages are taken across a thread and its sub-agents by time,
// whichever thread holds them.
func TestEpisodeReferencesOfInterleavedThreads(t *testing.T) {
	w := newWorld(t)
	w.project("pi", "ada", "", false, "")
	w.chat("ci", "ada", "pi", "", false)
	w.talk("ci", "Fix checkout", "Check the payment mock", "Ship the fix")
	w.exec(`INSERT INTO threads (id, chat_id, origin, parent_thread_id, created_at) VALUES ('ci-sub', 'ci', 'spawn', 'ci-t', now())`)
	edit := func(thread, file string, ago time.Duration) {
		w.toolCall("ci", thread, "edit", map[string]any{"file_path": file}, "ok", false, ago)
	}
	edit("ci-t", "main-old.go", 9*time.Hour)
	edit("ci-sub", "sub-old.go", 8*time.Hour)
	// 600 each: neither thread reaches the bound of 1000 alone, both do together.
	w.fill("ci", "ci-t", 600, 7*time.Hour)
	w.fill("ci", "ci-sub", 600, 6*time.Hour)
	edit("ci-t", "main-1.go", 5*time.Hour)
	edit("ci-sub", "sub-1.go", 4*time.Hour)
	edit("ci-t", "main-2.go", 3*time.Hour)
	edit("ci-sub", "sub-2.go", 2*time.Hour)

	b := w.prepare("ada")
	require.Equal(t, []string{"ci-t"}, threadIDs(b))
	require.Equal(t, []memory.EpisodeRef{
		{Kind: memory.RefFile, Ref: "sub-2.go"},
		{Kind: memory.RefFile, Ref: "main-2.go"},
		{Kind: memory.RefFile, Ref: "sub-1.go"},
		{Kind: memory.RefFile, Ref: "main-1.go"},
	}, b.Threads[0].Episode.Refs)
}

// A message whose seq and time disagree is ordered by its time, and seqs that
// are missing change nothing.
func TestEpisodeReferencesFollowTimeNotSeq(t *testing.T) {
	w := newWorld(t)
	w.project("pg", "ada", "", false, "")
	w.chat("cg", "ada", "pg", "", false)
	w.talk("cg", "Fix checkout", "Check the payment mock", "Ship the fix")
	edit := func(file string, ago time.Duration) {
		w.toolCall("cg", "cg-t", "edit", map[string]any{"file_path": file}, "ok", false, ago)
	}
	edit("second.go", 2*time.Hour)
	edit("first.go", 3*time.Hour) // saved later, with the earlier time
	w.seq += 5000
	edit("third.go", 90*time.Minute)

	b := w.prepare("ada")
	require.Equal(t, []string{"cg-t"}, threadIDs(b))
	require.Equal(t, []memory.EpisodeRef{
		{Kind: memory.RefFile, Ref: "third.go"},
		{Kind: memory.RefFile, Ref: "second.go"},
		{Kind: memory.RefFile, Ref: "first.go"},
	}, b.Threads[0].Episode.Refs)
}

func TestShortChatsGetAnEpisodeOnly(t *testing.T) {
	w := newWorld(t)
	w.project("ps", "ada", "", false, "")
	w.chat("cs-work", "ada", "ps", "", false)
	w.say("cs-work", 1, "Bump the Go version to 1.27", time.Hour)
	w.toolCall("cs-work", "cs-work-t", "edit", map[string]any{"file_path": "go.mod"}, "ok", false, 55*time.Minute)
	w.say("cs-work", 2, "Done: go.mod is on 1.27", 50*time.Minute)
	w.chat("cs-chat", "ada", "ps", "", false)
	w.talk("cs-chat", "hi", "thanks")

	b := w.prepare("ada")
	require.Equal(t, []string{"cs-work-t"}, threadIDs(b), "a short chat that touched nothing is not worth a model call")
	th := b.Threads[0]
	require.True(t, th.EpisodeOnly)
	require.Empty(t, th.Neighbours)
	require.Equal(t, []memory.EpisodeRef{{Kind: memory.RefFile, Ref: "go.mod"}}, th.Episode.Refs)

	rep := w.apply("ada", memory.ApplyConsolidationRequest{BatchID: b.BatchID, Results: []memory.ThreadResult{{
		ThreadID: "cs-work-t", Episode: memory.EpisodeDigest{Title: "Go 1.27", Summary: "Bumped go.mod to Go 1.27.", Outcome: "done"},
		Decisions: []memory.CandidateDecision{add(memory.KindFact, "Go version", "The repo is on Go 1.27", "Bump the Go version to 1.27")},
	}}})
	require.Equal(t, 1, rep.Episodes)
	require.Equal(t, 1, rep.Dropped, "nothing is learned from a chat this short")
	require.Zero(t, rep.Added)
	require.Zero(t, w.count(`SELECT count(*) FROM memory_items`))
	require.Len(t, w.episodes("ada", "bumped"), 1)
}

// Only the brief's consolidation step writes episodes: no other production
// code creates or changes a memory_episodes row.
func TestOnlyConsolidationWritesEpisodes(t *testing.T) {
	writes := regexp.MustCompile(`(?i)(INSERT\s+INTO|UPDATE)\s+memory_episodes\b|\b(Upsert|Create|Update)MemoryEpisode`)
	var writers []string
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		switch {
		case d.IsDir():
			if path == filepath.Join("..", "store") { // where the queries are defined
				return filepath.SkipDir
			}
			return nil
		case !strings.HasSuffix(name, ".go"), strings.HasSuffix(name, "_test.go"), strings.HasSuffix(name, "_gen.go"):
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if writes.Match(src) {
			writers = append(writers, filepath.ToSlash(path))
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, []string{"../memory/consolidate.go"}, writers)
}
