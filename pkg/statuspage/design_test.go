package statuspage

// These tests hold the page's design to its promises, reading the rendered
// page through css_test.go's resolver: every text, icon, bar and focus ring
// meets its contrast in every theme, colour scheme and in print, whatever
// the accent; the accent is decoration only; a state never reads by colour
// alone; and the page carries nothing of Reliant's into another app's page.

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	stdhtml "html"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"
)

// mode is one way a visitor sees the page.
type mode struct {
	name   string
	scheme string
	print  bool
}

var modes = []mode{{"light", "light", false}, {"dark", "dark", false}, {"print/light", "light", true}, {"print/dark", "dark", true}}

// contrastDoc is fullDoc with every state, impact, incident and maintenance
// step on the page, so every text style is drawn at least once.
func contrastDoc() Document {
	d := fullDoc()
	d.Components = append(d.Components, Component{Name: "Billing", State: StateMaintenance, Days: days("2026-11-25", 5, 0.95, nil)})
	d.Components[4].Days[4].Maintenance = true
	d.Incidents[0].Updates = append(d.Incidents[0].Updates, IncidentUpdate{Status: IncidentMonitoring, Body: "Watching.", At: at("2026-11-25T13:40:00Z")})
	d.Incidents = append(d.Incidents, Incident{
		ID: "inc-3", Title: "Everything is down", Impact: ImpactCritical, Status: IncidentInvestigating, StartedAt: at("2026-11-25T12:00:00Z"),
		Updates: []IncidentUpdate{{Status: IncidentInvestigating, Body: "Looking.", At: at("2026-11-25T12:01:00Z")}},
	})
	d.Maintenance = append(d.Maintenance, Maintenance{
		ID: "m-3", Title: "Billing move", Status: MaintenanceInProgress, Components: []string{"Billing"},
		StartsAt: at("2026-11-25T12:00:00Z"), EndsAt: at("2026-11-25T15:00:00Z"),
		Updates: []MaintenanceUpdate{{Status: MaintenanceInProgress, Body: "Started.", At: at("2026-11-25T12:00:00Z")}},
	})
	return d
}

// signature identifies what the cascade can see of n: its own and its
// ancestors' tags and classes, and each one's previous sibling's. Nodes with
// one signature resolve alike, so each is checked once.
func signature(n *html.Node) string {
	var b strings.Builder
	for e := n; e != nil; e = parentElement(e) {
		fmt.Fprintf(&b, "%s.%s", e.Data, strings.Join(classes(e), "."))
		if p := previousElement(e); p != nil {
			fmt.Fprintf(&b, "+%s.%s", p.Data, strings.Join(classes(p), "."))
		}
		b.WriteByte('<')
	}
	return b.String()
}

// colourIn is the first #hex or var() colour in a value such as a border or
// box-shadow shorthand, resolved from n.
func (s sheet) colourIn(n *html.Node, v string) (rgb, string) {
	s.t.Helper()
	v = s.resolve(n, v)
	m := regexp.MustCompile(`#[0-9a-fA-F]{3,6}\b`).FindString(v)
	if m == "" {
		s.t.Fatalf("no colour in %q", v)
	}
	return parseHex(s.t, m), m
}

// lowest tracks the lowest contrast seen per kind, for the PR's report.
type lowest map[string]float64

func (l lowest) see(kind string, r float64) {
	if v, ok := l[kind]; !ok || r < v {
		l[kind] = r
	}
}

