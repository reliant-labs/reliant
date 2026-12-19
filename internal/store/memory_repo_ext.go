// Copyright (c) 2026 Reliant Labs
//
// The memory store's queries (internal/memory; MEMORY_DESIGN.md §4): facts
// (memory_items) with their sources and citations, the episodes recall
// searches, the uses a turn saw, and the weekly review's flags.
//
// EVERY exported function in this file takes a memscope.ReadScope, and
// every one of them applies it: reads through memoryScopePredicate, writes
// through memoryScopeAdmits. There is no unscoped list or search of
// memory, by construction (TestMemoryRepoExtTakesAReadScope), and a scope
// memory.ScopeFor did not build is refused (memscope.ErrUnsealed). The
// lookups ScopeFor needs BEFORE a scope exists — a chat's context, the
// projects a repo fact came from — are in memory_scope_repo_ext.go and
// return ids only, each re-authorised by internal/authz before it enters a
// scope.
//
// Content is immutable (forge:immutable on the columns): an edit, a move or a
// re-scope is SupersedeMemoryItem, never an UPDATE of subject/body/namespace.
// Search repeats the index expression memory_search_tsv(m.subject, m.body,
// m.tags) verbatim so memory_items_search serves it (TestMemorySearchUsesTheFTSIndex).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/authz"

	"github.com/reliant-labs/reliant/internal/memory/memscope"
)

// Memory statuses a fact can be in; live ones are served (subject to expiry).
const (
	MemoryStatusCandidate  = "candidate"
	MemoryStatusActive     = "active"
	MemoryStatusSuperseded = "superseded"
	MemoryStatusRetired    = "retired"
	MemoryStatusRejected   = "rejected"
)

// ErrMemoryConflict is a revision that lost a race: the fact stopped being
// live (another supersede, retire or move committed first) between the
// caller reading it and changing it. Re-read and decide again.
var ErrMemoryConflict = svcerr.Aborted("the memory changed while it was being revised; read it again")

// MemoryItemHit is a fact a search found, with its full-text rank (0 when the
// search had no query).
type MemoryItemHit struct {
	MemoryItem `bun:",extend"`
	Rank       float64 `bun:"rank,scanonly"`
}

// MemorySearch narrows SearchMemoryItems within the scope.
type MemorySearch struct {
	// Query is matched with every word OR'ed (memoryOrQuery); "" lists by
	// recency instead.
	Query string
	// UIQuery matches with websearch (AND) semantics: the Memory page's box.
	UIQuery  bool
	Kinds    []string
	Scopes   []string
	Statuses []string // nil = candidate and active
	// Tags are all required (tags @> Tags).
	Tags  []string
	Since *time.Time
	// Before keeps facts created at or before it: the core block of a
	// context window is chosen from what existed when the window opened.
	Before *time.Time
	// OwnerOnly narrows to the scope actor's own facts.
	OwnerOnly bool
	// Refs keeps facts kept under one of these legacy_refs (a workflow's
	// keyed state, PutKeyedMemoryItem).
	Refs   []string
	Limit  int
	Offset int
}

// MemoryWrite is a fact to insert, with its first source and its citations.
type MemoryWrite struct {
	Item      *MemoryItem
	Source    *MemorySource
	Citations []*MemoryCitation
}

// MemoryConfirm is a bookkeeping update of a live fact: none of it is content.
type MemoryConfirm struct {
	// ExpiresAt replaces expires_at when SetExpires (nil clears it).
	SetExpires bool
	ExpiresAt  *time.Time
	// ConfidenceDelta is added to confidence, clamped to [0, 0.95].
	ConfidenceDelta float64
	// Verified stamps last_verified_at; Reviewed stamps last_reviewed_at;
	// Used stamps last_used_at and counts a use.
	Verified bool
	Reviewed bool
	Used     bool
}

// memQ accumulates bun arguments, each named by its index (`?N`), so a
// fragment may be built before the text around it and one argument may be
// named twice.
type memQ struct{ args []any }

func (q *memQ) arg(v any) string {
	q.args = append(q.args, v)
	return fmt.Sprintf("?%d", len(q.args)-1)
}

func (q *memQ) arr(v []string) string {
	if v == nil {
		v = []string{}
	}
	return q.arg(orm.Arg(v)) + "::text[]"
}

// memoryScopePredicate is THE visibility and relevance rule (§4.4), as SQL
// over memory_items aliased m: scope and namespace in one predicate, so no
// caller can apply one and forget the other.
func memoryScopePredicate(s memscope.ReadScope, q *memQ) string {
	if s.Empty() {
		return "FALSE"
	}
	actor := s.Actor()
	var b strings.Builder
	b.WriteString("(")
	if ns, all := s.Namespaces(); !all {
		b.WriteString("m.namespace = ANY(" + q.arr(ns) + ") AND ")
	}
	b.WriteString("(")
	// Personal: the actor's own, only where personal memory may be read, and
	// only the ones learned in this chat's org (or in none).
	if s.Personal() {
		b.WriteString("(m.scope = 'user' AND m.owner_user_id = " + q.arg(actor))
		if org, ok := s.PersonalOrg(); ok {
			b.WriteString(" AND (m.org_id IS NULL OR m.org_id = " + q.arg(org) + ")")
		}
		b.WriteString(")")
	} else {
		b.WriteString("FALSE")
	}
	// Org: approved facts of the readable orgs; a proposal only to its owner
	// and the org's administrators.
	b.WriteString(" OR (m.scope = 'org' AND m.org_id = ANY(" + q.arr(s.Orgs()) + ")" +
		" AND (m.status <> 'candidate' OR m.owner_user_id = " + q.arg(actor) +
		" OR m.org_id = ANY(" + q.arr(s.AdminOrgs()) + ")))")
	// Project and repo: readable projects (repo facts also through the same
	// repository in another readable project), each subject to the origin
	// project's org sharing setting for agent-learned, unpromoted facts.
	share := "(m.author_kind = 'user' OR m.approved_by IS NOT NULL OR m.owner_user_id = " + q.arg(actor) +
		" OR m.project_id = ANY(" + q.arr(s.ShareProjects()) + "))"
	projects := q.arr(s.Projects())
	b.WriteString(" OR (m.scope = 'project' AND m.project_id = ANY(" + projects + ") AND " + share + ")")
	b.WriteString(" OR (m.scope = 'repo' AND (m.project_id = ANY(" + projects + ")" +
		" OR (m.repo_key = ANY(" + q.arr(s.RepoKeys()) + ") AND m.project_id = ANY(" + q.arr(s.FanoutProjects()) + ")))" +
		" AND " + share + ")")
	b.WriteString(")")
	if s.OwnedOnly() {
		b.WriteString(" AND (m.owner_user_id = " + q.arg(actor) +
			" OR (m.scope = 'org' AND m.status = 'candidate' AND m.org_id = ANY(" + q.arr(s.AdminOrgs()) + ")))")
	}
	b.WriteString(")")
	return b.String()
}

// memoryLiveAndUnexpired keeps ended facts as they are and drops a live fact
// whose expiry has passed, before the daily brief's consolidation step retires
// it (§9 PR1).
const memoryLiveAndUnexpired = "(m.status NOT IN ('candidate', 'active') OR m.expires_at IS NULL OR m.expires_at > now())"

