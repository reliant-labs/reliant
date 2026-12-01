// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for RunEventLog: the per-run event log
// (core.RunLogEvent), appended by ProjectRunEvent (run_event_log_projection.go)
// and read here by seq. Every function takes and returns internal/db/core types.
package store

import (
	"context"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// ListRunLogEvents returns runID's events with seq > afterSeq, in seq order,
// at most limit of them (limit <= 0 is no rows). A reader resumes by passing
// the last seq it saw: a run's seqs are dense and assigned in commit order
// (projectRunEventSQL), so no event can commit below one already read.
func ListRunLogEvents(ctx context.Context, db orm.Context, runID string, afterSeq int64, limit int) ([]core.RunLogEvent, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := ListRunEventLog(ctx, db,
		orm.WhereEq(RunEventLogFieldRunID, runID),
		orm.WhereGt(RunEventLogFieldSeq, afterSeq),
		orm.WithOrderBy(RunEventLogFieldSeq, orm.Asc),
		orm.WithLimit(limit),
	)
	if err != nil {
		return nil, fmt.Errorf("list run log events: %w", err)
	}
	events := make([]core.RunLogEvent, len(rows))
	for i, r := range rows {
		version := core.RunLogEventVersion
		if r.EventVersion != nil {
			version = int(*r.EventVersion)
		}
		events[i] = core.RunLogEvent{
			RunID: r.RunID, Seq: r.Seq, ChatID: r.ChatID, WorkflowID: r.WorkflowID,
			Type: core.RunLogEventType(r.EventType), Version: version,
			SourceKind: r.SourceKind, SourceID: r.SourceID,
			Payload: r.Payload, OccurredAt: r.OccurredAt,
		}
	}
	return events, nil
}

// LoadRunLogEvent reads one event of runID's log by its seq; a missing one
// (its chat was purged) is core.ErrRunLogEventNotFound.
func LoadRunLogEvent(ctx context.Context, db orm.Context, runID string, seq int64) (*core.RunLogEvent, error) {
	rows, err := ListRunEventLog(ctx, db,
		orm.WhereEq(RunEventLogFieldRunID, runID),
		orm.WhereEq(RunEventLogFieldSeq, seq),
		orm.WithLimit(1),
	)
	if err != nil {
		return nil, fmt.Errorf("load run log event: %w", err)
	}
	if len(rows) == 0 {
		return nil, core.ErrRunLogEventNotFound
	}
	r := rows[0]
	version := core.RunLogEventVersion
	if r.EventVersion != nil {
		version = int(*r.EventVersion)
	}
	return &core.RunLogEvent{
		RunID: r.RunID, Seq: r.Seq, ChatID: r.ChatID, WorkflowID: r.WorkflowID,
		Type: core.RunLogEventType(r.EventType), Version: version,
		SourceKind: r.SourceKind, SourceID: r.SourceID,
		Payload: r.Payload, OccurredAt: r.OccurredAt,
	}, nil
}

// RunEventLogExtra carries fields on RunEventLog that are NOT columns. Every
// field MUST carry the `bun:"-"` tag.
type RunEventLogExtra struct {
}
