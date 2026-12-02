-- forge:backward-compatible — catalog only: adds defaulted columns and NOT VALID CHECKs to gtm_strategies (its status CHECK widened, DRAFT still admitted and still the default), lets a campaign have no strategy (a trigger stores the previous release's '' as NULL), adds gtm_idea_strategy_map and a trigger that carries every gtm_ideas write into gtm_strategies; gtm_ideas itself is unchanged, so the previous release keeps reading and writing every table it names.

-- Migration: gtm_strategies_absorb_ideas
-- Created: 2026-12-01T23:01:40Z
--
-- GTM folds ideas into strategies. A strategy is now the org's own play,
-- proposed by an agent or a person (usually from the strategy library), with
-- the idea's fields: body_md, evidence, source (AGENT or HUMAN),
-- source_chat_id, tailor_answers and suggested_workflow_md (library_key it
-- already had). Its lifecycle is PROPOSED -> ACTIVE -> DONE, or REJECTED, and
-- ARCHIVED; ACTIVE, REJECTED and DONE are a person's call (the service
-- enforces it). A campaign may now exist without a strategy.
--
-- Three migrations, each its own transaction:
--   20261201230139 (this file)  the catalog: no statement here reads or
--                               writes a row, so its locks last as long as
--                               the catalog changes do
--   20261201230140              the data: copies the existing ideas, bounded
--   20261201230141              validates the CHECKs added NOT VALID here
--
-- Stored status. A proposal is stored as GTM_STRATEGY_STATUS_DRAFT, its old
-- name, until the gtm_ideas cleanup PR: the previous release lets an agent
-- edit a strategy only when its stored status is DRAFT, and knows no
-- PROPOSED, so during a rollout, or after a rollback, it still edits every
-- proposal this release writes. This release reads a stored DRAFT as PROPOSED
-- (internal/gtm storedStrategyStatus). No stored status is rewritten, and
-- DRAFT stays the column default. The CHECK also admits PROPOSED, which
-- nothing writes yet, so the cleanup PR can rename DRAFT before narrowing it.
--
-- Idea -> strategy mapping (gtm_copy_idea_to_strategy, below). An idea becomes
-- a gtm_strategies row of the same org:
--   id                    the idea's id, unless a strategy already holds it
--                         (ids are random, so in practice never), then
--                         'idea-' || the idea's id
--   name                  title, trimmed and cut to 200 characters
--   body_md, evidence, source_chat_id, library_key, tailor_answers,
--   suggested_workflow_md, created_at, updated_at   as they are
--   source                GTM_IDEA_SOURCE_AGENT|HUMAN -> GTM_STRATEGY_SOURCE_AGENT|HUMAN
--   created_by, updated_by  the idea's created_by
--   goal_md, target_metric ''   category, period  NULL   revision  1
--   status (gtm_idea_strategy_status)
--                         GTM_IDEA_STATUS_PROPOSED -> GTM_STRATEGY_STATUS_DRAFT (a proposal, stored)
--                         GTM_IDEA_STATUS_ACCEPTED -> GTM_STRATEGY_STATUS_ACTIVE
--                         GTM_IDEA_STATUS_DONE     -> GTM_STRATEGY_STATUS_DONE
--                         GTM_IDEA_STATUS_REJECTED -> GTM_STRATEGY_STATUS_REJECTED
-- gtm_idea_strategy_map records each copy (idea id -> strategy id), with what
-- a strategy has no column for (the idea's kind and its campaign link, which
-- the campaign's own strategy link supersedes). A map row goes with its
-- strategy (ON DELETE CASCADE).
--
-- Write-through. The previous release, still serving during the rollout,
-- creates and edits gtm_ideas rows; this release never reads that table. So
-- the trigger gtm_ideas_write_through carries every such write into
-- gtm_strategies, in the writer's own transaction:
--   an idea not yet mapped (created, or edited before 20261201230140 copied
--   it) is copied whole by gtm_copy_idea_to_strategy;
--   an edit of a mapped idea sets, on its strategy, each field the edit
--   changed (title -> name, body_md, evidence, status mapped as above,
--   library_key, tailor_answers, suggested_workflow_md), advancing the
--   strategy's revision; a field the edit left alone keeps what this release
--   wrote. Content an agent may have written is not carried onto a strategy
--   a person here has moved past proposal (see gtm_ideas_write_through for
--   the rule, and for status changes). The map row takes the idea's kind,
--   status and campaign.
-- It is installed here, before 20261201230140 copies the existing ideas, so
-- no write falls between the two: an idea the trigger copied is mapped, and
-- the copy skips it. gtm_copy_idea_to_strategy locks the idea's row (FOR
-- NO KEY UPDATE) before it checks the map, so the copy and a concurrent write of the
-- same idea are serialized, never both copying it. A write the trigger cannot
-- carry (a CHECK refuses it) fails the previous release's own write, loudly.
--
-- gtm_ideas is deprecated: this release neither reads nor writes it (the idea
-- rpcs answer Unimplemented, the idea tools are gone). It is kept, with the
-- trigger, for one release, because the previous release reads and writes it
-- during the rollout; gtm_items.idea_id and its foreign key stay, unwritten,
-- for the same reason. The gtm_ideas cleanup PR drops the trigger
-- gtm_ideas_write_through, the functions gtm_ideas_write_through,
-- gtm_copy_idea_to_strategy and gtm_idea_strategy_status, then the table, the
-- column and the map; and the trigger gtm_campaigns_no_strategy_is_null with
-- its function (below), once no release that writes '' can run.
--
-- A campaign with no strategy. This release stores NULL. The previous
-- release's campaign model holds strategy_id as a plain string (bun
-- "strategy_id,notnull"): bun scans a NULL into it as '' (bun v1.3.0
-- schema.scanString), so it reads such a campaign without error, but every
-- campaign write it makes names strategy_id (campaignUpdateCols), so an edit
-- of that campaign on an old pod, or after a rollback, writes '' back, which
-- the same-org foreign key refuses (there is no strategy ''). The BEFORE
-- trigger gtm_campaigns_no_strategy_is_null stores a written '' as NULL,
-- before the foreign key is checked, so that edit succeeds and the campaign
-- stays standalone.
--
-- Never re-apply this file whole: its ALTERs drop and re-add the CHECKs NOT
-- VALID, undoing 20261201230141's validation.
--
-- Locks. Every statement here changes the catalog and touches no row: the new
-- columns carry constant defaults (no rewrite), DROP NOT NULL scans nothing,
-- every new CHECK is added NOT VALID (20261201230141 validates them), the map
-- table is new and empty (its foreign key checks no row), and a trigger is
-- catalog. The ACCESS EXCLUSIVE (gtm_strategies, gtm_campaigns) and SHARE ROW
-- EXCLUSIVE (gtm_ideas, gtm_strategies, gtm_campaigns) locks are held to this
-- transaction's commit, which follows at once; lock_timeout bounds the wait
-- for them.
--
-- Rollback: none needed. The previous release never names the new columns,
-- the map or the functions; reads every strategy this release writes with a
-- status it knows, except REJECTED (which it shows as unspecified, and lets
-- only a person edit); still has every idea in gtm_ideas; reads a
-- campaign's NULL strategy_id (none exist until this release writes one) as
-- '' and, editing it, writes '' back, which gtm_campaigns_no_strategy_is_null
-- stores as NULL. The write-through trigger keeps carrying its idea writes
-- across.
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
    -- The lifecycle, widened: REJECTED joins; DRAFT stays (a proposal's
    -- stored form, see above) and PROPOSED is admitted for the cleanup PR.
    DROP CONSTRAINT IF EXISTS gtm_strategies_status_check,
    ADD CONSTRAINT gtm_strategies_status_check CHECK (status IN ('GTM_STRATEGY_STATUS_PROPOSED', 'GTM_STRATEGY_STATUS_ACTIVE', 'GTM_STRATEGY_STATUS_DONE', 'GTM_STRATEGY_STATUS_REJECTED', 'GTM_STRATEGY_STATUS_ARCHIVED', 'GTM_STRATEGY_STATUS_DRAFT')) NOT VALID;

