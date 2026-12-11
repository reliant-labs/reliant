-- forge:backward-compatible — validates existing gtm_claims rows against the provenance CHECKs the previous migration added NOT VALID; every existing row holds the defaults ('') those CHECKs admit, and nothing is written.

-- Migration: gtm_claims_verified_by_agent_validate
-- Created: 2026-12-11T09:36:21Z
--
-- 20261210225522_gtm_claims_verified_by_agent added the provenance CHECKs
-- NOT VALID, so it never scanned gtm_claims under ACCESS EXCLUSIVE. Validate
-- them here, in their own transaction: VALIDATE CONSTRAINT holds SHARE
-- UPDATE EXCLUSIVE, which blocks neither reads nor writes of gtm_claims
-- while it scans.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_claims
    VALIDATE CONSTRAINT gtm_claims_verified_by_kind_known,
    VALIDATE CONSTRAINT gtm_claims_verification_method_known,
    VALIDATE CONSTRAINT gtm_claims_verification_pairs;
