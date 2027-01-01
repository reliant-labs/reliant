// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for LlmCallUsage. The generated llm_call_usage_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: llmCallUsageRepo (a *crud.Repo[LlmCallUsage]) and the
//     package-level GetLlmCallUsageByID / ListLlmCallUsage / CreateLlmCallUsage / UpdateLlmCallUsage / DeleteLlmCallUsage
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     LlmCallUsage struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindLlmCallUsageBy(ctx context.Context, db orm.Context, /* args */) ([]*LlmCallUsage, error) {
//		var rows []*LlmCallUsage
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("user_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveLlmCallUsages(ctx context.Context, db orm.Context) ([]*LlmCallUsage, error) {
//		return ListLlmCallUsage(ctx, db, orm.WhereEq("user_id", true))
//	}
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// llm_call_usage (count-only per-call ledger) and llm_call_usage_daily (its rollup).
// Neither table has a content column; the schema test pins that.

// Auth modes: how the credential that made the call was obtained.
const (
	LLMAuthModeManaged      = "managed"
	LLMAuthModeBYOK         = "byok"
	LLMAuthModeSubscription = "subscription"
	LLMAuthModeLocal        = "local"
)

// What a model request was for.
const (
	LLMPurposeChat            = "chat"
	LLMPurposeCompaction      = "compaction"
	LLMPurposeTitle           = "title"
	LLMPurposeDraftAutomation = "draft_automation"
	LLMPurposeVoice           = "voice"
)

// Call outcomes.
const (
	LLMOutcomeSuccess   = "success"
	LLMOutcomeError     = "error"
	LLMOutcomeCancelled = "cancelled"
)

// LLMCallUsageRecord is one call's counts. ID is the activity's idempotency key.
type LLMCallUsageRecord struct {
	ID               string
	UserID           string
	OrgID            string
	ChatID           string
	RunID            string
	Provider         string
	Model            string
	AuthMode         string
	Purpose          string
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	Outcome          string
	ErrorClass       string
	LatencyMs        int64
	Attempt          int32
	CreatedAt        time.Time
	// AccountID is the provider account that served the call
	// (provider_accounts.id); "" when the call was not routed to one.
	AccountID string
	// Funding is who paid for the call (llm_call_usage.funding: org_key,
	// org_seat, org_wallet, personal, local); "" when unknown. An org-funded
	// call also folds into llm_org_usage_daily, under FundingOrgID.
	Funding string
	// FundingOrgID is the org that paid: the org that owns the account, or
	// the org the account is attributed to. "" when no org is known to have
	// paid (a person's own account, or the org-less managed key, whose wallet
	// is the person's default org rather than necessarily the chat's). Only
	// what an org is known to have paid for reaches that org's rollup. Stored
	// as llm_call_usage.funding_org_id, NULL when "".
	FundingOrgID string

	// What the call was part of (agent-analytics.md §3.2), from the run
	// scope. Each is stored as NULL when "": not recorded, or a call outside
	// a run. WorkflowID is the Temporal workflow id; AIRunID and AIRootRunID
	// are forge.ai.run.id and forge.ai.root_run.id, which RunID (Temporal's
	// run id) is not.
	WorkflowID   string
	ThreadID     string
	WorkflowName string
	NodeID       string
	Preset       string
	ProjectID    string
	AIRunID      string
	AIRootRunID  string
	// ProviderRequestID is the request id the provider answered with, the
	// span's gen_ai.response.id; "" (NULL) when it sent none.
	ProviderRequestID string
	// GatewayCallID is the LLM gateway's id for the call (x-litellm-call-id,
	// the span's reliant.gateway.call_id), which control-plane's wallet
	// ledger stores as its provider_request_id; "" (NULL) when the call did
	// not go through the gateway.
	GatewayCallID string
	// TTFTMs is the time from the request to its first output token; nil
	// when no token arrived.
	TTFTMs *int64
	// CostUSDNanos is the call's cost on CostBasis (LLMCostBasis*). Both are
	// nil / "" (NULL) when the call is not priced: a NULL cost is unknown,
	// never zero, and the schema refuses a cost without a basis that prices.
	CostUSDNanos *int64
	CostBasis    string
}

// What a call's cost rests on (llm_call_usage.cost_basis, a closed set).
const (
	// LLMCostBasisReported is a cost the gateway reported for the call.
	LLMCostBasisReported = "reported"
	// LLMCostBasisEstimated is a list price at the call's date.
	LLMCostBasisEstimated = "estimated"
	// LLMCostBasisUnpriced is a call with no per-call price (a subscription,
	// a local model): tokens only, no cost.
	LLMCostBasisUnpriced = "unpriced"
)

// RecordLLMCallUsage writes one provider request and folds it into its day's
// rollup, in one transaction. A request is (ID, Attempt): Temporal re-runs an
// activity after a failure, and every attempt is a real call to the provider
// that may have used tokens, so each attempt is counted. Only a repeated write
// of the same attempt (a duplicate delivery) is ignored. Reports whether
// anything was written.
//
// A write for a user whose account was purged is refused (false, nil): a model
// call already in flight when the account was deleted must not recreate usage
// that the deletion promised to remove, whenever it started. The write holds a
// shared advisory lock
// on the user, so a purge (which takes it exclusively, see accountpurge) either
// waits for this write and then deletes its rows, or commits first and is seen
// here.
//
// The caller's ctx must be a transaction (orm.Client.RunTx) so the lock holds
// until the rollup is written.
func RecordLLMCallUsage(ctx context.Context, db orm.Context, rec LLMCallUsageRecord) (bool, error) {
	if rec.ID == "" || rec.UserID == "" {
		return false, errors.New("llm call usage: id and user id are required")
	}
	if rec.Attempt < 1 {
		rec.Attempt = 1
	}
	rec.CreatedAt = rec.CreatedAt.UTC()

	if _, err := db.Bun().NewRaw(`SELECT pg_advisory_xact_lock_shared(hashtextextended(?, 0))`, LLMUsageUserLockKey(rec.UserID)).Exec(ctx); err != nil {
		return false, fmt.Errorf("lock llm call usage for user: %w", err)
	}
	// Any fence row refuses the write. The purge holds the exclusive lock while it
	// writes the fence, so a write that waited on that lock sees the committed
	// fence here (READ COMMITTED takes a fresh snapshot per statement). No
	// timestamps are compared: purged_at is the purge transaction's start, and a
	// call that began mid-purge would compare as newer than it.
	var purged bool
	if err := db.Bun().NewRaw(`SELECT EXISTS (SELECT 1 FROM llm_usage_purged_users WHERE user_id = ?)`, rec.UserID).Scan(ctx, &purged); err != nil {
		return false, fmt.Errorf("check purged user: %w", err)
	}
	if purged {
		return false, nil
	}

	res, err := db.Bun().NewRaw(`INSERT INTO llm_call_usage (id, user_id, org_id, chat_id, run_id, provider, model, auth_mode, purpose,
		input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, outcome, error_class, latency_ms, attempt, created_at,
		account_id, funding, workflow_id, thread_id, workflow_name, node_id, preset, project_id, ai_run_id, ai_root_run_id,
		provider_request_id, ttft_ms, cost_usd_nanos, cost_basis, insights_folded, funding_org_id, gateway_call_id)
		VALUES (?0, ?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15, ?16, ?17, ?18, ?19,
		?20, ?21, ?22, ?23, ?24, ?25, ?26, ?27, ?28, ?29, ?30, ?31, true, ?32, ?33)
		ON CONFLICT (id, attempt) DO NOTHING`,
		rec.ID, rec.UserID, rec.OrgID, rec.ChatID, rec.RunID, rec.Provider, rec.Model, rec.AuthMode, rec.Purpose,
		rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens, rec.CacheWriteTokens, rec.Outcome, rec.ErrorClass,
		rec.LatencyMs, rec.Attempt, rec.CreatedAt, rec.AccountID, rec.Funding,
		emptyToNil(rec.WorkflowID), emptyToNil(rec.ThreadID), emptyToNil(rec.WorkflowName), emptyToNil(rec.NodeID),
		emptyToNil(rec.Preset), emptyToNil(rec.ProjectID), emptyToNil(rec.AIRunID), emptyToNil(rec.AIRootRunID),
		emptyToNil(rec.ProviderRequestID), rec.TTFTMs, rec.CostUSDNanos, emptyToNil(rec.CostBasis),
		emptyToNil(rec.FundingOrgID), emptyToNil(rec.GatewayCallID)).Exec(ctx)
	if err != nil {
		return false, fmt.Errorf("insert llm call usage %s: %w", rec.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return false, fmt.Errorf("insert llm call usage %s: %w", rec.ID, err)
	} else if n == 0 {
		return false, nil
	}
	if err := addLLMUsageDaily(ctx, db, rec); err != nil {
		return false, err
	}
	if err := addLLMOrgUsageDaily(ctx, db, rec); err != nil {
		return false, err
	}
	// The row was inserted folded: it is counted here, never by the backlog fold.
	if err := llmInsights.foldOne(ctx, db, rec.ID, rec.Attempt, rec.ProjectID, insightsModelTeam, insightsModelMember); err != nil {
		return false, err
	}
	return true, nil
}

// FoldLLMCallUsageIntoInsights adds up to batch of the oldest per-call rows
// the insights rollups do not count yet (written before them, or by a previous
// release) and returns how many. Each row is counted exactly once: it is
// marked in the transaction that adds it. Call it until it returns less than
// batch. The caller's ctx must be a transaction (orm.Client.RunTx).
func FoldLLMCallUsageIntoInsights(ctx context.Context, db orm.Context, batch int) (int64, error) {
	return llmInsights.foldBacklog(ctx, db, batch, insightsModelTeam, insightsModelMember)
}

// orgFunded is the funding classes llm_org_usage_daily holds: what an org pays for.
func orgFunded(funding string) bool {
	switch funding {
	case "org_key", "org_seat", "org_wallet":
		return true
	}
	return false
}

// addLLMOrgUsageDaily folds an org-funded call into the rollup of the org that paid for it, the
// only usage an org admin reads (org-provider-accounts §3.7, §5). A personal or unknown funding,
// or a call no org is known to have paid for, writes nothing there: a member's own-account usage
// never reaches it, and one org's spend never lands in another's.
func addLLMOrgUsageDaily(ctx context.Context, db orm.Context, rec LLMCallUsageRecord) error {
	if rec.FundingOrgID == "" || !orgFunded(rec.Funding) {
		return nil
	}
	_, err := db.Bun().NewRaw(`INSERT INTO llm_org_usage_daily AS d (day, org_id, account_id, user_id, provider, model, funding, purpose,
		calls, error_calls, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, latency_ms_total, updated_at)
		VALUES ((?0::timestamptz AT TIME ZONE 'UTC')::date, ?1, ?2, ?3, ?4, ?5, ?6, ?7, 1, ?8, ?9, ?10, ?11, ?12, ?13, now())
		ON CONFLICT (org_id, day, account_id, user_id, provider, model, funding, purpose) DO UPDATE SET
		    calls = d.calls + EXCLUDED.calls,
		    error_calls = d.error_calls + EXCLUDED.error_calls,
		    input_tokens = d.input_tokens + EXCLUDED.input_tokens,
		    output_tokens = d.output_tokens + EXCLUDED.output_tokens,
		    cache_read_tokens = d.cache_read_tokens + EXCLUDED.cache_read_tokens,
		    cache_write_tokens = d.cache_write_tokens + EXCLUDED.cache_write_tokens,
		    latency_ms_total = d.latency_ms_total + EXCLUDED.latency_ms_total,
		    updated_at = now()`,
		rec.CreatedAt.UTC(), rec.FundingOrgID, rec.AccountID, rec.UserID, rec.Provider, rec.Model, rec.Funding, rec.Purpose,
		llmErrorCalls(rec), rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens,
		rec.CacheWriteTokens, rec.LatencyMs).Exec(ctx)
	if err != nil {
		return fmt.Errorf("update org llm usage rollup: %w", err)
	}
	return nil
}

// LLMUsageUserLockKey is the advisory-lock key that serializes usage writes
// against an account purge for one user.
func LLMUsageUserLockKey(userID string) string { return "llm-usage-user:" + userID }

// addLLMUsageDaily adds one call to its UTC day's rollup row.
func addLLMUsageDaily(ctx context.Context, db orm.Context, rec LLMCallUsageRecord) error {
	_, err := db.Bun().NewRaw(`INSERT INTO llm_call_usage_daily AS d (user_id, day, org_id, provider, model, auth_mode, purpose,
		calls, error_calls, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, latency_ms_total, updated_at)
		VALUES (?0, (?1::timestamptz AT TIME ZONE 'UTC')::date, ?2, ?3, ?4, ?5, ?6, 1, ?7, ?8, ?9, ?10, ?11, ?12, now())
		ON CONFLICT (user_id, day, org_id, provider, model, auth_mode, purpose) DO UPDATE SET
		    calls = d.calls + EXCLUDED.calls,
		    error_calls = d.error_calls + EXCLUDED.error_calls,
		    input_tokens = d.input_tokens + EXCLUDED.input_tokens,
		    output_tokens = d.output_tokens + EXCLUDED.output_tokens,
		    cache_read_tokens = d.cache_read_tokens + EXCLUDED.cache_read_tokens,
		    cache_write_tokens = d.cache_write_tokens + EXCLUDED.cache_write_tokens,
		    latency_ms_total = d.latency_ms_total + EXCLUDED.latency_ms_total,
		    updated_at = now()`,
		rec.UserID, rec.CreatedAt.UTC(), rec.OrgID, rec.Provider, rec.Model, rec.AuthMode, rec.Purpose,
		llmErrorCalls(rec), rec.InputTokens, rec.OutputTokens, rec.CacheReadTokens,
		rec.CacheWriteTokens, rec.LatencyMs).Exec(ctx)
	if err != nil {
		return fmt.Errorf("update llm call usage rollup: %w", err)
	}
	return nil
}

func llmErrorCalls(rec LLMCallUsageRecord) int64 {
	if rec.Outcome == LLMOutcomeError {
		return 1
	}
	return 0
}

// LLMUsageFreezeGrace is how long past its retention a per-call row is kept
// while a linked pull request still lacks its cost. The freeze has had the
// whole retention period by then, so only one that keeps failing gets here,
// and the row goes all the same: docs/help/privacy.mdx states this number.
const LLMUsageFreezeGrace = 7 * 24 * time.Hour

// LLMUsagePruned is what one PruneLLMCallUsage batch deleted.
type LLMUsagePruned struct {
	Deleted int64 `bun:"deleted"`
	// Lost is how many of them the cost of a linked pull request lacks for
	// good, once per pull request: LLMUsageFreezeGrace ran out.
	// cost_lost_calls counts them too, unless a freeze or a purge holds the
	// contribution (SKIP LOCKED: waiting for an account purge, which deletes
	// both tables, could deadlock).
	Lost int64 `bun:"lost"`
}

// PruneLLMCallUsage deletes per-call rows created before cutoff, at most batch
// of them. The daily rollup is untouched: it already holds their totals. A
// row the insights rollups do not count yet is kept until
// FoldLLMCallUsageIntoInsights has folded it, and one whose cost a linked
// pull request still lacks until FreezeContributionCost has added it or
// LLMUsageFreezeGrace is over. Call it until it deletes less than batch.
func PruneLLMCallUsage(ctx context.Context, db orm.Context, cutoff time.Time, batch int) (LLMUsagePruned, error) {
	var out LLMUsagePruned
	if batch <= 0 {
		return out, errors.New("prune llm call usage: batch must be positive")
	}
	if err := db.Bun().NewRaw(`WITH gone AS (
			DELETE FROM llm_call_usage WHERE (id, attempt) IN (
				SELECT u.id, u.attempt FROM llm_call_usage u
				WHERE u.created_at < ?0 AND u.insights_folded AND (u.created_at < ?1 OR NOT EXISTS (
					SELECT 1 FROM chat_pr_links l LEFT JOIN change_contributions cc ON cc.link_id = l.id
					WHERE l.chat_id = u.chat_id AND (cc.cost_frozen_through IS NULL OR cc.cost_frozen_through < u.created_at)))
				ORDER BY u.created_at LIMIT ?2 FOR UPDATE OF u SKIP LOCKED)
			RETURNING chat_id, ai_root_run_id, created_at
		), missed AS (
			SELECT cc.id, count(*) AS calls FROM gone g
			JOIN chat_pr_links l ON l.chat_id = g.chat_id
			LEFT JOIN change_contributions cc ON cc.link_id = l.id
			WHERE (cc.cost_frozen_through IS NULL OR cc.cost_frozen_through < g.created_at)
				AND (cc.root_run_id = g.ai_root_run_id OR (cc.root_run_id IS NULL AND g.created_at <= coalesce(l.run_linked_at, l.created_at)))
			GROUP BY cc.id
		), held AS (
			SELECT id FROM change_contributions WHERE id IN (SELECT id FROM missed) FOR UPDATE SKIP LOCKED
		), marked AS (
			UPDATE change_contributions cc SET cost_lost_calls = cc.cost_lost_calls + missed.calls
			FROM missed JOIN held USING (id) WHERE cc.id = missed.id
		)
		SELECT (SELECT count(*) FROM gone) AS deleted, (SELECT coalesce(sum(calls), 0)::bigint FROM missed) AS lost`,
		cutoff.UTC(), cutoff.Add(-LLMUsageFreezeGrace).UTC(), orm.Arg(batch)).Scan(ctx, &out); err != nil {
		return LLMUsagePruned{}, fmt.Errorf("prune llm call usage: %w", err)
	}
	return out, nil
}

// ListLLMUsageDaily returns the user's rollup rows for days in [from, to] (UTC
// dates), oldest first. It is what the usage API reads: the per-call rows are
// deleted after the retention period, the rollup is not.
func ListLLMUsageDaily(ctx context.Context, db orm.Context, userID string, from, to time.Time) ([]*LlmCallUsageDaily, error) {
	if userID == "" {
		return nil, errors.New("llm call usage: user id is required")
	}
	var rows []*LlmCallUsageDaily
	err := db.Bun().NewSelect().Model(&rows).
		Where("user_id = ?", userID).
		Where("day >= ?::date", from.UTC().Format("2006-01-02")).
		Where("day <= ?::date", to.UTC().Format("2006-01-02")).
		OrderExpr("day, provider, model, auth_mode, purpose, org_id").
		Scan(ctx)
	return rows, err
}

// LLMUsageDetail is the user's per-call rows summed per UTC day and every
// recorded dimension, funding and account included: the breakdown the daily
// rollup does not keep (its key predates them).
type LLMUsageDetail struct {
	Day              time.Time `bun:"day"`
	OrgID            string    `bun:"org_id"`
	Provider         string    `bun:"provider"`
	Model            string    `bun:"model"`
	AuthMode         string    `bun:"auth_mode"`
	Purpose          string    `bun:"purpose"`
	Funding          string    `bun:"funding"`
	AccountID        string    `bun:"account_id"`
	Calls            int64     `bun:"calls"`
	ErrorCalls       int64     `bun:"error_calls"`
	InputTokens      int64     `bun:"input_tokens"`
	OutputTokens     int64     `bun:"output_tokens"`
	CacheReadTokens  int64     `bun:"cache_read_tokens"`
	CacheWriteTokens int64     `bun:"cache_write_tokens"`
	LatencyMsTotal   int64     `bun:"latency_ms_total"`
}

// ListLLMUsageDetail sums the user's per-call rows created on the UTC days
// from..to inclusive, per day and dimension, oldest first. Rows past the
// retention period are gone, so a day before it is partly or wholly absent;
// the caller reads such days from the rollup.
func ListLLMUsageDetail(ctx context.Context, db orm.Context, userID string, from, to time.Time) ([]*LLMUsageDetail, error) {
	if userID == "" {
		return nil, errors.New("llm call usage: user id is required")
	}
	start := from.UTC().Truncate(24 * time.Hour)
	end := to.UTC().Truncate(24*time.Hour).AddDate(0, 0, 1)
	var rows []*LLMUsageDetail
	err := db.Bun().NewRaw(`SELECT (created_at AT TIME ZONE 'UTC')::date AS day, org_id, provider, model, auth_mode, purpose, funding, account_id,
		count(*)::bigint AS calls, count(*) FILTER (WHERE outcome = 'error')::bigint AS error_calls,
		sum(input_tokens)::bigint AS input_tokens, sum(output_tokens)::bigint AS output_tokens,
		sum(cache_read_tokens)::bigint AS cache_read_tokens, sum(cache_write_tokens)::bigint AS cache_write_tokens,
		sum(latency_ms)::bigint AS latency_ms_total
		FROM llm_call_usage
		WHERE user_id = ? AND created_at >= ? AND created_at < ?
		GROUP BY 1, org_id, provider, model, auth_mode, purpose, funding, account_id
		ORDER BY 1, provider, model, auth_mode, purpose, org_id, funding, account_id`,
		userID, start, end).Scan(ctx, &rows)
	return rows, err
}

// ChatLLMCallQuery selects one chat's model calls: created in [From, To)
// (From zero: from the oldest kept), of run RunID when set (the run, or a run
// it spawned: ai_run_id or ai_root_run_id), at most Limit of them.
type ChatLLMCallQuery struct {
	ChatID   string
	From, To time.Time
	RunID    string
	Limit    int
}

// ListChatLLMCalls is a chat's per-call rows, oldest first (created_at, id,
// attempt), for its Trace/Cost tab. It reads llm_call_usage_chat_created_at_idx.
func ListChatLLMCalls(ctx context.Context, db orm.Context, q ChatLLMCallQuery) ([]*LlmCallUsage, error) {
	if q.ChatID == "" {
		return nil, errors.New("llm call usage: chat id is required")
	}
	if q.Limit <= 0 {
		return nil, errors.New("llm call usage: limit must be positive")
	}
	var rows []*LlmCallUsage
	sel := db.Bun().NewSelect().Model(&rows).Where("chat_id = ?", q.ChatID).Where("created_at < ?", q.To.UTC())
	if !q.From.IsZero() {
		sel = sel.Where("created_at >= ?", q.From.UTC())
	}
	if q.RunID != "" {
		sel = sel.Where("(ai_run_id = ? OR ai_root_run_id = ?)", q.RunID, q.RunID)
	}
	if err := sel.OrderExpr("created_at, id, attempt").Limit(int64(q.Limit)).Scan(ctx); err != nil {
		return nil, fmt.Errorf("list chat %s's model calls: %w", q.ChatID, err)
	}
	return rows, nil
}

// DeleteLLMCallUsageForUser removes everything the ledger holds for a user, the
// rollup included. Account deletion calls it.
func DeleteLLMCallUsageForUser(ctx context.Context, db orm.Context, userID string) (int64, error) {
	var total int64
	for _, table := range []string{"llm_call_usage", "llm_call_usage_daily"} {
		res, err := db.Bun().NewRaw(`DELETE FROM `+table+` WHERE user_id = ?`, userID).Exec(ctx)
		if err != nil {
			return 0, fmt.Errorf("delete %s for user: %w", table, err)
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}

// LlmCallUsageExtra carries fields on LlmCallUsage that are NOT columns — computed
// values, transient state, anything derived rather than stored. LlmCallUsage is
// embedded on LlmCallUsageExtra (see llm_call_usage_orm.go), so a field added here is a field on
// every LlmCallUsage value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type LlmCallUsageExtra struct {
}

// LLMUsagePurgeFenceRetention is how long a purged user's fence row is kept:
// longer than any workflow that could still be running at deletion (the
// workflow execution timeout is 14 days), so no call in flight at deletion can
// outlive it.
const LLMUsagePurgeFenceRetention = 30 * 24 * time.Hour

// PruneLLMUsagePurgeFences deletes purge fences older than
// LLMUsagePurgeFenceRetention at now.
func PruneLLMUsagePurgeFences(ctx context.Context, db orm.Context, now time.Time) (int64, error) {
	res, err := db.Bun().NewRaw(`DELETE FROM llm_usage_purged_users WHERE purged_at < ?`,
		now.Add(-LLMUsagePurgeFenceRetention).UTC()).Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("prune llm usage purge fences: %w", err)
	}
	return res.RowsAffected()
}

// OrgChatCall is the latest chat-turn model call one of an org's live chats
// made: what its next call would be judged on by a proposed org policy
// (org-policies §6, GetPolicyImpact). Counts and metadata only, like
// llm_call_usage itself.
type OrgChatCall struct {
	ChatID   string `bun:"chat_id"`
	Provider string `bun:"provider"`
	Model    string `bun:"model"`
	Funding  string `bun:"funding"`
}

// LatestOrgChatCalls is, for each of orgID's chats that is not archived and
// made a chat-turn call at or after since, its latest such call: the limit
// chats whose latest call is the most recent. The window rides the
// created_at index; the org and the chat's own org are both matched, so a
// call billed to the org from a chat that has since moved is not counted.
func LatestOrgChatCalls(ctx context.Context, db orm.Context, orgID string, since time.Time, limit int) ([]OrgChatCall, error) {
	if orgID == "" {
		return nil, errors.New("llm call usage: org id is required")
	}
	if limit <= 0 {
		return nil, errors.New("llm call usage: limit must be positive")
	}
	var rows []OrgChatCall
	err := db.Bun().NewRaw(`SELECT chat_id, provider, model, funding FROM (
		SELECT DISTINCT ON (u.chat_id) u.chat_id, u.provider, u.model, u.funding, u.created_at
		FROM llm_call_usage u
		JOIN chats c ON c.id = u.chat_id
		WHERE u.created_at >= ?0 AND u.org_id = ?1 AND c.org_id = ?1 AND c.state <> ?2 AND u.purpose = ?3
		ORDER BY u.chat_id, u.created_at DESC, u.attempt DESC
	) latest ORDER BY created_at DESC, chat_id LIMIT ?4`,
		since.UTC(), orgID, core.ChatStateArchived, LLMPurposeChat, limit).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("list the latest calls of org %s's chats: %w", orgID, err)
	}
	return rows, nil
}
