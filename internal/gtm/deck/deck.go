// Copyright (c) 2026 Reliant Labs

// Package deck turns a GTM DECK item's markdown into a self-contained HTML
// slide deck (research/gtm/phase4/design-repo-free-gtm.md §2.5, G5): arrow
// keys and buttons to move, a slide counter, speaker notes on N, and a print
// stylesheet that puts one slide on each page, so the browser's own "Save as
// PDF" is the deck's PDF (there is no server PDF yet: decision D7).
//
// The format (what a person or the deck-writer workflow writes):
//
//   - Slides are separated by a line that is exactly "---" (outside a fenced
//     code block). Empty slides are dropped.
//   - In a slide, a line "Note:" starts its speaker notes: everything after it
//     to the slide's end. Notes are shown only on N, never printed.
//   - A line starting "Source:" or "Sources:" is the slide's footnote: where
//     its numbers come from. Every such line is kept, in order, under the
//     slide.
//   - Everything else is CommonMark with GitHub tables.
//
// The output is safe to show anywhere, including to someone outside the org:
// raw HTML in the markdown is dropped, a link keeps only an http, https or
// mailto address, an image only an https or data:image address, every text is
// escaped, and the page carries its own Content-Security-Policy allowing no
// script but the deck's own (by hash), no connections and no frames. Render
// it in a sandboxed frame (allow-scripts, no allow-same-origin) or serve it
// from an origin that holds no session.
//
// Render is the one renderer: the item drawer's preview (GtmService
// RenderDeck) uses it, and a share-link page for a deck should too.
package deck

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// RenderVersion names this renderer's output format; bump it when what
// Render emits for any deck changes.
const RenderVersion = "gtm-deck-v1"

// MaxSlides caps a deck; a longer one is refused.
const MaxSlides = 100

// ErrNotRenderable is markdown that cannot be a deck: not valid UTF-8, no
// slide with content, or more than MaxSlides slides.
var ErrNotRenderable = errors.New("the deck cannot be rendered")

// Slide is one slide of a deck, as written.
type Slide struct {
	// BodyMD is the slide's markdown, without its notes and sources.
	BodyMD string
	// Notes is the speaker notes' markdown ("" for none).
	Notes string
	// Sources are the slide's footnote lines, without their "Source:" label.
	Sources []string
}

// Options change what Render includes.
type Options struct {
	// OmitNotes leaves the speaker notes out of the page entirely (not just
	// hidden): for a deck shown to someone outside the org.
	OmitNotes bool
}

// Page is a rendered deck.
type Page struct {
	// HTML is a complete HTML document.
	HTML string
	// Slides is how many slides it has.
	Slides int
}

// Parse splits md into its slides. It never fails: an empty deck is no
// slides.
func Parse(md string) []Slide {
	md = strings.ReplaceAll(md, "\r\n", "\n")
	var (
		slides  []Slide
		body    []string
		notes   []string
		sources []string
		inNotes bool
		fence   string
	)
	flush := func() {
		s := Slide{BodyMD: strings.TrimSpace(strings.Join(body, "\n")), Notes: strings.TrimSpace(strings.Join(notes, "\n")), Sources: sources}
		if s.BodyMD != "" || s.Notes != "" || len(s.Sources) > 0 {
			slides = append(slides, s)
		}
		body, notes, sources, inNotes = nil, nil, nil, false
	}
	for _, line := range strings.Split(md, "\n") {
		trimmed := strings.TrimSpace(line)
		// CommonMark fences may be indented by up to three spaces. Keep
		// the entire opening run: a shorter run is content, not a close.
		fenceLine := strings.TrimLeft(line, " ")
		run := 0
		if len(line)-len(fenceLine) <= 3 && len(fenceLine) > 0 && (fenceLine[0] == '`' || fenceLine[0] == '~') {
			for run < len(fenceLine) && fenceLine[run] == fenceLine[0] {
				run++
			}
		}
		if fence != "" {
			if run >= len(fence) && fenceLine[0] == fence[0] && strings.Trim(fenceLine[run:], " \t") == "" {
				fence = ""
			}
		} else if run >= 3 && (fenceLine[0] != '`' || !strings.Contains(fenceLine[run:], "`")) {
			fence = fenceLine[:run]
		} else {
			switch {
			case trimmed == "---" && line == trimmed:
				flush()
				continue
			case !inNotes && (trimmed == "Note:" || strings.HasPrefix(trimmed, "Note: ") || trimmed == "Notes:" || strings.HasPrefix(trimmed, "Notes: ")):
				inNotes = true
				rest := strings.TrimSpace(trimmed[strings.Index(trimmed, ":")+1:])
				if rest != "" {
					notes = append(notes, rest)
				}
				continue
			case !inNotes && (strings.HasPrefix(trimmed, "Source:") || strings.HasPrefix(trimmed, "Sources:")):
				if src := strings.TrimSpace(trimmed[strings.Index(trimmed, ":")+1:]); src != "" {
					sources = append(sources, src)
				}
				continue
			}
		}
		if inNotes {
			notes = append(notes, line)
		} else {
			body = append(body, line)
		}
	}
	flush()
	return slides
}