// memoryOrQuery is the agent recall query: websearch's lexemes, OR'ed. A
// websearch query ANDs its terms, so "postgres version" would miss
// "reliant-pg runs Postgres 16"; its text form quotes each lexeme, so
// rewriting the AND operator cannot split one.
func memoryOrQuery(arg string) string {
	return "replace(websearch_to_tsquery('english', " + arg + ")::text, ' & ', ' | ')::tsquery"
}

// memoryScopeAdmits is the write half of the scope: a row the actor writes
// must be theirs and readable in the scope it is written through.
func memoryScopeAdmits(s memscope.ReadScope, it *MemoryItem) error {
	if err := s.Check(); err != nil {
		return err
	}
	if s.Empty() {
		return svcerr.FailedPrecondition("memory is turned off")
	}
	if it.OwnerUserID != s.Actor() {
		return svcerr.PermissionDenied("a fact is written by its own author")
	}
	ns := "general"
	if it.Namespace != nil {
		ns = *it.Namespace
	}
	if !s.ReadsNamespace(ns) {
		return svcerr.PermissionDenied("namespace " + ns + " is not in this context's read set")
	}
	switch it.Scope {
	case "user":
		if !s.Personal() {
			return svcerr.PermissionDenied("personal memory cannot be written where another person can read")
		}
	case "project", "repo":
		if it.ProjectID == nil || !s.HasProject(*it.ProjectID) {
			return svcerr.PermissionDenied("the project is not readable here")
		}
	case "org":
		if it.OrgID == nil || !s.HasOrg(*it.OrgID) {
			return svcerr.PermissionDenied("the organization is not readable here")
		}
	default:
		return svcerr.InvalidArgument("unknown scope " + it.Scope)
	}
	return nil
}

func memoryLimit(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

// SearchMemoryItems finds the facts the scope may read: with a Query by
// full-text rank (the GIN index on memory_search_tsv), without one by
// recency. Expired live facts are never returned.
func SearchMemoryItems(ctx context.Context, db orm.Context, scope memscope.ReadScope, f MemorySearch) ([]*MemoryItemHit, error) {
	text, args, err := MemorySearchQuery(scope, f)
	if err != nil {
		return nil, err
	}
	var rows []*MemoryItemHit
	if err := db.Bun().NewRaw(text, args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("search memory: %w", err)
	}
	return rows, nil
}

// MemorySearchQuery is SearchMemoryItems' statement and its bun arguments,
// exported so a test can EXPLAIN exactly what runs.
func MemorySearchQuery(scope memscope.ReadScope, f MemorySearch) (string, []any, error) {
	if err := scope.Check(); err != nil {
		return "", nil, err
	}
	q := &memQ{}
	hasQuery := strings.TrimSpace(f.Query) != ""
	rank := "0::float8"
	var where []string
	if hasQuery {
		qa := q.arg(f.Query)
		tsq := memoryOrQuery(qa)
		if f.UIQuery {
			tsq = "websearch_to_tsquery('english', " + qa + ")"
		}
		rank = "ts_rank_cd(memory_search_tsv(m.subject, m.body, m.tags), " + tsq + ")::float8"
		// The index expression, verbatim, so memory_items_search serves it.
		where = append(where, "memory_search_tsv(m.subject, m.body, m.tags) @@ "+tsq)
	}
	where = append(where, memoryScopePredicate(scope, q))
	statuses := f.Statuses
	if len(statuses) == 0 {
		statuses = []string{MemoryStatusCandidate, MemoryStatusActive}
	}
	where = append(where, "m.status = ANY("+q.arr(statuses)+")", memoryLiveAndUnexpired)
	if len(f.Kinds) > 0 {
		where = append(where, "m.kind = ANY("+q.arr(f.Kinds)+")")
	}
	if len(f.Scopes) > 0 {
		where = append(where, "m.scope = ANY("+q.arr(f.Scopes)+")")
	}
	if len(f.Tags) > 0 {
		where = append(where, "m.tags @> "+q.arr(f.Tags))
	}
	if f.Since != nil {
		where = append(where, "m.created_at >= "+q.arg(*f.Since))
	}
	if f.Before != nil {
		where = append(where, "m.created_at <= "+q.arg(*f.Before))
	}
	if f.OwnerOnly {
		where = append(where, "m.owner_user_id = "+q.arg(scope.Actor()))
	}
	if f.Refs != nil {
		where = append(where, "m.legacy_ref = ANY("+q.arr(f.Refs)+")")
	}
	order := " ORDER BY m.created_at DESC, m.id"
	if hasQuery {
		order = " ORDER BY rank DESC, m.created_at DESC, m.id"
	}
	text := "SELECT " + columnsOf[MemoryItem]("m") + ", " + rank + " AS rank FROM memory_items m WHERE " +
		strings.Join(where, " AND ") + order +
		" LIMIT " + q.arg(memoryLimit(f.Limit, 50, 201)) + " OFFSET " + q.arg(max(f.Offset, 0))
	return text, q.args, nil
}

// GetMemoryItemScoped reads one fact, in any status, if the scope may read
// it; otherwise NotFound, so an id never tells whether it exists.
func GetMemoryItemScoped(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string) (*MemoryItem, error) {
	return getMemoryItem(ctx, db, scope, id, false)
}

func getMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string, lock bool) (*MemoryItem, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.id = " + q.arg(id) +
		" AND " + memoryScopePredicate(scope, q)
	if lock {
		text += " AND m.status IN ('candidate', 'active') FOR UPDATE"
	}
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("get memory: %w", err)
	}
	if len(rows) == 0 {
		return nil, svcerr.NotFound("memory")
	}
	return rows[0], nil
}

// ListMemoryLineage is the fact's history as the scope may read it: the fact
// first, then each version it superseded, newest to oldest.
func ListMemoryLineage(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string) ([]*MemoryItem, error) {
	if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := `WITH RECURSIVE lineage(id, depth) AS (
    SELECT ` + q.arg(id) + `::text, 0
  UNION ALL
    SELECT p.id, l.depth + 1 FROM memory_items p JOIN lineage l ON p.superseded_by = l.id WHERE l.depth < 100)
SELECT ` + columnsOf[MemoryItem]("m") + ` FROM lineage l JOIN memory_items m ON m.id = l.id
WHERE ` + memoryScopePredicate(scope, q) + ` ORDER BY l.depth`
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("memory lineage: %w", err)
	}
	return rows, nil
}

// InsertMemoryItem writes a fact with its first source and citations. A fact
// already live with the same author, scope keys, namespace and content (the
// memory_items_dedupe index), or written before under the same idempotency
// key, is not written again: it is returned with deduped true and gains the
// new source instead.
func InsertMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, w MemoryWrite) (*MemoryItem, bool, error) {
	if w.Item == nil {
		return nil, false, svcerr.InvalidArgument("memory: no item")
	}
	if err := memoryScopeAdmits(scope, w.Item); err != nil {
		return nil, false, err
	}
	var stored *MemoryItem
	var deduped bool
	err := db.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts), func(ctx context.Context) error {
		var err error
		stored, deduped, err = insertMemoryItemTx(ctx, db, scope, w)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return stored, deduped, nil
}

