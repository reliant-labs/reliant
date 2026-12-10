// Package eventfeed parses an event feed body (a confs.tech JSON file, an
// RFC 5545 iCal calendar or an RSS/Atom feed) that a workflow fetched into
// event candidates, and places a candidate against an org's location rule.
//
// It is pure: no network, no database. Every string it returns came from the
// feed and is data, never instructions; names and descriptions are cut and
// stripped of control characters but otherwise passed through.
package eventfeed

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

// Kind is how a body is parsed.
type Kind string

const (
	KindConfsTech Kind = "confs_tech" // a confs.tech JSON array (tech-conferences/conference-data conferences/<year>/<topic>.json)
	KindICal      Kind = "ical"       // RFC 5545 VCALENDAR with VEVENTs (Luma, Meetup)
	KindRSS       Kind = "rss"        // RSS 2.0 or Atom; an item's day is its pubDate (Atom: published, else updated) day
)

// Event is one candidate. Days are calendar dates at 00:00 UTC.
type Event struct {
	Ref         string     // stable id within the source: ICS UID; confs.tech url+"#"+startDate; RSS guid (else link)
	Name        string     // trimmed, white space collapsed, ≤300 runes
	URL         string     // http(s) only, else ""
	StartsOn    time.Time  // date
	EndsOn      time.Time  // date, >= StartsOn
	StartsAt    *time.Time // instant (UTC) for timed iCal events; nil for all-day / date-only sources
	EndsAt      *time.Time
	Online      bool
	City        string
	Country     string
	Venue       string // iCal LOCATION
	Lat, Lon    *float64
	CFPURL      string
	CFPDeadline *time.Time // date
	Description string     // plain text, ≤1500 runes
}

// Options bound a parse.
type Options struct {
	Now       time.Time      // required; events ending before Now's date are dropped (Past)
	Horizon   time.Duration  // 0 = 270 days; events starting after Now+Horizon are dropped (BeyondHorizon)
	Location  *time.Location // the zone a timed event's day (and Now's date) is read in (nil = UTC)
	MaxBytes  int            // 0 = 1 MiB; a larger body is ErrTooLarge
	MaxEvents int            // 0 = 200; Events is cut to this many (soonest first), Truncated set
}

// Result is a parse's outcome.
type Result struct {
	Events        []Event // soonest first, then name
	Invalid       int     // rows dropped for a missing/invalid name or date
	Past          int
	BeyondHorizon int
	Truncated     bool
}

var (
	ErrTooLarge    = errors.New("eventfeed: body too large")
	ErrMalformed   = errors.New("eventfeed: malformed feed")
	ErrEmpty       = errors.New("eventfeed: feed holds no events")
	ErrUnknownKind = errors.New("eventfeed: unknown feed kind")
)

const (
	defaultHorizon   = 270 * 24 * time.Hour
	defaultMaxBytes  = 1 << 20
	defaultMaxEvents = 200
	maxNameRunes     = 300
	maxDescRunes     = 1500
)

// Parse parses body as kind and filters the rows to [Now's date, Now+Horizon].
func Parse(kind Kind, body []byte, opts Options) (Result, error) {
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = defaultMaxBytes
	}
	if opts.Horizon <= 0 {
		opts.Horizon = defaultHorizon
	}
	if opts.MaxEvents <= 0 {
		opts.MaxEvents = defaultMaxEvents
	}
	if opts.Location == nil {
		opts.Location = time.UTC
	}
	if len(body) > opts.MaxBytes {
		return Result{}, fmt.Errorf("%w: %d bytes > %d", ErrTooLarge, len(body), opts.MaxBytes)
	}
	var (
		events  []Event
		rows    int
		invalid int
		err     error
	)
	switch kind {
	case KindConfsTech:
		events, rows, invalid, err = parseConfsTech(body)
	case KindICal:
		events, rows, invalid, err = parseICal(body, opts.Location)
	case KindRSS:
		events, rows, invalid, err = parseRSS(body)
	default:
		return Result{}, fmt.Errorf("%w: %q", ErrUnknownKind, kind)
	}
	if err != nil {
		return Result{}, err
	}
	if rows == 0 {
		return Result{}, ErrEmpty
	}
	res := Result{Invalid: invalid}
	today := dayOf(opts.Now.In(opts.Location))
	last := dayOf(opts.Now.In(opts.Location).Add(opts.Horizon))
	for _, e := range events {
		switch {
		case e.EndsOn.Before(today):
			res.Past++
		case e.StartsOn.After(last):
			res.BeyondHorizon++
		default:
			res.Events = append(res.Events, e)
		}
	}
	sort.SliceStable(res.Events, func(i, j int) bool {
		a, b := res.Events[i], res.Events[j]
		if !a.StartsOn.Equal(b.StartsOn) {
			return a.StartsOn.Before(b.StartsOn)
		}
		if at, bt := instantOr(a), instantOr(b); !at.Equal(bt) {
			return at.Before(bt)
		}
		return a.Name < b.Name
	})
	if len(res.Events) > opts.MaxEvents {
		res.Events = res.Events[:opts.MaxEvents]
		res.Truncated = true
	}
	return res, nil
}

func instantOr(e Event) time.Time {
	if e.StartsAt != nil {
		return *e.StartsAt
	}
	return e.StartsOn
}

// dayOf is t's calendar date (in t's own zone) at 00:00 UTC.
func dayOf(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func parseDate(s string) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
