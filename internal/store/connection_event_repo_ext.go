// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for ConnectionEvent. The generated connection_event_orm.go is
// Tier-1 (a live projection of the migrations, regenerated every run);
// hand-written queries that outgrow the generated CRUD belong HERE, in a
// sibling file forge never rewrites. You have three building blocks:
//
//  1. The generated repo + delegates: connectionEventRepo (a *crud.Repo[ConnectionEvent]) and the
//     package-level GetConnectionEventByID / ListConnectionEvent / CreateConnectionEvent / UpdateConnectionEvent / DeleteConnectionEvent
//     functions — compose orm.QueryOption filters (orm.WhereEq,
//     orm.WhereILikeAny, orm.WithOrderBy, orm.WithLimit) onto List/Count.
//  2. Raw SQL via the Bun handle: db.Bun() (bun.IDB) gives you
//     NewSelect()/NewRaw()/bun.Raw — for joins, aggregates, CTEs, or
//     anything the builder can't express. Scan into the generated
//     ConnectionEvent struct (or your own row type).
//  3. orm.Context: every query takes one. Take no transaction parameter:
//     called with the ctx that s.deps.DB.RunTx hands its fn, a method
//     here (db.Bun() builders and raw SQL included) joins that
//     transaction; with any other ctx it runs on the pool.
//
// Example (uncomment and adapt):
//
//	func FindConnectionEventBy(ctx context.Context, db orm.Context, /* args */) ([]*ConnectionEvent, error) {
//		var rows []*ConnectionEvent
//		err := db.Bun().NewSelect().Model(&rows).
//			Where("connection_id = ?", /* value */).
//			Scan(ctx)
//		return rows, err
//	}
//
// Or reuse the generated repo for a filtered list:
//
//	func ActiveConnectionEvents(ctx context.Context, db orm.Context) ([]*ConnectionEvent, error) {
//		return ListConnectionEvent(ctx, db, orm.WhereEq("connection_id", true))
//	}
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A connection's append-only audit trail (P5b lane L5).

// AppendConnectionEvent records ev; its id and time are the database's.
func AppendConnectionEvent(ctx context.Context, db orm.Context, ev core.ConnectionEvent) error {
	_, err := InsertConnectionEvent(ctx, db, ev)
	return err
}

// InsertConnectionEvent records ev, with the audit columns it carries, and
// returns its id. The insert is synchronous: an error means no row was
// written, so a caller that must not act unaudited can stop on it.
//
// A chat is kept only on an organization's connection. An event whose person's
// account was deleted meanwhile (a run still going) is written as
// EraseUserConnectionEvents would leave it: without the person on an
// organization's connection, and refused with core.ErrConnectionNotFound on one
// that went with the account. One that reads the list of deleted accounts just
// before the deletion commits is caught by EraseDeletedUsersConnectionEvents.
func InsertConnectionEvent(ctx context.Context, db orm.Context, ev core.ConnectionEvent) (int64, error) {
	if ev.UserID != "" || ev.ChatID != "" {
		ownerKind, deleted, err := connectionEventFacts(ctx, db, ev)
		if err != nil {
			return 0, err
		}
		if ownerKind != core.ConnectionOwnerOrg {
			ev.ChatID = ""
		}
		switch {
		case deleted && ownerKind == core.ConnectionOwnerOrg:
			ev = ev.WithoutPerson()
		case deleted && ownerKind == "":
			return 0, core.ErrConnectionNotFound
		}
	}
	row := &ConnectionEvent{
		ConnectionID: ev.ConnectionID, UserID: ev.UserID, Kind: ev.Kind,
		RunID: emptyToNil(ev.RunID), NodeID: emptyToNil(ev.NodeID), ToolCallID: emptyToNil(ev.ToolCallID),
		Actor: ev.Actor,
		Host:  emptyToNil(ev.Host), Method: emptyToNil(ev.Method), Outcome: emptyToNil(ev.Outcome),
		GrantID: emptyToNil(ev.GrantID), Reason: emptyToNil(ev.Reason),
		PersonDeleted: ev.PersonDeleted,
	}
	if ev.HTTPStatus != 0 {
		status := int32(ev.HTTPStatus)
		row.HTTPStatus = &status
	}
	if ev.Principal != nil {
		raw, err := json.Marshal(ev.Principal)
		if err != nil {
			return 0, fmt.Errorf("encode the principal of a connection event: %w", err)
		}
		row.Principal = raw
	}
	if ev.ChatID == "" {
		if err := CreateConnectionEvent(ctx, db, row); err != nil {
			return 0, err
		}
		return row.ID, nil
	}
	// The key share waits for a purge of the chat and then finds no chat, so a
	// use recorded meanwhile never brings a deleted chat's id back.
	if _, err := db.Bun().NewInsert().Model(row).
		Value(ConnectionEventFieldChatID, "(SELECT id FROM chats WHERE id = ? FOR KEY SHARE)", ev.ChatID).
		Exec(ctx); err != nil {
		return 0, err
	}
	return row.ID, nil
}