func insertMemoryItemTx(ctx context.Context, db orm.Context, scope memscope.ReadScope, w MemoryWrite) (*MemoryItem, bool, error) {
	// The partial dedupe index includes expired live rows. Retire matching
	// content in this transaction so a fresh write gets its own lifecycle
	// (including candidate/approval policy), rather than silently disappearing.
	it := w.Item
	q := &memQ{}
	text := `UPDATE memory_items m SET status = 'retired', retired_at = now(), updated_at = now()
WHERE ` + memoryScopePredicate(scope, q) + ` AND m.owner_user_id = ` + q.arg(it.OwnerUserID) + `
  AND m.scope = ` + q.arg(it.Scope) + ` AND m.namespace = ` + q.arg(deref(it.Namespace)) + `
  AND COALESCE(m.project_id, '') = ` + q.arg(deref(it.ProjectID)) + `
  AND COALESCE(m.repo_key, '') = ` + q.arg(deref(it.RepoKey)) + `
  AND COALESCE(m.org_id, '') = ` + q.arg(deref(it.OrgID)) + ` AND m.content_hash = ` + q.arg(it.ContentHash) + `
  AND m.status IN ('candidate', 'active') AND m.expires_at <= now()`
	if _, err := db.Bun().NewRaw(text, q.args...).Exec(ctx); err != nil {
		return nil, false, fmt.Errorf("retire expired memory duplicate: %w", err)
	}
	res, err := db.Bun().NewInsert().Model(w.Item).On("CONFLICT DO NOTHING").Exec(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("insert memory: %w", err)
	}
	n, _ := res.RowsAffected()
	id := w.Item.ID
	deduped := n == 0
	if deduped {
		existing, err := memoryDuplicateOf(ctx, db, w.Item)
		if err != nil {
			return nil, false, err
		}
		id = existing
	}
	if w.Source != nil {
		src := *w.Source
		src.MemoryID = id
		if err := insertMemorySource(ctx, db, &src); err != nil {
			return nil, false, err
		}
	}
	if !deduped {
		for _, c := range w.Citations {
			cc := *c
			cc.MemoryID = id
			if _, err := db.Bun().NewInsert().Model(&cc).Exec(ctx); err != nil {
				return nil, false, fmt.Errorf("insert memory citation: %w", err)
			}
		}
	}
	got, err := GetMemoryItemScoped(ctx, db, scope, id)
	if err != nil {
		return nil, false, err
	}
	return got, deduped, nil
}

// memoryDuplicateOf names the row an insert of it conflicted with: the
// author's earlier write under the same idempotency key, else the live row
// with the same dedupe key.
func memoryDuplicateOf(ctx context.Context, db orm.Context, it *MemoryItem) (string, error) {
	var id string
	if it.IdempotencyKey != nil {
		err := db.QueryRow(ctx, `SELECT id FROM memory_items WHERE owner_user_id = $1 AND idempotency_key = $2`,
			it.OwnerUserID, *it.IdempotencyKey).Scan(&id)
		if err == nil {
			return id, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("memory idempotency lookup: %w", err)
		}
	}
	id, err := liveMemoryDuplicate(ctx, db, it, false)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", svcerr.AlreadyExists("a memory with this id already exists")
	}
	return id, nil
}

// liveMemoryDuplicate is the live row with it's dedupe key (the
// memory_items_dedupe index's columns), "" for none; unexpiredOnly skips one
// whose expiry has passed.
func liveMemoryDuplicate(ctx context.Context, db orm.Context, it *MemoryItem, unexpiredOnly bool) (string, error) {
	ns := "general"
	if it.Namespace != nil {
		ns = *it.Namespace
	}
	text := `SELECT id FROM memory_items
WHERE owner_user_id = $1 AND scope = $2 AND namespace = $3 AND COALESCE(project_id, '') = $4
  AND COALESCE(repo_key, '') = $5 AND COALESCE(org_id, '') = $6 AND content_hash = $7
  AND status IN ('candidate', 'active')`
	if unexpiredOnly {
		text += ` AND (expires_at IS NULL OR expires_at > now())`
	}
	var id string
	err := db.QueryRow(ctx, text,
		it.OwnerUserID, it.Scope, ns, deref(it.ProjectID), deref(it.RepoKey), deref(it.OrgID), it.ContentHash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("memory dedupe lookup: %w", err)
	}
	return id, nil
}

// MemoryImportOutcome is what ImportMemoryItem did with one imported fact.
type MemoryImportOutcome int

// The outcomes of an import.
const (
	// MemoryImportUnchanged: the fact is already known as written, or the
	// person ended or edited the version imported from this content.
	MemoryImportUnchanged MemoryImportOutcome = iota
	// MemoryImportInserted: a new fact.
	MemoryImportInserted
	// MemoryImportSuperseded: the source changed, and its new version
	// superseded the live fact imported from it.
	MemoryImportSuperseded
)

// ImportMemoryItem writes a fact imported from an outside source named by
// w.Item.LegacyRef (memory.ImportFiles: an agent's memory file). It is
// idempotent per source, under a lock on (owner, legacy_ref):
//
//   - The newest row imported from the source, in any status, holding the same
//     content and scope keys: nothing is written. An unchanged file never
//     resurrects a fact its person retired or edited, nor renews an expired
//     one.
//   - Different content while that row is live: the new version supersedes
//     it, in this transaction.
//   - Otherwise (no row, or an ended one): the fact is inserted, unless the
//     same content is already live and unexpired for its author, which is
//     then left as it is.
func ImportMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, w MemoryWrite) (*MemoryItem, MemoryImportOutcome, error) {
	if w.Item == nil || w.Item.LegacyRef == nil || *w.Item.LegacyRef == "" {
		return nil, 0, svcerr.InvalidArgument("memory: an import names its source")
	}
	if err := memoryScopeAdmits(scope, w.Item); err != nil {
		return nil, 0, err
	}
	it := w.Item
	var out *MemoryItem
	var outcome MemoryImportOutcome
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"memory-import:"+it.OwnerUserID+":"+*it.LegacyRef); err != nil {
			return fmt.Errorf("lock memory import: %w", err)
		}
		q := &memQ{}
		text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.owner_user_id = " + q.arg(it.OwnerUserID) +
			" AND m.legacy_ref = " + q.arg(*it.LegacyRef) + " AND " + memoryScopePredicate(scope, q) +
			" ORDER BY (m.status IN ('candidate', 'active')) DESC, m.created_at DESC, m.id DESC LIMIT 1 FOR UPDATE"
		var rows []*MemoryItem
		if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("memory import lookup: %w", err)
		}
		var prev *MemoryItem
		if len(rows) > 0 {
			prev = rows[0]
		}
		switch {
		case prev != nil && sameImportedFact(prev, it):
			out, outcome = prev, MemoryImportUnchanged
			return nil
		case prev != nil && (prev.Status == MemoryStatusCandidate || prev.Status == MemoryStatusActive):
			res, err := db.Exec(ctx, `UPDATE memory_items SET status = 'superseded', retired_at = now(), updated_at = now() WHERE id = $1 AND status IN ('candidate', 'active')`, prev.ID)
			if err != nil {
				return fmt.Errorf("supersede imported memory: %w", err)
			}
			if n, _ := res.RowsAffected(); n == 0 {
				return ErrMemoryConflict
			}
			stored, _, err := insertMemoryItemTx(ctx, db, scope, w)
			if err != nil {
				return err
			}
			if _, err := db.Exec(ctx, `UPDATE memory_items SET superseded_by = $2 WHERE id = $1`, prev.ID, stored.ID); err != nil {
				return fmt.Errorf("link memory successor: %w", err)
			}
			out, outcome = stored, MemoryImportSuperseded
			return nil
		}
		dup, err := liveMemoryDuplicate(ctx, db, it, true)
		if err != nil {
			return err
		}
		if dup != "" {
			out, err = GetMemoryItemScoped(ctx, db, scope, dup)
			outcome = MemoryImportUnchanged
			return err
		}
		stored, deduped, err := insertMemoryItemTx(ctx, db, scope, w)
		if err != nil {
			return err
		}
		out, outcome = stored, MemoryImportInserted
		if deduped {
			outcome = MemoryImportUnchanged
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	return out, outcome, nil
}

