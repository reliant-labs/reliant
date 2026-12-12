-- forge:backward-compatible — a new partial index; the previous release never writes a hosted_blog row, so nothing it writes can violate it

-- Migration: gtm_publications_hosted_blog_slug_idx
-- Created: 2026-12-11T09:50:56Z
--
-- One live post per slug on an org's hosted blog: a post's slug is its path
-- on the blog (/<slug>/), so two live posts may never share one. The
-- database refuses the second; gtm.Service picks a free slug first.
--
-- CONCURRENTLY, so it is the only statement in this file
-- (internal/db/SCHEMA.md).
--
-- Rollback: none needed.

CREATE UNIQUE INDEX CONCURRENTLY gtm_publications_hosted_blog_slug_idx ON gtm_publications (org_id, external_post_id)
    WHERE integration_kind = 'hosted_blog' AND status IN ('GTM_PUBLICATION_STATUS_HELD', 'GTM_PUBLICATION_STATUS_PUBLISHED');