// connectionEventFacts reads what decides how ev is stored: who its connection
// belongs to ("" when there is no such connection, a deleted one included) and
// whether its person's account was deleted.
func connectionEventFacts(ctx context.Context, db orm.Context, ev core.ConnectionEvent) (ownerKind string, personDeleted bool, err error) {
	var facts struct {
		OwnerKind     string `bun:"owner_kind"`
		PersonDeleted bool   `bun:"person_deleted"`
	}
	err = db.Bun().NewRaw(`SELECT
		COALESCE((SELECT owner_kind FROM connections WHERE id = ?0), '') AS owner_kind,
		EXISTS (SELECT 1 FROM llm_usage_purged_users WHERE user_id = ?1) AS person_deleted`,
		ev.ConnectionID, ev.UserID).Scan(ctx, &facts)
	if err != nil {
		return "", false, fmt.Errorf("read what a connection event is about: %w", err)
	}
	return facts.OwnerKind, facts.PersonDeleted, nil
}

// UpdateConnectionEventStatus records the response status of the request a
// "sent" event stands for. It touches no other column. It fills the status
// once, and only of a "sent" row: any other id, kind or an already recorded
// status is a no-op, so an audit row is never rewritten.
func UpdateConnectionEventStatus(ctx context.Context, db orm.Context, id int64, status int) error {
	_, err := db.Bun().NewUpdate().Model((*ConnectionEvent)(nil)).
		Set("? = ?", bun.Ident(ConnectionEventFieldHTTPStatus), int32(status)).
		Where("? = ?", bun.Ident(ConnectionEventFieldID), id).
		Where("? = ?", bun.Ident(ConnectionEventFieldKind), core.ConnectionEventSent).
		Where("? IS NULL", bun.Ident(ConnectionEventFieldHTTPStatus)).
		Exec(ctx)
	return err
}

// UpdateConnectionEventOutcome sets the outcome of a "sent" row that has no
// status yet: the request it stands for was never made (its credential could
// not be applied). Any other row is left as it is.
func UpdateConnectionEventOutcome(ctx context.Context, db orm.Context, id int64, outcome string) error {
	_, err := db.Bun().NewUpdate().Model((*ConnectionEvent)(nil)).
		Set("? = ?", bun.Ident(ConnectionEventFieldOutcome), outcome).
		Where("? = ?", bun.Ident(ConnectionEventFieldID), id).
		Where("? = ?", bun.Ident(ConnectionEventFieldKind), core.ConnectionEventSent).
		Where("? IS NULL", bun.Ident(ConnectionEventFieldHTTPStatus)).
		Exec(ctx)
	return err
}

// QueryConnectionEvents pages one connection's events, newest first, narrowed
// by person, kind, time and run, and paged by the id of the last row of the
// previous page (f.BeforeID). f.Limit is the page size: 100 when unset, and at
// most 501 (a 500-row page and the row that says another follows), so a caller that pages by asking for one row
// more than its page can tell whether an older page exists. The caller has
// already established that the connection is one it may audit, and sets
// f.UserID when it may see only its own rows.
func QueryConnectionEvents(ctx context.Context, db orm.Context, f core.ConnectionEventFilter) ([]core.ConnectionEvent, error) {
	var filters []orm.QueryOption
	if f.UserID != "" {
		filters = append(filters, orm.WhereEq(ConnectionEventFieldUserID, f.UserID))
	}
	if len(f.Kinds) > 0 {
		filters = append(filters, orm.WhereIn(ConnectionEventFieldKind, f.Kinds))
	}
	if f.Since != nil {
		filters = append(filters, orm.WhereGte(ConnectionEventFieldAt, *f.Since))
	}
	if f.RunID != "" {
		filters = append(filters, orm.WhereEq(ConnectionEventFieldRunID, f.RunID))
	}
	return listConnectionEvents(ctx, db, f.ConnectionID, f.Limit, f.BeforeID, filters...)
}

