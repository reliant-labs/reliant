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
	"encoding/json"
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
func InsertConnectionEvent(ctx context.Context, db orm.Context, ev core.ConnectionEvent) (int64, error) {
	row := &ConnectionEvent{
		ConnectionID: ev.ConnectionID, UserID: ev.UserID, Kind: ev.Kind,
		RunID: emptyToNil(ev.RunID), NodeID: emptyToNil(ev.NodeID), ToolCallID: emptyToNil(ev.ToolCallID),
		Actor: ev.Actor,
		Host:  emptyToNil(ev.Host), Method: emptyToNil(ev.Method), Outcome: emptyToNil(ev.Outcome),
		GrantID: emptyToNil(ev.GrantID), Reason: emptyToNil(ev.Reason),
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
	if err := CreateConnectionEvent(ctx, db, row); err != nil {
		return 0, err
	}
	return row.ID, nil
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

// connectionEventPruneBatch bounds one DELETE of PruneConnectionEvents, so a
// first run over a long history holds no long lock and writes no huge WAL
// burst.
const connectionEventPruneBatch = 5000

// connectionEventPruneMaxBatches caps one PruneConnectionEvents call, so a
// first run over years of history takes several nightly passes instead of
// holding the database for one long one.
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
	var total int64
	for range connectionEventPruneMaxBatches {
		var n int64
		err := db.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			if _, err := db.Bun().NewRaw("SET LOCAL statement_timeout = '" + connectionEventPruneTimeout + "'").Exec(ctx); err != nil {
				return err
			}
			res, err := db.Bun().NewDelete().Model((*ConnectionEvent)(nil)).
				Where("? IN (SELECT ? FROM ? WHERE ? < ? LIMIT ?)",
					bun.Ident(ConnectionEventFieldID), bun.Ident(ConnectionEventFieldID), bun.Ident(ConnectionEventTableName),
					bun.Ident(ConnectionEventFieldAt), before, connectionEventPruneBatch).
				Exec(ctx)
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
		if n < connectionEventPruneBatch {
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

// DeleteUserConnectionEvents deletes the audit rows keyed to the person, and returns how many. The
// rows are the person's data: a deleted account leaves none.
func DeleteUserConnectionEvents(ctx context.Context, db orm.Context, userID string) (int64, error) {
	res, err := db.Bun().NewDelete().Model((*ConnectionEvent)(nil)).Where("user_id = ?", userID).Exec(ctx)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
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
