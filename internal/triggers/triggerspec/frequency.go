// Copyright (c) 2026 Reliant Labs

package triggerspec

import (
	"fmt"
	"math/bits"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// frequencyDays is how many days PeakRunsPerWeek walks from frequencyStart:
// one leap cycle, so every month length, weekday alignment within a year and
// February 29 are seen.
const frequencyDays = 4*365 + 1

var frequencyStart = time.Date(2028, time.January, 1, 0, 0, 0, 0, time.UTC)

// PeakRunsPerWeek is the most times cfg fires in any 7 consecutive days, on
// wall-clock days (a zone and its clock changes do not count). The peak, not
// an average, so a schedule that fires every minute of one day a year counts
// as the burst it is. Times two cron expressions share fire once; an interval
// is added to them, so for a config with both it is an upper bound.
func PeakRunsPerWeek(cfg core.ScheduleConfig) (int, error) {
	exprs := make([]*cron.SpecSchedule, 0, len(cfg.Cron))
	for _, expr := range cfg.Cron {
		parsed, err := cron.ParseStandard(expr)
		if err != nil {
			return 0, &ConfigError{Field: "cron", Reason: fmt.Sprintf("invalid expression %q: %v", expr, err)}
		}
		spec, ok := parsed.(*cron.SpecSchedule)
		if !ok {
			return 0, &ConfigError{Field: "cron", Reason: "not a 5-field expression: " + expr}
		}
		exprs = append(exprs, spec)
	}

	var (
		week      [7]int
		sum, peak int
	)
	for i := 0; len(exprs) > 0 && i < frequencyDays; i++ {
		day := frequencyStart.AddDate(0, 0, i)
		var minutes [24]uint64
		for _, spec := range exprs {
			if !firesOn(spec, day) {
				continue
			}
			for hour := range minutes {
				if spec.Hour&(1<<uint(hour)) != 0 {
					minutes[hour] |= spec.Minute & (1<<60 - 1)
				}
			}
		}
		count := 0
		for _, m := range minutes {
			count += bits.OnesCount64(m)
		}
		sum += count - week[i%7]
		week[i%7] = count
		peak = max(peak, sum)
	}

	if cfg.Interval != "" {
		every, err := time.ParseDuration(cfg.Interval)
		if err != nil || every <= 0 {
			return 0, &ConfigError{Field: "interval", Reason: "not a positive Go duration: " + cfg.Interval}
		}
		const week = 7 * 24 * time.Hour
		peak += int(week / every)
		if week%every != 0 {
			peak++
		}
	}
	return peak, nil
}

// firesOn reports whether spec fires at all on day: cron's rule, where a day
// of month and a day of week that are both restricted match either.
func firesOn(spec *cron.SpecSchedule, day time.Time) bool {
	const starred = 1 << 63
	if spec.Month&(1<<uint(day.Month())) == 0 {
		return false
	}
	dom := spec.Dom&(1<<uint(day.Day())) != 0
	dow := spec.Dow&(1<<uint(day.Weekday())) != 0
	if spec.Dom&starred != 0 || spec.Dow&starred != 0 {
		return dom && dow
	}
	return dom || dow
}