// connectionEventPruneBatch bounds one statement of PruneConnectionEvents and
// EraseUserConnectionEvents, so a first run over a long history holds no long
// lock and writes no huge WAL burst.
const connectionEventPruneBatch = 5000

// connectionEventPruneMaxBatches caps one call of either, so a first run over
// years of history takes several nightly passes instead of holding the
// database for one long one.
const connectionEventPruneMaxBatches = 200

// connectionEventPruneTimeout bounds each batch's statements.
const connectionEventPruneTimeout = "30s"

// PruneConnectionEvents deletes the events recorded before the cutoff, in
// batches of its own transaction each (any batch-size set of expired rows: no
// ordering, so a long backlog never sorts to find its oldest), and returns how
// many went.
// It stops after connectionEventPruneMaxBatches batches: the next pass
// continues. It is the retention job's delete.
func PruneConnectionEvents(ctx context.Context, db orm.Context, before time.Time) (int64, error) {
	return connectionEventBatches(ctx, db, connectionEventPruneBatch, func(ctx context.Context) (sql.Result, error) {
		return db.Bun().NewDelete().Model((*ConnectionEvent)(nil)).
			Where("? IN (SELECT ? FROM ? WHERE ? < ? LIMIT ?)",
				bun.Ident(ConnectionEventFieldID), bun.Ident(ConnectionEventFieldID), bun.Ident(ConnectionEventTableName),
				bun.Ident(ConnectionEventFieldAt), before, connectionEventPruneBatch).
			Exec(ctx)
	})
}

// connectionEventBatches runs stmt, which changes at most size rows and never
// the same one twice, in a transaction of its own each time, until it finds
// fewer or connectionEventPruneMaxBatches have run. It returns how many rows
// changed, also beside an error.
func connectionEventBatches(ctx context.Context, db orm.Context, size int64, stmt func(ctx context.Context) (sql.Result, error)) (int64, error) {
	var total int64
	for range connectionEventPruneMaxBatches {
		var n int64
		err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			if _, err := db.Bun().NewRaw("SET LOCAL statement_timeout = '" + connectionEventPruneTimeout + "'").Exec(ctx); err != nil {
				return err
			}
			res, err := stmt(ctx)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			return err
		})
		if err != nil {
			return total, err
		}
		total += n
		if n < size {
			break
		}
	}
	return total, nil
}

// connectionEventMaxLimit is the largest limit a reader may ask for: a
// 500-row page and the row that says another follows.
const connectionEventMaxLimit = 501

