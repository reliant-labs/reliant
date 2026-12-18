package obsbackend

import (
	"encoding/json"
	"testing"
	"time"
)

func TestDoraWindowsCutAtCalendarBoundaries(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	rng := Range{From: at("2026-09-22T12:00:00Z"), To: at("2026-10-22T12:00:00Z")}
	for _, tc := range []struct {
		by     DoraBy
		starts []string
	}{
		{DoraByNone, []string{"2026-09-22T12:00:00Z"}},
		{DoraByWeek, []string{"2026-09-22T12:00:00Z", "2026-09-28T00:00:00Z", "2026-10-05T00:00:00Z", "2026-10-12T00:00:00Z", "2026-10-19T00:00:00Z"}},
		{DoraByMonth, []string{"2026-09-22T12:00:00Z", "2026-10-01T00:00:00Z"}},
	} {
		ws := DoraWindows(rng, tc.by)
		if len(ws) != len(tc.starts) {
			t.Fatalf("%q: %d windows %v, want %d", tc.by, len(ws), ws, len(tc.starts))
		}
		for i, w := range ws {
			if got := w.From.Format(time.RFC3339); got != tc.starts[i] {
				t.Errorf("%q window %d starts %s, want %s", tc.by, i, got, tc.starts[i])
			}
			if i > 0 && !ws[i-1].To.Equal(w.From) {
				t.Errorf("%q window %d is not contiguous", tc.by, i)
			}
		}
		if !ws[len(ws)-1].To.Equal(rng.To) {
			t.Errorf("%q: last window ends %s", tc.by, ws[len(ws)-1].To)
		}
	}
	if days := DoraWindows(rng, DoraByDay); len(days) != 31 || days[1].From.Format(time.RFC3339) != "2026-09-23T00:00:00Z" {
		t.Errorf("days = %d, second starts %s", len(days), days[1].From)
	}
	// A range starting on a boundary has no empty first window.
	if ws := DoraWindows(Range{From: at("2026-09-28T00:00:00Z"), To: at("2026-10-05T00:00:00Z")}, DoraByWeek); len(ws) != 1 {
		t.Errorf("one aligned week = %v", ws)
	}
}

func TestParseDoraBy(t *testing.T) {
	for _, ok := range []string{"", "day", "Week", "month"} {
		if _, err := ParseDoraBy(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	if _, err := ParseDoraBy("hour"); err == nil {
		t.Error("hour accepted")
	}
}

// Unset durations stay unset: nothing measured is not zero seconds.
func TestDoraResponseDecodesUnsetDurations(t *testing.T) {
	var w wireDoraResponse
	if err := json.Unmarshal([]byte(`{"leadTime":{"measuredChanges":0},"timeToRestore":{"source":"release_ledger","median":"90.5s"},"changeFailureRate":{"changes":0}}`), &w); err != nil {
		t.Fatal(err)
	}
	m := w.metrics()
	if m.LeadTime.MedianSeconds != nil || m.ChangeFailureRate.Rate != nil || m.AlertTimeToRestore != nil {
		t.Errorf("unset figures decoded as values: %+v", m)
	}
	if m.TimeToRestore.MedianSeconds == nil || *m.TimeToRestore.MedianSeconds != 90.5 || m.TimeToRestore.MeanSeconds != nil {
		t.Errorf("time to restore = %+v", m.TimeToRestore)
	}
	tbl := DoraTable(m)
	if len(tbl.Rows) != 6 || tbl.Rows[1][2] != nil {
		t.Errorf("table = %v", tbl.Rows)
	}
}
