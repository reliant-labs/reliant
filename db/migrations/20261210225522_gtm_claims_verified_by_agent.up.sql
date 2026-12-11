-- forge:backward-compatible — adds defaulted provenance columns and paired CHECKs (NOT VALID; validated in the next file); legacy verification writes clear agent ownership via a trigger, and empty provenance on a VERIFIED row reads as a person's verification.

-- Migration: gtm_claims_verified_by_agent
-- Created: 2026-12-10T17:46:37Z
--
-- An agent may now set a fact VERIFIED, but only on evidence the server
-- checks itself: it fetches the source (public https, size and time
-- bounded, through the deployment's egress guard) and finds the excerpt in
-- it. Each verification records who and how, so a person can tell an
-- agent's apart from their own and revert it:
--   * verified_by_kind: GtmActorKind of the verifier (verified_by is the
--     person, or the person the agent acted for).
--   * verification_method: GtmVerificationMethod, PERSON (a person vouched),
--     QUOTE_FOUND (the server found the excerpt on the page at source_url,
--     at verified_at) or CODE_PERMALINK (the server found it in the file at
--     the commit a repo permalink pins).
-- Both are '' on a row that is not verified, and on one a release before
-- this verified (a person: agents could not verify until now).
--
-- The CHECK pairs them only (a person's verification is PERSON, an agent's
-- one of the server-checked methods); it names no status or excerpt, so a
-- previous release that retires or edits a row keeps working.
--
-- Every ADD COLUMN has a constant default: a catalog change, no rewrite.
-- The CHECKs are added NOT VALID, so this file never scans gtm_claims under
-- its ACCESS EXCLUSIVE lock: new and updated rows are checked from here on,
-- and 20261211093621_gtm_claims_verified_by_agent_validate validates the
-- existing rows (all '', which every CHECK admits) under SHARE UPDATE
-- EXCLUSIVE, which blocks neither reads nor writes. lock_timeout bounds the
-- wait for the lock behind a long transaction, and the next deploy retries.
--
-- Rollback: none needed; the previous release never reads the new columns.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_claims
    ADD COLUMN verification_revision INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN verified_by_kind TEXT NOT NULL DEFAULT '',
    ADD COLUMN verification_method TEXT NOT NULL DEFAULT '',
    ADD CONSTRAINT gtm_claims_verified_by_kind_known
        CHECK (verified_by_kind IN ('', 'GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')) NOT VALID,
    ADD CONSTRAINT gtm_claims_verification_method_known
        CHECK (verification_method IN ('', 'GTM_VERIFICATION_METHOD_PERSON', 'GTM_VERIFICATION_METHOD_QUOTE_FOUND', 'GTM_VERIFICATION_METHOD_CODE_PERMALINK')) NOT VALID,
    ADD CONSTRAINT gtm_claims_verification_pairs CHECK (
        (verified_by_kind = '' AND verification_method = '')
        OR (verified_by_kind = 'GTM_ACTOR_KIND_PERSON' AND verification_method = 'GTM_VERIFICATION_METHOD_PERSON')
        OR (verified_by_kind = 'GTM_ACTOR_KIND_AGENT'
            AND verification_method IN ('GTM_VERIFICATION_METHOD_QUOTE_FOUND', 'GTM_VERIFICATION_METHOD_CODE_PERMALINK'))) NOT VALID;

-- New writers stamp the revision even when the provenance values stay the
-- same (agent re-verification). Legacy writers cannot supply that stamp.
-- Clear inherited provenance when they change verification or its evidence.
CREATE FUNCTION gtm_claims_legacy_verification() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.verification_revision <> NEW.revision AND (
        NEW.verified_by IS DISTINCT FROM OLD.verified_by
        OR NEW.verified_at IS DISTINCT FROM OLD.verified_at
        OR NEW.status IS DISTINCT FROM OLD.status
        OR NEW.source_url IS DISTINCT FROM OLD.source_url
        OR NEW.source_kind IS DISTINCT FROM OLD.source_kind
        OR NEW.excerpt IS DISTINCT FROM OLD.excerpt
    ) THEN
        NEW.verified_by_kind := '';
        NEW.verification_method := '';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER gtm_claims_legacy_verification
BEFORE UPDATE ON gtm_claims
FOR EACH ROW EXECUTE FUNCTION gtm_claims_legacy_verification();
