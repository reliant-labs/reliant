// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for MachineAlert (machine_alerts): what is or was
// wrong with a machine. internal/machinemonitor writes them; the Inbox and the
// machine page list them.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// MachineAlertExtra carries fields on MachineAlert that are NOT columns — computed
// values, transient state, anything derived rather than stored. MachineAlert is
// embedded on MachineAlertExtra (see machine_alert_orm.go), so a field added here is a field on
// every MachineAlert value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type MachineAlertExtra struct {
}

// SaveMachineAlert writes a, new or changed, by its id; it never changes one of
// another owner or machine. A second open alert
// of one machine, kind and volume is refused by the table.
func SaveMachineAlert(ctx context.Context, db orm.Context, a core.MachineAlert) error {
	if a.ID == "" || a.UserID == "" || a.DaemonID == "" {
		return errors.New("machine alert: no id, owner or machine")
	}
	_, err := db.Exec(ctx, `
INSERT INTO machine_alerts (id, user_id, daemon_id, kind, volume, value, peak, started_at, updated_at, ended_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (id) DO UPDATE SET volume = EXCLUDED.volume, value = EXCLUDED.value, peak = EXCLUDED.peak,
    updated_at = EXCLUDED.updated_at, ended_at = EXCLUDED.ended_at
WHERE machine_alerts.user_id = EXCLUDED.user_id AND machine_alerts.daemon_id = EXCLUDED.daemon_id`,
		a.ID, a.UserID, a.DaemonID, string(a.Kind), a.Volume, a.Value, a.Peak, a.StartedAt, a.UpdatedAt, a.EndedAt)
	if err != nil {
		return fmt.Errorf("failed to save a machine alert: %w", err)
	}
	return nil
}

// ListCurrentMachineAlerts is every alert that is open, or ended after
// endedSince, of every machine, the newest first.
func ListCurrentMachineAlerts(ctx context.Context, db orm.Context, endedSince time.Time) ([]core.MachineAlert, error) {
	var rows []MachineAlert
	err := db.Bun().NewSelect().Model(&rows).
		Where("ended_at IS NULL OR ended_at > ?", endedSince).
		OrderExpr("started_at DESC, id").Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list the current machine alerts: %w", err)
	}
	return machineAlertsToCore(rows), nil
}

// ListMachineAlerts is the alerts of daemonID, as userID's machine, that were
// open at some time since since, the newest first, at most limit.
func ListMachineAlerts(ctx context.Context, db orm.Context, userID, daemonID string, since time.Time, limit int) ([]core.MachineAlert, error) {
	var rows []MachineAlert
	err := db.Bun().NewSelect().Model(&rows).
		Where("daemon_id = ?", daemonID).Where("user_id = ?", userID).
		Where("ended_at IS NULL OR ended_at > ?", since).
		OrderExpr("started_at DESC, id").Limit(int64(limit)).Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list a machine's alerts: %w", err)
	}
	return machineAlertsToCore(rows), nil
}

// inboxMachineAlertRow is a listed alert with the name of its machine.
type inboxMachineAlertRow struct {
	MachineAlert
	DaemonName string `bun:"daemon_name,scanonly"`
}

// ListInboxMachineAlerts is what userID's Inbox lists of their machines'
// alerts: the open ones, and what passes by itself, a saturated disk or a lost
// machine, when it ended after endedSince. An alert of a machine that was
// removed is not listed.
func ListInboxMachineAlerts(ctx context.Context, db orm.Context, userID string, endedSince time.Time) ([]core.MachineAlert, error) {
	if userID == "" {
		return nil, errors.New("machine alerts: no person")
	}
	var rows []inboxMachineAlertRow
	err := db.Bun().NewRaw(`
SELECT `+columnsOf[MachineAlert]("a")+`, COALESCE(NULLIF(d.name, ''), d.hostname, '') AS daemon_name
FROM machine_alerts a
JOIN daemons d ON d.id = a.daemon_id AND d.user_id = a.user_id
WHERE a.user_id = ?0 AND (a.ended_at IS NULL OR (a.ended_at > ?1 AND a.kind IN ('disk_saturated', 'disconnected')))
ORDER BY a.started_at DESC, a.id
LIMIT 50`, userID, endedSince).Scan(ctx, &rows)
	if err != nil {
		return nil, fmt.Errorf("failed to list the machine alerts of an inbox: %w", err)
	}
	out := make([]core.MachineAlert, len(rows))
	for i := range rows {
		out[i] = machineAlertToCore(&rows[i].MachineAlert)
		out[i].DaemonName = rows[i].DaemonName
	}
	return out, nil
}

// EndAlertsOfRemovedMachines ends, at now, the open alerts of machines that
// were removed, or are another owner's now: nothing judges them any more.
func EndAlertsOfRemovedMachines(ctx context.Context, db orm.Context, now time.Time) error {
	if _, err := db.Exec(ctx, `
UPDATE machine_alerts a SET ended_at = $1, updated_at = $1
WHERE a.ended_at IS NULL AND NOT EXISTS (SELECT 1 FROM daemons d WHERE d.id = a.daemon_id AND d.user_id = a.user_id)`, now); err != nil {
		return fmt.Errorf("failed to end the alerts of removed machines: %w", err)
	}
	return nil
}

// PruneMachineAlerts deletes the alerts that ended before before.
func PruneMachineAlerts(ctx context.Context, db orm.Context, before time.Time) (int64, error) {
	res, err := db.Exec(ctx, `DELETE FROM machine_alerts WHERE ended_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("failed to prune machine alerts: %w", err)
	}
	return res.RowsAffected()
}

func machineAlertsToCore(rows []MachineAlert) []core.MachineAlert {
	out := make([]core.MachineAlert, len(rows))
	for i := range rows {
		out[i] = machineAlertToCore(&rows[i])
	}
	return out
}

func machineAlertToCore(r *MachineAlert) core.MachineAlert {
	return core.MachineAlert{
		ID: r.ID, UserID: r.UserID, DaemonID: r.DaemonID, Kind: core.MachineAlertKind(r.Kind), Volume: r.Volume,
		Value: r.Value, Peak: r.Peak, StartedAt: r.StartedAt, UpdatedAt: r.UpdatedAt, EndedAt: r.EndedAt,
	}
}
