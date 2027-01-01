package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Waits: a chat parked by its agent (wait_for) until a condition holds. The
// row is the wait's lifecycle and its history; every transition below is a
// compare-and-set on state, so two workers (or a worker and a cancel) racing
// on one wait leave exactly one winner, and the loser learns it lost.

// WaitExtra carries fields on Wait that are NOT columns. Every field MUST
// carry the `bun:"-"` tag.
type WaitExtra struct{}

const (
	// waitListDefault and waitListMax bound ListWaits' page.
	waitListDefault = 50
	waitListMax     = 200
)

// InsertWait stores a new wait and its watches in one statement, so a wait
// never exists without its routing keys. It is idempotent per tool call: when
// the chat already has a wait for w.ToolCallID (a retried activity), nothing
// is written and that wait is returned with created false. CreatedAt is the
// database's now().
func InsertWait(ctx context.Context, db orm.Context, w *core.Wait, watches []core.WaitWatch) (*core.Wait, bool, error) {
	providers := make([]string, len(watches))
	resources := make([]string, len(watches))
	families := make([]string, len(watches))
	for i, wt := range watches {
		providers[i], resources[i], families[i] = wt.Provider, wt.Resource, wt.Family
	}
	leafState := w.LeafState
	if len(leafState) == 0 {
		leafState = json.RawMessage("[]")
	}
	var ids []string
	err := db.Bun().NewRaw(`WITH ins AS (
		INSERT INTO waits (id, org_id, user_id, chat_id, thread_id, tool_call_id, title, mode,
			conditions, leaf_state, resume_note, deadline, state, outcome, outcome_detail,
			next_check_at, acting_identity, automation, unattended, resolved_at, delivered_at,
			delivered_message_id, last_error, degraded)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?::jsonb, ?::jsonb, ?, ?, ?, ?, ?::jsonb, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (chat_id, tool_call_id) DO NOTHING
		RETURNING id
	), watched AS (
		INSERT INTO wait_watches (wait_id, provider, resource, family)
		SELECT ins.id, x.provider, x.resource, x.family
		  FROM ins, unnest(?::text[], ?::text[], ?::text[]) AS x(provider, resource, family)
		ON CONFLICT DO NOTHING
	)
	SELECT id FROM ins`,
		w.ID, w.OrgID, w.UserID, w.ChatID, w.ThreadID, w.ToolCallID, w.Title, string(w.Mode),
		string(w.Conditions), string(leafState), w.ResumeNote, w.Deadline.UTC(), string(w.State),
		waitNullText(string(w.Outcome)), waitNullJSON(w.OutcomeDetail),
		waitNullTime(w.NextCheckAt), w.ActingIdentity, w.Automation, w.Unattended,
		waitNullTime(w.ResolvedAt), waitNullTime(w.DeliveredAt), waitNullText(w.DeliveredMessageID),
		waitNullText(w.LastError), waitNullText(w.Degraded),
		orm.Arg(providers), orm.Arg(resources), orm.Arg(families),
	).Scan(ctx, &ids)
	if err != nil {
		return nil, false, err
	}
	created := len(ids) == 1
	var row Wait
	q := db.Bun().NewSelect().Model(&row)
	if created {
		q = q.Where("id = ?", ids[0])
	} else {
		q = q.Where("chat_id = ? AND tool_call_id = ?", w.ChatID, w.ToolCallID)
	}
	if err := q.Scan(ctx); err != nil {
		return nil, false, err
	}
	return waitToCore(&row), created, nil
}

