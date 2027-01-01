package statuspage

import (
	"fmt"
	"time"
)

// How the page writes times. Every time is UTC and named so; a time in
// another year than the document's generated_at carries its year. Relative
// times ("about 25 minutes") are measured from generated_at, never from a
// clock, so Render stays pure. A publisher may keep an unchanged page up to
// five minutes, so a relative time is coarse, says "about", and always sits
// beside the absolute time it rounds. A window's length is exact: it is a
// plan, not a measurement.
type clockFormat struct {
	year int // generated_at's year, in UTC
}

func newClock(generated time.Time) clockFormat {
	return clockFormat{year: generated.UTC().Year()}
}

// day is "Dec 22", or "Dec 22, 2025" in another year.
func (c clockFormat) day(t time.Time) string {
	t = t.UTC()
	if t.Year() != c.year {
		return t.Format("Jan 2, 2006")
	}
	return t.Format("Jan 2")
}

// at is "Dec 22, 8:41 PM UTC".
func (c clockFormat) at(t time.Time) string {
	return c.day(t) + ", " + t.UTC().Format("3:04 PM") + " UTC"
}

// window is a range: "Dec 22, 8:11 – 9:41 PM UTC" within one half-day,
// "Dec 22, 11:00 AM – 1:00 PM UTC" within one day, and both days in full
// otherwise.
func (c clockFormat) window(from, to time.Time) string {
	from, to = from.UTC(), to.UTC()
	switch {
	case from.Format(time.DateOnly) != to.Format(time.DateOnly):
		return c.day(from) + ", " + from.Format("3:04 PM") + " – " + c.at(to)
	case from.Format("PM") != to.Format("PM"):
		return c.day(from) + ", " + from.Format("3:04 PM") + " – " + to.Format("3:04 PM") + " UTC"
	default:
		return c.day(from) + ", " + from.Format("3:04") + " – " + to.Format("3:04 PM") + " UTC"
	}
}

func plural(n int, unit string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", unit)
	}
	return fmt.Sprintf("%d %ss", n, unit)
}

// about is a coarse duration: "a few minutes", "about 25 minutes" (to five
// minutes), "about 3 hours", "about 4 days". The page it is on may be a few
// minutes old, so it never claims more precision than that.
func about(d time.Duration) string {
	minutes := int(d.Round(time.Minute) / time.Minute)
	switch {
	case minutes < 5:
		return "a few minutes"
	case minutes < 58:
		return "about " + plural((minutes+2)/5*5, "minute")
	}
	hours := int(d.Round(time.Hour) / time.Hour)
	if hours < 48 {
		return "about " + plural(hours, "hour")
	}
	return "about " + plural(int(d.Round(24*time.Hour)/(24*time.Hour)), "day")
}

// windowLength is a window's exact length: "45 minutes", "1 hour 30 minutes",
// "2 days 4 hours" (to the minute, and to the hour past a day).
func windowLength(d time.Duration) string {
	minutes := max(1, int(d.Round(time.Minute)/time.Minute))
	if minutes < 60 {
		return plural(minutes, "minute")
	}
	hours := minutes / 60
	if hours < 24 {
		if minutes%60 == 0 {
			return plural(hours, "hour")
		}
		return plural(hours, "hour") + " " + plural(minutes%60, "minute")
	}
	days := hours / 24
	if hours%24 == 0 {
		return plural(days, "day")
	}
	return plural(days, "day") + " " + plural(hours%24, "hour")
}