-- A campaign may stand alone. The same-org foreign key still holds a set
-- strategy_id (a NULL one matches nothing).
ALTER TABLE gtm_campaigns ALTER COLUMN strategy_id DROP NOT NULL;

-- The previous release writes a standalone campaign's strategy_id as '' (see
-- above): store it as NULL, the no-strategy this release writes, before the
-- foreign key is checked. search_path is pinned and the table named by
-- schema, as for the functions below.
CREATE OR REPLACE FUNCTION public.gtm_campaigns_no_strategy_is_null() RETURNS trigger
LANGUAGE plpgsql
SET search_path = public, pg_temp
AS $$
BEGIN
    NEW.strategy_id := NULLIF(NEW.strategy_id, '');
    RETURN NEW;
END
$$;

DROP TRIGGER IF EXISTS gtm_campaigns_no_strategy_is_null ON public.gtm_campaigns;
CREATE TRIGGER gtm_campaigns_no_strategy_is_null BEFORE INSERT OR UPDATE OF strategy_id ON public.gtm_campaigns
    FOR EACH ROW WHEN (NEW.strategy_id = '') EXECUTE FUNCTION public.gtm_campaigns_no_strategy_is_null();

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

-- The functions below pin search_path (public, then pg_temp last) and name
-- every table by schema, so a caller's search_path never changes what they
-- read or write.

