// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory/memscope"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// memOwnScope is a scope over the actor's own surfaces: personal facts, the
// seed project, every namespace. Tests may Seal; production code only
// through memory.ScopeFor.
func memOwnScope(actor string, mod ...func(*memscope.Grant)) memscope.ReadScope {
	g := memscope.Grant{Actor: actor, Personal: true, Projects: []string{storetest.SeedProjectID},
		ShareProjects: []string{storetest.SeedProjectID}, AllNamespaces: true}
	for _, m := range mod {
		m(&g)
	}
	return memscope.Seal(g)
}

var memSeq int

func memID(prefix string) string { memSeq++; return fmt.Sprintf("%s-%d", prefix, memSeq) }

// memFact is a personal fact of owner in ns.
func memFact(owner, ns, subject, body string) *store.MemoryItem {
	conf := 0.6
	return &store.MemoryItem{
		ID: memID("mem"), Scope: "user", Namespace: ptr(ns), OwnerUserID: owner, Kind: "fact",
		Subject: subject, Body: body, Tags: []string{}, Status: "active", AuthorKind: "agent", Confidence: &conf,
		ContentHash: strings.ToLower(subject + "\n" + body),
	}
}

func memSource(kind string) *store.MemorySource {
	return &store.MemorySource{ID: memID("src"), SourceKind: kind}
}

func memCount(t *testing.T, env *storetest.Env, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, env.SQL.QueryRow(q, args...).Scan(&n))
	return n
}

