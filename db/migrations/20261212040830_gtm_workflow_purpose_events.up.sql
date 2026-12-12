-- forge:backward-compatible — widens the purpose CHECKs of gtm_campaign_workflows and gtm_workflow_templates by two values (and the signal watcher's, #4434, so the order of the two migrations does not matter) (NOT VALID, validated in 20261212040831_gtm_workflow_purpose_events_validate); every value the previous release writes is still admitted, and it never writes the new ones.

-- Migration: gtm_workflow_purpose_events
-- Created: 2026-12-11T03:24:50Z
--
-- The GTM event workflows' purposes (research/gtm/phase4/design-events.md
-- §6): GTM_WORKFLOW_PURPOSE_EVENT_FINDER (the weekly event finder) and
-- GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP (drafts follow-ups to the people met
-- at an attended event). Both are org-wide, like the reply watcher: their
-- templates declare no campaign_id.
--
-- The CHECKs also admit GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH (10, the signal
-- inbox's watcher, reliant #4434), so whichever of the two migrations runs
-- last, neither narrows away the other's purpose. Until that purpose ships,
-- nothing writes it.
--
-- Each CHECK is dropped and added again, wider, NOT VALID in one ALTER (the
-- catalog change only, never a scan under ACCESS EXCLUSIVE); the next
-- migration validates the existing rows in its own transaction.
-- lock_timeout bounds the wait behind a long transaction, and the next
-- deploy retries.
--
-- Post-deploy verification (prod): no row uses the new values yet:
--   reliant forge db query prod --database reliant --confirm-env prod \
--     --reason "verify gtm workflow purposes" \
--     "SELECT (SELECT count(*) FROM gtm_workflow_templates WHERE purpose LIKE 'GTM_WORKFLOW_PURPOSE_EVENT_%'), (SELECT count(*) FROM gtm_campaign_workflows WHERE purpose LIKE 'GTM_WORKFLOW_PURPOSE_EVENT_%')"
--
-- Rollback: none needed. The previous release reads a row of a new purpose
-- as an unknown purpose (its enum's zero on the wire) and writes none.
SET LOCAL lock_timeout = '5s';

ALTER TABLE gtm_campaign_workflows
    DROP CONSTRAINT IF EXISTS gtm_campaign_workflows_purpose_known,
    ADD CONSTRAINT gtm_campaign_workflows_purpose_known CHECK (purpose IN ('GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER', 'GTM_WORKFLOW_PURPOSE_DRAFTER', 'GTM_WORKFLOW_PURPOSE_REPLY_WATCHER', 'GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER', 'GTM_WORKFLOW_PURPOSE_CRM_SYNC', 'GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER', 'GTM_WORKFLOW_PURPOSE_OTHER', 'GTM_WORKFLOW_PURPOSE_EVENT_FINDER', 'GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP', 'GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH')) NOT VALID;
ALTER TABLE gtm_workflow_templates
    DROP CONSTRAINT IF EXISTS gtm_workflow_templates_purpose_known,
    ADD CONSTRAINT gtm_workflow_templates_purpose_known CHECK (purpose IN ('GTM_WORKFLOW_PURPOSE_PROSPECT_FINDER', 'GTM_WORKFLOW_PURPOSE_DRAFTER', 'GTM_WORKFLOW_PURPOSE_REPLY_WATCHER', 'GTM_WORKFLOW_PURPOSE_FOLLOW_UP_SENDER', 'GTM_WORKFLOW_PURPOSE_CRM_SYNC', 'GTM_WORKFLOW_PURPOSE_BLOG_PUBLISHER', 'GTM_WORKFLOW_PURPOSE_OTHER', 'GTM_WORKFLOW_PURPOSE_EVENT_FINDER', 'GTM_WORKFLOW_PURPOSE_EVENT_FOLLOW_UP', 'GTM_WORKFLOW_PURPOSE_SIGNAL_WATCH')) NOT VALID;
