-- forge:backward-compatible — widens three CHECKs: every existing row satisfies the new ones, the previous release only ever writes the four older purposes, and each constraint is added NOT VALID so the swap holds its lock for the catalog change only.

-- Migration: llm_usage_purpose_voice
--
-- A live voice call's spoken replies, when they run on the caller's own
-- provider accounts, are model requests of their own purpose: 'voice'. They
-- are kept apart from 'chat' so that what a call used, and who paid for it,
-- can be read without mixing it with agent turns.
--
-- The constraint names are kept, so the generated constraint names do not
-- move. The next migration validates them.
--
-- Rollback: none needed. The previous release never writes 'voice', and reads
-- a purpose as an opaque bucket key.

ALTER TABLE llm_call_usage
    DROP CONSTRAINT llm_call_usage_purpose_check,
    ADD CONSTRAINT llm_call_usage_purpose_check
        CHECK (purpose IN ('chat', 'compaction', 'title', 'draft_automation', 'voice')) NOT VALID;

ALTER TABLE llm_call_usage_daily
    DROP CONSTRAINT llm_call_usage_daily_purpose_check,
    ADD CONSTRAINT llm_call_usage_daily_purpose_check
        CHECK (purpose IN ('chat', 'compaction', 'title', 'draft_automation', 'voice')) NOT VALID;

ALTER TABLE llm_org_usage_daily
    DROP CONSTRAINT llm_org_usage_daily_purpose_check,
    ADD CONSTRAINT llm_org_usage_daily_purpose_check
        CHECK (purpose IN ('chat', 'compaction', 'title', 'draft_automation', 'voice')) NOT VALID;