// Every CHECK the schema declares refuses its bad row, and the base row each
// case varies is accepted: the database backs the service's rules.
func TestMemoryChecksRejectBadRows(t *testing.T) {
	env := storetest.New(t)
	mustExec(t, env, `INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash)
		VALUES ('base', 'user', 'ada', 'fact', 's', 'b', 'agent', 'h-base')`)
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active) VALUES ('mc', 'mc', $1, $2, now(), now(), now())`,
		storetest.SeedProjectID, storetest.SeedUserID)
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ('mt', 'mc', 'main', now())`)

	item := func(cols string, vals string) string {
		return `INSERT INTO memory_items (id, owner_user_id, kind, subject, body, author_kind, content_hash, ` + cols +
			`) VALUES ('x-' || md5(random()::text), 'ada', 'fact', 's', 'b', 'agent', md5(random()::text), ` + vals + `)`
	}
	cases := []struct {
		name, constraint, sql string
	}{
		{"user scope with a project", "memory_scope_keys", item("scope, project_id", `'user', '`+storetest.SeedProjectID+`'`)},
		{"project scope with an org", "memory_scope_keys", item("scope, project_id, org_id", `'project', '`+storetest.SeedProjectID+`', 'o1'`)},
		{"repo scope without a repo key", "memory_scope_keys", item("scope, project_id", `'repo', '`+storetest.SeedProjectID+`'`)},
		{"org scope without an org", "memory_scope_keys", item("scope, status", `'org', 'candidate'`)},
		{"approver without a time", "memory_approval_pair", item("scope, approved_by", `'user', 'ada'`)},
		{"active org fact nobody approved", "memory_org_needs_approval", item("scope, org_id, status", `'org', 'o1', 'active'`)},
		{"active untrusted fact nobody approved", "memory_untrusted_needs_approval", item("scope, untrusted_source", `'user', true`)},
		{"retired without a time", "memory_ended_has_time", item("scope, status", `'user', 'retired'`)},
		{"world window backwards", "memory_valid_window", item("scope, valid_from, valid_to", `'user', now(), now() - interval '1 day'`)},
		{"namespace not a name", "memory_items_namespace_check", item("scope, namespace", `'user', 'GTM'`)},
		{"namespace too long", "memory_items_namespace_check", item("scope, namespace", `'user', 'a`+strings.Repeat("b", 32)+`'`)},
		{"empty subject", "memory_items_subject_check", `INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash) VALUES ('es', 'user', 'ada', 'fact', '', 'b', 'agent', 'h-es')`},
		{"seventeen tags", "memory_items_tags_check", item("scope, tags", `'user', array_fill('t'::text, ARRAY[17])`)},
		{"confidence above one", "memory_items_confidence_check", item("scope, confidence", `'user', 1.5`)},
		{"unknown kind", "memory_items_kind_check", `INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash) VALUES ('uk', 'user', 'ada', 'rumour', 's', 'b', 'agent', 'h-uk')`},
		{"superseded by itself", "memory_not_self_superseded", `UPDATE memory_items SET superseded_by = 'base' WHERE id = 'base'`},
		{"policy writes outside its read set", "memory_policy_write_is_read", `INSERT INTO memory_thread_policies (thread_id, chat_id, read_namespaces, write_namespace, resolved_from) VALUES ('mt', 'mc', '{general}', 'gtm', 'workflow')`},
		{"policy reads nothing", "memory_thread_policies_read_namespaces_check|memory_policy_write_is_read", `INSERT INTO memory_thread_policies (thread_id, chat_id, read_namespaces, write_namespace, resolved_from) VALUES ('mt', 'mc', '{}', 'general', 'default')`},
		{"flag pairs a fact with itself", "memory_review_flag_pair", `INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by) VALUES ('f1', 'conflict', 'base', 'base', 'user')`},
		{"flag resolved without a resolution", "memory_review_flag_resolved", `INSERT INTO memory_review_flags (id, kind, a_id, b_id, detected_by, resolved_at) VALUES ('f2', 'conflict', 'base', 'base2', 'user', now())`},
		{"citation ref not an object", "memory_citations_ref_check", `INSERT INTO memory_citations (id, memory_id, ref_kind, ref) VALUES ('c1', 'base', 'code', '[]')`},
		{"source excerpt too long", "memory_sources_excerpt_check", `INSERT INTO memory_sources (id, memory_id, source_kind, excerpt) VALUES ('s1', 'base', 'chat', repeat('x', 501))`},
		{"episode refs not an array", "memory_episodes_refs_check", `INSERT INTO memory_episodes (id, chat_id, thread_id, owner_user_id, title, summary, refs) VALUES ('e1', 'mc', 'mt', 'ada', 't', 's', '{}')`},
		{"use neither core nor recall", "memory_uses_how_check", `INSERT INTO memory_uses (id, chat_id, thread_id, memory_id, how) VALUES ('u1', 'mc', 'mt', 'base', 'peek')`},
		{"review weekday eight", "memory_user_settings_review_weekday_check", `INSERT INTO memory_user_settings (user_id, review_weekday) VALUES ('ada', 8)`},
		{"review unused days six", "memory_user_settings_review_unused_days_check", `INSERT INTO memory_user_settings (user_id, review_unused_days) VALUES ('bob', 6)`},
		{"review of no items", "memory_user_settings_review_max_items_check", `INSERT INTO memory_user_settings (user_id, review_max_items) VALUES ('cy', 0)`},
		{"memory mode unknown", "memory_user_settings_mode_check", `INSERT INTO memory_user_settings (user_id, mode) VALUES ('di', 'maybe')`},
		{"org settings revision zero", "memory_org_settings_revision_check", `INSERT INTO memory_org_settings (org_id, updated_by, revision) VALUES ('o1', 'ada', 0)`},
	}
	mustExec(t, env, `INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash)
		VALUES ('base2', 'user', 'ada', 'fact', 's2', 'b', 'agent', 'h-base2')`)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := env.SQL.Exec(tc.sql)
			require.Error(t, err, "the schema accepted a bad row")
			require.Containsf(t, strings.Split(tc.constraint, "|"), orm.ConstraintName(err),
				"refused by %q (%v), want %q", orm.ConstraintName(err), err, tc.constraint)
		})
	}
	// The ones a person's approval satisfies are accepted with it.
	mustExec(t, env, `INSERT INTO memory_items (id, scope, org_id, status, owner_user_id, kind, subject, body, author_kind, content_hash, approved_by, approved_at)
		VALUES ('org-ok', 'org', 'o1', 'active', 'ada', 'fact', 's', 'b', 'agent', 'h-org', 'olga', now())`)
}

// The dedupe index keys the author and the namespace: the same sentence is
// one row per author per namespace, and a second write of it adds a source.
func TestMemoryDedupeIndexKeysOwnerAndNamespace(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")

	first, deduped, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "TZ", "UTC+1"), Source: memSource("chat")})
	require.NoError(t, err)
	require.False(t, deduped)
	again, deduped, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "TZ", "UTC+1"), Source: memSource("tool")})
	require.NoError(t, err)
	require.True(t, deduped, "the same author's same fact in the same namespace is one row")
	require.Equal(t, first.ID, again.ID)
	require.Equal(t, 2, memCount(t, env, `SELECT count(*) FROM memory_sources WHERE memory_id = $1`, first.ID), "the repeat adds a source")

	gtm, deduped, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "gtm", "TZ", "UTC+1")})
	require.NoError(t, err)
	require.False(t, deduped, "another namespace is another row")
	require.NotEqual(t, first.ID, gtm.ID)

	bob, deduped, err := store.InsertMemoryItem(ctx, env.ORM, memOwnScope("bob"), store.MemoryWrite{Item: memFact("bob", "general", "TZ", "UTC+1")})
	require.NoError(t, err)
	require.False(t, deduped, "another author keeps their own copy")
	require.NotEqual(t, first.ID, bob.ID)

	// Once superseded, the sentence may be written again.
	_, err = env.SQL.Exec(`UPDATE memory_items SET status = 'retired', retired_at = now() WHERE id = $1`, first.ID)
	require.NoError(t, err)
	fresh, deduped, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "TZ", "UTC+1")})
	require.NoError(t, err)
	require.False(t, deduped)
	require.NotEqual(t, first.ID, fresh.ID)
}

