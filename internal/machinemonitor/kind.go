// Copyright (c) 2026 Reliant Labs
package machinemonitor

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// KindToProto is k on the wire.
func KindToProto(k core.MachineAlertKind) reliantv1.MachineAlertKind {
	switch k {
	case core.MachineAlertDiskFull:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DISK_FULL
	case core.MachineAlertDiskSaturated:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DISK_SATURATED
	case core.MachineAlertDisconnected:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DISCONNECTED
	case core.MachineAlertDriveErrors:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DRIVE_ERRORS
	case core.MachineAlertDriveFault:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DRIVE_FAULT
	case core.MachineAlertDriveSpareLow:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DRIVE_SPARE_LOW
	case core.MachineAlertDriveWorn:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DRIVE_WORN
	case core.MachineAlertDriveWornOut:
		return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_DRIVE_WORN_OUT
	}
	return reliantv1.MachineAlertKind_MACHINE_ALERT_KIND_UNSPECIFIED
}
