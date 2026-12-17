package obsdash

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	// The IANA database, embedded, so a heartbeat's timezone resolves the
	// same on a host with no zoneinfo (Windows ships none). It is consulted
	// only when the system's is missing.
	_ "time/tzdata"
)

// HeartbeatScheduleMaxGap is the longest a scheduled heartbeat may go between
// two runs: 31 days, so a calendar-monthly job (`0 3 1 * *`, @monthly) fits,
// plus the hour a daylight-saving change adds to a month in a zone that has
// one.
// The rule reads check-ins back to the last due run, at most this plus grace
// ago, so the env's logs must be kept that long (`every` is held to 30 days,
// kcl/schema.k).
const HeartbeatScheduleMaxGap = 31*24*time.Hour + time.Hour

// heartbeatCheckinSkew is how long before its scheduled time a check-in still
// counts for that run: a scheduler's and a sender's clocks may disagree by
// seconds, never by a run.
const heartbeatCheckinSkew = time.Minute

// HeartbeatSchedule is a forge.Heartbeat's cron `schedule` in its `timezone`:
// a run is due at every time the expression names, and is missed when no ok
// check-in has arrived since that time once `grace` has passed. A gap rule
// (`every`) cannot say this for a schedule that is uneven: a weekday job's
// longest gap is Friday to Monday, so `every = "72h"` would notice a missed
// Tuesday run only on Friday.
//
// It keeps the expression as cron's own field sets, which heartbeatSQL
// matches minute by minute in ClickHouse, and the schedule's longest gap,
// which bounds how far back that search, and the check-in read, must look.
type HeartbeatSchedule struct {
	// Spec is the expression as declared (five fields, or @hourly, @daily,
	// @midnight, @weekly, @monthly).
	Spec string
	// Timezone is the IANA zone the fields are read in.
	Timezone string
	// MaxGap is the longest time between two scheduled runs.
	MaxGap time.Duration

	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

// cronStarBit is robfig/cron's marker on a field written as `*` (or `?`),
// which decides how day-of-month and day-of-week combine.
const cronStarBit = 1 << 63

var heartbeatCronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// ParseHeartbeatSchedule reads a forge.Heartbeat schedule: a five-field cron
// expression or a descriptor, in timezone (an IANA name; "" is UTC). It
// refuses `@every` (that is the heartbeat's `every`), a zone prefix in the
// expression (that is `timezone`), and a schedule whose runs can be more than
// HeartbeatScheduleMaxGap apart.
func ParseHeartbeatSchedule(spec, timezone string) (*HeartbeatSchedule, error) {
	spec = strings.TrimSpace(spec)
	if timezone == "" {
		timezone = "UTC"
	}
	if strings.HasPrefix(spec, "TZ=") || strings.HasPrefix(spec, "CRON_TZ=") {
		return nil, fmt.Errorf("schedule %q: name the zone in timezone, not in the expression", spec)
	}
	if strings.HasPrefix(spec, "@every") {
		return nil, fmt.Errorf("schedule %q: a fixed interval is every (e.g. every = \"6h\"), not a schedule", spec)
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("timezone %q is not an IANA time zone (e.g. UTC, Europe/Berlin, America/New_York): %w", timezone, err)
	}
	parsed, err := heartbeatCronParser.Parse(spec)
	if err != nil {
		return nil, fmt.Errorf("schedule %q is not a cron expression (five fields: minute hour day-of-month month day-of-week, e.g. \"0 3 * * *\"): %w", spec, err)
	}
	fields, ok := parsed.(*cron.SpecSchedule)
	if !ok {
		return nil, fmt.Errorf("schedule %q is not a cron expression", spec)
	}
	fields.Location = loc
	s := &HeartbeatSchedule{
		Spec:     spec,
		Timezone: timezone,
		minute:   fields.Minute &^ cronStarBit,
		hour:     fields.Hour &^ cronStarBit,
		dom:      fields.Dom &^ cronStarBit,
		month:    fields.Month &^ cronStarBit,
		dow:      fields.Dow &^ cronStarBit,
		domStar:  fields.Dom&cronStarBit != 0,
		dowStar:  fields.Dow&cronStarBit != 0,
	}
	if s.MaxGap, err = scheduleMaxGap(fields, s); err != nil {
		return nil, fmt.Errorf("schedule %q: %w", spec, err)
	}
	return s, nil
}

// scheduleMaxGap is the longest time between two runs, found by walking the
// runs from a fixed date, so it is the same on every render. The walk spans
// what the fields can vary over: two days when only minutes and hours are
// restricted, two weeks when the day of the week is, and two years
// otherwise (a month or day-of-month pattern repeats within a year). It stops
// at the first gap over HeartbeatScheduleMaxGap.
func scheduleMaxGap(fields *cron.SpecSchedule, s *HeartbeatSchedule) (time.Duration, error) {
	span := 2 * 365 * 24 * time.Hour
	monthStar := s.month == allBits(1, 12)
	switch {
	case s.domStar && s.dowStar && monthStar:
		span = 2 * 24 * time.Hour
	case s.domStar && monthStar:
		span = 14 * 24 * time.Hour
	}
	start := time.Date(2025, time.January, 1, 0, 0, 0, 0, fields.Location)
	prev := fields.Next(start.Add(-time.Second))
	if prev.IsZero() {
		return 0, fmt.Errorf("it never runs")
	}
	var longest time.Duration
	for prev.Before(start.Add(span)) {
		next := fields.Next(prev)
		if next.IsZero() {
			return 0, fmt.Errorf("it stops running")
		}
		gap := next.Sub(prev)
		if gap > HeartbeatScheduleMaxGap {
			return 0, fmt.Errorf("two runs can be %s apart (%s to %s), over 31 days (a monthly job is the longest gap a schedule may have)",
				gap.Round(time.Hour), prev.Format("2006-01-02 15:04"), next.Format("2006-01-02 15:04"))
		}
		longest = max(longest, gap)
		prev = next
	}
	return longest, nil
}

func allBits(lo, hi uint) uint64 {
	var b uint64
	for i := lo; i <= hi; i++ {
		b |= 1 << i
	}
	return b
}

// dueBudgetSQL is how long ago, in seconds, the run that should have checked
// in by now was due: the latest scheduled minute at least grace ago, less
// heartbeatCheckinSkew. heartbeatSQL compares a heartbeat's last ok check-in
// with now() minus this, as it does with every + grace for a gap rule.
//
// The search walks back minute by minute over one MaxGap from now() - grace,
// which always holds a scheduled run, matching each minute against the cron
// fields in the schedule's zone with cron's rule for the two day fields: both
// restricted, either may match; otherwise both must.
func (s *HeartbeatSchedule) dueBudgetSQL(grace time.Duration) string {
	tz := sqlQuote(s.Timezone)
	var conds []string
	field := func(mask uint64, lo, hi uint, expr string) {
		if mask != allBits(lo, hi) {
			conds = append(conds, bitTestSQL(mask, expr))
		}
	}
	field(s.minute, 0, 59, "toMinute(t, "+tz+")")
	field(s.hour, 0, 23, "toHour(t, "+tz+")")
	field(s.month, 1, 12, "toMonth(t, "+tz+")")
	dom := bitTestSQL(s.dom, "toDayOfMonth(t, "+tz+")")
	dow := bitTestSQL(s.dow, "toDayOfWeek(t, 0, "+tz+") % 7")
	switch {
	case !s.domStar && !s.dowStar:
		conds = append(conds, "("+dom+" OR "+dow+")")
	default:
		if s.dom != allBits(1, 31) {
			conds = append(conds, dom)
		}
		if s.dow != allBits(0, 6) {
			conds = append(conds, dow)
		}
	}
	match := "1"
	if len(conds) > 0 {
		match = strings.Join(conds, " AND ")
	}
	minutes := int64(s.MaxGap/time.Minute) + 1
	return fmt.Sprintf("toInt64(toUnixTimestamp(now())) - toInt64(toUnixTimestamp(arrayMax(arrayFilter(t -> %s, "+
		"arrayMap(i -> toStartOfMinute(now() - toIntervalSecond(%d)) - toIntervalMinute(i), range(%d)))))) + %d",
		match, int64(grace/time.Second), minutes, int64(heartbeatCheckinSkew/time.Second))
}

// bitTestSQL tests bit expr of a cron field's mask. The mask is cast to
// UInt64: ClickHouse types a small literal as UInt8 and then refuses a bit
// position over 7 (PARAMETER_OUT_OF_BOUND), minute 8 of an hourly job.
func bitTestSQL(mask uint64, expr string) string {
	return "bitTest(toUInt64(" + strconv.FormatUint(mask, 10) + "), " + expr + ")"
}
