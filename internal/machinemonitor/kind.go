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

var writerKinds = map[core.DiskWriterKind]reliantv1.DiskWriterKind{
	core.DiskWriterService:   reliantv1.DiskWriterKind_DISK_WRITER_KIND_SERVICE,
	core.DiskWriterContainer: reliantv1.DiskWriterKind_DISK_WRITER_KIND_CONTAINER,
	core.DiskWriterChat:      reliantv1.DiskWriterKind_DISK_WRITER_KIND_CHAT,
	core.DiskWriterReliant:   reliantv1.DiskWriterKind_DISK_WRITER_KIND_RELIANT,
}

// WriterKindToProto is k on the wire.
func WriterKindToProto(k core.DiskWriterKind) reliantv1.DiskWriterKind { return writerKinds[k] }

// WriterKindFromProto is k as it is stored; "" for one this build does not know.
func WriterKindFromProto(k reliantv1.DiskWriterKind) core.DiskWriterKind {
	for stored, wire := range writerKinds {
		if wire == k {
			return stored
		}
	}
	return ""
}
