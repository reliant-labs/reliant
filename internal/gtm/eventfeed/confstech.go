package eventfeed

import (
	"encoding/json"
	"fmt"
	"strings"
)

type confsTechRow struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	StartDate  string `json:"startDate"`
	EndDate    string `json:"endDate"`
	City       string `json:"city"`
	Country    string `json:"country"`
	Online     bool   `json:"online"`
	CFPURL     string `json:"cfpUrl"`
	CFPEndDate string `json:"cfpEndDate"`
}

// parseConfsTech reads a confs.tech array. A row that fails to decode (a
// field of the wrong type) is Invalid, never the whole feed.
func parseConfsTech(body []byte) (events []Event, rows, invalid int, err error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, 0, 0, fmt.Errorf("%w: confs.tech: %v", ErrMalformed, err)
	}
	for _, r := range raw {
		rows++
		var c confsTechRow
		if json.Unmarshal(r, &c) != nil {
			invalid++
			continue
		}
		name := cleanName(c.Name)
		start, ok := parseDate(strings.TrimSpace(c.StartDate))
		if name == "" || !ok {
			invalid++
			continue
		}
		end, ok := parseDate(strings.TrimSpace(c.EndDate))
		if !ok || end.Before(start) {
			end = start
		}
		e := Event{
			Name:     name,
			URL:      httpURL(c.URL),
			StartsOn: start,
			EndsOn:   end,
			City:     cleanName(c.City),
			Country:  cleanName(c.Country),
			Online:   c.Online,
			CFPURL:   httpURL(c.CFPURL),
		}
		if strings.EqualFold(e.City, "online") {
			e.Online = true
			e.City = ""
		}
		if d, ok := parseDate(strings.TrimSpace(c.CFPEndDate)); ok {
			e.CFPDeadline = &d
		}
		key := e.URL
		if key == "" {
			key = name
		}
		e.Ref = key + "#" + start.Format("2006-01-02")
		events = append(events, e)
	}
	return events, rows, invalid, nil
}
