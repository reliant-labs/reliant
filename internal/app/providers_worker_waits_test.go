// Copyright (c) 2026 Reliant Labs

package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/types/known/durationpb"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/waits"
)

// The worker's wait caps are its config's, and an unset (0) cap is the
// built-in default, never "unlimited".
func TestWaitLimits(t *testing.T) {
	t.Parallel()
	assert.Equal(t, waits.Limits{PerChat: 2, PerOrg: 50, MaxConditions: 4, MaxTimeout: 48 * time.Hour},
		WaitLimits(&configv1.WorkerConfig{WaitMaxOpenPerChat: 2, WaitMaxOpenPerOrg: 50, WaitMaxConditions: 4,
			WaitMaxTimeout: durationpb.New(48 * time.Hour)}))
	assert.Equal(t, waits.Limits{}, WaitLimits(nil), "nil config: zero limits, which waits.New reads as its defaults")
}
