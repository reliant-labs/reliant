// Copyright (c) 2025 Reliant Labs
package triggerspec

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func TestParseRateLimit(t *testing.T) {
	none, err := ParseRateLimit(nil)
	require.NoError(t, err)
	assert.Nil(t, none, "no rate_limit is no limit")

	for _, tc := range []struct {
		runs int32
		per  string
		want RateLimit
	}{
		{6, "1h", RateLimit{Runs: 6, Per: time.Hour}},
		{1, "1m", RateLimit{Runs: 1, Per: time.Minute}},
		{1000, "168h", RateLimit{Runs: 1000, Per: 7 * 24 * time.Hour}},
		{3, " 30m ", RateLimit{Runs: 3, Per: 30 * time.Minute}},
	} {
		got, err := ParseRateLimit(&reliantv1.TriggerRateLimit{Runs: tc.runs, Per: tc.per})
		require.NoError(t, err, "%d per %q", tc.runs, tc.per)
		assert.Equal(t, tc.want, *got)
	}

	for _, tc := range []struct {
		runs int32
		per  string
		want string
	}{
		{0, "1h", "runs is 0"},
		{-1, "1h", "runs is -1"},
		{1001, "1h", "runs is 1001"},
		{6, "", "per is required"},
		{6, "hourly", "not a duration"},
		{6, "30s", "outside"},
		{6, "169h", "outside"},
	} {
		_, err := ParseRateLimit(&reliantv1.TriggerRateLimit{Runs: tc.runs, Per: tc.per})
		require.Error(t, err, "%d per %q", tc.runs, tc.per)
		assert.Contains(t, err.Error(), tc.want)
		assert.Contains(t, err.Error(), "rate_limit: ")
	}
}
