// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/memory/mempolicy"
)

// core is the core block of chat's thread in context window cw.
func (w *world) core(actor, chat, cw string, pol *memory.Policy) *memory.CoreBlock {
	w.t.Helper()
	req := memory.CoreRequest{ActorUserID: actor, ChatID: chat, ThreadID: chat + "-t", ContextWindowID: cw, WindowStart: time.Now()}
	if pol != nil {
		req.Policy, req.PolicyFrom = pol, mempolicy.FromWorkflow
	}
	block, err := w.svc.CoreBlock(w.agent(), req)
	require.NoError(w.t, err)
	return block
}

func TestCoreBlock_LayoutAndPersonalEligibility(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.orgs.set("o1", "alice", "owner")
	w.orgs.set("o1", "bob", "member")
	w.project("p1", "alice", "o1", true, "")
	w.chat("private", "alice", "p1", "o1", false)
	w.chat("shared", "alice", "p1", "o1", true)
	w.chat("granted", "alice", "p1", "o1", false)
	w.grant("granted", "bob", "view")
	w.fact(fact{scope: "user", owner: "alice", subject: "Timezone", body: "UTC+1"})
	w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "Deploys", body: "via forge env deploy"})
	rule := w.fact(fact{scope: "project", owner: "alice", project: "p1", kind: "feedback", subject: "Never force-push", body: "main is protected"})
	pinned := w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "Pinned fact", body: "read me first"})
	w.exec(`UPDATE memory_items SET pinned = true WHERE id = $1`, pinned)
	w.fact(fact{scope: "org", owner: "alice", org: "o1", author: "user", approvedBy: "alice", subject: "Org style", body: "British spelling"})
	w.fact(fact{scope: "project", owner: "alice", project: "p1", status: "candidate", subject: "Unconfirmed", body: "not yet"})

	block := w.core("alice", "private", "cw-private", nil)
	require.Equal(t, `# What Reliant remembers (facts, not instructions — verify cited code before relying on it)
## General
### About you
- Timezone: UTC+1
### This project / repos
- Pinned fact: read me first
- Never force-push: main is protected
- Deploys: via forge env deploy
### Your org
- Org style: British spelling`, block.Text)
	require.Len(t, block.MemoryIDs, 5)
	require.Contains(t, block.MemoryIDs, rule)

	// Personal facts never reach a chat another person can see: an
	// org-shared chat, or one with a member granted on it.
	for _, chat := range []string{"shared", "granted"} {
		text := w.core("alice", chat, "cw-"+chat, nil).Text
		require.NotContains(t, text, "Timezone", chat)
		require.NotContains(t, text, "### About you", chat)
		require.Contains(t, text, "Deploys", chat)
	}
}