// AdmitWait stores a new wait under the open-wait caps, in one READ
// COMMITTED transaction (it opens one, or joins the one ctx carries):
//
//  1. Take the transaction-scoped advisory lock of the wait's org (of its
//     chat, when it has no org), so concurrent registrations in one org
//     count and write one at a time on every replica.
//  2. Return the chat's existing wait for w.ToolCallID, if any (a retried
//     tool call): it was admitted once, and is not counted again.
//  3. Lock the chat's row and refuse when it is archived. The caller read the
//     chat before evaluating the conditions; archiving updates the row and
//     then cancels the chat's waits (chatwrite.UpdateChatState), so an
//     archive either committed first and is seen here, or waits for this
//     transaction and cancels the wait it stored.
//  4. Refuse when the chat already has caps.PerChat open waits, or the org
//     caps.PerOrg (no org: no org cap).
//  5. Otherwise store it and its watches (InsertWait).
func AdmitWait(ctx context.Context, db orm.Context, w *core.Wait, watches []core.WaitWatch, caps core.WaitCaps) (core.WaitAdmission, error) {
	if w.ChatID == "" || w.ToolCallID == "" {
		return core.WaitAdmission{}, errors.New("admit wait: chat and tool call are required")
	}
	var out core.WaitAdmission
	err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		lockKey := "waits:chat:" + w.ChatID
		if w.OrgID != "" {
			lockKey = "waits:org:" + w.OrgID
		}
		if _, err := db.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return fmt.Errorf("lock waits: %w", err)
		}
		existing, err := GetWaitByToolCall(ctx, db, w.ChatID, w.ToolCallID)
		if err != nil {
			return err
		}
		if existing != nil {
			out = core.WaitAdmission{Wait: existing}
			return nil
		}
		var state core.ChatState
		err = db.Bun().NewRaw(`SELECT state FROM chats WHERE id = ? FOR SHARE`, w.ChatID).Scan(ctx, &state)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", core.ErrChatNotFound, w.ChatID)
		}
		if err != nil {
			return fmt.Errorf("lock the wait's chat: %w", err)
		}
		if state == core.ChatStateArchived {
			out = core.WaitAdmission{Archived: true}
			return nil
		}
		counts, err := CountOpenWaits(ctx, db, w.ChatID, w.OrgID)
		if err != nil {
			return err
		}
		if caps.PerChat > 0 && counts.Chat >= caps.PerChat {
			out = core.WaitAdmission{Exceeded: core.WaitCapChat, Limit: caps.PerChat}
			return nil
		}
		if w.OrgID != "" && caps.PerOrg > 0 && counts.Org >= caps.PerOrg {
			out = core.WaitAdmission{Exceeded: core.WaitCapOrg, Limit: caps.PerOrg}
			return nil
		}
		got, created, err := InsertWait(ctx, db, w, watches)
		if err != nil {
			return err
		}
		out = core.WaitAdmission{Wait: got, Created: created}
		return nil
	})
	if err != nil {
		return core.WaitAdmission{}, err
	}
	return out, nil
}

// GetWaitByToolCall returns the wait a chat's tool call registered, or
// (nil, nil) when there is none.
func GetWaitByToolCall(ctx context.Context, db orm.Context, chatID, toolCallID string) (*core.Wait, error) {
	var row Wait
	err := db.Bun().NewSelect().Model(&row).
		Where("chat_id = ? AND tool_call_id = ?", chatID, toolCallID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return waitToCore(&row), nil
}

// GetWait returns one wait, or (nil, nil) when there is none.
func GetWait(ctx context.Context, db orm.Context, id string) (*core.Wait, error) {
	var row Wait
	err := db.Bun().NewSelect().Model(&row).Where("id = ?", id).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return waitToCore(&row), nil
}

// ListWaitWatches returns a wait's routing keys.
func ListWaitWatches(ctx context.Context, db orm.Context, waitID string) ([]core.WaitWatch, error) {
	var rows []*WaitWatch
	if err := db.Bun().NewSelect().Model(&rows).Where("wait_id = ?", waitID).
		Order("provider", "resource", "family").Scan(ctx); err != nil {
		return nil, err
	}
	out := make([]core.WaitWatch, len(rows))
	for i, r := range rows {
		out[i] = core.WaitWatch{Provider: r.Provider, Resource: r.Resource, Family: r.Family}
	}
	return out, nil
}

// ClaimDueWaits locks up to limit open waits whose next check is due,
// earliest first, for the scanner to evaluate. FOR UPDATE SKIP LOCKED: run
// it in the transaction that evaluates and then reschedules or resolves the
// claimed rows (READ COMMITTED), so two workers' scans split the due waits
// between them and a crashed scan's rows come due again on rollback.
func ClaimDueWaits(ctx context.Context, db orm.Context, limit int) ([]*core.Wait, error) {
	var rows []*Wait
	if err := db.Bun().NewSelect().Model(&rows).
		Where("state = ?", string(core.WaitOpen)).
		Where("(next_check_at IS NULL OR next_check_at <= now())").
		OrderExpr("next_check_at ASC NULLS FIRST, id").
		Limit(int64(limit)).
		For("UPDATE SKIP LOCKED").
		Scan(ctx); err != nil {
		return nil, err
	}
	return waitsToCore(rows), nil
}

// WithDueWaits claims up to limit due open waits (ClaimDueWaits) in one READ
// COMMITTED transaction and calls fn with them, the database's now() and a
// context carrying the transaction, so fn's RecordWaitCheck and ResolveWait
// commit with the claim, or roll back with it: a scan that fails leaves its
// rows due for the next. fn is not called when nothing is due. Rows stay
// locked while fn runs, so an event's nudge of one of them waits for the
// scan to finish, and is never lost to it.
func WithDueWaits(ctx context.Context, db orm.Context, limit int, fn func(ctx context.Context, now time.Time, due []*core.Wait) error) error {
	return db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		due, err := ClaimDueWaits(ctx, db, limit)
		if err != nil || len(due) == 0 {
			return err
		}
		var now time.Time
		if err := db.Bun().NewRaw(`SELECT now()`).Scan(ctx, &now); err != nil {
			return err
		}
		return fn(ctx, now, due)
	})
}

