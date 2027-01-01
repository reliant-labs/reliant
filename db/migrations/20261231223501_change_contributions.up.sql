-- forge:backward-compatible — two new tables the previous release never names. Its deletes of chat_pr_links (chat, project and account purge, and an inferred link an explicit one replaces) cascade to them, so it neither fails on a row nor leaves one behind.

-- Migration: change_contributions
-- Created: 2026-12-31T22:35:01Z
--
-- Which run worked on which pull request, and what that run's model calls
-- cost. llm_call_usage rows, the only record of a run's cost, are deleted 90
-- days after the call, so the cost of a linked run is added up here first.
--
-- change_contributions is one row per (chat_pr_links row, run). The link names
-- the chat, its owner, the project and the pull request; they are not copied,
-- so they cannot disagree with it. store.RecordChangeContribution derives the
-- rows from the links, for old links and new ones alike: that is the backfill,
-- and it also picks up a link the previous release writes during a rollout.
--
-- change_contribution_models is the run's calls summed per model. Calls are
-- added once each, about an hour after they were made, up to
-- cost_frozen_through (store.FreezeContributionCost), so a run that goes on
-- after its pull request opened keeps adding and nothing is ever recounted.
-- The retention prune keeps a call until it is added, for at most
-- store.LLMUsageFreezeGrace; a call deleted unadded counts in cost_lost_calls.
--
-- Two contributions can hold the same calls: two pull requests of one run each
-- hold that run's whole cost, and a row with no root_run_id its chat's. A
-- reader that sums over pull requests has to split them.
--
-- Deleting the link deletes both rows. Nothing here may outlive its chat or
-- its owner's account (owner, 2026-12-31): only the insights team rollups,
-- which name no chat, person or pull request, keep an org's totals.
--
-- IDS, LABELS AND COUNTS ONLY: TestLLMUsageTablesHoldNoContent lists these
-- columns exactly.
--
-- Post-deploy verification (prod): 0 within two hours of the deploy:
--   SELECT count(*) FROM chat_pr_links l LEFT JOIN change_contributions c ON c.link_id = l.id
--   WHERE l.updated_at < now() - interval '2 hours' AND c.cost_frozen_through IS NULL
--
-- Rollback: none needed. The rows stop growing, and the next upgrade adds what
-- was made meanwhile, as long as it comes within the calls' 90 days.
CREATE TABLE change_contributions (
    id                  text PRIMARY KEY,
    link_id             text NOT NULL REFERENCES chat_pr_links (id) ON DELETE CASCADE,
    -- The chat's org when the row was written; '' for none.
    org_id              text NOT NULL DEFAULT '',
    -- The run that acted and the root of its spawn chain, as
    -- llm_call_usage.ai_run_id and ai_root_run_id name them. run_id is NULL
    -- when the link names no run. root_run_id is NULL when it is not known;
    -- the cost is then that of the chat's calls up to the link.
    run_id              text,
    root_run_id         text,
    thread_id           text,
    workflow_name       text,
    preset              text,
    -- What the run did to the pull request; NULL when no run is named.
    role                text CHECK (role IN ('opened', 'pushed')),
    -- How it is known. shim (the chat's machine reported it) and marker are
    -- unverified, head_ref is inferred: see core.ChatPRLinkShim before showing one.
    evidence            text NOT NULL CHECK (evidence IN ('integration', 'worktree_pr', 'shim', 'marker', 'head_ref')),
    -- Calls made up to here are in change_contribution_models. NULL: none yet.
    -- Calls more than 90 days older than created_at were already gone.
    cost_frozen_through timestamp with time zone,
    cost_lost_calls     bigint NOT NULL DEFAULT 0 CHECK (cost_lost_calls >= 0),
    created_at          timestamp with time zone NOT NULL DEFAULT now(),
    UNIQUE NULLS NOT DISTINCT (link_id, run_id)
);
COMMENT ON TABLE change_contributions IS 'forge:no-entity';

CREATE TABLE change_contribution_models (
    contribution_id          text NOT NULL REFERENCES change_contributions (id) ON DELETE CASCADE,
    provider                 text NOT NULL,
    model                    text NOT NULL,
    -- The contribution's org paid. A false row is a personal account's, or a
    -- payer that is not known, and is never shown as the org's spend.
    paid_by_org              boolean NOT NULL,
    calls                    bigint NOT NULL,
    input_tokens             bigint NOT NULL,
    output_tokens            bigint NOT NULL,
    cache_read_tokens        bigint NOT NULL,
    cache_write_tokens       bigint NOT NULL,
    -- NULL when no call has such a cost: unknown, never zero.
    reported_cost_usd_nanos  bigint,
    estimated_cost_usd_nanos bigint,
    -- Calls with no per-call price (a subscription, a local model), and calls
    -- whose cost was not reported.
    unpriced_calls           bigint NOT NULL,
    unknown_cost_calls       bigint NOT NULL,
    PRIMARY KEY (contribution_id, provider, model, paid_by_org),
    CONSTRAINT change_contribution_models_counts_nonnegative CHECK (
        calls > 0 AND input_tokens >= 0 AND output_tokens >= 0 AND cache_read_tokens >= 0 AND cache_write_tokens >= 0
        AND reported_cost_usd_nanos >= 0 AND estimated_cost_usd_nanos >= 0
        AND unpriced_calls >= 0 AND unknown_cost_calls >= 0 AND unpriced_calls + unknown_cost_calls <= calls),
    CONSTRAINT change_contribution_models_cost_has_a_priced_call CHECK (
        (reported_cost_usd_nanos IS NOT NULL OR estimated_cost_usd_nanos IS NOT NULL) = (unpriced_calls + unknown_cost_calls < calls))
);
COMMENT ON TABLE change_contribution_models IS 'forge:no-entity';
