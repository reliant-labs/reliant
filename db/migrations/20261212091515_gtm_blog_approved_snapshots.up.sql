-- forge:backward-compatible — Adds immutable approved text; existing columns and constraints are unchanged.
-- Verify: SELECT to_regclass('public.gtm_blog_post_snapshots');
CREATE TABLE gtm_blog_post_snapshots (
    publication_id text PRIMARY KEY REFERENCES gtm_publications(id) ON DELETE CASCADE,
    org_id text NOT NULL,
    title text NOT NULL,
    body_md text NOT NULL
);
-- Existing publications have no provable approved text. Do not backfill from
-- mutable items: they require a fresh approval before they can be rendered.