// checkContrast holds every text, state icon, state bar and (with
// focus-visible in force) focus ring on the page to its minimum.
func checkContrast(t *testing.T, css sheet, doc *html.Node, low lowest) {
	t.Helper()
	body := findAll(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "body" })[0]
	seen := map[string]bool{}
	once := func(kind string, n *html.Node) bool {
		k := kind + signature(n)
		if seen[k] {
			return false
		}
		seen[k] = true
		return true
	}
	for _, txt := range texts(body) {
		el := parentElement(txt)
		if slices.Contains(classes(el), "sr") { // read aloud, never drawn
			continue
		}
		if !once("text", el) {
			continue
		}
		fg, fgv := css.textColour(el)
		bg, bgv := css.backdrop(el)
		r := contrast(fg, bg)
		low.see("text", r)
		if r < 4.5 {
			t.Errorf("text %q in <%s class=%q> is %s on %s: %.2f:1, want 4.5:1", strings.TrimSpace(txt.Data), el.Data, classes(el), fgv, bgv, r)
		}
	}
	for _, ic := range findAll(body, func(n *html.Node) bool {
		return n.Type == html.ElementNode && (slices.Contains(classes(n), "icon") || slices.Contains(classes(n), "clock"))
	}) {
		if !once("icon", ic) {
			continue
		}
		fg, fgv := css.textColour(ic)
		bg, bgv := css.backdrop(ic)
		r := contrast(fg, bg)
		low.see("icon", r)
		if r < 3 {
			t.Errorf("icon in %v is %s on %s: %.2f:1, want 3:1", classes(parentElement(ic)), fgv, bgv, r)
		}
	}
	for _, bar := range findAll(body, func(n *html.Node) bool {
		return n.Type == html.ElementNode && (slices.Contains(classes(n), "bar") || slices.Contains(classes(n), "swatch"))
	}) {
		cls := classes(bar)
		if !once("bar", bar) {
			continue
		}
		bg, bgv := css.backdrop(parentElement(bar))
		if slices.ContainsFunc(cls, func(c string) bool { return c == "b-ok" || c == "b-warn" || c == "b-bad" }) {
			v, _ := css.cascaded(bar, "background", "background-color")
			fg, fgv := css.colourIn(bar, v)
			r := contrast(fg, bg)
			low.see("bar", r)
			if r < 3 {
				t.Errorf("bar %v is %s on %s: %.2f:1, want 3:1", cls, fgv, bgv, r)
			}
		}
		if slices.Contains(cls, "b-maint") {
			v, ok := css.cascaded(bar, "box-shadow")
			if !ok {
				t.Fatalf("bar %v has no maintenance band", cls)
			}
			fg, fgv := css.colourIn(bar, v)
			r := contrast(fg, bg)
			low.see("bar", r)
			if r < 3 {
				t.Errorf("maintenance band on %v is %s on %s: %.2f:1, want 3:1", cls, fgv, bgv, r)
			}
		}
	}
	if css.pseudo["focus-visible"] {
		for _, a := range findAll(body, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "a" }) {
			if !once("focus", a) {
				continue
			}
			v, ok := css.cascaded(a, "outline")
			if !ok || !strings.Contains(v, "solid") || length(t, strings.Fields(v)[0]) < 2 {
				t.Errorf("link %v has focus outline %q, want a solid ring at least 2px", classes(parentElement(a)), v)
				continue
			}
			fg, fgv := css.colourIn(a, v)
			bg, bgv := css.backdrop(a)
			r := contrast(fg, bg)
			low.see("focus", r)
			if r < 3 {
				t.Errorf("focus ring on a link in %v is %s on %s: %.2f:1, want 3:1", classes(parentElement(a)), fgv, bgv, r)
			}
		}
	}
}

// awkwardAccents would break the page if the accent reached any text,
// state or ring: white, black, yellow and the palettes' own backgrounds.
var awkwardAccents = []string{"", "#ffffff", "#000000", "#ffff00", light.panel, light.canvas, dark.panel, dark.canvas}

// TestContrast: in each theme value, colour scheme and in print, at rest,
// hovered and focused, fresh and aged, with any accent, every text meets 4.5:1 and every
// state icon, state-carrying bar and focus ring meets 3:1 against what it
// is drawn on. It logs the lowest ratio of each kind per theme.
func TestContrast(t *testing.T) {
	for _, theme := range Themes {
		low := map[string]lowest{} // by medium and age
		for _, accent := range awkwardAccents {
			d := contrastDoc()
			d.Page.Theme, d.Page.AccentColor = theme, accent
			out, err := Render(d)
			if err != nil {
				t.Fatal(err)
			}
			p := parsePage(t, out.Index)
			for _, m := range modes {
				for _, pseudo := range [][]string{nil, {"hover", "focus-visible"}} {
					for _, aged := range []bool{false, true} {
						t.Run(fmt.Sprintf("%s/accent=%s/%s/%v/aged=%v", theme, accent, m.name, pseudo, aged), func(t *testing.T) {
							css := p.as(t, m.scheme, m.print, pseudo...)
							css.aged = aged
							key := map[bool]string{false: "screen", true: "print"}[m.print] + map[bool]string{false: ", fresh", true: ", aged"}[aged]
							if low[key] == nil {
								low[key] = lowest{}
							}
							checkContrast(t, css, p.doc, low[key])
						})
					}
				}
			}
		}
		for medium, l := range low {
			t.Logf("theme %s, %s: lowest text %.2f:1, icon %.2f:1, bar %.2f:1, focus ring %.2f:1", theme, medium, l["text"], l["icon"], l["bar"], l["focus"])
		}
	}
}

// TestAccentIsDecorationOnly: the accent colour reaches the page as one
// custom property, used by one border, and never as a colour, outline,
// background or state; with no accent there is no stripe at all.
func TestAccentIsDecorationOnly(t *testing.T) {
	for _, accent := range awkwardAccents[1:] {
		d := fullDoc()
		d.Page.AccentColor = accent
		out, err := Render(d)
		if err != nil {
			t.Fatal(err)
		}
		p := parsePage(t, out.Index)
		uses := 0
		for _, r := range p.rules {
			for _, decl := range r.decls {
				switch {
				case decl.prop == "--accent":
					if decl.value != accent {
						t.Errorf("--accent is %q, want %q", decl.value, accent)
					}
				case strings.Contains(decl.value, "var(--accent)"):
					uses++
					if decl.prop != "border-top" || !slices.Equal(r.selectors, []string{"body"}) {
						t.Errorf("%s{%s:%s}: the accent is only the stripe at the top of the page", strings.Join(r.selectors, ","), decl.prop, decl.value)
					}
				case strings.Contains(strings.ToLower(decl.value), accent) && !strings.HasPrefix(decl.prop, "--"):
					t.Errorf("%s{%s:%s} uses the accent's value", strings.Join(r.selectors, ","), decl.prop, decl.value)
				}
			}
		}
		if uses != 1 {
			t.Errorf("accent %s is used %d times, want once (the stripe)", accent, uses)
		}
	}
	out, err := Render(minimalDoc())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out.Index), "--accent") {
		t.Error("a page with no accent still draws an accent")
	}
}

