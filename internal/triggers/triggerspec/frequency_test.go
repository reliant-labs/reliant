// Copyright (c) 2026 Reliant Labs
package triggerspec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestPeakRunsPerWeek(t *testing.T) {
	for _, tc := range []struct {
		cron     []string
		interval string
		want     int
	}{
		{cron: []string{"0 9 * * 1"}, want: 1},
		{cron: []string{"0 9 * * 1-5"}, want: 5},
		{cron: []string{"0 9 * * *"}, want: 7},
		{cron: []string{"0 9 * * *", "0 9 * * 1"}, want: 7},
		{cron: []string{"0 9 * * *", "0 17 * * *"}, want: 14},
		{cron: []string{"0 * * * *"}, want: 168},
		{cron: []string{"0 */4 * * *"}, want: 42},
		{cron: []string{"0 9 1 * *"}, want: 1},
		// A day of month and a day of week both restricted fire on either:
		// the 1st and the Mondays around it.
		{cron: []string{"0 9 1 * 1"}, want: 2},
		// A burst counts as one, not averaged over the year.
		{cron: []string{"* * 29 2 *"}, want: 1440},
		{interval: "24h", want: 7},
		{interval: "1m", want: 10080},
		{interval: "1000h", want: 1},
		{cron: []string{"0 9 * * 1"}, interval: "84h", want: 3},
	} {
		got, err := PeakRunsPerWeek(core.ScheduleConfig{Cron: tc.cron, Interval: tc.interval})
		require.NoError(t, err)
		assert.Equal(t, tc.want, got, "%v %s", tc.cron, tc.interval)
	}
}