-- The stored strategy status an idea's status maps to (see above).
CREATE OR REPLACE FUNCTION public.gtm_idea_strategy_status(idea_status TEXT) RETURNS TEXT
LANGUAGE sql IMMUTABLE
SET search_path = public, pg_temp
AS $$
    SELECT CASE idea_status
        WHEN 'GTM_IDEA_STATUS_ACCEPTED' THEN 'GTM_STRATEGY_STATUS_ACTIVE'
        WHEN 'GTM_IDEA_STATUS_DONE' THEN 'GTM_STRATEGY_STATUS_DONE'
        WHEN 'GTM_IDEA_STATUS_REJECTED' THEN 'GTM_STRATEGY_STATUS_REJECTED'
        ELSE 'GTM_STRATEGY_STATUS_DRAFT'
    END
$$;

-- Copies the idea p_idea_id into a strategy of its org and maps it (see
-- above), unless it is gone or already mapped. Its row is locked first, so a
-- concurrent copy of the same idea waits, then finds it mapped. The copy
-- migration (20261201230140) and the write-through trigger both call it.
CREATE OR REPLACE FUNCTION public.gtm_copy_idea_to_strategy(p_idea_id TEXT) RETURNS void
LANGUAGE plpgsql
SET search_path = public, pg_temp
AS $$
DECLARE
    i public.gtm_ideas%ROWTYPE;
    sid TEXT;
