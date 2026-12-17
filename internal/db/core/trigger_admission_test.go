// Copyright (c) 2025 Reliant Labs
package core

import (
	"testing"
	"time"
)

func TestRateLimitedDetail(t *testing.T) {
	for _, tc := range []struct {
		window time.Duration
		want   string
	}{
		{time.Hour, "rate_limited: this activation already started 6 runs in the last 1h (rate_limit: 6 per 1h)"},
		{90 * time.Minute, "rate_limited: this activation already started 6 runs in the last 1h30m (rate_limit: 6 per 1h30m)"},
		{10 * time.Minute, "rate_limited: this activation already started 6 runs in the last 10m (rate_limit: 6 per 10m)"},
		{168 * time.Hour, "rate_limited: this activation already started 6 runs in the last 168h (rate_limit: 6 per 168h)"},
	} {
		if got := RateLimitedDetail(6, tc.window); got != tc.want {
			t.Errorf("RateLimitedDetail(6, %s) = %q; want %q", tc.window, got, tc.want)
		}
	}
}
