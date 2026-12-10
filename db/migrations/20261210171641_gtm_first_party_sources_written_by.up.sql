-- forge:backward-compatible — adds three NOT NULL columns with constant defaults to gtm_first_party_sources; the previous release never names them, and its writes (a person's) get the defaults, which say a person wrote the row.

-- Migration: gtm_first_party_sources_written_by
-- Created: 2026-12-10T17:16:41Z
--
-- Agents may now set the org's first-party sources (the
-- save_gtm_first_party_sources tool), so the row records who acted, as
-- gtm_positioning does:
--   * updated_by_kind: who wrote the latest revision, GtmActorKind (PERSON
--     or AGENT). The web shows an agent's as "Set by an agent".
--   * updated_chat_id: the agent's chat, when an agent wrote it from one;
--     '' for a person, and for an agent with no chat (an access token).
--   * confirmed_by_person: an agent's write that changed lists a person
--     set, after the person said yes in the agent's chat.
--
-- Existing rows get the default, PERSON: until this release only a person
-- could write them, so the default is true of every one.
--
-- Every ADD COLUMN has a constant default: a catalog change, no rewrite. The
-- CHECKs are validated under the lock against one row per allowlisted org;
-- lock_timeout bounds the wait behind a long transaction, and the next
-- deploy retries.
--
-- Rollback: none needed; the previous release never reads the new columns.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_first_party_sources
    ADD COLUMN updated_by_kind TEXT NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON'
        CONSTRAINT gtm_first_party_sources_updated_by_kind_known
        CHECK (updated_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    ADD COLUMN updated_chat_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN confirmed_by_person BOOLEAN NOT NULL DEFAULT false,
    ADD CONSTRAINT gtm_first_party_sources_agent_fields CHECK (
        updated_by_kind = 'GTM_ACTOR_KIND_AGENT' OR (updated_chat_id = '' AND NOT confirmed_by_person));