// TestThemes: dark and light emit only their palette and say so in
// color-scheme and theme-color; auto carries both, switched by the
// visitor's preference; a fixed theme ignores the visitor's preference.
func TestThemes(t *testing.T) {
	for _, tc := range []struct {
		theme        Theme
		scheme       string
		hasDark      bool
		hasLight     bool
		themeColours int
	}{
		{ThemeAuto, "light dark", true, true, 2},
		{"", "light dark", true, true, 2},
		{ThemeDark, "dark", true, false, 1},
		{ThemeLight, "light", false, true, 1},
	} {
		d := fullDoc()
		d.Page.Theme = tc.theme
		out, err := Render(d)
		if err != nil {
			t.Fatal(err)
		}
		page := string(out.Index)
		screen, _, _ := strings.Cut(page, "@media print") // print is always light
		if got := strings.Contains(screen, "--canvas:"+dark.canvas); got != tc.hasDark {
			t.Errorf("theme %q: dark palette present %v, want %v", tc.theme, got, tc.hasDark)
		}
		if got := strings.Contains(screen, "--canvas:"+light.canvas); got != tc.hasLight {
			t.Errorf("theme %q: light palette present %v, want %v", tc.theme, got, tc.hasLight)
		}
		if !strings.Contains(page, `<meta name="color-scheme" content="`+tc.scheme+`">`) {
			t.Errorf("theme %q: want color-scheme %q", tc.theme, tc.scheme)
		}
		if n := strings.Count(page, `<meta name="theme-color"`); n != tc.themeColours {
			t.Errorf("theme %q: %d theme-color metas, want %d", tc.theme, n, tc.themeColours)
		}
		p := parsePage(t, out.Index)
		body := findAll(p.doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "body" })[0]
		for _, scheme := range []string{"light", "dark"} {
			bg, _ := p.as(t, scheme, false).backdrop(body)
			want := scheme
			if tc.theme == ThemeDark || tc.theme == ThemeLight {
				want = string(tc.theme)
			}
			wantBG := parseHex(t, light.canvas)
			if want == "dark" {
				wantBG = parseHex(t, dark.canvas)
			}
			if bg != wantBG {
				t.Errorf("theme %q, visitor prefers %s: canvas %v, want the %s canvas", tc.theme, scheme, bg, want)
			}
		}
	}
	if err := ValidateTheme("sepia"); err == nil {
		t.Error("theme sepia is accepted")
	}
}

// TestCanonicalTheme: auto is written as no theme, so a page that never
// chose one and one that chose auto have the same status.json.
func TestCanonicalTheme(t *testing.T) {
	a, b := fullDoc(), fullDoc()
	a.Page.Theme, b.Page.Theme = ThemeAuto, ""
	ra, err := Render(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := Render(b)
	if err != nil {
		t.Fatal(err)
	}
	if string(ra.JSON) != string(rb.JSON) || strings.Contains(string(ra.JSON), `"theme"`) {
		t.Errorf("theme auto changes status.json:\n%s", ra.JSON)
	}
	d := fullDoc()
	d.Page.Theme = ThemeDark
	rd, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rd.JSON), `"theme": "dark"`) {
		t.Error("a fixed theme is not in status.json")
	}
}

// TestNoReliantBranding: another app's page carries no name, link, logo or
// brand colour of Reliant's, in any theme.
func TestNoReliantBranding(t *testing.T) {
	for _, theme := range Themes {
		d := fullDoc()
		d.Page.Theme = theme
		out, err := Render(d)
		if err != nil {
			t.Fatal(err)
		}
		for name, file := range out.Files() {
			low := strings.ToLower(string(file))
			for _, bad := range []string{"reliant", "0d8cff", "5cb0ff", "geist"} {
				if strings.Contains(low, bad) {
					t.Errorf("theme %s: %s mentions %q", theme, name, bad)
				}
			}
		}
	}
}

// agedDocs are pages in every state the banner has to age through.
func agedDocs() map[string]Document {
	out := map[string]Document{"full": contrastDoc(), "minimal": minimalDoc()}
	for _, st := range States {
		d := minimalDoc()
		d.Components[0].State = st
		out[string(st)] = d
	}
	return out
}

