// Copyright (c) 2025 Reliant Labs
package chat

import (
	"fmt"
	"os"
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
)

// TestMain sizes the run for a package of DB-backed tests. It runs at least 8
// tests at once (db.WidenTestParallelism): they wait on Postgres rather than
// on a CPU, and the merge gate's GOMAXPROCS of 2 otherwise ran them two at a
// time. It also boots the test Postgres, builds its migrated template and
// starts the warm supply of test databases before any test runs
// (db.PrepareTestDatabases), so a test's copy and drop are off its own time.
func TestMain(m *testing.M) {
	db.WidenTestParallelism()
	release, err := db.PrepareTestDatabases()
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
