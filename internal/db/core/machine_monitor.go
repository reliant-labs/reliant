package core

import "time"

// MachineSample is what a connected machine's daemon reported of it in one
// minute (machine_samples). A nil reading was not reported. Ratios are from 0
// to 1.
type MachineSample struct {
	DaemonID, UserID string
	SampledAt        time.Time

	CPUs, Load1, CPUBusy        *float64
	MemTotalBytes, MemAvailable *int64
	// The kernel's 60-second pressure averages.
	CPUSome, MemSome, IOSome, IOFull *float64
	DiskBusy, DiskRequestMs          *float64
	// The fullest volume, and what it holds.
	DiskTotalBytes, DiskFreeBytes *int64
	DiskVolume                    string
	// Writers is what wrote most to the disks; empty unless work waited for
	// them.
	Writers []DiskWriter
}

// DiskWriterKind is what kind of thing wrote to a machine's disks.
type DiskWriterKind string

const (
	DiskWriterService   DiskWriterKind = "service"
	DiskWriterContainer DiskWriterKind = "container"
	DiskWriterChat      DiskWriterKind = "chat"
	DiskWriterReliant   DiskWriterKind = "reliant"
)

// DiskWriter is one thing that wrote to a machine's disks
// (machine_samples.writers holds them as JSON).
type DiskWriter struct {
	Kind DiskWriterKind `json:"kind"`
	// Name is the service or container; ChatID the chat whose commands wrote.
	Name   string `json:"name,omitempty"`
	ChatID string `json:"chat_id,omitempty"`
	Bytes  int64  `json:"bytes"`
	// ChatTitle is read only, by MachineWriters.
	ChatTitle string `json:"-"`
}

// WriterWindow is a stretch of a machine's history to add writers up over.
type WriterWindow struct {
	ID   string    `json:"id"`
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

// MachineAlertKind is what is wrong with a machine (machine_alerts.kind).
type MachineAlertKind string

const (
	MachineAlertDiskFull      MachineAlertKind = "disk_full"
	MachineAlertDiskSaturated MachineAlertKind = "disk_saturated"
	MachineAlertDisconnected  MachineAlertKind = "disconnected"
	// One per drive (MachineAlert.Volume).
	MachineAlertDriveErrors   MachineAlertKind = "drive_errors"
	MachineAlertDriveFault    MachineAlertKind = "drive_fault"
	MachineAlertDriveSpareLow MachineAlertKind = "drive_spare_low"
	MachineAlertDriveWorn     MachineAlertKind = "drive_worn"
	MachineAlertDriveWornOut  MachineAlertKind = "drive_worn_out"
)

// MachineAlert is one time something was wrong with a machine.
type MachineAlert struct {
	ID, UserID, DaemonID string
	Kind                 MachineAlertKind
	// Volume is the volume a disk_full alert is about, or the drive of a drive_*
	// one.
	Volume string
	// Value is the newest reading it was judged on, Peak the worst.
	Value, Peak float64
	StartedAt   time.Time
	UpdatedAt   time.Time
	// EndedAt is nil while it lasts.
	EndedAt *time.Time

	// DaemonName is the machine's name, else its hostname; read only, by
	// ListInboxMachineAlerts.
	DaemonName string
}

// MachineReading is what one machine's alerts are judged from.
type MachineReading struct {
	DaemonID, UserID string
	// SelfHosted: the machine is a person's own, not one that sleeps when idle.
	SelfHosted bool
	// LastAt is its newest sample; zero when none is kept.
	LastAt time.Time
	// StorageState is its newest disk report, every volume of it
	// (daemons.storage_state, diskwatch.Decode); "" when it sent none.
	StorageState string
	// IOFull is the mean over the window, of IOFullSamples samples.
	IOFull        float64
	IOFullSamples int
	// ActiveShare is, for a machine that fell silent, the share of the day
	// before its newest sample in which it was reporting.
	ActiveShare float64
	// DriveReport is MachineDrives.Report.
	DriveReport string
}

// MachineHistoryPoint is a machine's samples over one step: means, but the
// highest pressure and disk figures.
type MachineHistoryPoint struct {
	At                                     time.Time
	CPUBusy, LoadPerCPU, MemUsed, DiskUsed *float64
	CPUSome, MemSome, IOSome, IOFull       *float64
	DiskBusy, DiskRequestMs                *float64
}

// MachineDrives is what is kept of a machine's drives (machine_drive_reports).
type MachineDrives struct {
	DaemonID, UserID string
	// Report is its DriveReport as protojson; "" when it sent none.
	Report string
	// SudoAllowed is whether the owner lets the daemon use sudo to read them.
	SudoAllowed bool
}