// visibleText is n's text as a screen reader reads it: a text whose element
// resolves to visibility:hidden or display:none (itself or an ancestor) is
// skipped.
func visibleText(css sheet, n *html.Node) string {
	var b strings.Builder
	for _, txt := range findAll(n, func(c *html.Node) bool { return c.Type == html.TextNode }) {
		el := parentElement(txt)
		if css.inherited(el, "visibility") == "hidden" {
			continue
		}
		shown := true
		for e := el; e != nil; e = parentElement(e) {
			if v, _ := css.cascaded(e, "display"); v == "none" {
				shown = false
			}
		}
		if shown {
			b.WriteString(txt.Data)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// TestHeadlineAges: with no script and no refresh, once the page has been
// open AgesAfter its headline stops claiming the present. The banner's
// border and icon turn neutral and the headline reads "Last known: <it>".
// Before then "Last known:" is not shown or read (visibility, not opacity or
// clipping). The reload link beside "As of" is there, and focusable, from
// the start. The headline is one heading, never two. Everything the change
// touches is said by visibility or a colour: no box moves ("Last known:"
// always takes its space), no keyframe moves or fades anything, so reduced
// motion keeps it, and nothing announces it.
func TestHeadlineAges(t *testing.T) {
	if AgesAfter != 2*time.Minute {
		t.Fatalf("AgesAfter is %v; the design says two minutes", AgesAfter)
	}
	for name, d := range agedDocs() {
		t.Run(name, func(t *testing.T) {
			out, err := Render(d)
			if err != nil {
				t.Fatal(err)
			}
			p := parsePage(t, out.Index)
			banner := findAll(p.doc, byClass("banner"))[0]
			heads := findAll(banner, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "h2" })
			if len(heads) != 1 {
				t.Fatalf("the banner has %d headings, want 1", len(heads))
			}
			want := OverallOf(d.Components).Message
			for _, m := range []mode{{"light", "light", false}, {"dark", "dark", false}} {
				fresh, aged := p.as(t, m.scheme, false), p.as(t, m.scheme, false)
				aged.aged = true
				if got := visibleText(fresh, heads[0]); got != want {
					t.Errorf("%s, fresh: headline reads %q, want %q", m.name, got, want)
				}
				if got := visibleText(aged, heads[0]); got != "Last known: "+want {
					t.Errorf("%s, aged: headline reads %q, want %q", m.name, got, "Last known: "+want)
				}
				for _, css := range []sheet{fresh, aged} {
					if got := visibleText(css, findAll(banner, byClass("asof"))[0]); !strings.HasSuffix(got, " · Reload for the latest") {
						t.Errorf("%s, aged=%v: the As of line reads %q, want it to end · Reload for the latest", m.name, css.aged, got)
					}
				}
				// The neutral border and icon once aged; the state's before.
				bf, _ := fresh.cascaded(banner, "border-color", "border")
				ba, _ := aged.cascaded(banner, "border-color", "border")
				if c, _ := aged.colourIn(banner, ba); c != parseHex(t, map[string]string{"light": light.line, "dark": dark.line}[m.scheme]) {
					t.Errorf("%s, aged: banner border %s, want the neutral hairline", m.name, ba)
				}
				if d.Components[0].State == StateOutage && bf == ba {
					t.Errorf("%s: an outage's banner border does not change when it ages (%s)", m.name, bf)
				}
				icon := findAll(banner, byClass("icon"))[0]
				clock := findAll(banner, byClass("clock"))[0]
				if fresh.inherited(icon, "visibility") == "hidden" || fresh.inherited(clock, "visibility") != "hidden" {
					t.Errorf("%s, fresh: want the state's icon, not the clock", m.name)
				}
				if aged.inherited(icon, "visibility") != "hidden" || aged.inherited(clock, "visibility") == "hidden" {
					t.Errorf("%s, aged: want the neutral clock, not the state's icon", m.name)
				}
				if c, _ := aged.textColour(clock); contrast(c, parseHex(t, map[string]string{"light": light.panel, "dark": dark.panel}[m.scheme])) < 3 {
					t.Errorf("%s, aged: the clock is below 3:1", m.name)
				}
			}
			// Nothing moves: what changes is only ever visibility or a
			// border colour, and every animation waits AgesAfter.
			for _, r := range p.rules {
				if r.keyframes != "" {
					for _, dcl := range r.decls {
						if dcl.prop != "visibility" && dcl.prop != "border-color" && dcl.prop != "color" {
							t.Errorf("@keyframes %s changes %s, which moves or fades the page", r.keyframes, dcl.prop)
						}
					}
				}
				for _, dcl := range r.decls {
					if dcl.prop == "animation" && dcl.value != "none" {
						if f := strings.Fields(dcl.value); len(f) != 4 || f[2] != "120s" || f[3] != "forwards" {
							t.Errorf("%s{animation:%s}: want <name> <duration> 120s forwards", strings.Join(r.selectors, ","), dcl.value)
						}
					}
				}
			}
			// Nothing announces the change.
			for e := heads[0]; e != nil; e = parentElement(e) {
				for _, a := range e.Attr {
					if a.Key == "aria-live" || (a.Key == "role" && (a.Val == "alert" || a.Val == "status" || a.Val == "log")) {
						t.Errorf("<%s %s=%q> announces the change", e.Data, a.Key, a.Val)
					}
				}
			}
			if strings.Contains(string(out.Index), `http-equiv="refresh"`) {
				t.Error("the page refreshes itself, which WCAG F41 and 2.2.1 refuse")
			}
		})
	}
}

// TestNoLayoutMoves: the lines that appear when the page ages take their
// space from the start (hidden by visibility, never display, max-height or
// a zero size), so the text a reader is on never moves.
func TestNoLayoutMoves(t *testing.T) {
	out, err := Render(fullDoc())
	if err != nil {
		t.Fatal(err)
	}
	p := parsePage(t, out.Index)
	for _, class := range []string{"known", "clock", "said", "state"} {
		el := findAll(p.doc, byClass(class))[0]
		for _, aged := range []bool{false, true} {
			css := p.at(t, 390)
			css.aged = aged
			for _, prop := range []string{"display", "max-height", "height", "position", "font-size", "line-height", "margin", "padding"} {
				fresh, _ := p.at(t, 390).cascaded(el, prop)
				if now, _ := css.cascaded(el, prop); now != fresh {
					t.Errorf(".%s's %s changes as the page ages (%q to %q): the text under it moves", class, prop, fresh, now)
				}
			}
			// Hidden, it must still be laid out at its full size.
			for prop, collapsed := range map[string][]string{
				"display": {"none"}, "max-height": {"0", "0px", "0rem"}, "height": {"0", "0px", "0rem"},
				"font-size": {"0", "0px", "0rem"}, "position": {"absolute", "fixed"}, "overflow": {"hidden"},
			} {
				if v, ok := css.cascaded(el, prop); ok && slices.Contains(collapsed, v) {
					t.Errorf(".%s has %s:%s, so it takes its space only when shown and the text under it moves", class, prop, v)
				}
			}
		}
	}
}

// TestReloadLink: the reload link is a real link with no script that loads
// the page itself again, wherever it was opened: an empty href resolves to
// the document's own address without its fragment (at /, /index.html, a
// #fragment and a local file alike, checked in Chrome).
func TestReloadLink(t *testing.T) {
	out, err := Render(fullDoc())
	if err != nil {
		t.Fatal(err)
	}
	page := string(out.Index)
	if !strings.Contains(page, `<p class="asof">As of <time datetime="2026-11-25T13:05:00Z">Nov 25, 1:05 PM UTC</time><span class="again"> · <a href="">Reload</a> for the latest</span></p>`) {
		t.Error("the As of line does not end with a link to the page itself")
	}
	if strings.Contains(strings.ToLower(page), "<script") || strings.Contains(page, "javascript:") || strings.Contains(page, "onclick") {
		t.Error("the reload link needs script")
	}
	p := parsePage(t, out.Index)
	if v, _ := p.as(t, "light", true).cascaded(findAll(p.doc, byClass("again"))[0], "display"); v != "none" {
		t.Error("the reload link prints, where it cannot be followed")
	}
	for _, scheme := range []string{"light", "dark"} {
		again := findAll(p.doc, byClass("again"))[0]
		if v := p.as(t, scheme, false).inherited(again, "visibility"); v == "hidden" {
			t.Errorf("%s: the reload link is hidden on a fresh page", scheme)
		}
	}
	// Print is read later: it prints the aged headline.
	pr := p.as(t, "light", true)
	if got := visibleText(pr, findAll(p.doc, byClass("banner"))[0]); !strings.HasPrefix(got, "Last known: ") {
		t.Errorf("print shows %q, want the aged headline", got)
	}
}

// TestAgedEmphasis: once aged, the emphasis swaps by colour alone. "Last
// known:" takes the normal text colour and the headline's words the muted
// one; every component's state word and icon and each measured-problem
// card's state turn muted, with their words kept. The daily bars, and the
// posted incidents' and maintenance's colours, are history and keep theirs.
// Fresh, nothing is muted that carries a state. Print is the aged page.
func TestAgedEmphasis(t *testing.T) {
	for _, theme := range Themes {
		d := contrastDoc()
		d.Page.Theme = theme
		out, err := Render(d)
		if err != nil {
			t.Fatal(err)
		}
		p := parsePage(t, out.Index)
		for _, m := range modes {
			pal := light
			if m.scheme == "dark" && theme != ThemeLight || theme == ThemeDark {
				pal = dark
			}
			if m.print {
				pal = light
			}
			fresh := p.as(t, m.scheme, m.print)
			aged := p.as(t, m.scheme, m.print)
			aged.aged = true
			muted, fg := parseHex(t, pal.muted), parseHex(t, pal.fg)
			name := fmt.Sprintf("%s/%s", theme, m.name)
			col := func(css sheet, n *html.Node) rgb { c, _ := css.textColour(n); return c }
			known := findAll(p.doc, byClass("known"))[0]
			said := findAll(p.doc, byClass("said"))[0]
			if col(aged, known) != fg || col(aged, said) != muted {
				t.Errorf("%s, aged: Last known: is %v and the headline %v; want the normal text colour, then muted", name, col(aged, known), col(aged, said))
			}
			if !m.print && col(fresh, said) != fg {
				t.Errorf("%s, fresh: the headline is %v, want the normal text colour", name, col(fresh, said))
			}
			var stated []*html.Node
			for _, st := range findAll(p.doc, byClass("state")) {
				stated = append(stated, st, findAll(st, byClass("icon"))[0])
			}
			cards := findAll(p.doc, byClass("measured"))
			problems := 0
			for _, c := range d.Components {
				if c.State == StateDegraded || c.State == StateOutage {
					problems++
				}
			}
			if len(cards) != problems || problems == 0 {
				t.Fatalf("%s: %d measured-problem cards carry class measured, want %d", name, len(cards), problems)
			}
			for _, card := range cards {
				tone := findAll(card, byClass("tone"))[0]
				stated = append(stated, tone, findAll(tone, byClass("icon"))[0])
			}
			if len(stated) < 10 {
				t.Fatalf("%s: only %d stated elements", name, len(stated))
			}
			for _, n := range stated {
				if col(aged, n) != muted {
					t.Errorf("%s, aged: <%s class=%q> is %v, want the muted grey", name, n.Data, classes(n), col(aged, n))
				}
				if !m.print && col(fresh, n) == muted && !slices.Contains(classes(parentElement(n)), "s-no_data") && !slices.Contains(classes(n), "s-no_data") {
					t.Errorf("%s, fresh: <%s class=%q> is already muted", name, n.Data, classes(n))
				}
			}
			// History keeps its colour: the bars, and what people posted.
			for _, n := range append(findAll(p.doc, byClass("bar")), findAll(p.doc, byClass("swatch"))...) {
				fb, _ := fresh.cascaded(n, "background")
				ab, _ := aged.cascaded(n, "background")
				if fb != ab {
					t.Errorf("%s: a bar's colour changes as the page ages (%s to %s)", name, fb, ab)
				}
			}
			for _, n := range append(append(findAll(p.doc, byClass("uword")), findAll(p.doc, byClass("i-major"))...), findAll(p.doc, func(n *html.Node) bool {
				return slices.Contains(classes(n), "tone") && slices.Contains(classes(n), "s-maintenance")
			})...) {
				if col(fresh, n) != col(aged, n) {
					t.Errorf("%s: posted <%s class=%q> changes colour as the page ages", name, n.Data, classes(n))
				}
			}
		}
	}
}

// unavailableDoc has everything a frozen page must not repeat as current:
// every state, an override, a since, an open incident, a window in
// progress and one scheduled.
func unavailableDoc() Document {
	d := contrastDoc()
	d.Components = append(d.Components, Component{Name: "Search API", State: StateDegraded, Overridden: true, Since: ptr(at("2026-11-25T12:00:00Z")), Days: days("2026-11-25", 3, 1, nil)})
	return d
}

// TestUnavailablePage: RenderUnavailable shows "Status unavailable" with
// the time of the last update and a reload link from the start; every
// component reads "No data" with its history labelled as history; posted
// incidents and maintenance stay, as of then; and nothing on it is a state,
// a "since" or a time relative to now from the input.
func TestUnavailablePage(t *testing.T) {
	d := unavailableDoc()
	page, err := RenderUnavailable(d)
	if err != nil {
		t.Fatal(err)
	}
	s := string(page)
	for _, want := range []string{
		`<h2 id="overall-h">Status unavailable</h2>`,
		`<p class="detail">Last updated <time datetime="2026-11-25T13:05:00Z">Nov 25, 1:05 PM UTC</time>. Nothing newer has reached this page, so it can't say whether systems are up now.</p>`,
		`<p class="reload"><a href="">Reload</a> to check for a newer update.</p>`,
		`The bars and uptime below are history up to the last update`,
		`The incidents and maintenance below are as of the last update`,
		`id="incident-inc-2"`, `Started Nov 25, 1:02 PM UTC, open at the last update`,
		`id="maintenance-m-3"`, `In progress at the last update`,
		`id="maintenance-m-2"`, `(1 hour)`,
		`Open incidents at the last update`,
		`<span class="uptime">99.94% uptime</span>`,
		`<link rel="alternate" type="application/json"`, `href="status.json"`, `href="feed.atom"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the unavailable page lacks %s", want)
		}
	}
	for _, bad := range []string{
		"Operational", "Degraded", "Outage", "Under maintenance", "Partial outage", "Major outage", "All systems",
		"Set by our team", "Detected automatically", " since ", "Since ", "about ", "a few minutes",
		"starts in", "ends in", "Today", "days ago", "Last known", `class="stale"`, `class="known"`, "Current incidents",
	} {
		if strings.Contains(s, bad) {
			t.Errorf("the unavailable page says %q, which it cannot know is still true", bad)
		}
	}
	if n := strings.Count(s, `<span>No data</span>`); n != len(d.Components) {
		t.Errorf("%d components read No data, want all %d", n, len(d.Components))
	}
	again, _ := RenderUnavailable(d)
	if string(again) != s {
		t.Error("RenderUnavailable is not pure")
	}
	d.Schema = "x"
	if _, err := RenderUnavailable(d); err == nil {
		t.Error("RenderUnavailable accepted an invalid document")
	}
}

// TestUnavailablePageDesign: the unavailable page meets the same contrast,
// CSP, no-branding and phone-width rules as index.html, in every theme.
func TestUnavailablePageDesign(t *testing.T) {
	for _, theme := range Themes {
		for _, accent := range []string{"", "#ffff00"} {
			d := unavailableDoc()
			d.Page.Theme, d.Page.AccentColor = theme, accent
			page, err := RenderUnavailable(d)
			if err != nil {
				t.Fatal(err)
			}
			p := parsePage(t, page)
			for _, m := range modes {
				t.Run(fmt.Sprintf("%s/%s/%s", theme, accent, m.name), func(t *testing.T) {
					checkContrast(t, p.as(t, m.scheme, m.print, "hover", "focus-visible"), p.doc, lowest{})
				})
			}
			sum := sha256.Sum256([]byte(p.style))
			if !strings.Contains(stdhtml.UnescapeString(string(page)), "style-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
				t.Error("the unavailable page's CSP does not admit its style")
			}
			if strings.Contains(strings.ToLower(string(page)), "reliant") || strings.Contains(string(page), "style=") {
				t.Error("the unavailable page carries Reliant branding or a style attribute")
			}
			bars := findAll(p.doc, byClass("bars"))
			for w := 320; w <= 1280; w += 16 {
				css := p.at(t, float64(w))
				gap, _ := css.cascaded(bars[0], "gap")
				minW, _ := css.cascaded(findAll(bars[0], byClass("bar"))[0], "min-width")
				if need := MaxDays*length(t, minW) + (MaxDays-1)*length(t, gap); need > css.contentWidth(bars[0]) {
					t.Fatalf("at %dpx the bars need %.0fpx", w, need)
				}
			}
		}
	}
}

// TestBarsReadWithoutColour: a bar below 99.9% has a notch cut from its
// top, deeper below 99%, and the legend's swatches are drawn by the same
// rules, so the legend explains the shapes as well as the colours.
func TestBarsReadWithoutColour(t *testing.T) {
	out, err := Render(contrastDoc())
	if err != nil {
		t.Fatal(err)
	}
	p := parsePage(t, out.Index)
	css := p.at(t, 1280)
	shape := map[string]string{}
	for _, class := range []string{"b-ok", "b-warn", "b-bad", "b-none"} {
		bars := findAll(p.doc, func(n *html.Node) bool {
			return slices.Contains(classes(n), "bar") && slices.Contains(classes(n), class)
		})
		swatches := findAll(p.doc, func(n *html.Node) bool {
			return slices.Contains(classes(n), "swatch") && slices.Contains(classes(n), class) && !slices.Contains(classes(n), "b-maint")
		})
		if len(bars) == 0 || len(swatches) != 1 {
			t.Fatalf("%s: %d bars and %d legend swatches, want some and one", class, len(bars), len(swatches))
		}
		b, _ := css.cascaded(bars[0], "clip-path")
		s, _ := css.cascaded(swatches[0], "clip-path")
		if b != s {
			t.Errorf("%s: bar clip-path %q, its legend swatch %q", class, b, s)
		}
		shape[class] = b
	}
	if shape["b-ok"] != "" || shape["b-none"] != "" {
		t.Errorf("a full or empty day is notched: %q", shape)
	}
	if shape["b-warn"] == "" || shape["b-bad"] == "" || shape["b-warn"] == shape["b-bad"] {
		t.Errorf("below 99.9%% and below 99%% must each have their own notch: %q", shape)
	}
	if !strings.Contains(string(out.Index), `<span class="sr">Nov 20: 95.83% available</span>`) {
		t.Error("a bar's day is not readable as text")
	}
	for _, class := range []string{"bar", "swatch"} {
		el := findAll(p.doc, byClass(class))[0]
		if v, _ := p.as(t, "light", true).cascaded(el, "print-color-adjust"); v != "exact" {
			t.Errorf(".%s loses its colour in print (print-color-adjust %q)", class, v)
		}
	}
}

// TestSectionOrder: the page reads as the status site does, with CSS or
// without: banner, components and their legend, maintenance in progress,
// current incidents, scheduled maintenance, past incidents, recent
// maintenance.
func TestSectionOrder(t *testing.T) {
	out, err := Render(contrastDoc())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range regexp.MustCompile(`<h2 id="([a-z-]+)"|class="(legend)"`).FindAllStringSubmatch(string(out.Index), -1) {
		got = append(got, m[1]+m[2])
	}
	want := []string{"overall-h", "components-h", "legend", "in-progress-h", "current-h", "scheduled-h", "history-h", "completed-h"}
	if !slices.Equal(got, want) {
		t.Errorf("sections in order %v, want %v", got, want)
	}
	m, err := Render(minimalDoc())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"No incidents reported.", "No recent incidents."} {
		if !strings.Contains(string(m.Index), want) {
			t.Errorf("a calm page does not say %q", want)
		}
	}
	for _, absent := range []string{"in-progress-h", "scheduled-h", "completed-h"} {
		if strings.Contains(string(m.Index), absent) {
			t.Errorf("a page with no maintenance has section %s", absent)
		}
	}
}

// TestBannerDetail: the banner says what is going on and links to it, as
// the notices now sit below the components.
func TestBannerDetail(t *testing.T) {
	out, err := Render(contrastDoc())
	if err != nil {
		t.Fatal(err)
	}
	page := string(out.Index)
	want := `<p class="detail"><a href="#incident-inc-2">2 incidents</a> and <a href="#maintenance-m-3">maintenance on Billing</a> in progress, below. No current data for Search.</p>`
	if !strings.Contains(page, want) {
		t.Errorf("banner detail is not\n%s\nin\n%s", want, regexp.MustCompile(`<p class="detail">.*</p>`).FindString(page))
	}
	for _, id := range []string{`id="incident-inc-2"`, `id="maintenance-m-3"`} {
		if !strings.Contains(page, id) {
			t.Errorf("the banner links to %s, which the page does not have", id)
		}
	}
	if !strings.Contains(page, `<p class="asof">As of <time datetime="2026-11-25T13:05:00Z">Nov 25, 1:05 PM UTC</time><span class="again">`) {
		t.Error("the banner does not say when it was true")
	}
	calm, err := Render(minimalDoc())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(calm.Index), `class="detail"`) {
		t.Error("a calm page's banner has a detail line")
	}
}

// TestMeasuredProblems: a degraded or out component gets a card under the
// current incidents, saying who set its state and, only when the document
// says, since when; it is shown even when a posted incident covers it, as
// on the status site.
func TestMeasuredProblems(t *testing.T) {
	d := fullDoc()
	out, err := Render(d)
	if err != nil {
		t.Fatal(err)
	}
	page := string(out.Index)
	for _, want := range []string{
		`<h3>API: <span class="tone s-outage">`,
		`Detected automatically by our monitors · since <time datetime="2026-11-25T12:50:00Z">Nov 25, 12:50 PM UTC</time> (about 15 minutes)</p>`,
		`<h3>Checkout: <span class="tone s-degraded">`,
		`>Status set by our team</span></p>`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("index.html lacks %s", want)
		}
	}
	if strings.Count(page, " · since ") != 1 {
		t.Errorf("want exactly one since: Checkout has none, so none is invented")
	}
	if strings.Contains(page, "<h3>Search:") || strings.Contains(page, "<h3>Website:") {
		t.Error("an operational or no-data component has a problem card")
	}
}

func TestTimes(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "a few minutes", 4 * time.Minute: "a few minutes", 8 * time.Minute: "about 10 minutes", 22 * time.Minute: "about 20 minutes",
		23 * time.Minute: "about 25 minutes", 57 * time.Minute: "about 55 minutes", 59 * time.Minute: "about 1 hour", 89 * time.Minute: "about 1 hour",
		91 * time.Minute: "about 2 hours", 47 * time.Hour: "about 47 hours", 49 * time.Hour: "about 2 days", 37 * time.Hour: "about 37 hours",
	} {
		if got := about(d); got != want {
			t.Errorf("about(%v) = %q, want %q", d, got, want)
		}
	}
	for d, want := range map[time.Duration]string{
		30 * time.Second: "1 minute", 45 * time.Minute: "45 minutes", time.Hour: "1 hour", 90 * time.Minute: "1 hour 30 minutes",
		24 * time.Hour: "1 day", 52 * time.Hour: "2 days 4 hours",
	} {
		if got := windowLength(d); got != want {
			t.Errorf("windowLength(%v) = %q, want %q", d, got, want)
		}
	}
	c := newClock(at("2026-12-22T20:41:00Z"))
	for _, tc := range []struct{ got, want string }{
		{c.at(at("2026-12-22T20:41:00Z")), "Dec 22, 8:41 PM UTC"},
		{c.at(at("2025-12-31T23:59:00-01:00")), "Jan 1, 12:59 AM UTC"},
		{c.at(at("2025-12-31T09:05:00Z")), "Dec 31, 2025, 9:05 AM UTC"},
		{c.window(at("2026-12-22T20:11:00Z"), at("2026-12-22T21:41:00Z")), "Dec 22, 8:11 – 9:41 PM UTC"},
		{c.window(at("2026-12-22T11:00:00Z"), at("2026-12-22T13:00:00Z")), "Dec 22, 11:00 AM – 1:00 PM UTC"},
		{c.window(at("2026-12-22T23:00:00Z"), at("2026-12-23T01:00:00Z")), "Dec 22, 11:00 PM – Dec 23, 1:00 AM UTC"},
	} {
		if tc.got != tc.want {
			t.Errorf("got %q, want %q", tc.got, tc.want)
		}
	}
}

// TestHead: description, canonical address and icon, each only when the
// page has what it needs.
func TestHead(t *testing.T) {
	out, err := Render(fullDoc())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<meta name="description" content="Acme status: the current state`,
		`<link rel="canonical" href="https://status.acme.test/">`,
		`<link rel="icon" href="https://acme.test/logo.svg">`,
	} {
		if !strings.Contains(string(out.Index), want) {
			t.Errorf("head lacks %s", want)
		}
	}
	m, err := Render(minimalDoc())
	if err != nil {
		t.Fatal(err)
	}
	for _, absent := range []string{`rel="canonical"`, `rel="icon"`, `class="logo"`} {
		if strings.Contains(string(m.Index), absent) {
			t.Errorf("a page without a URL or logo has %s", absent)
		}
	}
}

// TestUptimeFigure: a component's figure is the document's probe-weighted
// availability when it has one, labelled uptime, else the mean of its days,
// labelled as that mean; both round down.
func TestUptimeFigure(t *testing.T) {
	d := minimalDoc()
	d.Components[0].Days = days("2026-11-25", 3, 1, map[string]*float64{"2026-11-25": avail(0.95)})
	for _, tc := range []struct {
		availability *float64
		want         string
	}{
		{nil, `<span class="uptime">98.33% average daily uptime</span>`},
		{avail(0.99999), `<span class="uptime">99.99% uptime</span>`},
		{avail(1), `<span class="uptime">100% uptime</span>`},
	} {
		d.Components[0].Availability = tc.availability
		out, err := Render(d)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out.Index), tc.want) {
			t.Errorf("availability %v: want %s", tc.availability, tc.want)
		}
	}
}
