package pgtest

import (
	"context"
	"testing"
	"time"
)

// TestOpenBaseMaintenancePoolCapacity pins the pool used by scratch database
// creates and drops, rather than a separately configured benchmark pool.
func TestOpenBaseMaintenancePoolCapacity(t *testing.T) {
	if testing.Short() {
		t.Skip("boots real postgres; runs in task test")
	}

	dsn, release, err := AcquireShared()
	if err != nil {
		t.Fatalf("AcquireShared: %v", err)
	}
	defer release()

	db, err := openBase(dsn)
	if err != nil {
		t.Fatalf("openBase: %v", err)
	}
	defer func() { _ = db.Close() }()

	// Use a literal: changing the production constant back to four must fail.
	if got := db.Stats().MaxOpenConnections; got != 8 {
		t.Fatalf("MaxOpenConnections = %d, want 8", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// Keep every connection checked out until the end, so acquiring the fifth
	// through eighth cannot reuse one of the first four. No timing assumptions
	// or concurrent DDL are needed to demonstrate the additional capacity.
	for i := 0; i < 8; i++ {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatalf("acquire connection %d: %v", i+1, err)
		}
		defer func() { _ = conn.Close() }()
	}
	stats := db.Stats()
	if stats.InUse != 8 || stats.OpenConnections != 8 {
		t.Fatalf("pool with eight held connections: InUse = %d, OpenConnections = %d, want 8 each", stats.InUse, stats.OpenConnections)
	}
}
