// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// This is the custom-query seam for RunEventLog: the per-run event log
// (core.RunLogEvent), appended by ProjectRunEvent (run_event_log_projection.go)
// and read here by seq. Every function takes and returns internal/db/core types.
package store

import (
	"context"
	"fmt"
	"time"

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

<<<<<<< HEAD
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
=======
// Retention of run_event_log (internal/db/run_retention.go). A run's log is
// deleted once the run stopped for good before the cutoff and its log has had
// no event since; its run_event_log_counters row is kept.
//
// "Stopped for good" is the root run's workflows row, the run's record:
// STOPPED (state 3) with reason completed (1), failed (2) or cancelled (4),
// and completed_at before the cutoff. A paused run (reason 3) has not ended,
// and a running or pending one has no completed_at. The log's own newest
// event must be older than the cutoff too, so an event projected after the
// run stopped (a late node or approval update) holds its log as long.
//
// The counter is kept because a root run id is reused: a chat's follow-up
// message reactivates its root workflow (WorkflowStatusActivity), whose events
// land in the same log. With the counter gone the next event would take seq 1
// again, and a reader resuming from an old seq would skip events it never
// read. With it kept, seq carries on and a reader of a pruned run sees its
// events start above 1, as after any retention. A counter row is a few dozen
// bytes per root run, and goes with its chat in the account purge and the
// project delete.

// RunLogRetentionRun is one run of a retention page: its id, and whether its
// log is due for deletion through ThroughSeq (its newest event's seq).
type RunLogRetentionRun struct {
	RunID      string `bun:"run_id"`
	Due        bool   `bun:"due"`
	ThroughSeq int64  `bun:"through_seq"`
}

// runLogRetentionPageSQL reads the page of run_event_log_counters after run
// ?1 (at most ?2 runs, in run_id order) and judges each against cutoff ?0.
// The page bounds the statement whatever the share of due runs. A run with no
// log row left (pruned, or never projected) has no newest event, so it is not
// due; a partly pruned one (a pass stopped mid-run) still is. The workflow
// literals are pinned by TestRunLogRetentionLiteralsMatchTheEnums.
const runLogRetentionPageSQL = `
WITH page AS (
    SELECT run_id, chat_id FROM run_event_log_counters
     WHERE run_id > ?1
     ORDER BY run_id
     LIMIT ?2
)
SELECT p.run_id,
       COALESCE(w.state = 3 AND w.stop_reason IN (1, 2, 4) AND w.completed_at < ?0
                AND newest.occurred_at < ?0, false) AS due,
       COALESCE(newest.seq, 0) AS through_seq
  FROM page p
  LEFT JOIN workflows w ON w.id = p.run_id AND w.chat_id = p.chat_id AND w.parent_id IS NULL
  LEFT JOIN LATERAL (
      SELECT l.seq, l.occurred_at FROM run_event_log l
       WHERE l.run_id = p.run_id
       ORDER BY l.seq DESC
       LIMIT 1
  ) newest ON true
 ORDER BY p.run_id`

// RunLogRetentionPage returns the page of runs after afterRunID (at most
// limit, in run_id order), each judged against cutoff. A page shorter than
// limit is the last.
func RunLogRetentionPage(ctx context.Context, db orm.Context, cutoff time.Time, afterRunID string, limit int) ([]RunLogRetentionRun, error) {
	if limit <= 0 {
		return nil, nil
	}
	var out []RunLogRetentionRun
	if err := db.Bun().NewRaw(runLogRetentionPageSQL, cutoff.UTC(), afterRunID, limit).Scan(ctx, &out); err != nil {
		return nil, fmt.Errorf("run log retention page: %w", err)
	}
	return out, nil
}

// PruneRunEventLog deletes up to limit of runID's events with seq <=
// throughSeq, lowest first, and returns how many it deleted. An event
// appended after the run was judged (a reactivated run) has a higher seq and
// is kept. Rows another replica's prune holds are skipped, not waited for.
func PruneRunEventLog(ctx context.Context, db orm.Context, runID string, throughSeq int64, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	res, err := db.Exec(ctx, `DELETE FROM run_event_log
WHERE run_id = $1 AND seq IN (
    SELECT seq FROM run_event_log
     WHERE run_id = $1 AND seq <= $2
     ORDER BY seq
     LIMIT $3
     FOR UPDATE SKIP LOCKED)`, runID, throughSeq, limit)
	if err != nil {
		return 0, fmt.Errorf("prune run event log %s: %w", runID, err)
	}
	return res.RowsAffected()
>>>>>>> origin/main
}

// RunEventLogExtra carries fields on RunEventLog that are NOT columns. Every
// field MUST carry the `bun:"-"` tag.
type RunEventLogExtra struct {
}