BEGIN
    -- FOR NO KEY UPDATE serializes with the previous release's UPDATE of
    -- the idea (non-key columns) without blocking the FOR KEY SHARE of its
    -- gtm_items.idea_id foreign-key check.
    SELECT * INTO i FROM public.gtm_ideas WHERE id = p_idea_id FOR NO KEY UPDATE;
    IF NOT FOUND OR EXISTS (SELECT 1 FROM public.gtm_idea_strategy_map m WHERE m.idea_id = p_idea_id) THEN
        RETURN;
    END IF;
    sid := CASE WHEN EXISTS (SELECT 1 FROM public.gtm_strategies s WHERE s.id = i.id) THEN 'idea-' || i.id ELSE i.id END;
    INSERT INTO public.gtm_strategies (
        id, org_id, name, goal_md, target_metric, status, revision, created_by, updated_by, created_at, updated_at,
        library_key, body_md, evidence, source, source_chat_id, tailor_answers, suggested_workflow_md)
    VALUES (
        sid, i.org_id, left(btrim(i.title), 200), '', '', public.gtm_idea_strategy_status(i.status),
        1, i.created_by, i.created_by, i.created_at, i.updated_at,
        i.library_key, i.body_md, i.evidence,
        CASE i.source WHEN 'GTM_IDEA_SOURCE_AGENT' THEN 'GTM_STRATEGY_SOURCE_AGENT' ELSE 'GTM_STRATEGY_SOURCE_HUMAN' END,
        i.source_chat_id, i.tailor_answers, i.suggested_workflow_md);
    INSERT INTO public.gtm_idea_strategy_map (idea_id, org_id, strategy_id, idea_kind, idea_status, idea_campaign_id)
    VALUES (i.id, i.org_id, sid, i.kind, i.status, i.campaign_id);
END
$$;

-- Carries a gtm_ideas write into gtm_strategies (see above), keeping the
-- agents-edit-proposals-only rule across releases. The previous release lets
-- an agent edit an idea's content only while the idea is PROPOSED, and makes
-- every status change a person's (SetIdeaStatus refuses an agent any move).
-- So, on a mapped idea:
--   content (title, body_md, evidence, library_key, tailor_answers,
--   suggested_workflow_md) is carried only while the strategy is still a
--   proposal (stored DRAFT, or PROPOSED once the cleanup PR renames it),
--   or when the idea was not PROPOSED before the
--   edit, which only a person could make. An edit of a PROPOSED idea whose
--   strategy a person here has moved on (ACTIVE, DONE, REJECTED, ARCHIVED)
--   may be an agent's, and is not carried: this release would refuse that
--   agent the same edit. It is still recorded in gtm_ideas.
--   a status change (an UPDATE's; an INSERT re-creating a mapped id changes
--   none) is always carried, mapped as above: only a person makes one, so
--   the latest person's decision stands, on whichever release it was made,
--   as two people's decisions here do; the strategy's revision advances, so
--   an editor holding the old one conflicts.
-- The strategy row is read, and locked, only when there is something to
-- carry.
-- The map row takes the idea's kind, status and campaign either way: they
-- are the idea's own facts (for the cleanup PR), which this release neither
-- reads nor shows, so recording them bypasses nothing.
CREATE OR REPLACE FUNCTION public.gtm_ideas_write_through() RETURNS trigger
LANGUAGE plpgsql
SET search_path = public, pg_temp
AS $$
DECLARE
    sid TEXT;
    -- OLD on an UPDATE; all NULL on an INSERT (an id the map already names),
    -- so every content field counts as changed.
    o public.gtm_ideas%ROWTYPE;
    -- The strategy's stored status, read under its row lock.
    stored TEXT;
    carry_content BOOLEAN;
    content_changed BOOLEAN;
    status_changed BOOLEAN;
