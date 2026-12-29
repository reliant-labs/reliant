package dbdrill

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// The drill's metrics, by database. An alert on "no successful drill in N
// days" reads MetricLastSuccess, which only a successful drill records.
const (
	MetricSuccess     = "forge.db.restore_drill.success"
	MetricDuration    = "forge.db.restore_drill.duration"
	MetricLastSuccess = "forge.db.restore_drill.last_success_timestamp"
	MetricRecoveredTo = "forge.db.restore_drill.recovered_timestamp"
)

// Record reports r on the process's meter provider. The caller flushes it.
func Record(ctx context.Context, r Report) error {
	meter := otel.Meter("github.com/reliant-labs/forge/internal/dbdrill")
	attrs := metric.WithAttributes(attribute.String("database", r.Database))
	gauge := func(name, unit, description string, v float64) error {
		g, err := meter.Float64Gauge(name, metric.WithUnit(unit), metric.WithDescription(description))
		if err != nil {
			return err
		}
		g.Record(ctx, v, attrs)
		return nil
	}
	var success float64
	if r.Success {
		success = 1
	}
	if err := gauge(MetricSuccess, "1", "1 when the last restore drill passed, 0 when it failed", success); err != nil {
		return err
	}
	if err := gauge(MetricDuration, "s", "how long the restore and its checks took", r.DurationSeconds); err != nil {
		return err
	}
	if r.RecoveredTo != nil {
		if err := gauge(MetricRecoveredTo, "s", "the point the last drill recovered to, as Unix time", float64(r.RecoveredTo.Unix())); err != nil {
			return err
		}
	}
	if !r.Success {
		return nil
	}
	return gauge(MetricLastSuccess, "s", "when a restore drill last passed, as Unix time", float64(r.Finished.Unix()))
}
