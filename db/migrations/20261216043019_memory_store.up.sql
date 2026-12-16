-- forge:backward-compatible — new tables and functions only; the previous release never names them.

-- Migration: memory_store
-- Created: 2026-12-16T04:30:19Z
--
-- Reliant's memory store (internal/memory; the design is the assistant workstream's MEMORY_DESIGN.md §3–§4).
-- Agent-learned and person-written FACTS live here, beside — never instead of — the human-written rule files
-- (reliant.md, global and repo memory), which stay in project_configs and are injected exactly as before.
--
-- Two orthogonal dimensions on every fact:
--   * scope (user | project | repo | org) decides WHO MAY SEE it. internal/memory.ScopeFor is the one place a
--     read is scoped; every query in internal/store/memory_repo_ext.go takes the ReadScope it builds. Personal
--     (user) facts are never read into a chat another person can see. Project/repo facts carry no org_id: their
--     org is the project's CURRENT projects.org_id, so a project move takes its memory along. Org facts are
--     readable only in chats of that org.
--   * namespace (general, routine, pr-review, gtm, seo, or a custom name) decides WHICH WORKFLOW'S memory it is.
--     It is relevance, not security: 'general' is the default, never NULL.
--
-- Who writes what: agents and the daily brief's consolidation step write candidates or active facts at the narrowest scope;
-- an org fact is only ever PROPOSED by software (status candidate) and made active by a person (approved_by:
-- the fact's owner or an org owner/admin), which memory_org_needs_approval enforces here too. Facts from
-- untrusted input (email, webhooks, web pages) stay candidates until a person approves them.
--
-- Content is immutable: an edit, a namespace move or a re-scope inserts a new row and supersedes the old one
-- (status superseded, superseded_by the new id) in one transaction, so history is a query. updated_at moves
-- only for bookkeeping: status, counters, the last_*_at stamps, approval and pin.
--
-- Search is Postgres full-text search through IMMUTABLE wrapper functions backing expression indexes (a STORED
-- generated column over array_to_string is refused as not immutable). Queries repeat the index expression
-- verbatim so the GIN index serves them. Vectors (pgvector) arrive in a later, separate migration.
--
-- org_id is not a foreign key, as on every org-keyed table here: orgs live in the control plane. Every object is
-- new and every table empty, so the indexes are built inside this migration's transaction.

-- FTS document for a fact. IMMUTABLE so it can back an expression index: to_tsvector with a pinned regconfig is
-- immutable; array_to_string is catalogued STABLE (polymorphic), but over text[] depends on no setting. A STORED
-- generated column calling it directly is refused ("generation expression is not immutable", verified on PG17).
CREATE FUNCTION memory_search_tsv(subject text, body text, tags text[]) RETURNS tsvector
    LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT setweight(to_tsvector('english'::regconfig, subject), 'A')
        || setweight(to_tsvector('english'::regconfig, body), 'B')
        || setweight(to_tsvector('simple'::regconfig, array_to_string(tags, ' ')), 'A') $$;

CREATE FUNCTION memory_episode_tsv(title text, summary text) RETURNS tsvector
    LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$
    SELECT setweight(to_tsvector('english'::regconfig, title), 'A')
        || setweight(to_tsvector('english'::regconfig, summary), 'B') $$;

-- L2: one row per version of a fact. Content is never updated; a change is a new row + supersede.
CREATE TABLE memory_items (
    id               text PRIMARY KEY CHECK (id <> ''),
    scope            text NOT NULL CHECK (scope IN ('user', 'project', 'repo', 'org')),
    namespace        text NOT NULL DEFAULT 'general' CHECK (namespace ~ '^[a-z][a-z0-9-]{0,31}$'),
    owner_user_id    text NOT NULL CHECK (owner_user_id <> ''),      -- author / whose fact it is
    org_id           text CHECK (org_id <> ''),                      -- user: org learned in (NULL = all personal); org: the org
    project_id       text REFERENCES projects(id) ON DELETE CASCADE, -- project/repo scope only
    repo_key         text CHECK (repo_key <> ''),                    -- repo scope only; projects.remote_key form
    kind             text NOT NULL CHECK (kind IN ('preference', 'fact', 'decision', 'feedback', 'pointer', 'note', 'gotcha')),
    subject          text NOT NULL CHECK (length(subject) BETWEEN 1 AND 200),
    body             text NOT NULL CHECK (length(body) BETWEEN 1 AND 2000),
    tags             text[] NOT NULL DEFAULT '{}' CHECK (cardinality(tags) <= 16),
    status           text NOT NULL DEFAULT 'active'
                     CHECK (status IN ('candidate', 'active', 'superseded', 'retired', 'rejected')),
    pinned           boolean NOT NULL DEFAULT false,
    author_kind      text NOT NULL CHECK (author_kind IN ('user', 'agent', 'consolidator', 'import')),
    approved_by      text CHECK (approved_by <> ''),                 -- a PERSON's user id (approve / promote)
    approved_at      timestamptz,
    untrusted_source boolean NOT NULL DEFAULT false,
    confidence       real NOT NULL DEFAULT 0.6 CHECK (confidence BETWEEN 0 AND 1),
    valid_from       timestamptz,                                    -- world time
    valid_to         timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),             -- system time
    updated_at       timestamptz NOT NULL DEFAULT now(),             -- bookkeeping changes only
    retired_at       timestamptz,
    superseded_by    text REFERENCES memory_items(id) ON DELETE SET NULL,
    expires_at       timestamptz,
    last_used_at     timestamptz,                                    -- recall hit or confirm; NOT core injection
    use_count        integer NOT NULL DEFAULT 0 CHECK (use_count >= 0),
    last_verified_at timestamptz,                                    -- citation verified or agent confirmed
    last_reviewed_at timestamptz,                                    -- a person chose "keep" in a review
    content_hash     text NOT NULL CHECK (content_hash <> ''),       -- sha256(normalised subject + "\n" + body)
    legacy_ref       text CHECK (legacy_ref <> ''),                  -- e.g. 'file:<daemon>:~/.claude/memory/x.md'
    idempotency_key  text CHECK (idempotency_key <> ''),
    CONSTRAINT memory_scope_keys CHECK (
           (scope = 'user'    AND project_id IS NULL     AND repo_key IS NULL)
        OR (scope = 'project' AND project_id IS NOT NULL AND repo_key IS NULL     AND org_id IS NULL)
        OR (scope = 'repo'    AND project_id IS NOT NULL AND repo_key IS NOT NULL AND org_id IS NULL)
        OR (scope = 'org'     AND org_id IS NOT NULL     AND project_id IS NULL   AND repo_key IS NULL)),
    CONSTRAINT memory_approval_pair CHECK ((approved_by IS NULL) = (approved_at IS NULL)),
    CONSTRAINT memory_org_needs_approval CHECK (scope <> 'org' OR status <> 'active' OR approved_by IS NOT NULL),
    CONSTRAINT memory_untrusted_needs_approval CHECK (NOT untrusted_source OR status <> 'active' OR approved_by IS NOT NULL),
    CONSTRAINT memory_ended_has_time CHECK (status IN ('candidate', 'active') OR retired_at IS NOT NULL),
    CONSTRAINT memory_valid_window CHECK (valid_from IS NULL OR valid_to IS NULL OR valid_to > valid_from),
    CONSTRAINT memory_not_self_superseded CHECK (superseded_by IS NULL OR superseded_by <> id)
);
CREATE INDEX memory_items_search    ON memory_items USING gin (memory_search_tsv(subject, body, tags));
CREATE INDEX memory_items_user      ON memory_items (owner_user_id, namespace, status) WHERE scope = 'user';
CREATE INDEX memory_items_project   ON memory_items (project_id, namespace, status) WHERE project_id IS NOT NULL;
CREATE INDEX memory_items_repo      ON memory_items (repo_key, namespace, status) WHERE scope = 'repo';
CREATE INDEX memory_items_org       ON memory_items (org_id, namespace, status) WHERE scope = 'org';
CREATE INDEX memory_items_owner     ON memory_items (owner_user_id, status);
CREATE INDEX memory_items_expiry    ON memory_items (expires_at) WHERE status = 'active' AND expires_at IS NOT NULL;
CREATE INDEX memory_items_successor ON memory_items (superseded_by) WHERE superseded_by IS NOT NULL;
-- One live copy of a sentence per author, scope keys and namespace. The owner is always in the key: with sharing
-- OFF, two authors' unpromoted copies must each stay visible to their author. Recall collapses equal
-- content_hash at query time, and consolidation flags cross-author pairs as duplicates.
CREATE UNIQUE INDEX memory_items_dedupe ON memory_items
    (owner_user_id, scope, namespace, COALESCE(project_id, ''), COALESCE(repo_key, ''), COALESCE(org_id, ''), content_hash)
    WHERE status IN ('candidate', 'active');
