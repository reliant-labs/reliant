package eventfeed

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type icalProp struct {
	name   string
	params map[string]string
	value  string
}

// unfold splits body into RFC 5545 content lines: CRLF or LF ends a line,
// and a line starting with a space or tab continues the previous one.
func unfold(body []byte) []string {
	body = bytes.ReplaceAll(body, []byte("\r\n"), []byte("\n"))
	body = bytes.ReplaceAll(body, []byte("\r"), []byte("\n"))
	var lines []string
	var line strings.Builder
	for i, l := range strings.Split(string(body), "\n") {
		if (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) && i > 0 {
			line.WriteString(l[1:])
			continue
		}
		if i > 0 {
			lines = append(lines, line.String())
			line.Reset()
		}
		line.WriteString(l)
	}
	return append(lines, line.String())
}

// parseLine splits `NAME;P=V;P2="V:2":value`; quoted parameter values may
// hold ':' and ';'.
func parseLine(l string) (icalProp, bool) {
	p := icalProp{params: map[string]string{}}
	inQuote := false
	var head string
	for i, r := range l {
		switch {
		case r == '"':
			inQuote = !inQuote
		case r == ':' && !inQuote:
			head, p.value = l[:i], l[i+1:]
			goto split
		}
	}
	return p, false
split:
	parts := strings.Split(head, ";")
	p.name = strings.ToUpper(strings.TrimSpace(parts[0]))
	for _, kv := range parts[1:] {
		k, v, _ := strings.Cut(kv, "=")
		p.params[strings.ToUpper(strings.TrimSpace(k))] = strings.Trim(v, `"`)
	}
	return p, p.name != ""
}

// unescapeText undoes RFC 5545 TEXT escaping (\n \N \, \; \\).
func unescapeText(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// icalTime reads a DATE or DATE-TIME. allDay reports a DATE value; at is
// the instant for a DATE-TIME (UTC `Z`, TZID, else floating in loc). An
// unknown TZID is read as UTC.
func icalTime(p icalProp, loc *time.Location) (at time.Time, allDay, ok bool) {
	v := strings.TrimSpace(p.value)
	if strings.EqualFold(p.params["VALUE"], "DATE") || len(v) == 8 {
		t, err := time.Parse("20060102", v)
		return t, true, err == nil
	}
	zone := loc
	if strings.HasSuffix(v, "Z") || strings.HasSuffix(v, "z") {
		v, zone = v[:len(v)-1], time.UTC
	} else if tz := p.params["TZID"]; tz != "" {
		zone = time.UTC
		if l, err := time.LoadLocation(strings.TrimPrefix(tz, "/")); err == nil {
			zone = l
		}
	}
	for _, layout := range []string{"20060102T150405", "20060102T1504"} {
		if t, err := time.ParseInLocation(layout, v, zone); err == nil {
			return t, false, true
		}
	}
	return time.Time{}, false, false
}

func parseICal(body []byte, loc *time.Location) (events []Event, rows, invalid int, err error) {
	lines := unfold(body)
	sawCal := false
	var cur map[string]icalProp
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		p, ok := parseLine(l)
		if !ok {
			continue
		}
		v := strings.ToUpper(strings.TrimSpace(p.value))
		switch {
		case p.name == "BEGIN" && v == "VCALENDAR":
			sawCal = true
		case p.name == "BEGIN" && v == "VEVENT":
			cur = map[string]icalProp{}
		case p.name == "END" && v == "VEVENT" && cur != nil:
			rows++
			if e, ok := icalEvent(cur, loc); ok {
				events = append(events, e)
			} else {
				invalid++
			}
			cur = nil
		case cur != nil:
			if _, seen := cur[p.name]; !seen {
				cur[p.name] = p
			}
		}
	}
	if !sawCal {
		return nil, 0, 0, fmt.Errorf("%w: ical: no BEGIN:VCALENDAR", ErrMalformed)
	}
	return events, rows, invalid, nil
}

func icalEvent(props map[string]icalProp, loc *time.Location) (Event, bool) {
	name := cleanName(unescapeText(props["SUMMARY"].value))
	sp, ok := props["DTSTART"]
	if name == "" || !ok {
		return Event{}, false
	}
	start, allDay, ok := icalTime(sp, loc)
	if !ok {
		return Event{}, false
	}
	e := Event{Name: name}
	end, endAllDay, endOK := time.Time{}, allDay, false
	if ep, has := props["DTEND"]; has {
		end, endAllDay, endOK = icalTime(ep, loc)
	}
	if allDay {
		e.StartsOn = dayOf(start)
		e.EndsOn = e.StartsOn
		if endOK && endAllDay {
			// DTEND is exclusive for an all-day event.
			if d := dayOf(end).AddDate(0, 0, -1); d.After(e.StartsOn) {
				e.EndsOn = d
			}
		}
	} else {
		s := start.UTC()
		e.StartsAt = &s
		e.StartsOn = dayOf(start.In(loc))
		e.EndsOn = e.StartsOn
		if endOK && !endAllDay && !end.Before(start) {
			en := end.UTC()
			e.EndsAt = &en
			// An event ending exactly at midnight ends the day before.
			if d := dayOf(end.In(loc).Add(-time.Nanosecond)); d.After(e.StartsOn) {
				e.EndsOn = d
			}
		}
	}
	e.Description = cleanText(unescapeText(props["DESCRIPTION"].value), false)
	e.Venue = cleanName(unescapeText(props["LOCATION"].value))
	e.URL = httpURL(props["URL"].value)
	if e.URL == "" {
		e.URL = firstURL(e.Description)
	}
	if httpURL(e.Venue) != "" || strings.EqualFold(e.Venue, "online") {
		e.Online = true
	}
	if g, ok := props["GEO"]; ok {
		a, b, _ := strings.Cut(g.value, ";")
		lat, err1 := strconv.ParseFloat(strings.TrimSpace(a), 64)
		lon, err2 := strconv.ParseFloat(strings.TrimSpace(b), 64)
		if err1 == nil && err2 == nil && lat >= -90 && lat <= 90 && lon >= -180 && lon <= 180 {
			e.Lat, e.Lon = &lat, &lon
		}
	}
	e.Ref = strings.TrimSpace(props["UID"].value)
	if e.Ref == "" {
		e.Ref = e.URL
	}
	if e.Ref == "" {
		e.Ref = name + "#" + e.StartsOn.Format("2006-01-02")
	}
	return e, true
}
