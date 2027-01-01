package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Which chats made a pull request, and what that cost: the reads behind
// ChangeAttributionService. They join chat_pr_links with llm_call_usage, whose
// rows are deleted after llmusage.Retention. No entity owns the file.

// ListChangeLinks returns the chats linked to the queried pull requests, by
// number, then oldest first. It checks no access: the caller decides on each
// link's Chat, Source and author.
//
// A chat of a project scheduled for deletion is returned with ProjectDeleted
// set, which authz reads as absent.
func ListChangeLinks(ctx context.Context, db orm.Context, q core.ChangeLinkQuery) ([]core.ChangeLink, error) {
	ref := chatPRRef(core.PRRef{Provider: q.Provider, Repository: q.Repository})
	if ref.Repository == "" || len(q.Numbers) == 0 {
		return nil, nil
	}
	var rows []struct {
		PRNumber        int
		RunID           string
		RepositoryID    string
		Source          string
		ChatID          string
		UserID          string
		OrgID           *string
		EndUserID       *string
		ChatCreatedAt   time.Time
		ProjectDeleted  bool
		Workflow        string
		AuthorID        string
		AuthorLogin     string
		OwnerProviderID string
	}
	if err := db.Bun().NewRaw(`SELECT l.pr_number, coalesce(l.run_id, '') AS run_id,
			coalesce(NULLIF(l.repository_id, ''), r.repository_id, '') AS repository_id, l.source,
			c.id AS chat_id, c.user_id, c.org_id, c.end_user_id, c.created_at AS chat_created_at,
			coalesce(p.delete_after IS NOT NULL, false) AS project_deleted,
			coalesce(w.workflow_name, c.workflow_name, '') AS workflow,
			coalesce(r.author_id, '') AS author_id, coalesce(r.author_login, '') AS author_login,
			coalesce(a.subject_id, '') AS owner_provider_id
		FROM chat_pr_links l
		JOIN chats c ON c.id = l.chat_id
		LEFT JOIN projects p ON p.id = c.project_id
		LEFT JOIN workflows w ON w.id = l.run_id AND w.chat_id = l.chat_id
		LEFT JOIN LATERAL (SELECT pr.repository_id, pr.author_id, pr.author_login FROM pr_records pr
			WHERE pr.provider = l.provider AND lower(pr.repository) = l.repository AND pr.number = l.pr_number
				AND (l.repository_id = '' OR pr.repository_id = l.repository_id)
			ORDER BY pr.observed_at DESC, pr.repository_id LIMIT 1) r ON true
		LEFT JOIN LATERAL (SELECT ia.subject_id FROM integration_event_access ia
			WHERE ia.user_id = c.user_id AND ia.integration_id = l.provider AND ia.subject_id <> '' AND ia.refreshed_at >= ?3
			ORDER BY ia.refreshed_at DESC LIMIT 1) a ON true
		WHERE l.provider = ?0 AND l.repository = ?1 AND l.pr_number = ANY(?2::int[])
		ORDER BY l.pr_number, l.created_at, l.id`,
		ref.Provider, ref.Repository, orm.Arg(q.Numbers), q.OwnerFreshAfter.UTC()).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list change links: %w", err)
	}
	out := make([]core.ChangeLink, len(rows))
	for i, r := range rows {
		out[i] = core.ChangeLink{
			PRNumber: r.PRNumber, RunID: r.RunID, RepositoryID: r.RepositoryID, Source: r.Source,
			Chat: core.ChatRow{
				ID: r.ChatID, UserID: r.UserID, OrgID: r.OrgID, EndUserID: r.EndUserID,
				CreatedAt: r.ChatCreatedAt, ProjectDeleted: r.ProjectDeleted,
			},
			Workflow: r.Workflow, AuthorID: r.AuthorID, AuthorLogin: r.AuthorLogin,
			OwnerProviderID: r.OwnerProviderID,
		}
	}
	return out, nil
}

