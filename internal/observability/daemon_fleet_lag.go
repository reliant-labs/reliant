// Copyright (c) 2026 Reliant Labs
package observability

import (
	"sort"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"
)

// DaemonFleetLag is how many daemons one gateway replica holds a stream for,
// per how far their build trails the latest reliant release: the
// clientversion lag buckets (minors_behind: unknown, current, patch, 1-4,
// 5-9, 10-19, 20+, major; days_behind: unknown, 0, 1-6, 7-29, 30-89, 90+).
type DaemonFleetLag struct {
	MinorsBehind string
	DaysBehind   string
	Count        int
}

// maxLagLabelLen caps a lag label. The values are the gateway's own bucket
// names, never the daemon's, so this only guards a caller's mistake.
const maxLagLabelLen = 16

var daemonFleetLagDesc = prometheus.NewDesc(
	"reliant_daemon_fleet_lag",
	"Daemons attached to this gateway replica, by how far their build trails the latest reliant release: minors_behind "+
		"(unknown, current, patch, 1-4, 5-9, 10-19, 20+, major) and days_behind (unknown, 0, 1-6, 7-29, 30-89, 90+). "+
		"Everything reads unknown while the gateway cannot read the release manifest. Sum across replicas for the fleet.",
	[]string{"minors_behind", "days_behind"}, nil,
)

var daemonFleetLagSource atomic.Pointer[func() []DaemonFleetLag]

// SetDaemonFleetLagSource sets where reliant_daemon_fleet_lag reads the
// attached daemons' lag from at scrape time, replacing any earlier source.
// Passing nil clears it.
func SetDaemonFleetLagSource(source func() []DaemonFleetLag) {
	if source == nil {
		daemonFleetLagSource.Store(nil)
		return
	}
	daemonFleetLagSource.Store(&source)
}

type daemonFleetLagCollector struct{}

func (daemonFleetLagCollector) Describe(ch chan<- *prometheus.Desc) { ch <- daemonFleetLagDesc }

func (daemonFleetLagCollector) Collect(ch chan<- prometheus.Metric) {
	source := daemonFleetLagSource.Load()
	if source == nil {
		return
	}
	for _, s := range mergeFleetLag((*source)()) {
		ch <- prometheus.MustNewConstMetric(daemonFleetLagDesc, prometheus.GaugeValue, float64(s.Count), s.MinorsBehind, s.DaysBehind)
	}
}

// mergeFleetLag normalises the labels and merges the entries that share them,
// in a stable order.
func mergeFleetLag(lags []DaemonFleetLag) []DaemonFleetLag {
	type key struct{ minors, days string }
	merged := make(map[key]int, len(lags))
	for _, l := range lags {
		if l.Count <= 0 {
			continue
		}
		merged[key{fleetLabel(l.MinorsBehind, maxLagLabelLen), fleetLabel(l.DaysBehind, maxLagLabelLen)}] += l.Count
	}
	out := make([]DaemonFleetLag, 0, len(merged))
	for k, n := range merged {
		out = append(out, DaemonFleetLag{MinorsBehind: k.minors, DaysBehind: k.days, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MinorsBehind != out[j].MinorsBehind {
			return out[i].MinorsBehind < out[j].MinorsBehind
		}
		return out[i].DaysBehind < out[j].DaysBehind
	})
	return out
}
