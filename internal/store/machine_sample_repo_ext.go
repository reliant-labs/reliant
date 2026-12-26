// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for MachineSample (machine_samples): the gateway
// writes a sample a minute per connected machine, internal/machinemonitor
// judges alerts from them and prunes them, and the machine page reads their
// history.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// MachineSampleExtra carries fields on MachineSample that are NOT columns — computed
// values, transient state, anything derived rather than stored. MachineSample is
// embedded on MachineSampleExtra (see machine_sample_orm.go), so a field added here is a field on
// every MachineSample value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type MachineSampleExtra struct {
}

// RecordMachineSample stores one sample. The values are bound, not formatted:
// every call's differ (internal/db/SCHEMA.md, rule 2).
func RecordMachineSample(ctx context.Context, db orm.Context, m core.MachineSample) error {
	if m.DaemonID == "" || m.UserID == "" {
		return errors.New("machine sample: no machine or owner")
	}
	var writers *string
	if len(m.Writers) > 0 {
		data, err := json.Marshal(m.Writers)
		if err != nil {
			return fmt.Errorf("failed to encode a machine's disk writers: %w", err)
		}
		text := string(data)
		writers = &text
	}
	_, err := db.Exec(ctx, `
INSERT INTO machine_samples (daemon_id, sampled_at, user_id, cpus, load1, cpu_busy, cpu_some,
    mem_total_bytes, mem_available_bytes, mem_some, io_some, io_full, disk_busy, disk_request_ms,
    disk_total_bytes, disk_free_bytes, disk_volume, writers)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18::jsonb)
ON CONFLICT (daemon_id, sampled_at) DO NOTHING`,
		m.DaemonID, m.SampledAt, m.UserID, m.CPUs, m.Load1, m.CPUBusy, m.CPUSome,
		m.MemTotalBytes, m.MemAvailable, m.MemSome, m.IOSome, m.IOFull, m.DiskBusy, m.DiskRequestMs,
		m.DiskTotalBytes, m.DiskFreeBytes, m.DiskVolume, writers)
	if err != nil {
		return fmt.Errorf("failed to record a machine sample: %w", err)
	}
	return nil
}