// Render renders md as a deck titled title (the browser tab's title; the
// first slide is the title slide as written). It is pure and deterministic.
func Render(title, md string, opts Options) (Page, error) {
	if !utf8.ValidString(md) || !utf8.ValidString(title) {
		return Page{}, fmt.Errorf("%w: it is not valid UTF-8", ErrNotRenderable)
	}
	slides := Parse(md)
	switch {
	case len(slides) == 0:
		return Page{}, fmt.Errorf("%w: it has no slides", ErrNotRenderable)
	case len(slides) > MaxSlides:
		return Page{}, fmt.Errorf("%w: it has %d slides; at most %d", ErrNotRenderable, len(slides), MaxSlides)
	}
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<meta http-equiv=\"Content-Security-Policy\" content=\"" + csp + "\">\n")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">\n<meta name=\"robots\" content=\"noindex\">\n")
	b.WriteString("<meta name=\"generator\" content=\"" + RenderVersion + "\">\n")
	// Links open in a new tab, never inside the deck's frame.
	b.WriteString("<base target=\"_blank\">\n")
	b.WriteString("<title>" + html.EscapeString(strings.TrimSpace(title)) + "</title>\n")
	b.WriteString("<style>" + style + "</style>\n</head>\n<body>\n<main class=\"deck\" aria-roledescription=\"slide deck\">\n")
	for i, s := range slides {
		fmt.Fprintf(&b, "<section class=\"slide\" id=\"slide-%d\" aria-roledescription=\"slide\" aria-label=\"%d of %d\"%s>\n", i+1, i+1, len(slides), hiddenUnless(i == 0))
		b.WriteString("<div class=\"content\">\n")
		b.WriteString(markdown(s.BodyMD))
		b.WriteString("</div>\n")
		if len(s.Sources) > 0 {
			b.WriteString("<footer class=\"sources\">")
			for j, src := range s.Sources {
				if j > 0 {
					b.WriteString("<br>")
				}
				b.WriteString(inline(src))
			}
			b.WriteString("</footer>\n")
		}
		fmt.Fprintf(&b, "<div class=\"number\" aria-hidden=\"true\">%d / %d</div>\n", i+1, len(slides))
		if s.Notes != "" && !opts.OmitNotes {
			b.WriteString("<aside class=\"notes\" aria-label=\"Speaker notes\">\n")
			b.WriteString(markdown(s.Notes))
			b.WriteString("</aside>\n")
		}
		b.WriteString("</section>\n")
	}
	b.WriteString("</main>\n")
	b.WriteString(`<nav class="controls" aria-label="Deck controls">` +
		`<button type="button" data-go="-1" aria-label="Previous slide">&#8592;</button>` +
		`<span class="counter" aria-live="polite">1 / ` + fmt.Sprint(len(slides)) + `</span>` +
		`<button type="button" data-go="1" aria-label="Next slide">&#8594;</button>` +
		notesButton(opts) +
		`<button type="button" data-print>Print or save as PDF (P)</button>` +
		"</nav>\n")
	b.WriteString("<script>" + script + "</script>\n</body>\n</html>\n")
	return Page{HTML: b.String(), Slides: len(slides)}, nil
}