func listConnectionEvents(ctx context.Context, db orm.Context, id string, limit int, beforeID int64, filters ...orm.QueryOption) ([]core.ConnectionEvent, error) {
	if limit <= 0 || limit > connectionEventMaxLimit {
		limit = 100
	}
	opts := append([]orm.QueryOption{
		orm.WhereEq(ConnectionEventFieldConnectionID, id),
		orm.WithOrderBy(ConnectionEventFieldID, orm.Desc),
		orm.WithLimit(limit),
	}, filters...)
	if beforeID != 0 {
		opts = append(opts, orm.WhereLt(ConnectionEventFieldID, beforeID))
	}
	rows, err := ListConnectionEvent(ctx, db, opts...)
	if err != nil {
		return nil, err
	}
	out := make([]core.ConnectionEvent, 0, len(rows))
	for _, row := range rows {
		ev, err := connectionEventToCore(row)
		if err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, nil
}

func connectionEventToCore(row *ConnectionEvent) (core.ConnectionEvent, error) {
	ev := core.ConnectionEvent{
		ID: row.ID, ConnectionID: row.ConnectionID, UserID: row.UserID, Kind: row.Kind,
		RunID: deref(row.RunID), NodeID: deref(row.NodeID), ToolCallID: deref(row.ToolCallID),
		Actor: row.Actor, At: row.At,
		Host: deref(row.Host), Method: deref(row.Method), Outcome: deref(row.Outcome),
		GrantID: deref(row.GrantID), Reason: deref(row.Reason),
		ChatID: deref(row.ChatID), PersonDeleted: row.PersonDeleted,
	}
	if row.HTTPStatus != nil {
		ev.HTTPStatus = int(*row.HTTPStatus)
	}
	if len(row.Principal) > 0 {
		var p core.GrantPrincipal
		if err := json.Unmarshal(row.Principal, &p); err != nil {
			return core.ConnectionEvent{}, fmt.Errorf("connection event %d principal: %w", row.ID, err)
		}
		ev.Principal = &p
	}
	return ev, nil
}

// EraseUserConnectionEvents takes a person whose account was deleted out of the
// audit trail, and returns how many rows it changed. Call it after the purge
// committed: a row goes when its connection went with the account, and stays
// without the person (core.ConnectionEvent.WithoutPerson, whose SQL twin this
// is) when the connection is an organization's. Rows of a personal connection
// that exists are left.
//
// It works in batches, each its own transaction, and can be called again until
// it finds nothing: what it changed no longer names the person.
func EraseUserConnectionEvents(ctx context.Context, db orm.Context, userID string) (int64, error) {
	return eraseUserConnectionEvents(ctx, db, userID, connectionEventPruneBatch)
}

func eraseUserConnectionEvents(ctx context.Context, db orm.Context, userID string, batch int64) (int64, error) {
	if userID == "" {
		// Every row nobody acted on has no person.
		return 0, errors.New("erase connection events: empty user id")
	}
	deleted, err := connectionEventBatches(ctx, db, batch, func(ctx context.Context) (sql.Result, error) {
		return db.Bun().NewRaw(`DELETE FROM connection_events WHERE id IN (
			SELECT e.id FROM connection_events e
			WHERE e.user_id = ?0 AND NOT EXISTS (SELECT 1 FROM connections c WHERE c.id = e.connection_id)
			LIMIT ?1)`, userID, orm.Arg(batch)).Exec(ctx)
	})
	if err != nil {
		return deleted, fmt.Errorf("delete the connection events of a deleted account: %w", err)
	}
	cleared, err := connectionEventBatches(ctx, db, batch, func(ctx context.Context) (sql.Result, error) {
		return db.Bun().NewRaw(`UPDATE connection_events SET
				person_deleted = true, user_id = '', actor = split_part(actor, ':', 1),
				chat_id = NULL, run_id = NULL, node_id = NULL, tool_call_id = NULL,
				grant_id = NULL, principal = NULL,
				host = CASE WHEN kind = '`+core.ConnectionEventDenied+`' THEN NULL ELSE host END
			WHERE id IN (
				SELECT e.id FROM connection_events e JOIN connections c ON c.id = e.connection_id
				WHERE e.user_id = ?0 AND c.owner_kind = '`+core.ConnectionOwnerOrg+`'
				LIMIT ?1)`, userID, orm.Arg(batch)).Exec(ctx)
	})
	if err != nil {
		return deleted + cleared, fmt.Errorf("clear a deleted account from connection events: %w", err)
	}
	return deleted + cleared, nil
}

// deletedUsersErasePage caps how many accounts one call of
// EraseDeletedUsersConnectionEvents works on.
const deletedUsersErasePage = 1000

// EraseDeletedUsersConnectionEvents is EraseUserConnectionEvents for every
// account deleted lately that still has rows: one whose erasure was cut short,
// or whose run recorded a use while the deletion committed. The list of
// deleted accounts is the one the purge writes (llm_usage_purged_users), kept
// longer than any run lives. One account that fails does not stop the others.
func EraseDeletedUsersConnectionEvents(ctx context.Context, db orm.Context) (int64, error) {
	var users []string
	if err := db.Bun().NewRaw(`SELECT p.user_id FROM llm_usage_purged_users p
		WHERE EXISTS (
			SELECT 1 FROM connection_events e LEFT JOIN connections c ON c.id = e.connection_id
			WHERE e.user_id = p.user_id AND (c.id IS NULL OR c.owner_kind = '`+core.ConnectionOwnerOrg+`'))
		ORDER BY p.user_id LIMIT ?0`, orm.Arg(deletedUsersErasePage)).Scan(ctx, &users); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("list the deleted accounts with connection events: %w", err)
	}
	var (
		total int64
		errs  []error
	)
	for _, userID := range users {
		n, err := EraseUserConnectionEvents(ctx, db, userID)
		total += n
		if err != nil {
			errs = append(errs, err)
		}
	}
	return total, errors.Join(errs...)
}

// ConnectionEventExtra carries fields on ConnectionEvent that are NOT columns — computed
// values, transient state, anything derived rather than stored. ConnectionEvent is
// embedded on ConnectionEventExtra (see connection_event_orm.go), so a field added here is a field on
// every ConnectionEvent value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type ConnectionEventExtra struct {
}