// sameImportedFact is whether an imported row already says what it would:
// the same content, kind and scope keys.
func sameImportedFact(a, b *MemoryItem) bool {
	return a.ContentHash == b.ContentHash && a.Kind == b.Kind && a.Scope == b.Scope &&
		deref(a.Namespace) == deref(b.Namespace) && deref(a.ProjectID) == deref(b.ProjectID) &&
		deref(a.RepoKey) == deref(b.RepoKey) && deref(a.OrgID) == deref(b.OrgID)
}

// keyedMemoryItem is the scope actor's live fact kept under ref (a
// workflow's keyed state, PutKeyedMemoryItem), expired or not: it holds the
// key until something replaces it. NotFound when the key holds nothing;
// PermissionDenied when it holds a fact this scope may not read (state kept
// in a private chat, written to from a shared one), so a write cannot replace
// it unseen.
func keyedMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, ref string, lock bool) (*MemoryItem, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	if ref == "" {
		return nil, svcerr.InvalidArgument("memory: a keyed fact names its key")
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.owner_user_id = " + q.arg(scope.Actor()) +
		" AND m.legacy_ref = " + q.arg(ref) + " AND m.status IN ('candidate', 'active') AND " + memoryScopePredicate(scope, q)
	if lock {
		text += " FOR UPDATE"
	}
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("keyed memory lookup: %w", err)
	}
	if len(rows) > 0 {
		return rows[0], nil
	}
	var held bool
	if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM memory_items WHERE owner_user_id = $1 AND legacy_ref = $2
  AND status IN ('candidate', 'active'))`, scope.Actor(), ref).Scan(&held); err != nil {
		return nil, fmt.Errorf("keyed memory lookup: %w", err)
	}
	if held {
		return nil, svcerr.PermissionDenied("this key holds a fact that cannot be read here")
	}
	return nil, svcerr.NotFound("memory")
}

// PutKeyedMemoryItem writes w.Item as the fact kept under its legacy_ref: a
// workflow's keyed state ("the last PR I saw"), at most one live fact per
// owner and key (the memory_items_legacy index). Under a lock on the key, in
// one transaction:
//
//   - a fact already written under w.Item's idempotency key is returned as it
//     is: a retry writes nothing;
//   - a fact under the key that this scope may not read refuses the write;
//   - a live fact saying the same (exact content, tags, scope keys, status
//     and trust) takes w.Item's expiry and the new source, and is returned;
//     each successful execution is recorded, including renewals;
//   - any other is superseded by w.Item, pointing at it.
func PutKeyedMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, w MemoryWrite) (*MemoryItem, error) {
	if w.Item == nil || w.Item.LegacyRef == nil || *w.Item.LegacyRef == "" {
		return nil, svcerr.InvalidArgument("memory: a keyed fact names its key")
	}
	if err := memoryScopeAdmits(scope, w.Item); err != nil {
		return nil, err
	}
	it := w.Item
	var out *MemoryItem
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"memory-key:"+it.OwnerUserID+":"+*it.LegacyRef); err != nil {
			return fmt.Errorf("lock keyed memory: %w", err)
		}
		if it.IdempotencyKey != nil {
			var id string
			err := db.QueryRow(ctx, `SELECT memory_id FROM memory_keyed_receipts WHERE owner_user_id = $1 AND idempotency_key = $2
UNION ALL SELECT id FROM memory_items WHERE owner_user_id = $1 AND idempotency_key = $2
LIMIT 1`, it.OwnerUserID, *it.IdempotencyKey).Scan(&id)
			if err == nil {
				out, err = GetMemoryItemScoped(ctx, db, scope, id)
				return err
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("memory idempotency lookup: %w", err)
			}
		}
		cur, err := keyedMemoryItem(ctx, db, scope, *it.LegacyRef, true)
		if err != nil && !svcerr.IsNotFound(err) {
			return err
		}
		record := func(id string) error {
			if it.IdempotencyKey == nil {
				return nil
			}
			_, err := db.Exec(ctx, `INSERT INTO memory_keyed_receipts (owner_user_id, idempotency_key, memory_id) VALUES ($1, $2, $3)`,
				it.OwnerUserID, *it.IdempotencyKey, id)
			return err
		}
		if cur != nil && cur.Subject == it.Subject && cur.Body == it.Body && slices.Equal(cur.Tags, it.Tags) &&
			cur.Kind == it.Kind && cur.Scope == it.Scope && deref(cur.Namespace) == deref(it.Namespace) &&
			deref(cur.ProjectID) == deref(it.ProjectID) && deref(cur.RepoKey) == deref(it.RepoKey) &&
			deref(cur.OrgID) == deref(it.OrgID) && cur.Status == it.Status && cur.UntrustedSource == it.UntrustedSource {
			if _, err := db.Exec(ctx, `UPDATE memory_items SET expires_at = $2, updated_at = now() WHERE id = $1`,
				cur.ID, it.ExpiresAt); err != nil {
				return fmt.Errorf("renew keyed memory: %w", err)
			}
			if w.Source != nil {
				src := *w.Source
				src.MemoryID = cur.ID
				if err := insertMemorySource(ctx, db, &src); err != nil {
					return err
				}
			}
			if err := record(cur.ID); err != nil {
				return err
			}
			out, err = GetMemoryItemScoped(ctx, db, scope, cur.ID)
			return err
		}
		if cur != nil {
			if _, err := db.Exec(ctx, `UPDATE memory_items SET status = 'superseded', retired_at = now(), updated_at = now() WHERE id = $1`, cur.ID); err != nil {
				return fmt.Errorf("supersede keyed memory: %w", err)
			}
		}
		stored, _, err := insertMemoryItemTx(ctx, db, scope, w)
		if err != nil {
			return err
		}
		if cur != nil {
			if _, err := db.Exec(ctx, `UPDATE memory_items SET superseded_by = $2 WHERE id = $1`, cur.ID, stored.ID); err != nil {
				return fmt.Errorf("link memory successor: %w", err)
			}
		}
		if err := record(stored.ID); err != nil {
			return err
		}
		out = stored
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func insertMemorySource(ctx context.Context, db orm.Context, src *MemorySource) error {
	if _, err := db.Bun().NewInsert().Model(src).Exec(ctx); err != nil {
		return fmt.Errorf("insert memory source: %w", err)
	}
	return nil
}

// AddMemorySource records one more place a fact was learned or acted on.
func AddMemorySource(ctx context.Context, db orm.Context, scope memscope.ReadScope, src *MemorySource) error {
	if _, err := GetMemoryItemScoped(ctx, db, scope, src.MemoryID); err != nil {
		return err
	}
	return insertMemorySource(ctx, db, src)
}

// SupersedeMemoryItem replaces the live fact oldID with w.Item in one
// transaction: the old row becomes superseded, retired now, pointing at its
// successor. When the successor's content is already live for its author
// (a move into a namespace that holds it), the old row points at that one
// instead and nothing new is written. carry copies the old row's sources and
// citations onto a new successor (a move keeps its provenance). A row that
// stopped being live meanwhile (a concurrent supersede) is ErrMemoryConflict.
func SupersedeMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, oldID string, w MemoryWrite, carry bool) (*MemoryItem, error) {
	if w.Item == nil {
		return nil, svcerr.InvalidArgument("memory: no item")
	}
	if err := memoryScopeAdmits(scope, w.Item); err != nil {
		return nil, err
	}
	var out *MemoryItem
	// READ COMMITTED, one attempt: the row lock decides the race, and the
	// loser re-reads the winner's write (no longer live) instead of failing
	// with a serialization error.
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		old, err := getMemoryItem(ctx, db, scope, oldID, true)
		if err != nil {
			if svcerr.IsNotFound(err) {
				if _, err2 := GetMemoryItemScoped(ctx, db, scope, oldID); err2 == nil {
					return ErrMemoryConflict
				}
			}
			return err
		}
		if old.ContentHash == w.Item.ContentHash && deref(old.Namespace) == deref(w.Item.Namespace) &&
			old.Scope == w.Item.Scope && deref(old.ProjectID) == deref(w.Item.ProjectID) &&
			deref(old.RepoKey) == deref(w.Item.RepoKey) && deref(old.OrgID) == deref(w.Item.OrgID) {
			return svcerr.InvalidArgument("the new version is the same as the old one")
		}
		if _, err := db.Exec(ctx, `UPDATE memory_items SET status = 'superseded', retired_at = now(), updated_at = now() WHERE id = $1`, old.ID); err != nil {
			return fmt.Errorf("supersede memory: %w", err)
		}
		stored, deduped, err := insertMemoryItemTx(ctx, db, scope, w)
		if err != nil {
			return err
		}
		if carry && !deduped {
			if _, err := db.Exec(ctx, `INSERT INTO memory_sources (id, memory_id, source_kind, chat_id, thread_id, message_id, run_id, excerpt, created_at)
