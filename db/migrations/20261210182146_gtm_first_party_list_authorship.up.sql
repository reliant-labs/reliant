-- forge:backward-compatible — additive columns with defaults; previous releases can still read and write the row.

-- Ownership is independent of the writer of the latest whole-row revision.
-- Existing lists conservatively remain person-owned: row authorship cannot
-- establish who last changed each list.
ALTER TABLE gtm_first_party_sources
    ADD COLUMN domains_written_by text NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON',
    ADD COLUMN repos_written_by text NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON',
    ADD COLUMN product_names_written_by text NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON',
    ADD COLUMN authorship_revision integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT gtm_first_party_sources_domains_written_by_check CHECK (domains_written_by IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')) NOT VALID,
    ADD CONSTRAINT gtm_first_party_sources_repos_written_by_check CHECK (repos_written_by IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')) NOT VALID,
    ADD CONSTRAINT gtm_first_party_sources_product_names_written_by_check CHECK (product_names_written_by IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')) NOT VALID;

-- New writers stamp authorship_revision with the revision they are writing.
-- Old writers advance only revision. Unlike comparing ownership values, this
-- also distinguishes consecutive agent writes whose ownership stays AGENT.
CREATE FUNCTION gtm_first_party_sources_legacy_authorship() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.authorship_revision <> NEW.revision THEN
        IF NEW.domains IS DISTINCT FROM OLD.domains THEN
            NEW.domains_written_by := 'GTM_ACTOR_KIND_PERSON';
        END IF;
        IF NEW.repos IS DISTINCT FROM OLD.repos THEN
            NEW.repos_written_by := 'GTM_ACTOR_KIND_PERSON';
        END IF;
        IF NEW.product_names IS DISTINCT FROM OLD.product_names THEN
            NEW.product_names_written_by := 'GTM_ACTOR_KIND_PERSON';
        END IF;
        NEW.updated_by_kind := 'GTM_ACTOR_KIND_PERSON';
        NEW.updated_chat_id := '';
        NEW.confirmed_by_person := false;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER gtm_first_party_sources_legacy_authorship
BEFORE UPDATE ON gtm_first_party_sources
FOR EACH ROW EXECUTE FUNCTION gtm_first_party_sources_legacy_authorship();

