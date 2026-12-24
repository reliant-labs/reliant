// Copyright (c) 2026 Reliant Labs
package core

// PlacementDisk is the disk a run asks of a machine pool's member, in bytes:
// its workflow's placement.min_free_disk and placement.disk_per_run
// (internal/machinepool). The zero value asks for none.
type PlacementDisk struct {
	// MinFreeBytes is the least free disk a member may have to be given the
	// run; 0 is no requirement.
	MinFreeBytes uint64
	// PerRunBytes is what the run may still write once placed: kept free of
	// other runs' MinFreeBytes on its member while the run is live.
	PerRunBytes uint64
}

// MachineDiskRow is what placement reads about a machine's disk.
type MachineDiskRow struct {
	DaemonID string
	// StorageState is the disk report the gateway last stored for it
	// (diskwatch.Decode); "" when it never reported one.
	StorageState string
	// ReservedBytes is the sum of the PerRunBytes of the live runs a pool
	// placed on it, each chat counted once.
	ReservedBytes uint64
}
