// Copyright (c) 2025 Reliant Labs
package db

import (
	"fmt"
	"os"
	"testing"
)

// TestMain sizes the run for a package of DB-backed tests. It runs at least 8
// tests at once (WidenTestParallelism): they wait on Postgres rather than on a
// CPU, and the merge gate's GOMAXPROCS of 2 otherwise ran them two at a time.
// It also boots the test Postgres, builds its migrated template and starts the
// warm supply of test databases before any test runs (PrepareTestDatabases),
// so a test's copy and drop are off its own time.
func TestMain(m *testing.M) {
	WidenTestParallelism()
	release, err := PrepareTestDatabases()
	if err != nil {
		// The DB-backed tests fail with the same error, naming themselves;
		// the rest of the package still runs.
		fmt.Fprintf(os.Stderr, "prepare test databases: %v\n", err)
	}
	code := m.Run()
	if release != nil {
		release()
	}
	os.Exit(code)
}
