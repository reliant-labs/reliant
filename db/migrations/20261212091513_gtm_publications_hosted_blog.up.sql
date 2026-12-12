-- forge:backward-compatible — widens three CHECKs on gtm_publications and adds a nullable column; every row the previous release could write still passes, and the previous release never reads the table

-- Migration: gtm_publications_hosted_blog
-- Created: 2026-12-11T09:50:35Z
--
-- A post published to the org's hosted GTM blog (gtm_blogs) is a publication
-- like any other: source HOSTED_BLOG, integration kind 'hosted_blog', the
-- post's slug as its external_post_id (so published_has_record already holds
-- for it) and its URL on the blog as post_url. A person's press publishes it
-- (gtm.Service.PublishItemToBlog); its approval_hash binds the text they
-- approved.
--
--   - source admits GTM_PUBLICATION_SOURCE_HOSTED_BLOG;
--   - connection_id may be '' on a HOSTED_BLOG row (the blog is the
--     platform's, not a person's connection);
--   - status admits GTM_PUBLICATION_STATUS_WITHDRAWN: a post that was on
--     the blog and a person took down. It is neither live nor a failed
--     attempt, so the one-live index frees the item for a new publication;
--   - publish_at: a press on a post scheduled for later holds the
--     publication (HELD) until then, and the blog publisher workflow
--     publishes it at that time under the person's approval of its hash
--     (design D6). NULL for every other row.
-- The constraint names are kept, so the generated GtmPublicationConstraint*
-- names do not move.
--
-- The table is small (rows are one per post a person publishes), so
-- re-checking the constraints while the ALTER holds its lock is brief.
--
-- Post-deploy verification (prod):
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_publications hosted blog" \
--     "SELECT conname FROM pg_constraint WHERE conrelid = 'gtm_publications'::regclass AND pg_get_constraintdef(oid) LIKE '%HOSTED_BLOG%'"
--
-- Rollback: none needed. The previous release never names this table; a
-- HOSTED_BLOG row it cannot write does not affect it.

ALTER TABLE gtm_publications
    ADD COLUMN publish_at TIMESTAMPTZ,
    DROP CONSTRAINT gtm_publications_source_check,
    ADD CONSTRAINT gtm_publications_source_check CHECK (source IN ('GTM_PUBLICATION_SOURCE_DIALOG',
        'GTM_PUBLICATION_SOURCE_AGENT_CARD', 'GTM_PUBLICATION_SOURCE_RESOLVED',
        'GTM_PUBLICATION_SOURCE_COMPOSE', 'GTM_PUBLICATION_SOURCE_HOSTED_BLOG')),
    DROP CONSTRAINT gtm_publications_connection_id_check,
    ADD CONSTRAINT gtm_publications_connection_id_check CHECK (
        connection_id <> '' OR source IN ('GTM_PUBLICATION_SOURCE_COMPOSE', 'GTM_PUBLICATION_SOURCE_HOSTED_BLOG')),
    DROP CONSTRAINT gtm_publications_status_check,
    ADD CONSTRAINT gtm_publications_status_check CHECK (status IN ('GTM_PUBLICATION_STATUS_HELD',
        'GTM_PUBLICATION_STATUS_PUBLISHED', 'GTM_PUBLICATION_STATUS_NOT_PUBLISHED',
        'GTM_PUBLICATION_STATUS_WITHDRAWN'));
