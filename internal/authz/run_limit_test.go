// Copyright (c) 2026 Reliant Labs

package authz

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A context that says nothing of a launch is not taken as unlimited. A chat
// with an end user of its own needs no launch to be limited.
func TestRunLimitIsNotAssumedWhereNothingStatesIt(t *testing.T) {
	t.Parallel()
	chat := &core.Chat{ID: "c"}
	_, err := LimitOf(context.Background(), chat)
	require.ErrorIs(t, err, ErrLimitNotSaid)

	limit, err := LimitOf(WithNoLaunch(context.Background(), "a test"), chat)
	require.NoError(t, err)
	require.Equal(t, RunLimit{}, limit)

	endUser := "eu-a"
	limit, err = LimitOf(context.Background(), &core.Chat{ID: "c", EndUserID: &endUser})
	require.NoError(t, err)
	require.Equal(t, RunLimit{Limited: true, EndUserID: endUser}, limit)
}
