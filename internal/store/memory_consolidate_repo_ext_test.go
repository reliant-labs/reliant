// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory/memscope"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// memOwnerScope is the consolidation step's scope: one owner's own facts.
func memOwnerScope(actor string) memscope.ReadScope {
	return memOwnScope(actor, func(g *memscope.Grant) { g.OwnedOnly = true })
}

// The consolidation queries read threads and messages, not facts, so they
// cannot be narrowed by the scope predicate: they refuse any scope but one
// owner's, and an unsealed one.
func TestMemoryConsolidationQueriesNeedAnOwnerScope(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now()
	for name, scope := range map[string]memscope.ReadScope{"a chat's": memOwnScope("ada"), "unsealed": {}} {
		_, err := store.ListLearnableMemoryThreads(ctx, env.ORM, scope, store.MemoryLearnableFilter{Cut: now})
		require.Error(t, err, name)
		_, err = store.OldestUnlearnedMemoryActivity(ctx, env.ORM, scope, store.MemoryLearnableFilter{Cut: now})
		require.Error(t, err, name)
		_, err = store.GetMemoryThreadText(ctx, env.ORM, scope, "c", "t", now, 10)
		require.Error(t, err, name)
		_, err = store.MemoryThreadQuotes(ctx, env.ORM, scope, "c", "t", now, "quote")
		require.Error(t, err, name)
		require.Error(t, store.UpsertMemoryEpisode(ctx, env.ORM, scope, &store.MemoryEpisode{OwnerUserID: "ada"}), name)
		require.Error(t, store.RecordMemoryConsolidation(ctx, env.ORM, scope, now, nil, ""), name)
		_, err = store.CountDueMemoryItems(ctx, env.ORM, scope)
		require.Error(t, err, name)
		_, err = store.SweepMemoryNearDuplicates(ctx, env.ORM, scope, now, 0.7, 20)
		require.Error(t, err, name)
	}
	// A thread of a chat the owner does not own is not found (the memory
	// tests' leak matrix covers another person's real chat).
	_, err := store.GetMemoryThreadText(ctx, env.ORM, memOwnerScope("bob"), "ada-chat", "ada-thread", now, 10)
	require.True(t, svcerr.IsNotFound(err), "%v", err)
}

// The near-duplicate sweep flags the owner's near-identical active facts in
// one scope and namespace once, and never another person's.
func TestSweepMemoryNearDuplicates(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	write := func(owner, ns, subject, body string) string {
		t.Helper()
		row, _, err := store.InsertMemoryItem(ctx, env.ORM, memOwnScope(owner), store.MemoryWrite{Item: memFact(owner, ns, subject, body)})
		require.NoError(t, err)
		return row.ID
	}
	a := write("ada", "general", "Database", "The API runs Postgres 16 in production")
	b := write("ada", "general", "Database version", "The API runs Postgres 16 in production today")
	write("ada", "gtm", "Database", "The API runs Postgres 16 in production")
	write("ada", "general", "Lunch", "Tacos on Tuesday")
	write("bob", "general", "Database", "The API runs Postgres 16 in production")

	n, err := store.SweepMemoryNearDuplicates(ctx, env.ORM, memOwnerScope("ada"), time.Now().Add(-time.Hour), 0.7, 20)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_review_flags WHERE kind = 'duplicate'
		AND LEAST(a_id, b_id) = LEAST($1, $2) AND GREATEST(a_id, b_id) = GREATEST($1, $2)`, a, b))
	n, err = store.SweepMemoryNearDuplicates(ctx, env.ORM, memOwnerScope("ada"), time.Now().Add(-time.Hour), 0.7, 20)
	require.NoError(t, err)
	require.Zero(t, n, "a pair is flagged once")

	dup, err := store.FindMemoryNearDuplicate(ctx, env.ORM, ada, a, 0.7)
	require.NoError(t, err)
	require.Equal(t, b, dup)
}
