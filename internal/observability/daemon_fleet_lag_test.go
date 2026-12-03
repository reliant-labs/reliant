// Copyright (c) 2026 Reliant Labs
package observability

import (
	"fmt"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func collectFleetLag(t *testing.T) string {
	t.Helper()
	reg := prometheus.NewRegistry()
	reg.MustRegister(daemonFleetLagCollector{})
	mfs, err := reg.Gather()
	require.NoError(t, err)
	var b strings.Builder
	for _, mf := range mfs {
		require.Equal(t, "reliant_daemon_fleet_lag", mf.GetName())
		for _, m := range mf.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			fmt.Fprintf(&b, "%s/%s=%v\n", labels["minors_behind"], labels["days_behind"], m.GetGauge().GetValue())
		}
	}
	return b.String()
}

func TestDaemonFleetLagGaugeMergesBuckets(t *testing.T) {
	t.Cleanup(func() { SetDaemonFleetLagSource(nil) })
	SetDaemonFleetLagSource(func() []DaemonFleetLag {
		return []DaemonFleetLag{
			{MinorsBehind: "20+", DaysBehind: "7-29", Count: 1},
			{MinorsBehind: "current", DaysBehind: "0", Count: 4},
			{MinorsBehind: "20+", DaysBehind: "7-29", Count: 2},
			{MinorsBehind: "", DaysBehind: "", Count: 1},
			{MinorsBehind: "patch", DaysBehind: "0", Count: 0},
		}
	})
	require.ElementsMatch(t, []string{"20+/7-29=3", "current/0=4", "unknown/unknown=1"},
		strings.Fields(collectFleetLag(t)),
		"entries sharing labels merge, an empty label is unknown, and a zero count is dropped")
}

func TestDaemonFleetLagGaugeEmitsNothingWithoutASource(t *testing.T) {
	SetDaemonFleetLagSource(nil)
	require.Empty(t, collectFleetLag(t))
}
