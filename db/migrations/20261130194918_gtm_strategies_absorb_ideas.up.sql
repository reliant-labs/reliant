-- forge:backward-compatible — adds defaulted columns and NOT VALID CHECKs to gtm_strategies, widens its status CHECK (DRAFT still admitted), lets a campaign have no strategy, and copies gtm_ideas rows into gtm_strategies; gtm_ideas itself is kept unchanged, so the previous release keeps reading and writing every table it names.

-- Migration: gtm_strategies_absorb_ideas
-- Created: 2026-11-30T19:49:18Z
--
-- GTM folds ideas into strategies. A strategy is now the org's own play,
-- proposed by an agent or a person (usually from the strategy library), with
-- the idea's fields: body_md, evidence, source (AGENT or HUMAN),
-- source_chat_id, tailor_answers and suggested_workflow_md (library_key it
-- already had). Its lifecycle is PROPOSED -> ACTIVE -> DONE, or REJECTED, and
-- ARCHIVED; ACTIVE, REJECTED and DONE are a person's call (the service
-- enforces it). A campaign may now exist without a strategy.
--
-- Strategy status mapping (existing rows):
--   GTM_STRATEGY_STATUS_DRAFT    -> GTM_STRATEGY_STATUS_PROPOSED
--   GTM_STRATEGY_STATUS_ACTIVE   -> unchanged
--   GTM_STRATEGY_STATUS_DONE     -> unchanged
--   GTM_STRATEGY_STATUS_ARCHIVED -> unchanged
-- The CHECK still admits DRAFT for one release: the previous release, still
-- serving during the rollout, writes it, and this release reads a stored
-- DRAFT as PROPOSED. The gtm_ideas cleanup migration maps any left and drops
-- DRAFT from the CHECK.
--
-- Idea -> strategy copy. Every gtm_ideas row becomes a gtm_strategies row of
-- the same org (in practice only the allowlisted tenant has any):
--   id                    the idea's id, unless a strategy already holds it
--                         (ids are random, so in practice never), then
--                         'idea-' || the idea's id
--   name                  title, cut to 200 characters (the strategy limit)
--   body_md, evidence, source_chat_id, library_key, tailor_answers,
--   suggested_workflow_md, created_at, updated_at   as they are
--   source                GTM_IDEA_SOURCE_AGENT|HUMAN -> GTM_STRATEGY_SOURCE_AGENT|HUMAN
--   created_by, updated_by  the idea's created_by
--   goal_md, target_metric ''   category, period  NULL   revision  1
--   status                GTM_IDEA_STATUS_PROPOSED -> GTM_STRATEGY_STATUS_PROPOSED
--                         GTM_IDEA_STATUS_ACCEPTED -> GTM_STRATEGY_STATUS_ACTIVE
--                         GTM_IDEA_STATUS_DONE     -> GTM_STRATEGY_STATUS_DONE
--                         GTM_IDEA_STATUS_REJECTED -> GTM_STRATEGY_STATUS_REJECTED
-- gtm_idea_strategy_map records each copy (idea id -> strategy id), with what
-- a strategy has no column for (the idea's kind and its campaign link, which
-- the campaign's own strategy link supersedes). It is also what makes the copy
-- idempotent: an idea already mapped is skipped, so the cleanup migration can
-- re-run the INSERT below (the WITH pending ... statement, and only it) to
-- pick up ideas the previous release CREATED during the rollout, before it
-- drops gtm_ideas. A map row goes with its strategy (ON DELETE CASCADE).
--
-- Never re-apply this file whole: its ALTERs drop and re-add the CHECKs above
-- NOT VALID, undoing 20261130194919's validation.
--
-- An idea the previous release EDITED after this copy ran (on an old pod,
-- during the rollout) is NOT carried over: the map already names it, so the
-- INSERT skips it. The cleanup must either compare gtm_ideas.updated_at with
-- gtm_idea_strategy_map.copied_at and re-copy the newer ones onto their
-- strategies, or accept that loss.
--
-- gtm_ideas is deprecated and read-only: this release neither reads nor writes
-- it (the idea rpcs answer Unimplemented, the idea tools are gone). It is kept
-- for one release, because the previous release reads it during the rollout;
-- gtm_items.idea_id and its foreign key stay, unwritten, for the same reason.
-- The gtm_ideas cleanup PR drops the table, the column and the map.
--
-- Locks: the new columns carry constant defaults (no rewrite), DROP NOT NULL
-- and SET DEFAULT scan nothing, and every new CHECK is added NOT VALID, so the
-- ACCESS EXCLUSIVE locks cover catalog changes only; lock_timeout bounds the
-- wait. 20261130194919_gtm_strategies_absorb_ideas_validate validates the
-- CHECKs in its own transaction. The tables are tiny (one tenant).
--
-- Post-deploy verification (prod): every idea was copied (the two counts are
-- equal) and no strategy is left DRAFT except any the previous release wrote
-- during the rollout:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm ideas folded into strategies" \
--     "SELECT (SELECT count(*) FROM gtm_ideas), (SELECT count(*) FROM gtm_idea_strategy_map), (SELECT count(*) FROM gtm_strategies WHERE status = 'GTM_STRATEGY_STATUS_DRAFT')"
--
-- Rollback: none needed. The previous release never names the new columns or
-- the map, still has every idea in gtm_ideas, and reads a campaign's NULL
-- strategy_id (none exist until this release writes one) as empty.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_strategies
    ADD COLUMN IF NOT EXISTS body_md TEXT NOT NULL DEFAULT '',
    -- A JSON array of GtmEvidence (analytics readouts, links, notes).
    ADD COLUMN IF NOT EXISTS evidence JSONB NOT NULL DEFAULT '[]',
    -- Who proposed it. Rows from before this release are a person's.
    ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT 'GTM_STRATEGY_SOURCE_HUMAN',
    -- The chat that proposed it, when an agent did. Chats can be deleted, so
    -- this is a reference, not a foreign key.
    ADD COLUMN IF NOT EXISTS source_chat_id TEXT NOT NULL DEFAULT '',
    -- A JSON array of GtmTailorAnswer ({"question", "answer"}): the library
    -- entry's tailor_questions answered for this business, at most 20.
    ADD COLUMN IF NOT EXISTS tailor_answers JSONB NOT NULL DEFAULT '[]',
    -- A tool-agnostic automation that carries it out (markdown); '' for none.
    ADD COLUMN IF NOT EXISTS suggested_workflow_md TEXT NOT NULL DEFAULT '';

ALTER TABLE gtm_strategies
    DROP CONSTRAINT IF EXISTS gtm_strategies_evidence_array,
    ADD CONSTRAINT gtm_strategies_evidence_array CHECK (jsonb_typeof(evidence) = 'array') NOT VALID,
    DROP CONSTRAINT IF EXISTS gtm_strategies_source_known,
    ADD CONSTRAINT gtm_strategies_source_known CHECK (source IN ('GTM_STRATEGY_SOURCE_AGENT', 'GTM_STRATEGY_SOURCE_HUMAN')) NOT VALID,
    DROP CONSTRAINT IF EXISTS gtm_strategies_tailor_answers_array,
    ADD CONSTRAINT gtm_strategies_tailor_answers_array CHECK (jsonb_typeof(tailor_answers) = 'array' AND jsonb_array_length(tailor_answers) <= 20) NOT VALID,
    -- As gtm_ideas_tailor_answers_shape: every element an object whose
    -- question and answer are strings; the strict type check refuses the
    -- nested arrays the lax path unwraps.
    DROP CONSTRAINT IF EXISTS gtm_strategies_tailor_answers_shape,
    ADD CONSTRAINT gtm_strategies_tailor_answers_shape CHECK (NOT jsonb_path_exists(tailor_answers, '$[*] ? (@.type() != "object" || !exists(@.question) || !exists(@.answer) || @.question.type() != "string" || @.answer.type() != "string")') AND jsonb_path_query_array(tailor_answers, 'strict $[*].type()', '{}', true) <@ '["object"]') NOT VALID,
    -- The lifecycle, widened: PROPOSED and REJECTED join, and DRAFT stays
    -- admitted for the rollout (see above).
    DROP CONSTRAINT IF EXISTS gtm_strategies_status_check,
    ADD CONSTRAINT gtm_strategies_status_check CHECK (status IN ('GTM_STRATEGY_STATUS_PROPOSED', 'GTM_STRATEGY_STATUS_ACTIVE', 'GTM_STRATEGY_STATUS_DONE', 'GTM_STRATEGY_STATUS_REJECTED', 'GTM_STRATEGY_STATUS_ARCHIVED', 'GTM_STRATEGY_STATUS_DRAFT')) NOT VALID;

ALTER TABLE gtm_strategies ALTER COLUMN status SET DEFAULT 'GTM_STRATEGY_STATUS_PROPOSED';

UPDATE gtm_strategies
SET status = 'GTM_STRATEGY_STATUS_PROPOSED', revision = revision + 1, updated_at = now()
WHERE status = 'GTM_STRATEGY_STATUS_DRAFT';

-- A campaign may stand alone. The same-org foreign key still holds a set
-- strategy_id (a NULL one matches nothing).
ALTER TABLE gtm_campaigns ALTER COLUMN strategy_id DROP NOT NULL;

-- Each idea copied into gtm_strategies, and what a strategy has no column for.
CREATE TABLE IF NOT EXISTS gtm_idea_strategy_map (
    idea_id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    strategy_id TEXT NOT NULL,
    -- The idea's kind (GTM_IDEA_KIND_*): a strategy has none.
    idea_kind TEXT NOT NULL,
    -- The idea's status, before the mapping above.
    idea_status TEXT NOT NULL,
    -- The campaign the idea was linked to; NULL for none.
    idea_campaign_id TEXT,
    copied_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_idea_strategy_map_org_id_strategy_id_key UNIQUE (org_id, strategy_id),
    -- The strategy the idea became, in the idea's own org. The table is new
    -- and empty, so the key is checked as it is created (no NOT VALID step).
    CONSTRAINT gtm_idea_strategy_map_strategy_same_org_fkey FOREIGN KEY (org_id, strategy_id)
        REFERENCES gtm_strategies (org_id, id) ON DELETE CASCADE
);
COMMENT ON TABLE gtm_idea_strategy_map IS 'forge:no-entity';

WITH pending AS (
    SELECT i.*,
        CASE WHEN EXISTS (SELECT 1 FROM gtm_strategies s WHERE s.id = i.id) THEN 'idea-' || i.id ELSE i.id END AS strategy_id
    FROM gtm_ideas i
    WHERE NOT EXISTS (SELECT 1 FROM gtm_idea_strategy_map m WHERE m.idea_id = i.id)
),
copied AS (
    INSERT INTO gtm_strategies (
        id, org_id, name, goal_md, target_metric, status, revision, created_by, updated_by, created_at, updated_at,
        library_key, body_md, evidence, source, source_chat_id, tailor_answers, suggested_workflow_md)
    SELECT
        p.strategy_id, p.org_id, left(btrim(p.title), 200), '', '',
        CASE p.status
            WHEN 'GTM_IDEA_STATUS_ACCEPTED' THEN 'GTM_STRATEGY_STATUS_ACTIVE'
            WHEN 'GTM_IDEA_STATUS_DONE' THEN 'GTM_STRATEGY_STATUS_DONE'
            WHEN 'GTM_IDEA_STATUS_REJECTED' THEN 'GTM_STRATEGY_STATUS_REJECTED'
            ELSE 'GTM_STRATEGY_STATUS_PROPOSED'
        END,
        1, p.created_by, p.created_by, p.created_at, p.updated_at,
        p.library_key, p.body_md, p.evidence,
        CASE p.source WHEN 'GTM_IDEA_SOURCE_AGENT' THEN 'GTM_STRATEGY_SOURCE_AGENT' ELSE 'GTM_STRATEGY_SOURCE_HUMAN' END,
        p.source_chat_id, p.tailor_answers, p.suggested_workflow_md
    FROM pending p
    RETURNING id
)
INSERT INTO gtm_idea_strategy_map (idea_id, org_id, strategy_id, idea_kind, idea_status, idea_campaign_id)
SELECT p.id, p.org_id, p.strategy_id, p.kind, p.status, p.campaign_id
FROM pending p
JOIN copied c ON c.id = p.strategy_id;

COMMENT ON TABLE gtm_ideas IS 'Deprecated: folded into gtm_strategies (20261130194918_gtm_strategies_absorb_ideas, gtm_idea_strategy_map). Read-only: nothing reads or writes it. Dropped by the gtm_ideas cleanup PR.';
COMMENT ON COLUMN gtm_items.idea_id IS 'Deprecated: ideas are folded into gtm_strategies; never written. Dropped by the gtm_ideas cleanup PR.';
