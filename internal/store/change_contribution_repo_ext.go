package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
)

// Which run worked on which pull request, and what it cost
// (change_contributions and change_contribution_models; both are
// forge:no-entity, so their columns are named here). The migration
// 20261231223501_change_contributions says what a row means.
//
// The rows are derived from chat_pr_links by the usage retention job, never
// by a link's writer, so a link from any release gets one. Both writes can be
// repeated: every api replica runs the job.

// ListPRLinksToRecord returns up to limit ids, after afterID in id order, of
// the links last written before settled that RecordChangeContribution has
// work for: one with no contribution, or whose source or run changed since.
func ListPRLinksToRecord(ctx context.Context, db orm.Context, settled time.Time, afterID string, limit int) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT l.id FROM chat_pr_links l
		WHERE l.updated_at < ?0 AND l.id > ?1
			AND NOT EXISTS (SELECT 1 FROM change_contributions cc
				WHERE cc.link_id = l.id AND cc.evidence = l.source AND (cc.run_id IS NOT NULL OR l.run_id IS NULL))
		ORDER BY l.id LIMIT ?2`, settled.UTC(), afterID, limit).Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("list pull request links to record: %w", err)
	}
	return ids, nil
}

// RecordChangeContribution writes the contribution a link stands for, or, when
// it has one, brings its evidence up to date. A link that is gone writes
// nothing.
//
// A link names a workflows row, which every run of a chat shares, so the run
// is the one whose step was executing when the link first named that workflow
// (run_linked_at). Steps are pruned, so failing that it is the run of the
// workflow's last model call before that event. A background command's link is written when the command
// ends, which can be in a later run than the one that started it.
func RecordChangeContribution(ctx context.Context, db orm.Context, linkID string) error {
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		// The chat, then the link: the order a purge takes them in. It either
		// waits and then deletes this row with the link, or was first and
		// leaves no link. The link's lock keeps replicas from both writing.
		for _, lock := range []string{
			`SELECT c.id FROM chats c WHERE c.id = (SELECT chat_id FROM chat_pr_links WHERE id = ?0) FOR KEY SHARE`,
			`SELECT id FROM chat_pr_links WHERE id = ?0 FOR UPDATE`,
		} {
			var locked []string
			if err := db.Bun().NewRaw(lock, linkID).Scan(ctx, &locked); err != nil {
				return err
			}
			if len(locked) == 0 {
				return nil
			}
		}
		res, err := db.Bun().NewRaw(`UPDATE change_contributions cc SET evidence = l.source, role = `+contributionRole+`
			FROM chat_pr_links l
			WHERE l.id = ?0 AND cc.link_id = l.id AND (cc.run_id IS NOT NULL OR l.run_id IS NULL)`, linkID).Exec(ctx)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			return err
		}
		// A row here is a link's that has learned its run since: what was
		// added up for the chat is not that run's cost.
		if _, err := db.Bun().NewRaw(`DELETE FROM change_contributions WHERE link_id = ?0`, linkID).Exec(ctx); err != nil {
			return err
		}
		_, err = db.Bun().NewRaw(`INSERT INTO change_contributions
			(id, link_id, org_id, run_id, root_run_id, thread_id, workflow_name, preset, role, evidence)
			SELECT gen_random_uuid()::text, l.id, coalesce(c.org_id, ''),
				coalesce(u.ai_run_id, CASE WHEN w.parent_id IS NULL THEN s.run_id ELSE w.id END, l.run_id),
				coalesce(s.run_id, u.ai_root_run_id), u.thread_id, u.workflow_name, u.preset, `+contributionRole+`, l.source
			FROM (SELECT id, chat_id, run_id, source, coalesce(run_linked_at, created_at) AS attributed_at FROM chat_pr_links) l
			JOIN chats c ON c.id = l.chat_id
			LEFT JOIN workflows w ON w.id = l.run_id
			LEFT JOIN LATERAL (SELECT se.run_id FROM step_executions se
				WHERE se.workflow_id = l.run_id AND se.run_id IS NOT NULL
					AND se.created_at >= l.attributed_at AND se.created_at < l.attributed_at + interval '1 day'
					AND se.created_at - coalesce(se.duration_ms, 0) * interval '1 millisecond' <= l.attributed_at
				ORDER BY se.created_at LIMIT 1) s ON true
			LEFT JOIN LATERAL (SELECT x.ai_run_id, x.ai_root_run_id, x.thread_id, x.workflow_name, x.preset FROM llm_call_usage x
				WHERE x.chat_id = l.chat_id AND x.workflow_id = l.run_id AND x.ai_root_run_id IS NOT NULL
					AND (s.run_id IS NULL OR x.ai_root_run_id = s.run_id) AND x.created_at <= l.attributed_at
				ORDER BY x.created_at DESC LIMIT 1) u ON true
			WHERE l.id = ?0`, linkID).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("record the contribution of link %s: %w", linkID, err)
	}
	return nil
}

// contributionRole is what link l says its run did: a link that names a run
// names the one that opened the pull request.
const contributionRole = `CASE WHEN l.run_id IS NOT NULL THEN 'opened' END`

// ListContributionsToFreeze returns up to limit ids, after afterID in id
// order, of the contributions whose chat made calls up to through that
// FreezeContributionCost has not looked at.
func ListContributionsToFreeze(ctx context.Context, db orm.Context, through time.Time, afterID string, limit int) ([]string, error) {
	var ids []string
	if err := db.Bun().NewRaw(`SELECT cc.id FROM change_contributions cc
		JOIN chat_pr_links l ON l.id = cc.link_id
		WHERE cc.id > ?1 AND (cc.cost_frozen_through IS NULL OR EXISTS (SELECT 1 FROM llm_call_usage u
			WHERE u.chat_id = l.chat_id AND u.created_at > cc.cost_frozen_through AND u.created_at <= ?0))
		ORDER BY cc.id LIMIT ?2`, through.UTC(), afterID, limit).Scan(ctx, &ids); err != nil {
		return nil, fmt.Errorf("list contributions to freeze: %w", err)
	}
	return ids, nil
}

// FreezeContributionCost adds the calls of a contribution's run, its
// sub-agents' included (ai_root_run_id), made since the last freeze and up to
// through, and moves cost_frozen_through there. Each call is added once: the
// sums and the mark commit together, under the row's lock. through must be
// far enough back that no call made before it is still being written.
//
// A contribution whose root run is not known takes its chat's calls up to the
// link instead, so that later, unrelated work in the chat never counts.
func FreezeContributionCost(ctx context.Context, db orm.Context, id string, through time.Time) error {
	through = through.UTC()
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		var rows []struct {
			ChatID, OrgID, RootRunID string
			LinkedAt                 time.Time
			CostFrozenThrough        *time.Time
		}
		// SKIP LOCKED: another replica is on it.
		if err := db.Bun().NewRaw(`SELECT l.chat_id, cc.org_id, coalesce(cc.root_run_id, '') AS root_run_id,
				coalesce(l.run_linked_at, l.created_at) AS linked_at, cc.cost_frozen_through
			FROM change_contributions cc JOIN chat_pr_links l ON l.id = cc.link_id
			WHERE cc.id = ?0 AND (cc.cost_frozen_through IS NULL OR cc.cost_frozen_through < ?1)
			FOR UPDATE OF cc SKIP LOCKED`, id, through).Scan(ctx, &rows); err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		c, until := rows[0], through
		if c.RootRunID == "" && c.LinkedAt.Before(until) {
			until = c.LinkedAt.UTC()
		}
		if _, err := db.Bun().NewRaw(`INSERT INTO change_contribution_models AS m
			(contribution_id, provider, model, paid_by_org, calls, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
				reported_cost_usd_nanos, estimated_cost_usd_nanos, unpriced_calls, unknown_cost_calls)
			SELECT ?0::text, provider, model, coalesce(funding IN ('org_key', 'org_seat', 'org_wallet') AND funding_org_id = ?1, false) AS by_org,
				count(*), sum(input_tokens)::bigint, sum(output_tokens)::bigint, sum(cache_read_tokens)::bigint, sum(cache_write_tokens)::bigint,
				(sum(cost_usd_nanos) FILTER (WHERE cost_basis = 'reported'))::bigint,
				(sum(cost_usd_nanos) FILTER (WHERE cost_basis = 'estimated'))::bigint,
				count(*) FILTER (WHERE cost_basis = 'unpriced'), count(*) FILTER (WHERE cost_basis IS NULL)
			FROM llm_call_usage
			WHERE chat_id = ?2 AND (?3 = '' OR ai_root_run_id = ?3)
				AND created_at <= ?4 AND (?5::timestamptz IS NULL OR created_at > ?5::timestamptz)
			GROUP BY provider, model, by_org
			ON CONFLICT (contribution_id, provider, model, paid_by_org) DO UPDATE SET
				calls = m.calls + EXCLUDED.calls,
				input_tokens = m.input_tokens + EXCLUDED.input_tokens,
				output_tokens = m.output_tokens + EXCLUDED.output_tokens,
				cache_read_tokens = m.cache_read_tokens + EXCLUDED.cache_read_tokens,
				cache_write_tokens = m.cache_write_tokens + EXCLUDED.cache_write_tokens,
				reported_cost_usd_nanos = coalesce(m.reported_cost_usd_nanos + EXCLUDED.reported_cost_usd_nanos,
					m.reported_cost_usd_nanos, EXCLUDED.reported_cost_usd_nanos),
				estimated_cost_usd_nanos = coalesce(m.estimated_cost_usd_nanos + EXCLUDED.estimated_cost_usd_nanos,
					m.estimated_cost_usd_nanos, EXCLUDED.estimated_cost_usd_nanos),
				unpriced_calls = m.unpriced_calls + EXCLUDED.unpriced_calls,
				unknown_cost_calls = m.unknown_cost_calls + EXCLUDED.unknown_cost_calls`,
			id, c.OrgID, c.ChatID, c.RootRunID, until, c.CostFrozenThrough).Exec(ctx); err != nil {
			return err
		}
		_, err := db.Bun().NewRaw(`UPDATE change_contributions SET cost_frozen_through = ?1 WHERE id = ?0`, id, through).Exec(ctx)
		return err
	})
	if err != nil {
		return fmt.Errorf("freeze the cost of contribution %s: %w", id, err)
	}
	return nil
}
