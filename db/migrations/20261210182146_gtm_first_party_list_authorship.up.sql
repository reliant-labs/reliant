-- forge:backward-compatible — additive columns with defaults; previous releases can still read and write the row.

-- Ownership is independent of the writer of the latest whole-row revision.
-- Existing lists conservatively remain person-owned: row authorship cannot
-- establish who last changed each list.
ALTER TABLE gtm_first_party_sources
    ADD COLUMN domains_written_by text NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON' CHECK (domains_written_by IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    ADD COLUMN repos_written_by text NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON' CHECK (repos_written_by IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    ADD COLUMN product_names_written_by text NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON' CHECK (product_names_written_by IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT'));

