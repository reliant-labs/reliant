package store

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// What the record_due trigger's due scan reads (pipeline build plan task
// M4): the enabled activations of record_due triggers, and the PR records
// a due pr_pipeline row is about.

// ListEnabledTriggersOfKind lists every enabled trigger of kind, across all
// users, oldest first.
func ListEnabledTriggersOfKind(ctx context.Context, db orm.Context, kind core.TriggerKind) ([]*core.Trigger, error) {
	rows, err := ListTrigger(ctx, db,
		orm.WhereEq(TriggerFieldKind, string(kind)),
		orm.WhereEq(TriggerFieldEnabled, true),
		orm.WithOrderBy(TriggerFieldCreatedAt, orm.Asc),
		orm.WithOrderBy(TriggerFieldID, orm.Asc))
	if err != nil {
		return nil, fmt.Errorf("list enabled %s triggers: %w", kind, err)
	}
	return triggersToCore(rows)
}

// WithDuePRPipelinesAfter runs the due scan (ListDuePRPipelinesAfter: up to
// limit rows due at now after the cursor, FOR UPDATE SKIP LOCKED) in a READ
// COMMITTED transaction and calls fn with the due rows and their PR records
// while the rows stay locked, so a concurrent scan skips them instead of
// acting on them too. fn is not handed the transaction: what it writes
// commits on its own, before the locks are released. A row whose record is
// gone is left out. With nothing due, the scan is the one indexed query and
// fn is not called. It returns the last row of a full page, including one
// whose record is gone, as the next call's cursor; nil means wrap around.
func WithDuePRPipelinesAfter(ctx context.Context, db orm.Context, now time.Time, limit int, after *core.PRPipeline, fn func([]core.DuePRPipeline) error) (*core.PRPipeline, error) {
	var next *core.PRPipeline
	err := db.RunTx(ctx, orm.ReadCommitted, func(tx context.Context) error {
		rows, err := ListDuePRPipelinesAfter(tx, db, now, limit, after)
		if err != nil || len(rows) == 0 {
			return err
		}
		if len(rows) == limit {
			next = rows[len(rows)-1]
		}
		ids := make([]string, len(rows))
		for i, row := range rows {
			ids[i] = row.RecordID
		}
		recs, err := ListPRRecordsByID(tx, db, ids)
		if err != nil {
			return err
		}
		byID := make(map[string]*core.PRRecord, len(recs))
		for _, rec := range recs {
			byID[rec.ID] = rec
		}
		due := make([]core.DuePRPipeline, 0, len(rows))
		for _, row := range rows {
			if rec := byID[row.RecordID]; rec != nil {
				due = append(due, core.DuePRPipeline{Row: row, Record: rec})
			}
		}
		return fn(due)
	})
	return next, err
}

// ListPRRecordsByID returns the PR records with the given ids, in no
// particular order; an id with no record is left out.
func ListPRRecordsByID(ctx context.Context, db orm.Context, ids []string) ([]*core.PRRecord, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []prRecordRow
	if err := db.Bun().NewRaw(`SELECT `+prRecordColumns+` FROM pr_records WHERE id = ANY(?::text[])`,
		orm.Arg(ids)).Scan(ctx, &rows); err != nil {
		return nil, fmt.Errorf("list pr records by id: %w", err)
	}
	out := make([]*core.PRRecord, 0, len(rows))
	for _, r := range rows {
		rec, err := r.core()
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}
