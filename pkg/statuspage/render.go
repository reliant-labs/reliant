package statuspage

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"slices"
	"strings"
	"time"
)

// The files [Render] writes, by name.
const (
	FileIndex = "index.html"
	FileFeed  = "feed.atom"
	FileJSON  = "status.json"
)

// Output is a rendered page.
type Output struct {
	// Index is index.html.
	Index []byte
	// Feed is feed.atom.
	Feed []byte
	// JSON is status.json, the canonical document.
	JSON []byte
}

// Files is the output keyed by file name ([FileIndex], [FileFeed],
// [FileJSON]).
func (o Output) Files() map[string][]byte {
	return map[string][]byte{FileIndex: o.Index, FileFeed: o.Feed, FileJSON: o.JSON}
}

// Render validates d and renders its three files from its canonical form.
// The same document always gives the same bytes.
func Render(d Document) (Output, error) {
	if err := d.Validate(); err != nil {
		return Output{}, err
	}
	d = d.Canonical()
	js, err := marshal(d)
	if err != nil {
		return Output{}, err
	}
	html, err := renderHTML(d, false)
	if err != nil {
		return Output{}, err
	}
	feed, err := renderFeed(d)
	if err != nil {
		return Output{}, err
	}
	return Output{Index: html, Feed: feed, JSON: js}, nil
}

// RenderUnavailable validates d and renders the page a static origin
// serves in place of index.html once d is too old to describe the present:
// the publisher has stopped, so the files froze. The page says so instead
// of repeating d's states as current: the headline is "Status unavailable"
// and says when d was generated; every component shows "No data", with
// its daily bars and uptime labelled as history up to then; the posted
// incidents and maintenance windows stay, labelled as of then; and nothing
// on it is relative to now (no "about 20 minutes", no "ends in"), since it
// may be read hours later. It has index.html's design, theme, logo, links,
// accent and Content-Security-Policy, and a reload link from the start.
//
// How old is too old is the serving side's decision, not this package's.
// status.json and feed.atom are not altered: a consumer judges their age by
// generated_at. Like [Render], it is pure.
func RenderUnavailable(d Document) ([]byte, error) {
	if err := d.Validate(); err != nil {
		return nil, err
	}
	return renderHTML(d.Canonical(), true)
}

