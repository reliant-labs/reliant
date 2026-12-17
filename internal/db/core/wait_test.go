// Copyright (c) 2025 Reliant Labs
package core

import (
	"testing"
	"time"
)

// A wait's result reads its duration in the two largest units, rounded to the
// second.
func TestFormatWaited(t *testing.T) {
	t.Parallel()

	for d, want := range map[time.Duration]string{
		0:                              "0s",
		1400 * time.Millisecond:        "1s",
		12 * time.Second:               "12s",
		4*time.Minute + 10*time.Second: "4m10s",
		2*time.Hour + 5*time.Minute + 59*time.Second:    "2h5m",
		27*time.Hour + 30*time.Minute:                   "1d3h",
		50*24*time.Hour + 23*time.Hour + 59*time.Minute: "50d23h",
	} {
		if got := FormatWaited(d); got != want {
			t.Errorf("FormatWaited(%v) = %q, want %q", d, got, want)
		}
	}
}