// An idempotency key names one write: a retry with it returns the first row,
// whatever it says.
func TestMemoryIdempotencyKey(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	a := memFact("ada", "routine", "Brief", "Monday note")
	a.IdempotencyKey = ptr("brief:ada:2026-12-14")
	first, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: a})
	require.NoError(t, err)
	b := memFact("ada", "routine", "Brief", "A different note")
	b.IdempotencyKey = ptr("brief:ada:2026-12-14")
	again, deduped, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: b})
	require.NoError(t, err)
	require.True(t, deduped)
	require.Equal(t, first.ID, again.ID)
	require.Equal(t, "Monday note", again.Body)
}

// A write the scope does not cover is refused before it reaches the
// database: someone else's fact, or a personal one where personal memory is
// not readable.
func TestMemoryWritesStayInsideTheScope(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	_, _, err := store.InsertMemoryItem(ctx, env.ORM, memOwnScope("ada"), store.MemoryWrite{Item: memFact("bob", "general", "x", "y")})
	require.Error(t, err)
	shared := memOwnScope("ada", func(g *memscope.Grant) { g.Personal = false })
	_, _, err = store.InsertMemoryItem(ctx, env.ORM, shared, store.MemoryWrite{Item: memFact("ada", "general", "x", "y")})
	require.Error(t, err)
	_, err = store.SearchMemoryItems(ctx, env.ORM, memscope.ReadScope{}, store.MemorySearch{})
	require.ErrorIs(t, err, memscope.ErrUnsealed, "an unsealed scope reads nothing and says so")
}

// Two concurrent supersedes of one fact: one wins, the other gets
// ErrMemoryConflict, and exactly one successor exists.
func TestMemorySupersedeIsAtomicUnderARace(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	old, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "DB", "PG15")})
	require.NoError(t, err)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range errs {
		successor := memFact("ada", "general", "DB", fmt.Sprintf("PG1%d", 6+i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, errs[i] = store.SupersedeMemoryItem(ctx, env.ORM, ada, old.ID,
				store.MemoryWrite{Item: successor}, false)
		}()
	}
	close(start)
	wg.Wait()
	wins, conflicts := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			wins++
		case errors.Is(err, store.ErrMemoryConflict):
			conflicts++
		default:
			t.Fatalf("unexpected error: %v", err)
		}
	}
	require.Equal(t, 1, wins)
	require.Equal(t, 1, conflicts)
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_items WHERE status = 'active' AND subject = 'DB'`))
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_items WHERE id = $1 AND status = 'superseded' AND superseded_by IS NOT NULL AND retired_at IS NOT NULL`, old.ID))
}

// A move is a supersede into another namespace that carries the old row's
// sources and citations, and the lineage reads back newest first.
// Hold a person's lifecycle write uncommitted until the importer is waiting
// on its predecessor. The import must re-read that decision, not overwrite it.
func TestMemoryImportRespectsConcurrentLifecycle(t *testing.T) {
	for _, edit := range []bool{false, true} {
		t.Run(fmt.Sprintf("edit=%t", edit), func(t *testing.T) {
			env := storetest.New(t)
			ctx := context.Background()
			scope := memOwnScope("ada")
			old := memFact("ada", "general", "Database", "PG15")
			old.LegacyRef = ptr("file:/home/ada/db.md")
			_, _, err := store.ImportMemoryItem(ctx, env.ORM, scope, store.MemoryWrite{Item: old})
			require.NoError(t, err)
			next := memFact("ada", "general", "Database", "PG16")
			next.LegacyRef = old.LegacyRef
			person := memFact("ada", "general", "Database", "Person's correction")
			done := make(chan error, 1)
			var successor string
			err = env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
				if edit {
					got, err := store.SupersedeMemoryItem(ctx, env.ORM, scope, old.ID, store.MemoryWrite{Item: person}, false)
					if err != nil {
						return err
					}
					successor = got.ID
				} else {
					if _, _, err := store.SetMemoryItemStatus(ctx, env.ORM, scope, old.ID, []string{"active"}, "retired"); err != nil {
						return err
					}
				}
				go func() {
					_, _, err := store.ImportMemoryItem(context.Background(), env.ORM, scope, store.MemoryWrite{Item: next})
					done <- err
				}()
				testkit.Eventually(t, "import to wait on the person's lifecycle write", func() bool {
					var waiting int
					err := env.SQL.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting)
					return err == nil && waiting > 0
				})
				return nil
			})
			require.NoError(t, err)
			require.NoError(t, <-done)
			got, err := store.GetMemoryItemScoped(ctx, env.ORM, scope, old.ID)
			require.NoError(t, err)
			if edit {
				require.Equal(t, "superseded", got.Status)
				require.Equal(t, successor, *got.SupersededBy)
			} else {
				require.Equal(t, "retired", got.Status)
				require.Nil(t, got.SupersededBy)
			}
		})
	}
}

