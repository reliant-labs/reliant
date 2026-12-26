// Copyright (c) 2026 Reliant Labs
package machinemonitor

import (
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

const (
	// Wear is told at two points of the drive's rated life and not before: a
	// drive at 80% is a figure on the machine's page (the owner's decision,
	// 2026-12-26, on a drive that is only watched).
	driveWornPercent    = 90
	driveWornOutPercent = 100
	// A drive's spare is low below half, or this near to the level at which
	// the drive itself calls it critical.
	driveSpareLowPercent  = 50
	driveSpareNearPercent = 10
)

// driveJudgment is what a report says of one kind of alert on one drive.
type driveJudgment struct {
	kind    core.MachineAlertKind
	drive   string
	verdict verdict
	value   float64
}

// judgeDrives judges every drive in report (a DriveReport as protojson).
// present is every drive the machine has, by name, readable or not: empty when
// it has none, nil when there is no report.
func judgeDrives(report string) (judged []driveJudgment, present map[string]bool) {
	rep := &reliantv1.DriveReport{}
	if report == "" || (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal([]byte(report), rep) != nil {
		return nil, nil
	}
	present = map[string]bool{}
	for _, d := range rep.GetDrives() {
		present[d.GetName()] = true
		if d.GetStatus() != reliantv1.DriveReadStatus_DRIVE_READ_STATUS_OK {
			continue // unclear: what is open stays open
		}
		add := func(kind core.MachineAlertKind, reported, bad bool, value float64) {
			v := unclear
			switch {
			case reported && bad:
				v = wrong
			case reported:
				v = fine
			}
			judged = append(judged, driveJudgment{kind, d.GetName(), v, value})
		}
		errs := d.GetMediaErrors()
		add(core.MachineAlertDriveErrors, d.MediaErrors != nil, errs > 0, float64(errs))
		add(core.MachineAlertDriveFault, d.CriticalWarning != nil || d.Failing != nil, d.GetCriticalWarning() != 0 || d.GetFailing(), 0)
		spare := d.GetAvailableSpare()
		add(core.MachineAlertDriveSpareLow, d.AvailableSpare != nil,
			spare < driveSpareLowPercent || spare <= d.GetAvailableSpareThreshold()+driveSpareNearPercent, 1-float64(min(spare, 100))/100)
		used := d.GetPercentageUsed()
		add(core.MachineAlertDriveWorn, d.PercentageUsed != nil, used >= driveWornPercent && used < driveWornOutPercent, float64(used)/100)
		add(core.MachineAlertDriveWornOut, d.PercentageUsed != nil, used >= driveWornOutPercent, float64(used)/100)
	}
	return judged, present
}

// ofDrive is whether k is about one drive.
func ofDrive(k core.MachineAlertKind) bool {
	switch k {
	case core.MachineAlertDriveErrors, core.MachineAlertDriveFault, core.MachineAlertDriveSpareLow,
		core.MachineAlertDriveWorn, core.MachineAlertDriveWornOut:
		return true
	case core.MachineAlertDiskFull, core.MachineAlertDiskSaturated, core.MachineAlertDisconnected:
	}
	return false
}
