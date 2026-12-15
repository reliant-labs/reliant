-- forge:backward-compatible — widens two CHECKs (a superset of the old values), adds NOT NULL columns with constant defaults to gtm_claims and gtm_positioning, and adds two new tables; the previous release never names the new columns or the table, never writes the new values, and its inserts get the defaults.

-- Migration: gtm_sourced_facts_positioning_revisions
-- Created: 2026-12-01T05:46:06Z
--
-- Agents may now propose GTM facts and write the positioning (the
-- save_gtm_fact and save_gtm_positioning tools), so both record who acted,
-- and facts gain a tier an agent can reach with evidence.
--
-- gtm_claims:
--   * created_by_kind: who added the fact, GtmActorKind (PERSON or AGENT;
--     an agent is an agent tool or any credential that is not a person's).
--     Fixed at creation. The web badges an agent's fact "Added by agent".
--   * status gains GTM_CLAIM_STATUS_SOURCED, between UNVERIFIED and
--     VERIFIED: backed by concrete first-party evidence (a commit-pinned repo
--     permalink, a docs page or a product page: source_url, source_kind) and
--     the words quoted from it (excerpt), but not vouched for by a person.
--     An agent may set it; VERIFIED and RETIRED stay a person's.
--     claimcheck accepts a SOURCED fact for first-party product claims only.
--   * source_kind gains GTM_CLAIM_SOURCE_KIND_PRODUCT_PAGE.
--   * gtm_claims_sourced_has_evidence: a SOURCED row has its URL, its kind
--     and a non-empty excerpt. The URL's shape (https; a repo link pinned to
--     a full commit SHA with a line range) is the service's check.
--
-- gtm_positioning gains updated_by_kind (who wrote the latest revision), and
-- gtm_positioning_revisions keeps every revision written from now on, whole
-- (a snapshot, so a person can diff it against the one before and restore
-- it; a restore writes a NEW revision, it never rewinds). Revisions written
-- before this release are not in it.
--
-- Existing rows get the default, PERSON, though some were an agent's:
-- agents could already create UNVERIFIED claims and update the positioning
-- (through an access token, and the earlier agent tools), and nothing
-- recorded who wrote them. That badge gap is accepted. The proto zero
-- (…_UNSPECIFIED) is never stored.
--
-- gtm_positioning_revisions.confirmed_by_person marks an agent's revision
-- that changed fields a person wrote, after the person said yes in the
-- agent's chat (the history shows "Agent, confirmed by <person> in chat").
--
-- gtm_first_party_sources is one row per org, written only by a person: the
-- domains (each covering its subdomains) and repos ("github.com/acme/") that
-- are the org's own, and its product names. A SOURCED claim's evidence must
-- be on one of them: a docs, product or pricing page on a first-party
-- domain, a code permalink under a first-party repo. With no row, nothing
-- can be SOURCED. Claim checks read the product names: a quantity in a
-- sentence that names any other company or product needs a verified fact.
--
-- Every ADD COLUMN has a constant default: a catalog change, no rewrite. The
-- new and widened CHECKs are validated against the existing rows under the
-- lock; both tables hold one small registry / one row per allowlisted org.
-- lock_timeout bounds the wait behind a long transaction, and the next
-- deploy retries. The new table is empty, so its index is built here.
--
-- Rollback: none needed; nothing existing reads the new columns or table. A
-- previous release reading a SOURCED row sees an unknown status and shows it
-- as unspecified.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_claims
    ADD COLUMN created_by_kind TEXT NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON'
        CONSTRAINT gtm_claims_created_by_kind_known
        CHECK (created_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    ADD COLUMN excerpt TEXT NOT NULL DEFAULT ''
        CONSTRAINT gtm_claims_excerpt_len CHECK (length(excerpt) <= 2000);
COMMENT ON COLUMN gtm_claims.created_by_kind IS 'forge:immutable';

ALTER TABLE gtm_claims DROP CONSTRAINT gtm_claims_status_check;
ALTER TABLE gtm_claims ADD CONSTRAINT gtm_claims_status_check
    CHECK (status IN ('GTM_CLAIM_STATUS_VERIFIED', 'GTM_CLAIM_STATUS_UNVERIFIED', 'GTM_CLAIM_STATUS_RETIRED', 'GTM_CLAIM_STATUS_SOURCED'));
ALTER TABLE gtm_claims DROP CONSTRAINT gtm_claims_source_kind_check;
ALTER TABLE gtm_claims ADD CONSTRAINT gtm_claims_source_kind_check
    CHECK (source_kind IN ('GTM_CLAIM_SOURCE_KIND_UNSPECIFIED', 'GTM_CLAIM_SOURCE_KIND_DOCS', 'GTM_CLAIM_SOURCE_KIND_PRICING_CATALOG', 'GTM_CLAIM_SOURCE_KIND_CODE', 'GTM_CLAIM_SOURCE_KIND_PRIMARY_THIRD_PARTY', 'GTM_CLAIM_SOURCE_KIND_PRODUCT_PAGE'));
ALTER TABLE gtm_claims ADD CONSTRAINT gtm_claims_sourced_has_evidence CHECK (
    status <> 'GTM_CLAIM_STATUS_SOURCED'
    OR (source_url <> '' AND source_kind <> 'GTM_CLAIM_SOURCE_KIND_UNSPECIFIED' AND btrim(excerpt) <> ''));

ALTER TABLE gtm_positioning
    ADD COLUMN updated_by_kind TEXT NOT NULL DEFAULT 'GTM_ACTOR_KIND_PERSON'
        CONSTRAINT gtm_positioning_updated_by_kind_known
        CHECK (updated_by_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT'));

-- One row per positioning revision written: the whole record as written,
-- who wrote it, and the revision it restored, if it was a restore.
CREATE TABLE gtm_positioning_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    org_id TEXT NOT NULL CHECK (org_id <> ''),
    revision INTEGER NOT NULL CHECK (revision > 0),
    positioning_md TEXT NOT NULL DEFAULT '',
    audiences TEXT[] NOT NULL DEFAULT '{}',
    business_type TEXT NOT NULL DEFAULT '',
    business_models TEXT[] NOT NULL DEFAULT '{}',
    actor_kind TEXT NOT NULL
        CONSTRAINT gtm_positioning_revisions_actor_kind_known
        CHECK (actor_kind IN ('GTM_ACTOR_KIND_PERSON', 'GTM_ACTOR_KIND_AGENT')),
    actor_user_id TEXT NOT NULL CHECK (actor_user_id <> ''),
    -- The revision a restore copied; NULL for an ordinary write.
    restored_from_revision INTEGER CHECK (restored_from_revision > 0),
    -- An agent's revision the person confirmed in the agent's chat.
    confirmed_by_person BOOLEAN NOT NULL DEFAULT false,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT gtm_positioning_revisions_confirmed_is_agent CHECK (NOT confirmed_by_person OR actor_kind = 'GTM_ACTOR_KIND_AGENT')
);
CREATE UNIQUE INDEX gtm_positioning_revisions_org_id_revision_key ON gtm_positioning_revisions (org_id, revision);

-- The org's own domains and repos, which a SOURCED claim's evidence must be
-- on. Each entry is normalized by the service (lower-cased; a domain a bare
-- host, a repo "host/owner/" or "host/owner/repo/").
CREATE TABLE gtm_first_party_sources (
    org_id TEXT PRIMARY KEY CHECK (org_id <> ''),
    domains TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(domains) <= 50),
    repos TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(repos) <= 50),
    -- The org's own product names ("Acme", "Acme Cloud"), as a person
    -- writes them.
    product_names TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(product_names) <= 20),
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