// ListMachineReadings is what the alerts of every machine heard from since
// since, or with an alert open, are judged from at now: its newest sample, the
// mean IO pressure of the last window, and, for one silent for silent, how
// much of the day before it was reporting. A machine that was removed is not
// listed, and what one reported under another owner is not read.
func ListMachineReadings(ctx context.Context, db orm.Context, now, since time.Time, window, silent time.Duration) ([]core.MachineReading, error) {
	rows, err := db.Query(ctx, `
SELECT d.id, d.user_id, COALESCE(d.daemon_type, '') = 'self_hosted', last.sampled_at,
    COALESCE(d.storage_state, ''),
    COALESCE(recent.io_full, 0), COALESCE(recent.n, 0), COALESCE(day.share, 0),
    COALESCE(drives.report, '')
FROM daemons d
LEFT JOIN machine_drive_reports drives ON drives.daemon_id = d.id AND drives.user_id = d.user_id
LEFT JOIN LATERAL (
    SELECT s.sampled_at FROM machine_samples s WHERE s.daemon_id = d.id AND s.user_id = d.user_id AND s.sampled_at <= $1
    ORDER BY s.sampled_at DESC LIMIT 1
) last ON true
LEFT JOIN LATERAL (
    SELECT avg(s.io_full) AS io_full, count(s.io_full) AS n
    FROM machine_samples s WHERE s.daemon_id = d.id AND s.user_id = d.user_id AND s.sampled_at > $3 AND s.sampled_at <= $1
) recent ON last.sampled_at > $3
LEFT JOIN LATERAL (
    SELECT count(DISTINCT date_bin('5 minutes', s.sampled_at, last.sampled_at)) / 288.0::float8 AS share
    FROM machine_samples s
    WHERE s.daemon_id = d.id AND s.user_id = d.user_id AND s.sampled_at > last.sampled_at - interval '1 day' AND s.sampled_at < last.sampled_at
) day ON last.sampled_at <= $4
WHERE last.sampled_at > $2
   OR EXISTS (SELECT 1 FROM machine_alerts a WHERE a.daemon_id = d.id AND a.user_id = d.user_id AND a.ended_at IS NULL)
ORDER BY d.id`, now, since, now.Add(-window), now.Add(-silent))
	if err != nil {
		return nil, fmt.Errorf("failed to list machine readings: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.MachineReading
	for rows.Next() {
		var r core.MachineReading
		var last *time.Time
		if err := rows.Scan(&r.DaemonID, &r.UserID, &r.SelfHosted, &last, &r.StorageState,
			&r.IOFull, &r.IOFullSamples, &r.ActiveShare, &r.DriveReport); err != nil {
			return nil, fmt.Errorf("failed to read a machine reading: %w", err)
		}
		if last != nil {
			r.LastAt = *last
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list machine readings: %w", err)
	}
	return out, nil
}

// MachineHistory is daemonID's samples from from up to to, in steps of step
// counted from from, oldest first: those it reported as userID's machine.
func MachineHistory(ctx context.Context, db orm.Context, userID, daemonID string, from, to time.Time, step time.Duration) ([]core.MachineHistoryPoint, error) {
	if userID == "" || daemonID == "" || step < time.Second {
		return nil, errors.New("machine history: no owner, machine or step")
	}
	rows, err := db.Query(ctx, `
SELECT date_bin(make_interval(secs => $4::float8), sampled_at, $2::timestamptz) AS at,
    avg(cpu_busy), avg(load1 / NULLIF(cpus, 0)),
    avg(1 - mem_available_bytes::float8 / NULLIF(mem_total_bytes, 0)),
    avg(1 - disk_free_bytes::float8 / NULLIF(disk_total_bytes, 0)),
    max(cpu_some), max(mem_some), max(io_some), max(io_full), max(disk_busy), max(disk_request_ms)
FROM machine_samples
WHERE daemon_id = $1 AND user_id = $5 AND sampled_at >= $2 AND sampled_at < $3
GROUP BY 1 ORDER BY 1`, daemonID, from, to, step.Seconds(), userID)
	if err != nil {
		return nil, fmt.Errorf("failed to read a machine's history: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []core.MachineHistoryPoint
	for rows.Next() {
		var p core.MachineHistoryPoint
		if err := rows.Scan(&p.At, &p.CPUBusy, &p.LoadPerCPU, &p.MemUsed, &p.DiskUsed,
			&p.CPUSome, &p.MemSome, &p.IOSome, &p.IOFull, &p.DiskBusy, &p.DiskRequestMs); err != nil {
			return nil, fmt.Errorf("failed to read a machine's history: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read a machine's history: %w", err)
	}
	return out, nil
}

// MachineWriters is what wrote most to daemonID's disks in each of windows, by
// the window's id, the largest first and at most limit each. Only samples of
// userID's count, and only their readable own chats are named: a chat that is
// gone or inaccessible has neither id nor title.
func MachineWriters(ctx context.Context, db orm.Context, userID, daemonID string, windows []core.WriterWindow, limit int) (map[string][]core.DiskWriter, error) {
	if len(windows) == 0 {
		return nil, nil
	}
	arg, err := json.Marshal(windows)
	if err != nil {
		return nil, fmt.Errorf("failed to encode the windows of a machine's disk writers: %w", err)
	}
	rows, err := db.Query(ctx, `
WITH summed AS (
    SELECT w.id, e.kind, COALESCE(e.name, '') AS name, COALESCE(e.chat_id, '') AS chat_id, sum(e.bytes)::bigint AS bytes
    FROM jsonb_to_recordset($3::jsonb) AS w(id text, "from" timestamptz, "to" timestamptz)
    JOIN machine_samples s ON s.daemon_id = $2 AND s.user_id = $1 AND s.sampled_at > w."from" AND s.sampled_at <= w."to"
    CROSS JOIN LATERAL jsonb_to_recordset(s.writers) AS e(kind text, name text, chat_id text, bytes bigint)
    GROUP BY 1, 2, 3, 4
), ranked AS (
    SELECT id, kind, name, chat_id, bytes, row_number() OVER (PARTITION BY id ORDER BY bytes DESC, kind, name, chat_id) AS n FROM summed
)
SELECT r.id, r.kind, r.name, COALESCE(c.id, ''), COALESCE(c.title, ''), r.bytes
FROM ranked r LEFT JOIN chats c ON c.id = r.chat_id AND c.user_id = $1
WHERE r.n <= $4 ORDER BY r.id, r.n`, userID, daemonID, string(arg), limit)
	if err != nil {
		return nil, fmt.Errorf("failed to read a machine's disk writers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]core.DiskWriter{}
	for rows.Next() {
		var id, kind string
		var w core.DiskWriter
		if err := rows.Scan(&id, &kind, &w.Name, &w.ChatID, &w.ChatTitle, &w.Bytes); err != nil {
			return nil, fmt.Errorf("failed to read a machine's disk writer: %w", err)
		}
		w.Kind = core.DiskWriterKind(kind)
		out[id] = append(out[id], w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read a machine's disk writers: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("failed to close a machine's disk writers: %w", err)
	}
	allowed := map[string]bool{}
	for _, writers := range out {
		for i := range writers {
			w := &writers[i]
			if w.ChatID == "" {
				continue
			}
			canRead, checked := allowed[w.ChatID]
			if !checked {
				chat, err := GetChatRow(ctx, db, w.ChatID)
				if err != nil && !errors.Is(err, core.ErrChatNotFound) {
					return nil, err
				}
				canRead = authz.CanReadChat(ctx, userID, chat)
				allowed[w.ChatID] = canRead
			}
			if !canRead {
				w.ChatID, w.ChatTitle = "", ""
			}
		}
	}
	return out, nil
}

// PruneMachineSamples deletes at most limit samples taken before before, and
// returns how many it deleted.
func PruneMachineSamples(ctx context.Context, db orm.Context, before time.Time, limit int) (int64, error) {
	res, err := db.Exec(ctx, `
DELETE FROM machine_samples WHERE ctid = ANY(ARRAY(
    SELECT ctid FROM machine_samples WHERE sampled_at < $1 ORDER BY sampled_at LIMIT $2))`, before, limit)
	if err != nil {
		return 0, fmt.Errorf("failed to prune machine samples: %w", err)
	}
	return res.RowsAffected()
}