SELECT id || ':' || $2, $2, source_kind, chat_id, thread_id, message_id, run_id, excerpt, created_at FROM memory_sources WHERE memory_id = $1`, old.ID, stored.ID); err != nil {
				return fmt.Errorf("carry memory sources: %w", err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO memory_citations (id, memory_id, ref_kind, ref, content_hash, verification, verified_at)
SELECT id || ':' || $2, $2, ref_kind, ref, content_hash, verification, verified_at FROM memory_citations WHERE memory_id = $1`, old.ID, stored.ID); err != nil {
				return fmt.Errorf("carry memory citations: %w", err)
			}
		}
		if _, err := db.Exec(ctx, `UPDATE memory_items SET superseded_by = $2 WHERE id = $1`, old.ID, stored.ID); err != nil {
			return fmt.Errorf("link memory successor: %w", err)
		}
		out, err = GetMemoryItemScoped(ctx, db, scope, stored.ID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// SetMemoryItemStatus moves a fact from one of from to to (retired or
// rejected end it: retired_at is stamped). A fact already in to is returned
// unchanged with changed false, so a second click is harmless; one in any
// other status is ErrMemoryConflict.
func SetMemoryItemStatus(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string, from []string, to string) (*MemoryItem, bool, error) {
	cur, err := GetMemoryItemScoped(ctx, db, scope, id)
	if err != nil {
		return nil, false, err
	}
	if cur.Status == to {
		return cur, false, nil
	}
	res, err := db.Exec(ctx, `UPDATE memory_items SET status = $2, updated_at = now(),
  retired_at = CASE WHEN $2 IN ('candidate', 'active') THEN retired_at ELSE now() END
WHERE id = $1 AND status = ANY($3::text[])`, id, to, from)
	if err != nil {
		return nil, false, fmt.Errorf("set memory status: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		got, err := GetMemoryItemScoped(ctx, db, scope, id)
		if err == nil && got.Status == to {
			return got, false, nil
		}
		return nil, false, ErrMemoryConflict
	}
	got, err := GetMemoryItemScoped(ctx, db, scope, id)
	return got, true, err
}

// ApproveMemoryItem records a person's approval of a live fact: a candidate
// becomes active, and a fact without an approver gets one (a promotion).
// Approving an approved fact changes nothing.
func ApproveMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, id, approver string) (*MemoryItem, error) {
	if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
		return nil, err
	}
	res, err := db.Exec(ctx, `UPDATE memory_items SET status = 'active', updated_at = now(),
  approved_by = COALESCE(approved_by, $2), approved_at = COALESCE(approved_at, now())
WHERE id = $1 AND status IN ('candidate', 'active')`, id, approver)
	if err != nil {
		return nil, fmt.Errorf("approve memory: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrMemoryConflict
	}
	return GetMemoryItemScoped(ctx, db, scope, id)
}

// ConfirmMemoryItem applies bookkeeping to a live fact: never its content.
func ConfirmMemoryItem(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string, c MemoryConfirm) (*MemoryItem, error) {
	if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
		return nil, err
	}
	res, err := db.Exec(ctx, `UPDATE memory_items SET updated_at = now(),
  expires_at = CASE WHEN $2 THEN $3::timestamptz ELSE expires_at END,
  confidence = LEAST(0.95, GREATEST(0, confidence + $4)),
  last_verified_at = CASE WHEN $5 THEN now() ELSE last_verified_at END,
  last_reviewed_at = CASE WHEN $6 THEN now() ELSE last_reviewed_at END,
  last_used_at = CASE WHEN $7 THEN now() ELSE last_used_at END,
  use_count = use_count + CASE WHEN $7 THEN 1 ELSE 0 END
WHERE id = $1 AND status IN ('candidate', 'active')`,
		id, c.SetExpires, c.ExpiresAt, c.ConfidenceDelta, c.Verified, c.Reviewed, c.Used)
	if err != nil {
		return nil, fmt.Errorf("confirm memory: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrMemoryConflict
	}
	return GetMemoryItemScoped(ctx, db, scope, id)
}

// RecordMemoryRecall counts a recall hit on each fact (last_used_at,
// use_count) and, when the recall ran in a chat's thread, records which facts
// that turn saw (memory_uses how='recall'). Facts the scope cannot read are
// skipped.
func RecordMemoryRecall(ctx context.Context, db orm.Context, scope memscope.ReadScope, ids []string, chatID, threadID string, newID func() string) error {
	if err := scope.Check(); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	q := &memQ{}
	text := `UPDATE memory_items m SET last_used_at = now(), use_count = m.use_count + 1
WHERE m.id = ANY(` + q.arr(ids) + `) AND ` + memoryScopePredicate(scope, q) + ` RETURNING m.id, m.scope`
	var used []memoryUsed
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &used); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("record memory recall: %w", err)
	}
	if chatID == "" || threadID == "" {
		return nil
	}
	for _, u := range used {
		if _, err := db.Exec(ctx, `INSERT INTO memory_uses (id, chat_id, thread_id, memory_id, how, personal) VALUES ($1, $2, $3, $4, 'recall', $5)`,
			newID(), chatID, threadID, u.ID, u.Scope == "user"); err != nil {
			return fmt.Errorf("record memory use: %w", err)
		}
	}
	return nil
}