BEGIN
    SELECT m.strategy_id INTO sid FROM public.gtm_idea_strategy_map m WHERE m.idea_id = NEW.id;
    IF NOT FOUND THEN
        PERFORM public.gtm_copy_idea_to_strategy(NEW.id);
        RETURN NULL;
    END IF;
    IF TG_OP = 'UPDATE' THEN
        o := OLD;
    END IF;
    content_changed := NEW.title IS DISTINCT FROM o.title OR NEW.body_md IS DISTINCT FROM o.body_md
        OR NEW.evidence IS DISTINCT FROM o.evidence OR NEW.library_key IS DISTINCT FROM o.library_key
        OR NEW.tailor_answers IS DISTINCT FROM o.tailor_answers
        OR NEW.suggested_workflow_md IS DISTINCT FROM o.suggested_workflow_md;
    -- Only an UPDATE changes a status. An INSERT on an id the map already
    -- names (its idea deleted and re-created) has no OLD to compare with, and
    -- must not move a strategy a person here has decided back to DRAFT.
    status_changed := TG_OP = 'UPDATE' AND NEW.status IS DISTINCT FROM OLD.status;
    IF content_changed OR status_changed THEN
        -- FOR NO KEY UPDATE, not FOR UPDATE: it still serializes against
        -- this release's own writes of the strategy (each an UPDATE of
        -- non-key columns), but not against the FOR KEY SHARE that a
        -- foreign-key check takes, so a campaign linked to this strategy is
        -- written meanwhile without waiting (as internal/store
        -- chat_repo_ext.go's admission locks).
        SELECT s.status INTO stored FROM public.gtm_strategies s WHERE s.org_id = NEW.org_id AND s.id = sid FOR NO KEY UPDATE;
        -- Still a proposal: stored as the legacy DRAFT, or as PROPOSED once
        -- the cleanup PR renames it.
        carry_content := stored IN ('GTM_STRATEGY_STATUS_DRAFT', 'GTM_STRATEGY_STATUS_PROPOSED')
            OR coalesce(o.status, NEW.status) <> 'GTM_IDEA_STATUS_PROPOSED';
    END IF;
    IF (carry_content AND content_changed) OR status_changed THEN
        UPDATE public.gtm_strategies s SET
            name = CASE WHEN carry_content AND NEW.title IS DISTINCT FROM o.title THEN left(btrim(NEW.title), 200) ELSE s.name END,
            body_md = CASE WHEN carry_content AND NEW.body_md IS DISTINCT FROM o.body_md THEN NEW.body_md ELSE s.body_md END,
            evidence = CASE WHEN carry_content AND NEW.evidence IS DISTINCT FROM o.evidence THEN NEW.evidence ELSE s.evidence END,
            status = CASE WHEN status_changed THEN public.gtm_idea_strategy_status(NEW.status) ELSE s.status END,
            library_key = CASE WHEN carry_content AND NEW.library_key IS DISTINCT FROM o.library_key THEN NEW.library_key ELSE s.library_key END,
            tailor_answers = CASE WHEN carry_content AND NEW.tailor_answers IS DISTINCT FROM o.tailor_answers THEN NEW.tailor_answers ELSE s.tailor_answers END,
            suggested_workflow_md = CASE WHEN carry_content AND NEW.suggested_workflow_md IS DISTINCT FROM o.suggested_workflow_md THEN NEW.suggested_workflow_md ELSE s.suggested_workflow_md END,
            revision = s.revision + 1,
            updated_at = now()
        WHERE s.org_id = NEW.org_id AND s.id = sid;
    END IF;
    UPDATE public.gtm_idea_strategy_map m
    SET idea_kind = NEW.kind, idea_status = NEW.status, idea_campaign_id = NEW.campaign_id
    WHERE m.idea_id = NEW.id;
    RETURN NULL;
END
$$;

DROP TRIGGER IF EXISTS gtm_ideas_write_through ON public.gtm_ideas;
CREATE TRIGGER gtm_ideas_write_through AFTER INSERT OR UPDATE ON public.gtm_ideas
    FOR EACH ROW EXECUTE FUNCTION public.gtm_ideas_write_through();

COMMENT ON TABLE gtm_ideas IS 'Deprecated: folded into gtm_strategies (20261201230139_gtm_strategies_absorb_ideas, gtm_idea_strategy_map); this release never reads or writes it, and the trigger gtm_ideas_write_through carries the previous release''s writes into gtm_strategies. Dropped by the gtm_ideas cleanup PR.';
COMMENT ON COLUMN gtm_items.idea_id IS 'Deprecated: ideas are folded into gtm_strategies; never written. Dropped by the gtm_ideas cleanup PR.';