func notesButton(opts Options) string {
	if opts.OmitNotes {
		return ""
	}
	return `<button type="button" data-notes aria-pressed="false">Notes (N)</button>`
}

func hiddenUnless(shown bool) string {
	if shown {
		return ""
	}
	return " hidden"
}

// md is CommonMark with GitHub tables and no raw HTML (goldmark drops it
// unless WithUnsafe), with every link and image address checked.
var md = goldmark.New(
	goldmark.WithExtensions(extension.NewTable(extension.WithTableCellAlignMethod(extension.TableCellAlignAttribute)), extension.Strikethrough),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(safeURLs{}, 100))),
)

func markdown(src string) string {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return "<p>" + html.EscapeString(src) + "</p>\n"
	}
	return buf.String()
}

// inline renders one line of markdown without its paragraph.
func inline(src string) string {
	out := strings.TrimSpace(markdown(src))
	out = strings.TrimPrefix(out, "<p>")
	return strings.TrimSuffix(out, "</p>")
}

// safeURLs keeps a link only for an http, https or mailto address with no
// user info, and an image only for an https or data:image address; anything
// else becomes its text.
type safeURLs struct{}

func (safeURLs) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	var unsafe []ast.Node
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Link:
			if !safeLink(string(v.Destination)) {
				unsafe = append(unsafe, n)
			}
		case *ast.AutoLink:
			if !safeLink(string(v.URL(reader.Source()))) {
				unsafe = append(unsafe, n)
			}
		case *ast.Image:
			if !safeImage(string(v.Destination)) {
				unsafe = append(unsafe, n)
			}
		}
		return ast.WalkContinue, nil
	})
	for _, n := range unsafe {
		parent := n.Parent()
		if parent == nil {
			continue
		}
		if al, ok := n.(*ast.AutoLink); ok {
			parent.ReplaceChild(parent, n, ast.NewString(al.Label(reader.Source())))
			continue
		}
		for c := n.FirstChild(); c != nil; {
			next := c.NextSibling()
			parent.InsertBefore(parent, n, c)
			c = next
		}
		parent.RemoveChild(parent, n)
	}
}

func safeLink(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}