func TestMemoryMoveCarriesProvenanceAndLineage(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	old, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{
		Item: memFact("ada", "general", "Tone", "Terse cold emails"), Source: memSource("chat"),
		Citations: []*store.MemoryCitation{{ID: memID("cite"), RefKind: "url", Ref: []byte(`{"url":"https://example.com/style"}`), Verification: "unverified"}},
	})
	require.NoError(t, err)
	moved, err := store.SupersedeMemoryItem(ctx, env.ORM, ada, old.ID, store.MemoryWrite{Item: memFact("ada", "gtm", "Tone", "Terse cold emails")}, true)
	require.NoError(t, err)
	require.Equal(t, "gtm", *moved.Namespace)
	require.Equal(t, old.Scope, moved.Scope)
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_sources WHERE memory_id = $1`, moved.ID))
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_citations WHERE memory_id = $1`, moved.ID))
	lineage, err := store.ListMemoryLineage(ctx, env.ORM, ada, moved.ID)
	require.NoError(t, err)
	require.Len(t, lineage, 2)
	require.Equal(t, moved.ID, lineage[0].ID)
	require.Equal(t, old.ID, lineage[1].ID)
	require.Equal(t, "superseded", lineage[1].Status)
	require.Equal(t, moved.ID, *lineage[1].SupersededBy)

	// Moving back holds the dedupe index: the general copy is gone (superseded), so a new one is written.
	back, err := store.SupersedeMemoryItem(ctx, env.ORM, ada, moved.ID, store.MemoryWrite{Item: memFact("ada", "general", "Tone", "Terse cold emails")}, true)
	require.NoError(t, err)
	require.Equal(t, "general", *back.Namespace)
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_items WHERE status IN ('active','candidate') AND subject = 'Tone'`))

	// Superseding with identical text is refused, not a silent no-op version.
	_, err = store.SupersedeMemoryItem(ctx, env.ORM, ada, back.ID, store.MemoryWrite{Item: memFact("ada", "general", "Tone", "Terse cold emails")}, false)
	require.Error(t, err)
}

// A hard delete removes the whole lineage the actor wrote, and nothing of
// anyone else's.
func TestMemoryLineageHardDelete(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	v1, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "DB", "PG14"), Source: memSource("chat")})
	require.NoError(t, err)
	v2, err := store.SupersedeMemoryItem(ctx, env.ORM, ada, v1.ID, store.MemoryWrite{Item: memFact("ada", "general", "DB", "PG15")}, false)
	require.NoError(t, err)
	v3, err := store.SupersedeMemoryItem(ctx, env.ORM, ada, v2.ID, store.MemoryWrite{Item: memFact("ada", "general", "DB", "PG16")}, false)
	require.NoError(t, err)
	_, _, err = store.InsertMemoryItem(ctx, env.ORM, memOwnScope("bob"), store.MemoryWrite{Item: memFact("bob", "general", "DB", "PG14")})
	require.NoError(t, err)

	n, err := store.DeleteMemoryLineage(ctx, env.ORM, ada, v2.ID)
	require.NoError(t, err)
	require.EqualValues(t, 3, n, "the middle version takes its predecessor and successor with it")
	require.Equal(t, 0, memCount(t, env, `SELECT count(*) FROM memory_items WHERE id = ANY($1)`, orm.StringArray{v1.ID, v2.ID, v3.ID}))
	require.Equal(t, 0, memCount(t, env, `SELECT count(*) FROM memory_sources WHERE memory_id = $1`, v1.ID))
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_items WHERE owner_user_id = 'bob'`))
}