// DeferOwnerWaits pushes every open wait of one owner that would be checked
// before until to until (or its deadline, if sooner): GitHub rate-limited
// the owner, and no read of theirs can succeed before then. Waits another
// scan holds are skipped (SKIP LOCKED); that scan reschedules them. It
// returns how many it moved.
func DeferOwnerWaits(ctx context.Context, db orm.Context, userID string, until time.Time) (int64, error) {
	res, err := db.Bun().NewRaw(`UPDATE waits SET next_check_at = least(?, deadline)
		WHERE id IN (SELECT id FROM waits
			WHERE user_id = ? AND state = ? AND (next_check_at IS NULL OR next_check_at < least(?, deadline))
			FOR UPDATE SKIP LOCKED)`,
		until.UTC(), userID, string(core.WaitOpen), until.UTC()).Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CountOpenWaitsByKind counts the open waits' conditions by kind: the
// stored protojson field of each condition's kind ("githubPullRequest",
// "timeAt", …), so a wait on two kinds counts once under each.
func CountOpenWaitsByKind(ctx context.Context, db orm.Context) (map[string]int, error) {
	var rows []struct {
		Kind  string `bun:"kind"`
		Count int    `bun:"count"`
	}
	if err := db.Bun().NewRaw(`SELECT k.kind, count(DISTINCT w.id) AS count
		FROM waits w, jsonb_array_elements(w.conditions) c, jsonb_object_keys(c) AS k(kind)
		WHERE w.state = ?
		GROUP BY k.kind`, string(core.WaitOpen)).Scan(ctx, &rows); err != nil {
		return nil, err
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Kind] = r.Count
	}
	return out, nil
}

// RecordWaitCheck records an evaluation of an open wait that did not decide
// it: the conditions' progress, when to check next, and the current error
// and degradation. It returns false when the wait is no longer open.
func RecordWaitCheck(ctx context.Context, db orm.Context, id string, c core.WaitCheck) (bool, error) {
	leafState := c.LeafState
	if len(leafState) == 0 {
		leafState = json.RawMessage("[]")
	}
	res, err := db.Bun().NewRaw(`UPDATE waits SET leaf_state = ?::jsonb, next_check_at = ?,
		check_count = check_count + 1, last_checked_at = now(), last_error = ?, degraded = ?
		WHERE id = ? AND state = ?`,
		string(leafState), c.NextCheckAt.UTC(), waitNullText(c.LastError), waitNullText(c.Degraded),
		id, string(core.WaitOpen)).Exec(ctx)
	return waitChanged(res, err)
}

