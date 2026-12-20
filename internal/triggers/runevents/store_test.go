// Copyright (c) 2025 Reliant Labs
package runevents

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// The bare database handle (*db.TestDB) does not carry the run-event outbox,
// so it cannot stand in for the emitter's store: a caller must hand it NewStore.
func TestBareHandleIsNotTheRunEventStore(t *testing.T) {
	var bare any = (*db.TestDB)(nil)
	_, ok := bare.(Store)
	require.False(t, ok, "*db.TestDB must not satisfy runevents.Store")
	require.Implements(t, (*Store)(nil), NewStore(nil))
}
