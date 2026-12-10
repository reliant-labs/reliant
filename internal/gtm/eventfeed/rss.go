package eventfeed

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"time"
)

type rssDoc struct {
	XMLName xml.Name
	// RSS 2.0
	Items []rssItem `xml:"channel>item"`
	// Atom
	Entries []atomEntry `xml:"entry"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	PubDate     string `xml:"pubDate"`
	Date        string `xml:"date"` // dc:date
	Description string `xml:"description"`
}

// atomText retains XHTML markup for the same plain-text cleanup used for HTML.
// Text and HTML constructs keep their XML-decoded character data.
type atomText struct {
	Type  string `xml:"type,attr"`
	Text  string `xml:",chardata"`
	Inner string `xml:",innerxml"`
}

func (t atomText) markup() string {
	if t.Type == "xhtml" {
		return t.Inner
	}
	return t.Text
}

type atomEntry struct {
	Title     atomText `xml:"title"`
	ID        string   `xml:"id"`
	Published string   `xml:"published"`
	Updated   string   `xml:"updated"`
	Summary   atomText `xml:"summary"`
	Content   atomText `xml:"content"`
	Links     []struct {
		Href string `xml:"href,attr"`
		Rel  string `xml:"rel,attr"`
	} `xml:"link"`
}

var rssDateLayouts = []string{
	time.RFC1123Z, time.RFC1123, time.RFC822Z, time.RFC822, time.RFC3339,
	"Mon, 2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST",
	"2 Jan 2006 15:04:05 -0700", "2006-01-02",
}

func parseRSSDate(s string) (time.Time, bool) {
	s = strings.TrimSpace(s)
	for _, l := range rssDateLayouts {
		if t, err := time.Parse(l, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// parseRSS reads RSS 2.0 items or Atom entries. RSS is a weak event source:
// an item's day is the day (in its own offset) it was published, StartsOn ==
// EndsOn, and the model judges whether it is an event at all.
func parseRSS(body []byte) (events []Event, rows, invalid int, err error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	var doc rssDoc
	if err := d.Decode(&doc); err != nil {
		return nil, 0, 0, fmt.Errorf("%w: rss: %v", ErrMalformed, err)
	}
	switch strings.ToLower(doc.XMLName.Local) {
	case "rss", "feed", "rdf":
	default:
		return nil, 0, 0, fmt.Errorf("%w: rss: root <%s>", ErrMalformed, doc.XMLName.Local)
	}
	add := func(title, link, id, date, desc string) {
		rows++
		name := cleanName(cleanText(title, true))
		t, ok := parseRSSDate(date)
		if name == "" || !ok {
			invalid++
			return
		}
		e := Event{
			Name:        name,
			URL:         httpURL(link),
			StartsOn:    dayOf(t),
			Description: cleanText(desc, true),
		}
		e.EndsOn = e.StartsOn
		e.Ref = strings.TrimSpace(id)
		if e.Ref == "" {
			e.Ref = e.URL
		}
		if e.Ref == "" {
			e.Ref = name + "#" + e.StartsOn.Format("2006-01-02")
		}
		events = append(events, e)
	}
	for _, it := range doc.Items {
		date := it.PubDate
		if strings.TrimSpace(date) == "" {
			date = it.Date
		}
		add(it.Title, it.Link, it.GUID, date, it.Description)
	}
	for _, en := range doc.Entries {
		link := ""
		for _, l := range en.Links {
			if l.Rel == "" || l.Rel == "alternate" {
				link = l.Href
				break
			}
		}
		date := en.Published
		if strings.TrimSpace(date) == "" {
			date = en.Updated
		}
		desc := en.Summary.markup()
		if desc == "" {
			desc = en.Content.markup()
		}
		add(en.Title.markup(), link, en.ID, date, desc)
	}
	return events, rows, invalid, nil
}
