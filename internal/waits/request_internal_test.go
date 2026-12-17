// Copyright (c) 2026 Reliant Labs

package waits

import (
	"testing"
	"time"
)

func TestParseDuration(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]time.Duration{
		"90m": 90 * time.Minute, "6h": 6 * time.Hour, "3d": 72 * time.Hour,
		"1d12h": 36 * time.Hour, " 2d ": 48 * time.Hour, "0d30m": 30 * time.Minute,
	} {
		if got, err := parseDuration(in); err != nil || got != want {
			t.Errorf("parseDuration(%q) = %s, %v; want %s", in, got, err, want)
		}
	}
	for _, in := range []string{"", "d", "3 days", "1d1d", "99999d", "soon"} {
		if got, err := parseDuration(in); err == nil {
			t.Errorf("parseDuration(%q) = %s, want an error", in, got)
		}
	}
	if s := formatDuration(14 * 24 * time.Hour); s != "14d" {
		t.Errorf("formatDuration = %q", s)
	}
}
