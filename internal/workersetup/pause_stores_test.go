// Copyright (c) 2025 Reliant Labs
package workersetup

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// A pause's notice reads its trigger through the shared row reads and writes
// claims, confirmations and refusals through the generated notice store. The
// bare database handle (*db.TestDB) carries none of the three writes, so it
// cannot stand in for the store, and the joined store refuses to be built without its trigger read.
func TestPauseStoresNeedBothHalves(t *testing.T) {
	var bare any = (*db.TestDB)(nil)
	_, store := bare.(PauseNoticeStore)
	_, confirmer := bare.(pauseNoticeConfirmer)
	assert.False(t, store || confirmer, "*db.TestDB must not satisfy the notice store on its own")

	require.PanicsWithValue(t, "workersetup: newPauseStores requires the trigger read", func() { newPauseStores(nil, nil) })
}