func safeImage(raw string) bool {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	for _, p := range []string{"data:image/png;", "data:image/jpeg;", "data:image/gif;", "data:image/webp;"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && strings.EqualFold(u.Scheme, "https") && u.Host != ""
}

// csp allows the deck's own script (by hash), inline styles, and https or
// data: images; nothing else loads, connects, frames or submits.
var csp = "default-src 'none'; script-src '" + scriptHash() + "'; style-src 'unsafe-inline'; img-src https: data:; form-action 'none'"

func scriptHash() string {
	sum := sha256.Sum256([]byte(script))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// ScriptHash is the CSP source of the deck's one script, for a server that
// sends the page's Content-Security-Policy as a header.
func ScriptHash() string { return scriptHash() }

const style = `
*,*::before,*::after{box-sizing:border-box}
html,body{margin:0;height:100%;background:#0b0b10;color:#16161d;font-family:system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
.deck{display:flex;align-items:center;justify-content:center;height:100%}
.slide{position:relative;display:flex;flex-direction:column;width:min(100vw,177.78vh);aspect-ratio:16/9;max-height:100vh;background:#fff;padding:5% 6% 7%;font-size:calc(min(100vw,177.78vh)/48);line-height:1.4;overflow:hidden}
.slide[hidden]{display:none}
.content{flex:1;min-height:0;overflow:hidden}
.content>:first-child{margin-top:0}
h1{font-size:2.4em;line-height:1.1;margin:0 0 .5em;letter-spacing:-.01em}
h2{font-size:1.7em;line-height:1.15;margin:0 0 .6em}
h3{font-size:1.25em;margin:.8em 0 .4em}
p,li{margin:.35em 0}
ul,ol{padding-left:1.2em}
a{color:#0a5cc2}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.85em;background:#f1f1f4;padding:.1em .3em;border-radius:.2em}
pre{background:#f1f1f4;padding:.6em .8em;border-radius:.3em;overflow:hidden;font-size:.8em}
pre code{background:none;padding:0}
blockquote{margin:.5em 0;padding-left:.8em;border-left:.2em solid #c9c9d2;color:#44444f}
table{border-collapse:collapse;font-size:.8em;margin:.5em 0}
th,td{border-bottom:1px solid #dcdce3;padding:.3em .6em;text-align:left;vertical-align:top}
th{font-weight:600}
img{max-width:100%;max-height:60vh;object-fit:contain}
.sources{position:absolute;left:6%;right:14%;bottom:3%;font-size:.55em;color:#5c5c68;line-height:1.3}
.number{position:absolute;right:4%;bottom:3%;font-size:.55em;color:#8a8a96;font-variant-numeric:tabular-nums}
.notes{display:none}
body.show-notes .notes{display:block;position:fixed;left:0;right:0;bottom:3.2rem;max-height:30vh;overflow:auto;background:#1c1c24;color:#ececf1;font-size:15px;padding:.75rem 1rem;border-top:1px solid #333}
.controls{position:fixed;left:50%;bottom:.5rem;transform:translateX(-50%);display:flex;gap:.4rem;align-items:center;background:rgba(20,20,28,.85);color:#ececf1;padding:.3rem .5rem;border-radius:.5rem;font-size:13px}
.controls button{font:inherit;color:inherit;background:transparent;border:1px solid #4a4a58;border-radius:.35rem;padding:.2rem .55rem;cursor:pointer}
.controls button:focus-visible{outline:2px solid #0d8cff;outline-offset:2px}
.counter{min-width:4.5em;text-align:center;font-variant-numeric:tabular-nums}
@media print{
  @page{size:13.333in 7.5in;margin:0}
  html,body{background:#fff;height:auto}
  .deck{display:block;height:auto}
  .slide,.slide[hidden]{display:flex;width:13.333in;height:7.5in;max-height:none;aspect-ratio:auto;font-size:20pt;break-after:page;page-break-after:always}
  .slide:last-child{break-after:auto;page-break-after:auto}
  .controls,.notes,body.show-notes .notes{display:none}
  a{color:inherit;text-decoration:none}
}
`

// script moves between slides (arrows, PageUp/PageDown, space, Home, End,
// the buttons, the URL's #n), toggles the notes (N) and prints (P). It reads
// and writes nothing but the page's own elements and location hash.
const script = `(function(){var s=Array.prototype.slice.call(document.querySelectorAll(".slide")),c=document.querySelector(".counter"),nb=document.querySelector("[data-notes]"),i=0;function show(n){n=Math.max(0,Math.min(s.length-1,n));s[i].hidden=true;i=n;s[i].hidden=false;c.textContent=(i+1)+" / "+s.length;try{history.replaceState(null,"","#"+(i+1))}catch(e){}}function notes(){if(!nb)return;var on=document.body.classList.toggle("show-notes");nb.setAttribute("aria-pressed",on?"true":"false")}var h=parseInt((location.hash||"").slice(1),10);if(h>1)show(h-1);document.addEventListener("keydown",function(e){if(e.altKey||e.ctrlKey||e.metaKey)return;var k=e.key;if(k==="ArrowRight"||k==="ArrowDown"||k==="PageDown"||k===" "){show(i+1);e.preventDefault()}else if(k==="ArrowLeft"||k==="ArrowUp"||k==="PageUp"){show(i-1);e.preventDefault()}else if(k==="Home"){show(0);e.preventDefault()}else if(k==="End"){show(s.length-1);e.preventDefault()}else if(k==="n"||k==="N"){notes()}else if(k==="p"||k==="P"){window.print()}});document.querySelectorAll("[data-go]").forEach(function(b){b.addEventListener("click",function(){show(i+parseInt(b.getAttribute("data-go"),10))})});if(nb)nb.addEventListener("click",notes);document.querySelector("[data-print]").addEventListener("click",function(){window.print()})})();`