// ListMemoryCoreUses is the core block a context window already chose
// (memory_uses how='core'): recorded reports whether it chose one at all, and
// items are those of its facts the scope still reads live (active,
// unexpired). A chosen block is never re-chosen inside its window, so the
// prompt prefix stays byte-stable for the prompt cache; a fact retired or
// deleted meanwhile just drops out.
func ListMemoryCoreUses(ctx context.Context, db orm.Context, scope memscope.ReadScope, chatID, contextWindowID string) (items []*MemoryItem, recorded bool, err error) {
	if err := scope.Check(); err != nil {
		return nil, false, err
	}
	var ids []string
	if err := db.Bun().NewRaw(`SELECT memory_id FROM memory_uses WHERE how = 'core' AND context_window_id = ? AND chat_id = ?`,
		contextWindowID, chatID).Scan(ctx, &ids); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, fmt.Errorf("list core memory uses: %w", err)
	}
	if len(ids) == 0 {
		return nil, false, nil
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.id = ANY(" + q.arr(ids) + ") AND m.status = 'active' AND " +
		memoryLiveAndUnexpired + " AND " + memoryScopePredicate(scope, q)
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &items); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, true, fmt.Errorf("read core memory: %w", err)
	}
	return items, true, nil
}

// RecordMemoryCore records the facts a context window's core block chose
// (memory_uses how='core', one row per fact and window) and counts each as
// used. A fact the window already recorded is not counted again, so a retried
// turn changes nothing. Facts the scope cannot read are skipped.
func RecordMemoryCore(ctx context.Context, db orm.Context, scope memscope.ReadScope, ids []string, chatID, threadID, contextWindowID string, newID func() string) error {
	if err := scope.Check(); err != nil {
		return err
	}
	if len(ids) == 0 || chatID == "" || threadID == "" || contextWindowID == "" {
		return nil
	}
	q := &memQ{}
	text := `SELECT m.id, m.scope FROM memory_items m WHERE m.id = ANY(` + q.arr(ids) + `) AND ` + memoryScopePredicate(scope, q)
	var readable []memoryUsed
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &readable); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("record core memory: %w", err)
	}
	for _, u := range readable {
		var inserted []string
		if err := db.Bun().NewRaw(`INSERT INTO memory_uses (id, chat_id, thread_id, context_window_id, memory_id, how, personal)
VALUES (?, ?, ?, ?, ?, 'core', ?)
ON CONFLICT (context_window_id, memory_id) WHERE how = 'core' AND context_window_id IS NOT NULL DO NOTHING
RETURNING memory_id`, newID(), chatID, threadID, contextWindowID, u.ID, u.Scope == "user").Scan(ctx, &inserted); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("record core memory use: %w", err)
		}
		if len(inserted) == 0 {
			continue
		}
		if _, err := db.Exec(ctx, `UPDATE memory_items SET last_used_at = now(), use_count = use_count + 1 WHERE id = $1`, u.ID); err != nil {
			return fmt.Errorf("count core memory use: %w", err)
		}
	}
	return nil
}

type memoryUsed struct {
	ID    string `bun:"id"`
	Scope string `bun:"scope"`
}

// DeleteMemoryLineage hard-deletes a fact and every version of it the actor
// wrote (predecessors and successors, through superseded_by): older versions
// hold the same information. Another author's version stays, its link
// nulled. It returns how many rows went.
func DeleteMemoryLineage(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string) (int64, error) {
	if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
		return 0, err
	}
	res, err := db.Exec(ctx, `WITH RECURSIVE back(id, depth) AS (
    SELECT $1::text, 0
  UNION
    SELECT p.id, b.depth + 1 FROM memory_items p JOIN back b ON p.superseded_by = b.id WHERE b.depth < 100
), fwd(id, depth) AS (
    SELECT $1::text, 0
  UNION
    SELECT m.superseded_by, f.depth + 1 FROM memory_items m JOIN fwd f ON m.id = f.id
    WHERE m.superseded_by IS NOT NULL AND f.depth < 100
)
DELETE FROM memory_items WHERE owner_user_id = $2 AND id IN (SELECT id FROM back UNION SELECT id FROM fwd)`, id, scope.Actor())
	if err != nil {
		return 0, fmt.Errorf("delete memory lineage: %w", err)
	}
	return res.RowsAffected()
}

// ExpireDueMemoryItems retires the scope owner's live facts whose expiry has
// passed. It takes an owner scope (OwnedOnly): the daily brief's consolidation
// step acts for one person at a time.
func ExpireDueMemoryItems(ctx context.Context, db orm.Context, scope memscope.ReadScope) (int64, error) {
	if err := scope.Check(); err != nil {
		return 0, err
	}
	if !scope.OwnedOnly() {
		return 0, svcerr.InvalidArgument("expiry runs for one owner")
	}
	q := &memQ{}
	text := `UPDATE memory_items m SET status = 'retired', retired_at = now(), updated_at = now()
WHERE m.owner_user_id = ` + q.arg(scope.Actor()) + ` AND m.status = 'active'
  AND m.expires_at IS NOT NULL AND m.expires_at <= now() AND ` + memoryScopePredicate(scope, q)
	res, err := db.Bun().NewRaw(text, q.args...).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("expire memory: %w", err)
	}
	return res.RowsAffected()
}

// ListMemoryCitations returns the citations of the given facts the scope may
// read.
func ListMemoryCitations(ctx context.Context, db orm.Context, scope memscope.ReadScope, memoryIDs []string) ([]*MemoryCitation, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := `SELECT ` + columnsOf[MemoryCitation]("c") + ` FROM memory_citations c JOIN memory_items m ON m.id = c.memory_id
WHERE c.memory_id = ANY(` + q.arr(memoryIDs) + `) AND ` + memoryScopePredicate(scope, q) + ` ORDER BY c.memory_id, c.id`
	var rows []*MemoryCitation
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list memory citations: %w", err)
	}
	return rows, nil
}

// ListMemorySources returns the sources of the given facts the scope may read.
func ListMemorySources(ctx context.Context, db orm.Context, scope memscope.ReadScope, memoryIDs []string) ([]*MemorySource, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := `SELECT ` + columnsOf[MemorySource]("s") + ` FROM memory_sources s JOIN memory_items m ON m.id = s.memory_id
WHERE s.memory_id = ANY(` + q.arr(memoryIDs) + `) AND ` + memoryScopePredicate(scope, q) + ` ORDER BY s.memory_id, s.created_at, s.id`
	var rows []*MemorySource
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list memory sources: %w", err)
	}
	for _, src := range rows {
		if src.ChatID == nil {
			continue
		}
		chat, err := GetChatRow(ctx, db, *src.ChatID)
		readable := false
		if err == nil {
			_, err = authz.ReadChatAccess(authz.WithViewerReads(ctx), scope.Actor(), chat)
			// A non-personal destination must not carry private-chat provenance,
			// even when the requesting actor owns that private chat.
			readable = err == nil && scope.Personal()
		}
		if !readable {
			src.ChatID, src.ThreadID, src.MessageID, src.RunID, src.Excerpt = nil, nil, nil, nil, nil
		}
	}
	return rows, nil
}

