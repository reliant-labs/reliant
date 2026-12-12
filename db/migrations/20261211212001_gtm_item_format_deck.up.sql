-- forge:backward-compatible — widens five CHECKs that list the item formats to admit GTM_ITEM_FORMAT_DECK; every row the previous release wrote still satisfies them, and it reads a DECK item's format as unknown (UNSPECIFIED), never fails on it.

-- Migration: gtm_item_format_deck
-- Created: 2026-12-11T09:20:13Z
--
-- A new item format, DECK (research/gtm/phase4/design-repo-free-gtm.md §2.5,
-- G5): a slide deck written as markdown, one slide per section, which the
-- deck renderer (internal/gtm/deck) turns into an HTML presentation. The
-- CHECKs that list every format admit it: the item's own format, a
-- campaign's planned formats, a campaign template's default formats, a
-- format-scoped style guide's scope_ref, and a draft-feedback row's format.
-- (An auto-approve rule never covers a deck: gtm_auto_rules_approve_formats
-- is left as it is, and the domain refuses DECK in one.)
--
-- Each DROP and ADD is one ALTER TABLE: one lock, and no instant without the
-- constraint. The new CHECKs are added NOT VALID, so the ACCESS EXCLUSIVE
-- lock is held for the catalog change only, never a scan; lock_timeout bounds
-- the wait. 20261211212002_gtm_item_format_deck_validate validates the
-- existing rows in its own transaction. Every existing row satisfied the
-- narrower CHECK each replaces, so validation cannot fail.
--
-- Post-deploy verification (prod): see the validate migration.
--
-- Rollback: none needed. The previous release writes none of the new value.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_items
    DROP CONSTRAINT gtm_items_format_check,
    ADD CONSTRAINT gtm_items_format_check CHECK (format IN ('GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER', 'GTM_ITEM_FORMAT_DECK')) NOT VALID;

ALTER TABLE gtm_campaigns
    DROP CONSTRAINT gtm_campaigns_planned_formats_known,
    ADD CONSTRAINT gtm_campaigns_planned_formats_known CHECK (planned_formats <@ ARRAY['GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER', 'GTM_ITEM_FORMAT_DECK']::TEXT[]) NOT VALID;

ALTER TABLE gtm_campaign_templates
    DROP CONSTRAINT gtm_campaign_templates_default_formats_known,
    ADD CONSTRAINT gtm_campaign_templates_default_formats_known CHECK (default_formats <@ ARRAY['GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER', 'GTM_ITEM_FORMAT_DECK']::TEXT[]) NOT VALID;

ALTER TABLE gtm_style_guides
    DROP CONSTRAINT gtm_style_guides_scope_ref_shape,
    ADD CONSTRAINT gtm_style_guides_scope_ref_shape CHECK (CASE scope
        WHEN 'GTM_STYLE_SCOPE_ORG' THEN scope_ref = ''
        WHEN 'GTM_STYLE_SCOPE_FORMAT' THEN scope_ref IN ('GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER', 'GTM_ITEM_FORMAT_DECK')
        ELSE scope_ref <> ''
    END) NOT VALID;

ALTER TABLE gtm_draft_feedback
    DROP CONSTRAINT gtm_draft_feedback_format_check,
    ADD CONSTRAINT gtm_draft_feedback_format_check CHECK (format IN ('GTM_ITEM_FORMAT_SHORT_POST', 'GTM_ITEM_FORMAT_LONG_POST', 'GTM_ITEM_FORMAT_EMAIL', 'GTM_ITEM_FORMAT_COLD_OUTREACH', 'GTM_ITEM_FORMAT_VIDEO', 'GTM_ITEM_FORMAT_MEDIA_PITCH', 'GTM_ITEM_FORMAT_AD', 'GTM_ITEM_FORMAT_OTHER', 'GTM_ITEM_FORMAT_DECK')) NOT VALID;
