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
}

// MachineAlertKind is what is wrong with a machine (machine_alerts.kind).
type MachineAlertKind string

const (
	MachineAlertDiskFull      MachineAlertKind = "disk_full"
	MachineAlertDiskSaturated MachineAlertKind = "disk_saturated"
	MachineAlertDisconnected  MachineAlertKind = "disconnected"
)

// MachineAlert is one time something was wrong with a machine.
type MachineAlert struct {
	ID, UserID, DaemonID string
	Kind                 MachineAlertKind
	// Volume is the volume a disk_full alert is about.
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
}

// MachineHistoryPoint is a machine's samples over one step: means, but the
// highest pressure and disk figures.
type MachineHistoryPoint struct {
	At                                     time.Time
	CPUBusy, LoadPerCPU, MemUsed, DiskUsed *float64
	CPUSome, MemSome, IOSome, IOFull       *float64
	DiskBusy, DiskRequestMs                *float64
}