// MoveMemorySources re-points every source of fromID at toID (a merge keeps
// the provenance of the fact it retires). Both must be readable.
func MoveMemorySources(ctx context.Context, db orm.Context, scope memscope.ReadScope, fromID, toID string) error {
	for _, id := range []string{fromID, toID} {
		if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
			return err
		}
	}
	if _, err := db.Exec(ctx, `UPDATE memory_sources SET memory_id = $2 WHERE memory_id = $1`, fromID, toID); err != nil {
		return fmt.Errorf("move memory sources: %w", err)
	}
	return nil
}

// MarkMemoryCitationsUnverifiable records a person's "keep" of a fact whose
// cited code changed: its stale citations stop counting as stale.
func MarkMemoryCitationsUnverifiable(ctx context.Context, db orm.Context, scope memscope.ReadScope, memoryID string) error {
	if _, err := GetMemoryItemScoped(ctx, db, scope, memoryID); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `UPDATE memory_citations SET verification = 'unverifiable', verified_at = now()
WHERE memory_id = $1 AND verification = 'stale'`, memoryID); err != nil {
		return fmt.Errorf("mark memory citations: %w", err)
	}
	return nil
}

// SearchMemoryEpisodes finds thread digests by full-text (OR'ed words), or
// the newest without a query. Episodes are authorised THROUGH THEIR CHAT:
// this narrows to the scope's own and its projects' episodes in its
// namespaces, and the caller still asks internal/authz about every chat.
func SearchMemoryEpisodes(ctx context.Context, db orm.Context, scope memscope.ReadScope, query string, since *time.Time, limit int) ([]*MemoryEpisode, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	if scope.Empty() {
		return nil, nil
	}
	q := &memQ{}
	where := []string{}
	order := " ORDER BY e.ended_at DESC NULLS LAST, e.id"
	if strings.TrimSpace(query) != "" {
		where = append(where, "memory_episode_tsv(e.title, e.summary) @@ "+memoryOrQuery(q.arg(query)))
	}
	if ns, all := scope.Namespaces(); !all {
		where = append(where, "e.namespace = ANY("+q.arr(ns)+")")
	}
	where = append(where, "(e.owner_user_id = "+q.arg(scope.Actor())+" OR e.project_id = ANY("+q.arr(scope.Projects())+"))")
	if since != nil {
		where = append(where, "COALESCE(e.ended_at, e.created_at) >= "+q.arg(*since))
	}
	text := "SELECT " + columnsOf[MemoryEpisode]("e") + " FROM memory_episodes e WHERE " + strings.Join(where, " AND ") +
		order + " LIMIT " + q.arg(memoryLimit(limit, 10, 50))
	var rows []*MemoryEpisode
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("search memory episodes: %w", err)
	}
	return rows, nil
}

// InsertMemoryReviewFlag records a conflict or duplicate between two facts the
// scope may read. An open flag of the same kind on the same pair is returned
// instead of a second one.
func InsertMemoryReviewFlag(ctx context.Context, db orm.Context, scope memscope.ReadScope, f *MemoryReviewFlag) (*MemoryReviewFlag, error) {
	for _, id := range []string{f.AID, f.BID} {
		if _, err := GetMemoryItemScoped(ctx, db, scope, id); err != nil {
			return nil, err
		}
	}
	if _, err := db.Bun().NewInsert().Model(f).On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
		return nil, fmt.Errorf("insert memory review flag: %w", err)
	}
	var id string
	if err := db.QueryRow(ctx, `SELECT id FROM memory_review_flags WHERE kind = $1 AND LEAST(a_id, b_id) = LEAST($2, $3)
  AND GREATEST(a_id, b_id) = GREATEST($2, $3) AND resolved_at IS NULL`, f.Kind, f.AID, f.BID).Scan(&id); err != nil {
		return nil, fmt.Errorf("read memory review flag: %w", err)
	}
	return GetMemoryReviewFlag(ctx, db, scope, id)
}

// memoryFlagVisible is a flag whose two facts the scope may both read.
func memoryFlagVisible(scope memscope.ReadScope, q *memQ) string {
	return "EXISTS (SELECT 1 FROM memory_items m WHERE m.id = f.a_id AND " + memoryScopePredicate(scope, q) + ")" +
		" AND EXISTS (SELECT 1 FROM memory_items m WHERE m.id = f.b_id AND " + memoryScopePredicate(scope, q) + ")"
}

// GetMemoryReviewFlag reads one flag whose facts the scope may both read.
func GetMemoryReviewFlag(ctx context.Context, db orm.Context, scope memscope.ReadScope, id string) (*MemoryReviewFlag, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryReviewFlag]("f") + " FROM memory_review_flags f WHERE f.id = " + q.arg(id) + " AND " + memoryFlagVisible(scope, q)
	var rows []*MemoryReviewFlag
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("get memory review flag: %w", err)
	}
	if len(rows) == 0 {
		return nil, svcerr.NotFound("memory review flag")
	}
	return rows[0], nil
}

// ListOpenMemoryReviewFlags returns unresolved flags between two live facts
// the scope may both read, oldest first.
func ListOpenMemoryReviewFlags(ctx context.Context, db orm.Context, scope memscope.ReadScope, limit int) ([]*MemoryReviewFlag, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryReviewFlag]("f") + " FROM memory_review_flags f WHERE f.resolved_at IS NULL AND " +
		memoryFlagVisible(scope, q) +
		" AND NOT EXISTS (SELECT 1 FROM memory_items x WHERE x.id IN (f.a_id, f.b_id) AND x.status NOT IN ('candidate', 'active'))" +
		" ORDER BY f.detected_at, f.id LIMIT " + q.arg(memoryLimit(limit, 100, 500))
	var rows []*MemoryReviewFlag
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list memory review flags: %w", err)
	}
	return rows, nil
}

// ResolveMemoryReviewFlag records a person's decision on a flag. A flag
// already resolved is returned as it is, with changed false.
func ResolveMemoryReviewFlag(ctx context.Context, db orm.Context, scope memscope.ReadScope, id, resolution string) (*MemoryReviewFlag, bool, error) {
	if _, err := GetMemoryReviewFlag(ctx, db, scope, id); err != nil {
		return nil, false, err
	}
	res, err := db.Exec(ctx, `UPDATE memory_review_flags SET resolved_at = now(), resolved_by = $2, resolution = $3
WHERE id = $1 AND resolved_at IS NULL`, id, scope.Actor(), resolution)
	if err != nil {
		return nil, false, fmt.Errorf("resolve memory review flag: %w", err)
	}
	n, _ := res.RowsAffected()
	got, err := GetMemoryReviewFlag(ctx, db, scope, id)
	return got, n > 0, err
}

// ListStaleCitedMemoryItems returns live facts with a citation whose code
// changed (verification 'stale'), oldest first.
func ListStaleCitedMemoryItems(ctx context.Context, db orm.Context, scope memscope.ReadScope, limit int) ([]*MemoryItem, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.status = 'active' AND " + memoryLiveAndUnexpired +
		" AND EXISTS (SELECT 1 FROM memory_citations c WHERE c.memory_id = m.id AND c.verification = 'stale') AND " +
		memoryScopePredicate(scope, q) + " ORDER BY m.created_at, m.id LIMIT " + q.arg(memoryLimit(limit, 100, 500))
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list stale memory: %w", err)
	}
	return rows, nil
}