// NudgeWaitsByWatch makes every open wait that watches family events on
// (provider, resource) due now, and returns how many it moved. An event only
// ever brings a check forward: a wait already due (a NULL next_check_at
// included) is left alone, and nothing about the event is stored.
func NudgeWaitsByWatch(ctx context.Context, db orm.Context, provider, resource, family string) (int64, error) {
	res, err := db.Bun().NewRaw(`UPDATE waits SET next_check_at = now()
		WHERE state = ? AND next_check_at > now()
		  AND id IN (SELECT wait_id FROM wait_watches WHERE provider = ? AND resource = ? AND family = ?)`,
		string(core.WaitOpen), provider, resource, family).Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ResolveWait decides an open wait: open → resolved with outcome and its
// detail, due for delivery at once. It returns the resolved wait, or nil
// when the wait was not open (another worker or a cancel won).
func ResolveWait(ctx context.Context, db orm.Context, id string, outcome core.WaitOutcome, detail json.RawMessage) (*core.Wait, error) {
	var row Wait
	err := db.Bun().NewRaw(`UPDATE waits SET state = ?, outcome = ?, outcome_detail = ?::jsonb,
		resolved_at = now(), next_check_at = NULL
		WHERE id = ? AND state = ?
		RETURNING `+columnsOf[Wait]("waits"),
		string(core.WaitResolved), string(outcome), waitNullJSON(detail), id, string(core.WaitOpen)).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return waitToCore(&row), nil
}

// ListUndeliveredWaits returns up to limit resolved waits whose delivery is
// due (never tried, or its retry time passed), oldest resolution first. A held
// chat's stay owed and are left out, so that they don't fill the batch.
// Delivery is idempotent, so the rows are not locked.
func ListUndeliveredWaits(ctx context.Context, db orm.Context, limit int) ([]*core.Wait, error) {
	var rows []*Wait
	if err := db.Bun().NewSelect().Model(&rows).
		Where("state = ?", string(core.WaitResolved)).
		Where("(next_check_at IS NULL OR next_check_at <= now())").
		Where("NOT EXISTS (SELECT 1 FROM chat_holds h WHERE h.chat_id = ?TableAlias.chat_id)").
		Order("resolved_at", "id").
		Limit(int64(limit)).
		Scan(ctx); err != nil {
		return nil, err
	}
	return waitsToCore(rows), nil
}

// DeferWaitDelivery records a failed delivery of a resolved wait: one more
// attempt, retried at retryAt. It returns false when the wait is no longer
// resolved (delivered meanwhile, or cancelled).
func DeferWaitDelivery(ctx context.Context, db orm.Context, id string, retryAt time.Time, errText string) (bool, error) {
	res, err := db.Bun().NewRaw(`UPDATE waits SET deliver_attempts = deliver_attempts + 1,
		next_check_at = ?, last_error = ?
		WHERE id = ? AND state = ?`,
		retryAt.UTC(), waitNullText(errText), id, string(core.WaitResolved)).Exec(ctx)
	return waitChanged(res, err)
}

// MarkWaitDelivered records that a resolved wait's result message is in the
// chat: resolved → delivered. It returns false when the wait was not
// resolved (already delivered, or cancelled).
func MarkWaitDelivered(ctx context.Context, db orm.Context, id, messageID string) (bool, error) {
	res, err := db.Bun().NewRaw(`UPDATE waits SET state = ?, delivered_at = now(),
		delivered_message_id = ?, next_check_at = NULL
		WHERE id = ? AND state = ?`,
		string(core.WaitDelivered), waitNullText(messageID), id, string(core.WaitResolved)).Exec(ctx)
	return waitChanged(res, err)
}

// CancelWait cancels an open wait: open → cancelled, recording who cancelled
// it ("agent", "user") and why. It returns the cancelled wait, or nil when
// the wait was not open.
func CancelWait(ctx context.Context, db orm.Context, id, by, reason string) (*core.Wait, error) {
	var row Wait
	err := db.Bun().NewRaw(`UPDATE waits SET state = ?, outcome = ?,
		outcome_detail = jsonb_build_object('by', ?::text, 'reason', ?::text),
		resolved_at = now(), next_check_at = NULL
		WHERE id = ? AND state = ?
		RETURNING `+columnsOf[Wait]("waits"),
		string(core.WaitCancelled), string(core.WaitOutcomeCancelled), by, reason,
		id, string(core.WaitOpen)).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return waitToCore(&row), nil
}

// CancelChatWaits cancels every wait of a chat that has not reached it yet,
// open or resolved, when the chat is archived: there is no one to deliver to.
// A resolved wait keeps what decided it under outcome_detail's
// "original_outcome" and "original_detail". It returns how many it cancelled.
func CancelChatWaits(ctx context.Context, db orm.Context, chatID, by, reason string) (int64, error) {
	res, err := db.Bun().NewRaw(`UPDATE waits SET state = ?, outcome = ?,
		outcome_detail = jsonb_strip_nulls(jsonb_build_object('by', ?::text, 'reason', ?::text,
			'original_outcome', outcome, 'original_detail', outcome_detail)),
		resolved_at = coalesce(resolved_at, now()), next_check_at = NULL
		WHERE chat_id = ? AND state IN (?, ?)`,
		string(core.WaitCancelled), string(core.WaitOutcomeCancelled), by, reason,
		chatID, string(core.WaitOpen), string(core.WaitResolved)).Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ListWaits lists one chat's waits, or one person's across their chats,
// newest first, a page at a time (WaitListFilter).
func ListWaits(ctx context.Context, db orm.Context, f core.WaitListFilter) ([]*core.Wait, error) {
	if f.ChatID == "" && f.UserID == "" {
		return nil, errors.New("list waits: a chat or a user is required")
	}
	limit := f.Limit
	if limit <= 0 {
		limit = waitListDefault
	}
	limit = min(limit, waitListMax)
	var rows []*Wait
	q := db.Bun().NewSelect().Model(&rows)
	if f.ChatID != "" {
		q = q.Where("chat_id = ?", f.ChatID)
	}
	if f.UserID != "" {
		q = q.Where("user_id = ?", f.UserID)
	}
	if len(f.States) > 0 {
		states := make([]string, len(f.States))
		for i, s := range f.States {
			states[i] = string(s)
		}
		q = q.Where("state IN (?)", bun.List(states))
	}
	if f.After != nil {
		q = q.Where("(created_at, id) < (?, ?)", f.After.CreatedAt.UTC(), f.After.ID)
	}
	if err := q.OrderExpr("created_at DESC, id DESC").Limit(int64(limit)).Scan(ctx); err != nil {
		return nil, err
	}
	return waitsToCore(rows), nil
}

// CountOpenWaits counts the open waits of a chat and of an org, what the
// per-chat and per-org caps admit against.
func CountOpenWaits(ctx context.Context, db orm.Context, chatID, orgID string) (core.OpenWaitCounts, error) {
	var counts struct {
		Chat int `bun:"chat"`
		Org  int `bun:"org"`
	}
	err := db.Bun().NewRaw(`SELECT count(*) FILTER (WHERE chat_id = ?) AS chat,
		count(*) FILTER (WHERE org_id = ?) AS org
		FROM waits WHERE state = ? AND (chat_id = ? OR org_id = ?)`,
		chatID, orgID, string(core.WaitOpen), chatID, orgID).Scan(ctx, &counts)
	if err != nil {
		return core.OpenWaitCounts{}, err
	}
	return core.OpenWaitCounts{Chat: counts.Chat, Org: counts.Org}, nil
}

func waitChanged(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func waitsToCore(rows []*Wait) []*core.Wait {
	out := make([]*core.Wait, len(rows))
	for i, r := range rows {
		out[i] = waitToCore(r)
	}
	return out
}

func waitToCore(r *Wait) *core.Wait {
	w := &core.Wait{
		ID: r.ID, OrgID: r.OrgID, UserID: r.UserID, ChatID: r.ChatID, ThreadID: r.ThreadID,
		ToolCallID: r.ToolCallID, Title: r.Title, Mode: core.WaitMode(r.Mode),
		Conditions: r.Conditions, LeafState: r.LeafState, ResumeNote: r.ResumeNote,
		Deadline: r.Deadline, State: core.WaitState(r.State), OutcomeDetail: r.OutcomeDetail,
		NextCheckAt: r.NextCheckAt, CheckCount: int(r.CheckCount), LastCheckedAt: r.LastCheckedAt,
		ActingIdentity: r.ActingIdentity, Automation: r.Automation, Unattended: r.Unattended,
		CreatedAt: r.CreatedAt, ResolvedAt: r.ResolvedAt, DeliveredAt: r.DeliveredAt,
		DeliverAttempts: int(r.DeliverAttempts),
	}
	if r.Outcome != nil {
		w.Outcome = core.WaitOutcome(*r.Outcome)
	}
	if r.LastError != nil {
		w.LastError = *r.LastError
	}
	if r.Degraded != nil {
		w.Degraded = *r.Degraded
	}
	if r.DeliveredMessageID != nil {
		w.DeliveredMessageID = *r.DeliveredMessageID
	}
	return w
}

func waitNullText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func waitNullJSON(j json.RawMessage) *string {
	if len(j) == 0 {
		return nil
	}
	s := string(j)
	return &s
}

func waitNullTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
