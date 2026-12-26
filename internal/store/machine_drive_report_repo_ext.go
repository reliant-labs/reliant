// yours: scaffolded once, never touched again — forge will not overwrite this file.
//
// The custom-query seam for MachineDriveReport (machine_drive_reports): what a machine's
// daemon last read of its drives, and whether its owner lets it use sudo to.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// MachineDriveReportExtra carries fields on MachineDriveReport that are NOT columns — computed
// values, transient state, anything derived rather than stored. MachineDriveReport is
// embedded on MachineDriveReportExtra (see machine_drive_report_orm.go), so a field added here is a field on
// every MachineDriveReport value.
//
// Every field MUST carry the `bun:"-"` tag. Bun otherwise treats an
// embedded struct's fields as columns of the parent table and tries to
// persist them — `bun:"-"` is Bun's own idiom for a field it must never
// bind or scan.
type MachineDriveReportExtra struct {
}

// GetMachineDrives is what is kept of daemonID's drives for userID, its owner;
// the zero value, sudo off, when nothing is.
func GetMachineDrives(ctx context.Context, db orm.Context, userID, daemonID string) (core.MachineDrives, error) {
	var row MachineDriveReport
	err := db.Bun().NewSelect().Model(&row).Where("daemon_id = ?", daemonID).Where("user_id = ?", userID).Scan(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return core.MachineDrives{}, nil
	}
	if err != nil {
		return core.MachineDrives{}, fmt.Errorf("failed to read a machine's drives: %w", err)
	}
	return core.MachineDrives{DaemonID: row.DaemonID, UserID: row.UserID, Report: row.Report, SudoAllowed: row.SudoAllowed}, nil
}

// RecordMachineDrives keeps report as the newest of daemonID's drives. It never
// changes what userID allowed, and drops what another owner did.
func RecordMachineDrives(ctx context.Context, db orm.Context, userID, daemonID, report string) error {
	_, err := db.Exec(ctx, `
INSERT INTO machine_drive_reports (daemon_id, user_id, report) VALUES ($1, $2, $3)
ON CONFLICT (daemon_id) DO UPDATE SET report = EXCLUDED.report, updated_at = now(), user_id = EXCLUDED.user_id,
    sudo_allowed = machine_drive_reports.sudo_allowed AND machine_drive_reports.user_id = EXCLUDED.user_id`, daemonID, userID, report)
	if err != nil {
		return fmt.Errorf("failed to record a machine's drives: %w", err)
	}
	return nil
}

// SetMachineDriveSudo records whether userID, daemonID's owner, lets its daemon
// use sudo to read its drives. It checks no owner: the caller does.
func SetMachineDriveSudo(ctx context.Context, db orm.Context, userID, daemonID string, allowed bool) error {
	_, err := db.Exec(ctx, `
INSERT INTO machine_drive_reports (daemon_id, user_id, sudo_allowed) VALUES ($1, $2, $3)
ON CONFLICT (daemon_id) DO UPDATE SET sudo_allowed = EXCLUDED.sudo_allowed, updated_at = now(), user_id = EXCLUDED.user_id,
    report = CASE WHEN machine_drive_reports.user_id = EXCLUDED.user_id THEN machine_drive_reports.report ELSE '' END`, daemonID, userID, allowed)
	if err != nil {
		return fmt.Errorf("failed to set whether a machine's drives are read with sudo: %w", err)
	}
	return nil
}