// ListUnusedMemoryItems returns live, unpinned facts neither used nor kept in
// a review since cutoff, least recently used first.
func ListUnusedMemoryItems(ctx context.Context, db orm.Context, scope memscope.ReadScope, cutoff time.Time, limit int) ([]*MemoryItem, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	c1, c2 := q.arg(cutoff), q.arg(cutoff)
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.status = 'active' AND NOT m.pinned AND " + memoryLiveAndUnexpired +
		" AND COALESCE(m.last_used_at, m.created_at) < " + c1 +
		" AND COALESCE(m.last_reviewed_at, '-infinity'::timestamptz) < " + c2 + " AND " +
		memoryScopePredicate(scope, q) + " ORDER BY COALESCE(m.last_used_at, m.created_at), m.id LIMIT " + q.arg(memoryLimit(limit, 100, 500))
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list unused memory: %w", err)
	}
	return rows, nil
}

// ListMemoryProposals returns what the scope's actor may approve or promote:
// org proposals (their own, and every one of an org they administer) and
// their own agent-learned project facts that only they can see because their
// project's org does not share learned facts.
func ListMemoryProposals(ctx context.Context, db orm.Context, scope memscope.ReadScope, limit int) ([]*MemoryItem, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	actor := q.arg(scope.Actor())
	admin := q.arr(scope.AdminOrgs())
	share := q.arr(scope.ShareProjects())
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE " + memoryLiveAndUnexpired + " AND (" +
		"(m.scope = 'org' AND m.status = 'candidate' AND (m.owner_user_id = " + actor + " OR m.org_id = ANY(" + admin + ")))" +
		" OR (m.scope IN ('project', 'repo') AND m.status = 'active' AND m.owner_user_id = " + q.arg(scope.Actor()) +
		" AND m.author_kind <> 'user' AND m.approved_by IS NULL AND NOT (m.project_id = ANY(" + share + "))))" +
		" AND " + memoryScopePredicate(scope, q) + " ORDER BY m.created_at, m.id LIMIT " + q.arg(memoryLimit(limit, 100, 500))
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list memory proposals: %w", err)
	}
	return rows, nil
}

// MarkMemoryReviewShown records that the scope actor's weekly review reached
// them on day (their local date). It never moves back: an earlier day than
// the one recorded changes nothing.
func MarkMemoryReviewShown(ctx context.Context, db orm.Context, scope memscope.ReadScope, day time.Time) error {
	if err := scope.Check(); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `INSERT INTO memory_user_settings (user_id, review_last_shown_on) VALUES ($1, $2::date)
ON CONFLICT (user_id) DO UPDATE SET
  review_last_shown_on = GREATEST(memory_user_settings.review_last_shown_on, EXCLUDED.review_last_shown_on),
  updated_at = CASE WHEN memory_user_settings.review_last_shown_on IS NULL
                      OR memory_user_settings.review_last_shown_on < EXCLUDED.review_last_shown_on
                    THEN now() ELSE memory_user_settings.updated_at END`,
		scope.Actor(), day.Format(time.DateOnly)); err != nil {
		return fmt.Errorf("mark memory review shown: %w", err)
	}
	return nil
}

// MemoryNamespaceCount is how many live facts a scope reads in one namespace.
type MemoryNamespaceCount struct {
	Namespace string `bun:"namespace"`
	Count     int    `bun:"count"`
}

// CountMemoryNamespaces counts the live, unexpired facts the scope may read,
// per namespace: the Memory page's namespace switcher.
func CountMemoryNamespaces(ctx context.Context, db orm.Context, scope memscope.ReadScope) ([]MemoryNamespaceCount, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := "SELECT COALESCE(m.namespace, 'general') AS namespace, count(*)::int AS count FROM memory_items m" +
		" WHERE m.status IN ('candidate', 'active') AND " + memoryLiveAndUnexpired + " AND " + memoryScopePredicate(scope, q) +
		" GROUP BY 1 ORDER BY 1"
	var rows []MemoryNamespaceCount
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("count memory namespaces: %w", err)
	}
	return rows, nil
}

// ListMemoryItemsLearnedInChat returns the live facts the scope may read that
// were learned in chatID: any source of that chat but a review decision made
// there (the brief's chat decides about facts it did not teach). Oldest
// first, at most 500. Pass the last row's created_at and id to advance, even
// when rows in that page were kept rather than retired. An empty afterID starts
// at the beginning.
func ListMemoryItemsLearnedInChat(ctx context.Context, db orm.Context, scope memscope.ReadScope, chatID string, afterCreatedAt time.Time, afterID string) ([]*MemoryItem, error) {
	if err := scope.Check(); err != nil {
		return nil, err
	}
	q := &memQ{}
	text := "SELECT " + columnsOf[MemoryItem]("m") + " FROM memory_items m WHERE m.status IN ('candidate', 'active')" +
		" AND EXISTS (SELECT 1 FROM memory_sources s WHERE s.memory_id = m.id AND s.chat_id = " + q.arg(chatID) +
		" AND s.source_kind <> 'review') AND " + memoryScopePredicate(scope, q)
	if afterID != "" {
		text += " AND (m.created_at, m.id) > (" + q.arg(afterCreatedAt) + ", " + q.arg(afterID) + ")"
	}
	text += " ORDER BY m.created_at, m.id LIMIT 500"
	var rows []*MemoryItem
	if err := db.Bun().NewRaw(text, q.args...).Scan(ctx, &rows); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("list memory learned in chat: %w", err)
	}
	return rows, nil
}

// MemoryUserSettingsWrite is a person's change to their own memory switches;
// a nil field keeps its value (or the column default, for a first write).
type MemoryUserSettingsWrite struct {
	Mode          *string
	ReviewEnabled *bool
	ReviewWeekday *int
	UnusedDays    *int
	MaxItems      *int
}

// SetMemoryUserSettings writes the scope actor's own memory switches. It
// takes the scope for its actor alone, so only a person ScopeFor resolved
// changes their own row; an empty scope (memory turned off) is accepted, or
// memory could never be turned back on. The review's delivery date is never
// touched here (MarkMemoryReviewShown).
func SetMemoryUserSettings(ctx context.Context, db orm.Context, scope memscope.ReadScope, w MemoryUserSettingsWrite) error {
	if err := scope.Check(); err != nil {
		return err
	}
	if _, err := db.Exec(ctx, `INSERT INTO memory_user_settings
  (user_id, mode, review_enabled, review_weekday, review_unused_days, review_max_items)
VALUES ($1, COALESCE($2, 'on'), COALESCE($3, true), COALESCE($4::smallint, 1), COALESCE($5::int, 45), COALESCE($6::int, 7))
ON CONFLICT (user_id) DO UPDATE SET
  mode = COALESCE($2, memory_user_settings.mode),
  review_enabled = COALESCE($3, memory_user_settings.review_enabled),
  review_weekday = COALESCE($4::smallint, memory_user_settings.review_weekday),
  review_unused_days = COALESCE($5::int, memory_user_settings.review_unused_days),
  review_max_items = COALESCE($6::int, memory_user_settings.review_max_items),
  updated_at = now()`,
		scope.Actor(), w.Mode, w.ReviewEnabled, w.ReviewWeekday, w.UnusedDays, w.MaxItems); err != nil {
		return fmt.Errorf("set memory settings: %w", err)
	}
	return nil
}