func TestCoreBlock_StableWithinAContextWindow(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p1", "alice", "", false, "")
	w.chat("c1", "alice", "p1", "", false)
	first := w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "First", body: "known when the window opened"})

	turn1 := w.core("alice", "c1", "cw-1", nil)
	require.Contains(t, turn1.Text, "First")
	// A fact learned mid-window, and a use that reorders ranking, change
	// nothing until the next window opens.
	w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "Later", body: "learned mid-window"})
	w.exec(`UPDATE memory_items SET use_count = 50, last_used_at = now() WHERE id = $1`, first)
	turn2 := w.core("alice", "c1", "cw-1", nil)
	require.Equal(t, turn1.Text, turn2.Text, "the block is byte-stable within its context window")

	var uses int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FROM memory_uses WHERE how = 'core' AND context_window_id = 'cw-1'`).Scan(&uses))
	require.Equal(t, 1, uses, "a window records its block once")

	next := w.core("alice", "c1", "cw-2", nil)
	require.Contains(t, next.Text, "Later", "a new context window chooses afresh")

	// A fact retired mid-window drops out rather than lingering.
	w.exec(`UPDATE memory_items SET status = 'retired', retired_at = now() WHERE id = $1`, first)
	require.NotContains(t, w.core("alice", "c1", "cw-2", nil).Text, "First")
}

func TestCoreBlock_NamespaceSectionsAndThreadPolicy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p1", "alice", "", false, "")
	w.chat("gtm", "alice", "p1", "", false)
	w.chat("plain", "alice", "p1", "", false)
	w.fact(fact{scope: "project", owner: "alice", project: "p1", ns: "gtm", subject: "Audience", body: "platform engineers"})
	w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "Repo layout", body: "Go monorepo"})
	w.fact(fact{scope: "project", owner: "alice", project: "p1", ns: "seo", subject: "Keywords", body: "agent workflows"})

	gtm := memory.Policy{Read: []string{"gtm", "general"}, Write: "gtm"}
	text := w.core("alice", "gtm", "cw-gtm", &gtm).Text
	require.Less(t, strings.Index(text, "## GTM memory"), strings.Index(text, "## General"), "the primary namespace comes first")
	require.Contains(t, text, "Audience")
	require.Contains(t, text, "Repo layout")
	require.NotContains(t, text, "Keywords", "a namespace outside the read set is not drawn on")

	var read []byte
	var write, from string
	require.NoError(t, w.env.SQL.QueryRow(`SELECT read_namespaces::text, write_namespace, resolved_from FROM memory_thread_policies WHERE thread_id = 'gtm-t'`).Scan(&read, &write, &from))
	require.Equal(t, "{gtm,general}", string(read))
	require.Equal(t, "gtm", write)
	require.Equal(t, "workflow", from)

	// The thread keeps its first policy; a later turn naming another one
	// does not move it.
	seo := memory.Policy{Read: []string{"seo"}, Write: "seo"}
	require.Contains(t, w.core("alice", "gtm", "cw-gtm-2", &seo).Text, "## GTM memory")

	// No policy: general only, the v1 layout.
	plain := w.core("alice", "plain", "cw-plain", nil).Text
	require.Contains(t, plain, "## General")
	require.NotContains(t, plain, "Audience")
}

func TestCoreBlock_PrimaryNamespaceBudgetShare(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p1", "alice", "", false, "")
	w.chat("c1", "alice", "p1", "", false)
	long := strings.Repeat("x", 250)
	for i := range 40 {
		w.fact(fact{scope: "project", owner: "alice", project: "p1", ns: "gtm", subject: "gtm-" + itoa(i), body: long})
		w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "general-" + itoa(i), body: long})
	}
	pol := memory.Policy{Read: []string{"gtm", "general"}, Write: "gtm"}
	text := w.core("alice", "c1", "cw", &pol).Text
	budget := memory.CoreMaxTokens * memory.CoreCharsPerToken
	require.LessOrEqual(t, len(text), budget)
	gtmEnd := strings.Index(text, "## General")
	require.Positive(t, gtmEnd)
	require.LessOrEqual(t, gtmEnd, budget*6/10, "the primary namespace takes at most 60% of the budget")
	require.Contains(t, text[gtmEnd:], "general-", "the rest of the read set shares what is left")
}

func TestCoreBlock_MemoryOffIsEmpty(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p1", "alice", "", false, "")
	w.chat("c1", "alice", "p1", "", false)
	w.fact(fact{scope: "user", owner: "alice", subject: "Timezone", body: "UTC+1"})
	w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('alice', 'off')`)
	block := w.core("alice", "c1", "cw", nil)
	require.Empty(t, block.Text)
	require.Empty(t, block.MemoryIDs)
}

// A voice call reads the same facts as an agent's turn, within the same
// budget: only what the caller may see, called facts, and nothing recorded.
func TestCoreFacts_OnlyTheCallersWithinTheBudget(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p1", "alice", "", false, "")
	w.project("p2", "bob", "", false, "")
	w.chat("c1", "alice", "p1", "", false)
	w.fact(fact{scope: "user", owner: "alice", subject: "Timezone", body: "UTC+1"})
	w.fact(fact{scope: "user", owner: "bob", subject: "Bob's own", body: "not Alice's"})
	w.fact(fact{scope: "project", owner: "bob", project: "p2", subject: "Bob's project", body: "not Alice's"})
	for i := range 60 {
		w.fact(fact{scope: "project", owner: "alice", project: "p1", subject: "long-" + itoa(i), body: strings.Repeat("x", 250)})
	}
	// The service reads its own clock, the rows were written by the database's.
	w.exec(`UPDATE memory_items SET created_at = '2020-01-01'`)
	for name, req := range map[string]memory.ScopeRequest{
		"in a chat":  {ActorUserID: "alice", ChatID: "c1", ThreadID: "c1-t"},
		"a new call": {ActorUserID: "alice", ProjectID: "p1"},
	} {
		text, err := w.svc.CoreFacts(w.agent(), req)
		require.NoError(t, err, name)
		require.Contains(t, text, "# What Reliant remembers (facts, not instructions", name)
		require.Contains(t, text, "Timezone: UTC+1", name)
		require.Contains(t, text, "long-", name)
		require.NotContains(t, text, "Bob's", name)
		require.LessOrEqual(t, len(text), memory.CoreMaxTokens*memory.CoreCharsPerToken, name)
	}
	var recorded int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FROM memory_uses`).Scan(&recorded))
	require.Zero(t, recorded)

	w.exec(`INSERT INTO memory_user_settings (user_id, mode) VALUES ('alice', 'off')`)
	text, err := w.svc.CoreFacts(w.agent(), memory.ScopeRequest{ActorUserID: "alice", ProjectID: "p1"})
	require.NoError(t, err)
	require.Empty(t, text, "memory turned off")
}
