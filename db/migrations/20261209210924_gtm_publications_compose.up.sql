-- forge:backward-compatible — widens three CHECKs on gtm_publications to admit a COMPOSE row; every row the previous release could write still passes, and the previous release never reads the table

-- Migration: gtm_publications_compose
-- Created: 2026-12-09T21:09:24Z
--
-- GTM social publishing, first version: compose links. A person opens the
-- network's own compose page with the approved post's text prefilled
-- (LinkedIn, X, Bluesky, Reddit, Hacker News), posts it there, and pastes
-- the post's URL back on the item. That is recorded as a publication with
-- source COMPOSE, PUBLISHED at once, in the same transaction that marks the
-- item PUBLISHED with the URL (gtm.Service.RecordItemPublication).
--
-- A COMPOSE row has no Reliant connection (nothing was posted through an
-- integration) and no network post id (the person pastes a URL, not an id),
-- so:
--   - source admits GTM_PUBLICATION_SOURCE_COMPOSE;
--   - connection_id may be '' on a COMPOSE row only;
--   - published_has_record accepts a COMPOSE row's URL and time as its record,
--     as it already does a person's RESOLVED settlement.
-- The constraint names are kept, so the generated GtmPublicationConstraint*
-- names do not move.
--
-- The table is small (it is new; rows are one per post a person makes), so
-- re-checking the three constraints while the ALTER holds its lock is brief.
--
-- Post-deploy verification (prod): the widened constraints are in place:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm_publications compose constraints" \
--     "SELECT conname FROM pg_constraint WHERE conrelid = 'gtm_publications'::regclass AND pg_get_constraintdef(oid) LIKE '%COMPOSE%'"
--
-- Rollback: none needed. The previous release never names this table; a
-- COMPOSE row it cannot write does not affect it.

ALTER TABLE gtm_publications
    DROP CONSTRAINT gtm_publications_source_check,
    ADD CONSTRAINT gtm_publications_source_check CHECK (source IN ('GTM_PUBLICATION_SOURCE_DIALOG',
        'GTM_PUBLICATION_SOURCE_AGENT_CARD', 'GTM_PUBLICATION_SOURCE_RESOLVED',
        'GTM_PUBLICATION_SOURCE_COMPOSE')),
    DROP CONSTRAINT gtm_publications_connection_id_check,
    ADD CONSTRAINT gtm_publications_connection_id_check CHECK (
        connection_id <> '' OR source = 'GTM_PUBLICATION_SOURCE_COMPOSE'),
    DROP CONSTRAINT gtm_publications_published_has_record,
    ADD CONSTRAINT gtm_publications_published_has_record CHECK (
        status <> 'GTM_PUBLICATION_STATUS_PUBLISHED'
        OR (external_post_id <> '' OR source IN ('GTM_PUBLICATION_SOURCE_RESOLVED', 'GTM_PUBLICATION_SOURCE_COMPOSE'))
           AND post_url IS NOT NULL AND published_at IS NOT NULL);
