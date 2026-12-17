// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"net/url"
	"strings"
	"time"
)

// GoogleCalendarURL is a Google Calendar "add event" link for an event,
// prefilled the way the Events page's is (googleCalendarUrl in
// frontends/web/src/components/Gtm/Events/ics.ts), so a digest can carry the
// same link: all-day dates with the end exclusive, unless the event has both
// its instants. Google keeps no current documentation of this format; the
// .ics file on the event's page is the dependable path.
func GoogleCalendarURL(f EventFields) string {
	q := url.Values{}
	q.Set("action", "TEMPLATE")
	q.Set("text", f.Name)
	const compactDay, compactUTC = "20060102", "20060102T150405Z"
	switch {
	case f.StartsAt != nil && f.EndsAt != nil:
		q.Set("dates", f.StartsAt.UTC().Format(compactUTC)+"/"+f.EndsAt.UTC().Format(compactUTC))
	case !f.StartsOn.IsZero():
		last := f.StartsOn
		if f.EndsOn != nil && !f.EndsOn.IsZero() {
			last = *f.EndsOn
		}
		q.Set("dates", f.StartsOn.Format(compactDay)+"/"+last.AddDate(0, 0, 1).Format(compactDay))
	}
	var details []string
	if f.URL != "" {
		details = append(details, "Event: "+f.URL)
	}
	if f.CFPURL != "" {
		details = append(details, "Call for papers: "+f.CFPURL)
	}
	if f.CFPDeadline != nil && !f.CFPDeadline.IsZero() {
		details = append(details, "CFP closes "+f.CFPDeadline.Format(time.DateOnly))
	}
	q.Set("details", strings.Join(append(details, "Added from Reliant GTM."), "\n"))
	var place []string
	for _, s := range []string{f.Venue, f.City, f.Country} {
		if s = strings.TrimSpace(s); s != "" {
			place = append(place, s)
		}
	}
	if location := strings.Join(place, ", "); location != "" {
		q.Set("location", location)
	} else if f.Online {
		q.Set("location", "Online")
	}
	return "https://calendar.google.com/calendar/render?" + q.Encode()
}
