// Copyright (c) 2026 Reliant Labs
package db

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Main already created the wait tables. This allocated migration must remain
// a no-op, including when upgrading a database that already has those tables.
func TestWaitsReconciliationHasNoSchemaChanges(t *testing.T) {
	src, err := fs.ReadFile(Source(), SourceDir+"/20261217044005_waits.up.sql")
	require.NoError(t, err)
	require.Contains(t, string(src), "-- forge:backward-compatible")
	var statements []string
	for _, line := range strings.Split(string(src), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "--") {
			statements = append(statements, line)
		}
	}
	// Pin the entire executable body, not merely the absence of CREATE TABLE:
	// an ALTER, DROP, or data mutation must not slip into the reconciliation.
	require.Equal(t, "SELECT 1;", strings.Join(statements, " "))
}