// A live fact past its expiry is never served, even before the daily brief's
// consolidation step retires it; ExpireDue then retires it.
func TestMemoryReadTimeExpiry(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	gone := memFact("ada", "general", "Old", "expired")
	gone.ExpiresAt = ptr(time.Now().Add(-time.Hour))
	_, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: gone})
	require.NoError(t, err)
	live := memFact("ada", "general", "New", "fresh")
	live.ExpiresAt = ptr(time.Now().Add(time.Hour))
	_, _, err = store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: live})
	require.NoError(t, err)

	hits, err := store.SearchMemoryItems(ctx, env.ORM, ada, store.MemorySearch{})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, live.ID, hits[0].ID)

	_, err = store.ExpireDueMemoryItems(ctx, env.ORM, ada)
	require.Error(t, err, "expiry runs for one owner (an owned-only scope)")
	n, err := store.ExpireDueMemoryItems(ctx, env.ORM, memOwnScope("ada", func(g *memscope.Grant) { g.OwnedOnly = true }))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, 1, memCount(t, env, `SELECT count(*) FROM memory_items WHERE id = $1 AND status = 'retired'`, gone.ID))
}

// Agent recall ORs the words: "postgres version" finds a fact that names
// Postgres but no version, which websearch's AND semantics (the UI box) miss.
func TestMemoryOrQueryFindsAnyWord(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	pg := memFact("ada", "general", "Database", "reliant-pg runs Postgres 16")
	_, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: pg})
	require.NoError(t, err)
	_, _, err = store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "Tone", "terse emails")})
	require.NoError(t, err)

	hits, err := store.SearchMemoryItems(ctx, env.ORM, ada, store.MemorySearch{Query: "postgres version"})
	require.NoError(t, err)
	require.Len(t, hits, 1)
	require.Equal(t, pg.ID, hits[0].ID)
	require.Greater(t, hits[0].Rank, 0.0)

	ui, err := store.SearchMemoryItems(ctx, env.ORM, ada, store.MemorySearch{Query: "postgres version", UIQuery: true})
	require.NoError(t, err)
	require.Empty(t, ui, "the UI box keeps AND semantics")

	tagged := memFact("ada", "routine", "Pause", "no review over the holidays")
	tagged.Tags = []string{"memory-review:pause"}
	_, _, err = store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: tagged})
	require.NoError(t, err)
	byTag, err := store.SearchMemoryItems(ctx, env.ORM, ada, store.MemorySearch{Tags: []string{"memory-review:pause"}})
	require.NoError(t, err)
	require.Len(t, byTag, 1)
}

// The recall query is served by the GIN expression index: the store repeats
// memory_search_tsv(subject, body, tags) verbatim.
func TestMemorySearchUsesTheFTSIndex(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	ada := memOwnScope("ada")
	mustExec(t, env, `INSERT INTO memory_items (id, scope, owner_user_id, kind, subject, body, author_kind, content_hash)
		SELECT 'filler-' || i, 'user', 'ada', 'fact', 'Fact ' || i, 'filler body number ' || i || ' about widgets', 'agent', 'h-' || i
		FROM generate_series(1, 300) i`)
	_, _, err := store.InsertMemoryItem(ctx, env.ORM, ada, store.MemoryWrite{Item: memFact("ada", "general", "Database", "reliant-pg runs Postgres 16")})
	require.NoError(t, err)
	mustExec(t, env, `ANALYZE memory_items`)

	text, args, err := store.MemorySearchQuery(ada, store.MemorySearch{Query: "postgres version"})
	require.NoError(t, err)
	var plan []string
	err = env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := env.ORM.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
			return err
		}
		return env.ORM.Bun().NewRaw("EXPLAIN "+text, args...).Scan(ctx, &plan)
	})
	require.NoError(t, err)
	joined := strings.Join(plan, "\n")
	require.Contains(t, joined, "memory_items_search", "plan:\n%s", joined)
}

// Every exported function of memory_repo_ext.go takes a memscope.ReadScope:
// there is no unscoped list or search of memory.
func TestMemoryRepoExtTakesAReadScope(t *testing.T) {
	fset := token.NewFileSet()
	var missing, checked []string
	for _, file := range []string{"memory_repo_ext.go", "memory_consolidate_repo_ext.go"} {
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			checked = append(checked, fn.Name.Name)
			found := false
			for _, p := range fn.Type.Params.List {
				if sel, ok := p.Type.(*ast.SelectorExpr); ok && sel.Sel.Name == "ReadScope" {
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "memscope" {
						found = true
					}
				}
			}
			if !found {
				missing = append(missing, fn.Name.Name)
			}

		}
	}
	sort.Strings(missing)
	require.NotEmpty(t, checked)
	require.Empty(t, missing, "every memory query takes a memscope.ReadScope; add one (and apply memoryScopePredicate) to these")
}