// Canonical is d in the one order a page is rendered and encoded in:
// times in UTC, incidents newest first, maintenance by start, updates
// oldest first, affected components in page order, and empty lists
// omitted. Unknown component references sort after known ones, by name.
// A copy: d is not modified.
func (d Document) Canonical() Document {
	out := d
	out.GeneratedAt = d.GeneratedAt.UTC()
	out.Page.AccentColor = strings.ToLower(d.Page.AccentColor)
	if out.Page.Theme == ThemeAuto {
		out.Page.Theme = ""
	}
	out.Page.Links = nilIfEmpty(slices.Clone(d.Page.Links))
	order := map[string]int{}
	out.Components = make([]Component, len(d.Components))
	for i, c := range d.Components {
		order[c.Name] = i
		if c.Since != nil {
			s := c.Since.UTC()
			c.Since = &s
		}
		c.Days = slices.Clone(c.Days)
		if c.Days == nil {
			c.Days = []Day{}
		}
		out.Components[i] = c
	}
	byPage := func(names []string) []string {
		names = nilIfEmpty(slices.Clone(names))
		slices.SortStableFunc(names, func(a, b string) int {
			ai, aKnown := order[a]
			bi, bKnown := order[b]
			switch {
			case aKnown && bKnown:
				return ai - bi
			case aKnown:
				return -1
			case bKnown:
				return 1
			default:
				return strings.Compare(a, b)
			}
		})
		return names
	}
	out.Incidents = nil
	for _, in := range d.Incidents {
		in.StartedAt = in.StartedAt.UTC()
		if in.ResolvedAt != nil {
			r := in.ResolvedAt.UTC()
			in.ResolvedAt = &r
		}
		in.Components = byPage(in.Components)
		in.Updates = slices.Clone(in.Updates)
		for i := range in.Updates {
			in.Updates[i].At = in.Updates[i].At.UTC()
		}
		slices.SortStableFunc(in.Updates, func(a, b IncidentUpdate) int { return a.At.Compare(b.At) })
		out.Incidents = append(out.Incidents, in)
	}
	slices.SortStableFunc(out.Incidents, func(a, b Incident) int {
		if c := b.StartedAt.Compare(a.StartedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	out.Maintenance = nil
	for _, m := range d.Maintenance {
		m.StartsAt, m.EndsAt = m.StartsAt.UTC(), m.EndsAt.UTC()
		m.Components = byPage(m.Components)
		m.Updates = slices.Clone(m.Updates)
		for i := range m.Updates {
			m.Updates[i].At = m.Updates[i].At.UTC()
		}
		slices.SortStableFunc(m.Updates, func(a, b MaintenanceUpdate) int { return a.At.Compare(b.At) })
		out.Maintenance = append(out.Maintenance, m)
	}
	slices.SortStableFunc(out.Maintenance, func(a, b Maintenance) int {
		if c := a.StartsAt.Compare(b.StartsAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func nilIfEmpty[T any](s []T) []T {
	if len(s) == 0 {
		return nil
	}
	return s
}

// marshal is the canonical status.json encoding: two-space indent and a
// trailing newline.
func marshal(d Document) ([]byte, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Decode reads a status.json strictly: an unknown schema or an unknown
// field is refused, and the document must validate.
func Decode(data []byte) (Document, error) {
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if head.Schema != Schema {
		return Document{}, invalid("schema %q (this reader knows %q)", head.Schema, Schema)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var d Document
	if err := dec.Decode(&d); err != nil {
		return Document{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if dec.More() {
		return Document{}, invalid("trailing data after the document")
	}
	return d, d.Validate()
}

//go:embed index.html.tmpl
var indexTemplate string

var page = template.Must(template.New("index").Funcs(template.FuncMap{
	"icon":  icon,
	"label": label,
	"lower": strings.ToLower,
}).Parse(indexTemplate))

// The state icons: inline SVG, so the page loads nothing for them and the
// CSP needs no new source. Each state has its own outline (a circle with a
// check, a triangle with an exclamation mark, an octagon with a cross, a
// wrench, a ring), so a state reads without colour; the word beside it says
// the same. width and height keep them small with CSS off; aria-hidden,
// because the word is what a screen reader reads.
var icons = map[State]template.HTML{
	StateOperational: svg(`<path fill="currentColor" fill-rule="evenodd" d="M8 1a7 7 0 1 1 0 14A7 7 0 0 1 8 1ZM4.2 8.3 6.9 11l4.9-4.9-1.2-1.2-3.7 3.7-1.5-1.5Z"/>`),
	StateDegraded:    svg(`<path fill="currentColor" fill-rule="evenodd" d="M8 1.2 15.4 14.4H.6ZM7.1 5.6h1.8v4.3H7.1ZM7.1 11h1.8v1.8H7.1Z"/>`),
	StateOutage:      svg(`<path fill="currentColor" fill-rule="evenodd" d="M5.1 1h5.8L15 5.1v5.8L10.9 15H5.1L1 10.9V5.1ZM8 6.66 9.87 4.78 11.22 6.13 9.34 8 11.22 9.87 9.87 11.22 8 9.34 6.13 11.22 4.78 9.87 6.66 8 4.78 6.13 6.13 4.78Z"/>`),
	StateMaintenance: svg(`<path fill="currentColor" d="M10.6 1.2a4.2 4.2 0 0 0-4.1 5.3L1.7 11.3a2.1 2.1 0 0 0 3 3l4.8-4.8a4.2 4.2 0 0 0 5.3-4.1c0-.5-.1-.9-.2-1.3l-2.5 2.5-2.3-.6-.6-2.3 2.5-2.5c-.4-.1-.8-.2-1.3-.2Z"/>`),
	StateNoData:      svg(`<path fill="currentColor" fill-rule="evenodd" d="M8 1a7 7 0 1 1 0 14A7 7 0 0 1 8 1Zm0 2.2a4.8 4.8 0 1 0 0 9.6 4.8 4.8 0 0 0 0-9.6Z"/>`),
}

func svg(body string) template.HTML {
	return template.HTML(`<svg class="icon" width="14" height="14" viewBox="0 0 16 16" aria-hidden="true" focusable="false">` + body + `</svg>`) //nolint:gosec // G203: a package constant
}

// icon is a state's icon.
func icon(s State) template.HTML {
	if i, ok := icons[s]; ok {
		return i
	}
	return icons[StateNoData]
}

// label is a state's word.
func label(s State) string {
	switch s {
	case StateOperational:
		return "Operational"
	case StateDegraded:
		return "Degraded"
	case StateOutage:
		return "Outage"
	case StateMaintenance:
		return "Under maintenance"
	default:
		return "No data"
	}
}

type view struct {
	Doc          Document
	CSS          template.CSS
	CSP          string
	Description  string
	ColorScheme  string
	ThemeColors  []themeColor
	Overall      Overall
	Detail       []detailPart
	Components   []componentView
	Legend       []legendItem
	Measured     []measuredView
	Active       []incidentView
	History      []incidentView
	InProgress   []maintenanceView
	Scheduled    []maintenanceView
	Completed    []maintenanceView
	Generated    string
	GeneratedISO string
	// Unavailable is RenderUnavailable's page: d is history, not the present.
	Unavailable bool
}

// detailPart is a piece of the banner's detail line: text, linked to the
// notice it names when Href is set.
type detailPart struct {
	Text string
	Href string
}

type componentView struct {
	Component
	Bars    []barView
	Span    string // under the oldest bar
	SpanEnd string // under the newest
	Summary string
}

type barView struct {
	Class       string
	Title       string
	Maintenance bool
}

type legendItem struct {
	Class string
	Label string
}

// measuredView is a component the probes (or a person) say is degraded or
// out, shown as its own card under current incidents.
type measuredView struct {
	Name       string
	State      State
	Overridden bool
	Since      string
	SinceISO   string
	For        string
}

type updateView struct {
	Status     string
	Label      string
	At         string
	ISO        string
	Paragraphs [][]string
}

type incidentView struct {
	ID          string
	Title       string
	Impact      Impact
	ImpactLabel string
	Components  string
	When        string
	Updates     []updateView
}

type maintenanceView struct {
	ID          string
	Title       string
	Status      MaintenanceStatus
	StatusLabel string
	Components  string
	When        string
	Updates     []updateView
}

const (
	clock   = "2006-01-02 15:04 UTC"
	isoTime = time.RFC3339
)

// renderHTML is index.html, or with unavailable RenderUnavailable's page.
func renderHTML(d Document, unavailable bool) ([]byte, error) {
	style := stylesheet(d.Page.Theme, d.Page.AccentColor)
	sum := sha256.Sum256([]byte(style))
	c := newClock(d.GeneratedAt)
	v := view{
		Doc: d,
		// The style is this package's constants plus a validated #rrggbb.
		CSS: template.CSS(style), //nolint:gosec // G203: no input reaches it but the regexp-checked accent colour
		CSP: "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
			"'; img-src https:; base-uri 'none'; form-action 'none'",
		Description:  d.Page.Title + ": the current state of each component, its daily availability, and incidents and maintenance.",
		Overall:      OverallOf(d.Components),
		Generated:    c.at(d.GeneratedAt),
		GeneratedISO: d.GeneratedAt.Format(isoTime),
		Unavailable:  unavailable,
	}
	if unavailable {
		v.Overall = Overall{State: StateNoData, Message: "Status unavailable"}
		v.Description = d.Page.Title + ": status unavailable. Daily availability, incidents and maintenance as of the last update."
	}
	v.ColorScheme, v.ThemeColors = colorScheme(d.Page.Theme)
	maintBars := false
	for _, comp := range d.Components {
		if unavailable {
			// The states are history: none is shown as current.
			comp.State, comp.Overridden, comp.Since = StateNoData, false, nil
		}
		cv := componentOf(c, comp, unavailable)
		v.Components = append(v.Components, cv)
		for _, b := range cv.Bars {
			maintBars = maintBars || b.Maintenance
		}
		if comp.State == StateDegraded || comp.State == StateOutage {
			v.Measured = append(v.Measured, measuredOf(c, d.GeneratedAt, comp))
		}
	}
	v.Legend = []legendItem{{"b-ok", "≥ 99.9%"}, {"b-warn", "≥ 99%"}, {"b-bad", "< 99%"}, {"b-none", "No data"}}
	if maintBars {
		v.Legend = append(v.Legend, legendItem{"b-ok b-maint", "Maintenance"})
	}
	for _, in := range d.Incidents {
		iv := incidentOf(c, in, unavailable)
		if in.Status == IncidentResolved {
			v.History = append(v.History, iv)
		} else {
			v.Active = append(v.Active, iv)
		}
	}
	for _, m := range d.Maintenance {
		mv := maintenanceOf(c, d.GeneratedAt, m, unavailable)
		switch m.Status {
		case MaintenanceCompleted:
			v.Completed = append([]maintenanceView{mv}, v.Completed...) // newest first
		case MaintenanceInProgress:
			v.InProgress = append(v.InProgress, mv)
		default:
			v.Scheduled = append(v.Scheduled, mv)
		}
	}
	if !unavailable {
		v.Detail = detail(d.Components, v.Active, v.InProgress)
	}
	var buf bytes.Buffer
	if err := page.Execute(&buf, v); err != nil {
		return nil, fmt.Errorf("render index.html: %w", err)
	}
	return buf.Bytes(), nil
}

// detail is the banner's second line: what is going on, linked to where the
// page says more, since the notices sit below the components. Open
// incidents and maintenance in progress first, then the components with no
// current data. Empty when there is nothing to add to the headline.
func detail(components []Component, active []incidentView, inProgress []maintenanceView) []detailPart {
	var ongoing [][]detailPart
	if n := len(active); n > 0 {
		ongoing = append(ongoing, []detailPart{{Text: plural(n, "incident"), Href: "#incident-" + active[0].ID}})
	}
	var maint, noData []string
	for _, c := range components {
		switch c.State {
		case StateMaintenance:
			maint = append(maint, c.Name)
		case StateNoData:
			noData = append(noData, c.Name)
		}
	}
	var href string
	if len(inProgress) > 0 {
		href = "#maintenance-" + inProgress[0].ID
	}
	switch {
	case len(maint) > 0:
		ongoing = append(ongoing, []detailPart{{Text: "maintenance on " + strings.Join(maint, ", "), Href: href}})
	case len(inProgress) > 0:
		ongoing = append(ongoing, []detailPart{{Text: "maintenance", Href: href}})
	}
	var out []detailPart
	for i, parts := range ongoing {
		if i > 0 {
			out = append(out, detailPart{Text: " and "})
		}
		out = append(out, parts...)
	}
	if len(out) > 0 {
		out[0].Text = capitalized(out[0].Text)
		out = append(out, detailPart{Text: " in progress, below."})
	}
	if len(noData) > 0 && len(noData) < len(components) {
		if len(out) > 0 {
			out = append(out, detailPart{Text: " "})
		}
		out = append(out, detailPart{Text: "No current data for " + strings.Join(noData, ", ") + "."})
	}
	return out
}

// percent is an availability as a percentage, rounded DOWN to two places:
// a day with one failed probe in ten thousand reads 99.99%, never 100%.
// A billionth of a hundredth is added before the floor, so a value written
// as 0.9999 (which a float64 holds as a hair under it) reads 99.99%, not
// 99.98%; no real share is that close below a step.
func percent(a float64) string {
	if a >= 1 {
		return "100%"
	}
	return fmt.Sprintf("%.2f%%", math.Floor(a*10000+1e-9)/100)
}

// componentOf is a component's row. frozen labels the bars' ends by date
// rather than relative to the newest day, which may no longer be today.
func componentOf(c clockFormat, comp Component, frozen bool) componentView {
	cv := componentView{Component: comp}
	var total float64
	var measured int
	for _, day := range comp.Days {
		b := barView{Maintenance: day.Maintenance}
		date := day.Date
		if t, err := time.Parse(time.DateOnly, day.Date); err == nil {
			date = c.day(t)
		}
		switch a := day.Availability; {
		case a == nil:
			b.Class, b.Title = "none", date+": no data"
		default:
			total += *a
			measured++
			b.Title = date + ": " + percent(*a) + " available"
			switch {
			case *a >= 0.999:
				b.Class = "ok"
			case *a >= 0.99:
				b.Class = "warn"
			default:
				b.Class = "bad"
			}
		}
		if day.Maintenance {
			b.Title += ", maintenance"
		}
		cv.Bars = append(cv.Bars, b)
	}
	if n := len(comp.Days); n > 0 {
		cv.Span, cv.SpanEnd = fmt.Sprintf("%d days ago", n-1), "Today"
		if n == 1 {
			cv.Span = "Today"
		}
		if frozen {
			cv.Span, cv.SpanEnd = dayLabel(c, comp.Days[0].Date), dayLabel(c, comp.Days[n-1].Date)
		}
	}
	switch {
	case comp.Availability != nil:
		cv.Summary = percent(*comp.Availability) + " uptime"
	case measured > 0:
		// Each day weighs the same, a day only minutes old too: say so.
		cv.Summary = percent(total/float64(measured)) + " average daily uptime"
	default:
		cv.Summary = "No data"
	}
	return cv
}

func measuredOf(c clockFormat, generated time.Time, comp Component) measuredView {
	mv := measuredView{Name: comp.Name, State: comp.State, Overridden: comp.Overridden}
	if comp.Since != nil {
		mv.Since, mv.SinceISO = c.at(*comp.Since), comp.Since.Format(isoTime)
		mv.For = about(generated.Sub(*comp.Since))
	}
	return mv
}

// paragraphs splits a plain-text body into paragraphs (at blank lines) of
// lines. The template escapes every line; nothing in a body is markup.
func paragraphs(body string) [][]string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var out [][]string
	for _, p := range strings.Split(body, "\n\n") {
		p = strings.Trim(p, "\n")
		if strings.TrimSpace(p) == "" {
			continue
		}
		out = append(out, strings.Split(p, "\n"))
	}
	return out
}

func words(s string) string { return strings.ReplaceAll(s, "_", " ") }

func capitalized(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// dayLabel is a YYYY-MM-DD day as the page writes days.
func dayLabel(c clockFormat, date string) string {
	t, err := time.Parse(time.DateOnly, date)
	if err != nil {
		return date
	}
	return c.day(t)
}

// incidentOf is an incident's notice. frozen says it is open as of the
// document's time rather than "since", which would claim it still is.
func incidentOf(c clockFormat, in Incident, frozen bool) incidentView {
	iv := incidentView{
		ID: in.ID, Title: in.Title, Impact: in.Impact, ImpactLabel: capitalized(string(in.Impact)) + " impact",
		Components: strings.Join(in.Components, ", "),
		When:       "Since " + c.at(in.StartedAt),
	}
	if frozen {
		iv.When = "Started " + c.at(in.StartedAt) + ", open at the last update"
	}
	if in.ResolvedAt != nil {
		iv.When = c.window(in.StartedAt, *in.ResolvedAt) + " (" + windowLength(in.ResolvedAt.Sub(in.StartedAt)) + ")"
	}
	for i := len(in.Updates) - 1; i >= 0; i-- { // newest first
		u := in.Updates[i]
		iv.Updates = append(iv.Updates, updateView{Status: string(u.Status), Label: capitalized(string(u.Status)), At: c.at(u.At), ISO: u.At.Format(isoTime), Paragraphs: paragraphs(u.Body)})
	}
	return iv
}

// maintenanceOf is a window's notice. frozen drops the countdowns, which
// are measured from the document's time, and says a window in progress was
// in progress then.
func maintenanceOf(c clockFormat, generated time.Time, m Maintenance, frozen bool) maintenanceView {
	mv := maintenanceView{
		ID: m.ID, Title: m.Title, Status: m.Status, StatusLabel: capitalized(words(string(m.Status))),
		Components: strings.Join(m.Components, ", "),
		When:       c.window(m.StartsAt, m.EndsAt) + " (" + windowLength(m.EndsAt.Sub(m.StartsAt)) + ")",
	}
	// The status is the publisher's, as of generated_at; a countdown that
	// would be negative there is left out rather than shown wrong.
	switch {
	case frozen:
		if m.Status == MaintenanceInProgress {
			mv.StatusLabel = "In progress at the last update"
		}
	case m.Status == MaintenanceScheduled && m.StartsAt.After(generated):
		mv.When += " · starts in " + about(m.StartsAt.Sub(generated))
	case m.Status == MaintenanceInProgress && m.EndsAt.After(generated):
		mv.When += " · ends in " + about(m.EndsAt.Sub(generated))
	}
	for i := len(m.Updates) - 1; i >= 0; i-- {
		u := m.Updates[i]
		mv.Updates = append(mv.Updates, updateView{Status: string(u.Status), Label: capitalized(words(string(u.Status))), At: c.at(u.At), ISO: u.At.Format(isoTime), Paragraphs: paragraphs(u.Body)})
	}
	return mv
}
