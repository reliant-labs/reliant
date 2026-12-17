package core

import (
	"testing"
	"time"
)

func TestFormatWaited(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{12 * time.Second, "12s"},
		{1500 * time.Millisecond, "2s"},
		{4*time.Minute + 10*time.Second, "4m10s"},
		{2*time.Hour + 5*time.Minute + 30*time.Second, "2h5m"},
		{27*time.Hour + 59*time.Second, "1d3h"},
	}
	for _, c := range cases {
		if got := FormatWaited(c.d); got != c.want {
			t.Errorf("FormatWaited(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}