CREATE UNIQUE INDEX memory_items_idem   ON memory_items (owner_user_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE UNIQUE INDEX memory_items_legacy ON memory_items (owner_user_id, legacy_ref)
    WHERE legacy_ref IS NOT NULL AND status IN ('candidate', 'active');

-- A fact's content and identity never change; an edit, move or re-scope is a new row that supersedes this one.
COMMENT ON COLUMN memory_items.scope IS 'forge:immutable';
COMMENT ON COLUMN memory_items.namespace IS 'forge:immutable';
COMMENT ON COLUMN memory_items.org_id IS 'forge:immutable';
COMMENT ON COLUMN memory_items.project_id IS 'forge:immutable';
COMMENT ON COLUMN memory_items.repo_key IS 'forge:immutable';
COMMENT ON COLUMN memory_items.kind IS 'forge:immutable';
COMMENT ON COLUMN memory_items.subject IS 'forge:immutable';
COMMENT ON COLUMN memory_items.body IS 'forge:immutable';
COMMENT ON COLUMN memory_items.tags IS 'forge:immutable';
COMMENT ON COLUMN memory_items.author_kind IS 'forge:immutable';
COMMENT ON COLUMN memory_items.content_hash IS
    'forge:immutable forge:readable SHA-256 of the normalised subject and body, a dedupe key, not a credential';

-- Provenance: which chat/run/surface taught a fact. Several per fact; independent sources raise confidence.
CREATE TABLE memory_sources (
    id          text PRIMARY KEY CHECK (id <> ''),
    memory_id   text NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
    source_kind text NOT NULL CHECK (source_kind IN
                ('chat', 'tool', 'brief', 'voice', 'consolidation', 'import_file', 'user_ui', 'api', 'review')),
    chat_id     text REFERENCES chats(id) ON DELETE SET NULL,
    thread_id   text,
    message_id  text,
    run_id      text,
    excerpt     text CHECK (length(excerpt) <= 500),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX memory_sources_memory ON memory_sources (memory_id);
CREATE INDEX memory_sources_chat   ON memory_sources (chat_id) WHERE chat_id IS NOT NULL;

-- Anchors to sources of truth (§3.5). ref's shape per ref_kind is validated by internal/memory.
CREATE TABLE memory_citations (
    id           text PRIMARY KEY CHECK (id <> ''),
    memory_id    text NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
    ref_kind     text NOT NULL CHECK (ref_kind IN ('code', 'obs', 'deploy', 'skill', 'pr', 'issue', 'chat', 'url')),
    ref          jsonb NOT NULL CHECK (jsonb_typeof(ref) = 'object'),
    content_hash text,                                               -- code: sha256 of the cited lines
    verification text NOT NULL DEFAULT 'unverified'
                 CHECK (verification IN ('unverified', 'verified', 'stale', 'unverifiable')),
    verified_at  timestamptz
);
COMMENT ON COLUMN memory_citations.content_hash IS
    'forge:readable SHA-256 of the cited code lines, a staleness check, not a credential';
CREATE INDEX memory_citations_memory ON memory_citations (memory_id);
CREATE INDEX memory_citations_stale  ON memory_citations (memory_id) WHERE verification = 'stale';

-- L3: one digest per thread. Authorised THROUGH THE CHAT; owner/org/project are filters, never grants.
CREATE TABLE memory_episodes (
    id                     text PRIMARY KEY CHECK (id <> ''),
    chat_id                text NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    thread_id              text NOT NULL CHECK (thread_id <> ''),
    namespace              text NOT NULL DEFAULT 'general' CHECK (namespace ~ '^[a-z][a-z0-9-]{0,31}$'),
    owner_user_id          text NOT NULL CHECK (owner_user_id <> ''),
    org_id                 text,
    project_id             text,
    title                  text NOT NULL CHECK (length(title) BETWEEN 1 AND 300),
    summary                text NOT NULL CHECK (length(summary) BETWEEN 1 AND 4000),
    outcome                text NOT NULL DEFAULT 'unknown' CHECK (outcome IN ('done', 'partial', 'abandoned', 'unknown')),
    refs                   jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(refs) = 'array'),
    started_at             timestamptz,
    ended_at               timestamptz,
    summarised_through_seq bigint,                                   -- messages.seq watermark; re-digest when it moves
    created_at             timestamptz NOT NULL DEFAULT now(),
    updated_at             timestamptz NOT NULL DEFAULT now(),
    UNIQUE (chat_id, thread_id)
);
CREATE INDEX memory_episodes_search  ON memory_episodes USING gin (memory_episode_tsv(title, summary));
CREATE INDEX memory_episodes_owner   ON memory_episodes (owner_user_id, namespace, ended_at DESC);
CREATE INDEX memory_episodes_project ON memory_episodes (project_id, ended_at DESC) WHERE project_id IS NOT NULL;

-- Which memories a turn saw: the "Used N memories" chip, share-dialog warning, per-context-window core cache.
CREATE TABLE memory_uses (
    id                text PRIMARY KEY CHECK (id <> ''),
    chat_id           text NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    thread_id         text NOT NULL CHECK (thread_id <> ''),
    context_window_id text,
    memory_id         text NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
    how               text NOT NULL CHECK (how IN ('core', 'recall')),
    personal          boolean NOT NULL DEFAULT false,               -- scope was 'user' (share-dialog count)
    created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX memory_uses_core ON memory_uses (context_window_id, memory_id)
    WHERE how = 'core' AND context_window_id IS NOT NULL;
CREATE INDEX memory_uses_chat   ON memory_uses (chat_id, created_at DESC);
CREATE INDEX memory_uses_memory ON memory_uses (memory_id, created_at DESC);

-- The memory policy a thread ran under (§3.6); written once where call_llm resolves ambient exclusion.
CREATE TABLE memory_thread_policies (
    thread_id       text PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    chat_id         text NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
    read_namespaces text[] NOT NULL CHECK (cardinality(read_namespaces) BETWEEN 1 AND 8),
    write_namespace text NOT NULL CHECK (write_namespace ~ '^[a-z][a-z0-9-]{0,31}$'),
    resolved_from   text NOT NULL CHECK (resolved_from IN ('preset', 'workflow', 'inherited', 'default')),
    created_at      timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT memory_policy_write_is_read CHECK (write_namespace = ANY (read_namespaces))
);
CREATE INDEX memory_thread_policies_chat ON memory_thread_policies (chat_id);

-- Pairs the weekly review shows a person: contradictions and near-duplicates (§5.6).
CREATE TABLE memory_review_flags (
    id          text PRIMARY KEY CHECK (id <> ''),
    kind        text NOT NULL CHECK (kind IN ('conflict', 'duplicate')),
    a_id        text NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
    b_id        text NOT NULL REFERENCES memory_items(id) ON DELETE CASCADE,
    detail      text CHECK (length(detail) <= 500),
    detected_by text NOT NULL CHECK (detected_by IN ('consolidator', 'write', 'user')),
    detected_at timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    resolved_by text,
    resolution  text CHECK (resolution IN ('kept_both', 'merged', 'retired_a', 'retired_b', 'edited', 'dismissed')),
    CONSTRAINT memory_review_flag_pair CHECK (a_id <> b_id),
    CONSTRAINT memory_review_flag_resolved CHECK ((resolved_at IS NULL) = (resolution IS NULL))
);
CREATE UNIQUE INDEX memory_review_flags_open ON memory_review_flags (kind, LEAST(a_id, b_id), GREATEST(a_id, b_id))
    WHERE resolved_at IS NULL;
CREATE INDEX memory_review_flags_a ON memory_review_flags (a_id);
CREATE INDEX memory_review_flags_b ON memory_review_flags (b_id);

-- Org admin settings. No row = defaults (sharing ON, embeddings allowed).
CREATE TABLE memory_org_settings (
    org_id              text PRIMARY KEY CHECK (org_id <> ''),
    share_learned_facts boolean NOT NULL DEFAULT true,               -- "Share learned project facts with the team"
    allow_embeddings    boolean NOT NULL DEFAULT true,
    revision            integer NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_by          text NOT NULL CHECK (updated_by <> ''),
    created_at          timestamptz NOT NULL DEFAULT now(),
    updated_at          timestamptz NOT NULL DEFAULT now()
);

-- Per-person switches and review state. No row = defaults.
CREATE TABLE memory_user_settings (
    user_id              text PRIMARY KEY CHECK (user_id <> ''),
    mode                 text NOT NULL DEFAULT 'on' CHECK (mode IN ('on', 'off', 'no_learn')),
    review_enabled       boolean NOT NULL DEFAULT true,
    review_weekday       smallint NOT NULL DEFAULT 1 CHECK (review_weekday BETWEEN 0 AND 6),  -- 0 = Sunday, user's tz
    review_unused_days   integer NOT NULL DEFAULT 45 CHECK (review_unused_days BETWEEN 7 AND 365),
    review_max_items     integer NOT NULL DEFAULT 7 CHECK (review_max_items BETWEEN 1 AND 25),
    review_last_shown_on date,                                       -- user-local date the review last appeared
    updated_at           timestamptz NOT NULL DEFAULT now()
);

-- Watermark and spend of the daily brief's consolidation step (§5.4).
CREATE TABLE memory_consolidation_state (
    owner_user_id text PRIMARY KEY CHECK (owner_user_id <> ''),
    watermark     timestamptz NOT NULL,
    last_run_at   timestamptz,
    last_cost_usd numeric(10, 4),
    last_error    text
);