// SumChangeUsage sums the model calls of each scope, allocating each call's
// price evenly across all linked PR scopes containing it, not just those asked
// for. Integer division leaves any sub-nanos remainder unattributed. orgID is
// the organization ChangeUsage.Org is about; "" is none. A scope with no
// recorded call is absent. It checks no access.
//
// A call counts for an organization only when that organization is recorded as
// having paid for it (funding_org_id), never because the chat is its.
func SumChangeUsage(ctx context.Context, db orm.Context, orgID string, scopes []core.ChangeScope) ([]core.ChangeUsage, error) {
	if len(scopes) == 0 {
		return nil, nil
	}
	chats, runs := make([]string, len(scopes)), make([]string, len(scopes))
	for i, s := range scopes {
		chats[i], runs[i] = s.ChatID, s.RunID
	}
	var rows []struct {
		ChatID        string
		RunID         string
		Model         string
		Turns         int64
		OwnerNanos    *int64
		OwnerUnpriced int64
		OrgNanos      *int64
		OrgUnpriced   int64
		Shared        bool
	}
	if err := db.Bun().NewRaw(`WITH RECURSIVE scope AS (
			SELECT DISTINCT c.v AS chat_id, r.v AS run_id
			FROM unnest(?0::text[]) WITH ORDINALITY AS c(v, i)
			JOIN unnest(?1::text[]) WITH ORDINALITY AS r(v, i) ON r.i = c.i
		), links AS (
			SELECT l.chat_id, coalesce(l.run_id, '') AS run_id, count(*) AS n
			FROM chat_pr_links l WHERE l.chat_id IN (SELECT chat_id FROM scope)
			GROUP BY l.chat_id, coalesce(l.run_id, '')
		), roots AS (
			SELECT chat_id, run_id FROM scope
			UNION SELECT chat_id, run_id FROM links
		), runs AS (
			SELECT chat_id, run_id, run_id AS workflow_id FROM roots WHERE run_id <> ''
			UNION
			SELECT r.chat_id, r.run_id, w.id FROM runs r
			JOIN workflows w ON w.chat_id = r.chat_id AND w.parent_id = r.workflow_id
		), calls AS (
			SELECT s.chat_id, s.run_id, u.model, u.purpose,
				CASE WHEN u.cost_basis = 'reported' THEN u.cost_usd_nanos / greatest(shares.n, 1) END AS nanos,
				shares.n > 1 AS shared,
				u.user_id = c.user_id AS by_owner,
				?2 <> '' AND u.funding_org_id = ?2 AND u.funding IN ('org_key', 'org_seat', 'org_wallet') AS by_org
			FROM scope s
			JOIN chats c ON c.id = s.chat_id
			JOIN llm_call_usage u ON u.chat_id = s.chat_id
			CROSS JOIN LATERAL (
				SELECT coalesce(sum(l.n), 0)::bigint AS n FROM links l
				WHERE l.chat_id = s.chat_id AND (l.run_id = '' OR EXISTS (
					SELECT 1 FROM runs r WHERE r.chat_id = l.chat_id
						AND r.run_id = l.run_id AND r.workflow_id = u.workflow_id))
			) shares
			WHERE s.run_id = '' OR EXISTS (SELECT 1 FROM runs r
				WHERE r.chat_id = s.chat_id AND r.run_id = s.run_id AND r.workflow_id = u.workflow_id)
		)
		SELECT chat_id, run_id, model,
			count(*) FILTER (WHERE purpose = 'chat') AS turns,
			(sum(nanos) FILTER (WHERE by_owner))::bigint AS owner_nanos,
			count(*) FILTER (WHERE nanos IS NULL OR NOT by_owner) AS owner_unpriced,
			(sum(nanos) FILTER (WHERE by_org))::bigint AS org_nanos,
			count(*) FILTER (WHERE by_org AND nanos IS NULL) AS org_unpriced,
			bool_or(shared) AS shared
		FROM calls GROUP BY chat_id, run_id, model
		ORDER BY chat_id, run_id, turns DESC, model`,
		orm.Arg(chats), orm.Arg(runs), orgID).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("sum change usage: %w", err)
	}
	var out []core.ChangeUsage
	for _, r := range rows {
		scope := core.ChangeScope{ChatID: r.ChatID, RunID: r.RunID}
		if len(out) == 0 || out[len(out)-1].ChangeScope != scope {
			out = append(out, core.ChangeUsage{ChangeScope: scope})
		}
		u := &out[len(out)-1]
		u.Shared = u.Shared || r.Shared
		if r.Turns > 0 {
			u.Models = append(u.Models, r.Model)
		}
		addSpend(&u.Owner, r.OwnerNanos, r.OwnerUnpriced)
		addSpend(&u.Org, r.OrgNanos, r.OrgUnpriced)
	}
	return out, nil
}

func addSpend(s *core.ChangeSpend, nanos *int64, unpriced int64) {
	if nanos != nil {
		sum := *nanos
		if s.USDNanos != nil {
			sum += *s.USDNanos
		}
		s.USDNanos = &sum
	}
	s.CallsWithoutPrice += unpriced
}
