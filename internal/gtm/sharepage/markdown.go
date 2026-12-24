// Copyright (c) 2026 Reliant Labs

package sharepage

import (
	"bytes"
	"errors"
	"fmt"
	"html"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"github.com/reliant-labs/reliant/internal/gtm/email"
)

// errNotRenderable is an item whose markdown cannot be shown.
var errNotRenderable = errors.New("sharepage: the item cannot be rendered")

const (
	// maxDepth bounds how deeply blocks and inlines nest.
	maxDepth = 32
	// maxTableCells bounds the cells a body's tables can make. The parser
	// pads every row to its header's width, so a wide header over many
	// short rows would otherwise make far more cells than the body has
	// bytes. A body past it is read without tables.
	maxTableCells = 50_000
)

// markdownParser reads CommonMark and tables, plainParser CommonMark alone.
var (
	markdownParser = goldmark.New(goldmark.WithExtensions(extension.Table)).Parser()
	plainParser    = goldmark.DefaultParser()
)

// linkRel is every link's rel: the page's reader learns nothing of us, and
// the page vouches for nothing it links to.
const linkRel = "noopener noreferrer nofollow"

// renderMarkdown is an item's body as its page serves it: CommonMark and
// tables, walked over a closed set of elements. The text may quote anyone,
// so nothing in it can put markup, script or style on the page:
//
//   - every character of text is escaped, and raw HTML (inline or block) is
//     shown as the literal text it is;
//   - the elements are p, br, h2 to h6, strong, em, code, pre, ul, ol, li,
//     blockquote, hr, a, a table's, and the div, section and span the
//     report parts use (report.go). Every attribute is written here; the
//     only ones holding the item's text are a's href and a table's labels;
//   - headings nest under the page's h1 with no level skipped, whatever
//     levels the body uses, and a first heading that repeats title is left
//     out, since the page's h1 already says it;
//   - a link keeps an address email.SafeURL allows (http, https, mailto);
//     any other goes out as its text. An image goes out as its alt text.
//
// A body with no heading, table or link renders as email.RenderBody does.
//
// letterhead asks for the Reliant letterhead, which a body gets only when it
// says Reliant Labs prepared it; its "For" line then moves up there.
func renderMarkdown(md, title string, letterhead bool) (rendering, error) {
	r, doc, err := parseMarkdown(md)
	if err != nil {
		return rendering{}, err
	}
	if h, ok := doc.FirstChild().(*ast.Heading); ok && h.Level == 1 && h.NextSibling() != nil && sameText(r.plain(h), title) {
		doc.RemoveChild(doc, h)
	}
	var out rendering
	if by, _ := r.field(doc, "Prepared by"); letterhead && strings.HasPrefix(by, "Reliant Labs") {
		out.Letterhead = true
		var line []ast.Node
		out.For, line = r.field(doc, "For")
		for _, n := range line {
			n.Parent().RemoveChild(n.Parent(), n)
		}
	}
	if out.HTML, err = r.document(doc); err != nil {
		return rendering{}, err
	}
	if strings.TrimSpace(out.HTML) == "" {
		return rendering{}, fmt.Errorf("%w: it has no text", errNotRenderable)
	}
	out.Wide = r.graded
	return out, nil
}

// parseMarkdown reads md, and is the renderer over it.
func parseMarkdown(md string) (*renderer, ast.Node, error) {
	if !utf8.ValidString(md) {
		return nil, nil, fmt.Errorf("%w: it is not valid UTF-8", errNotRenderable)
	}
	src := []byte(strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n"))
	p := plainParser
	if tablesFit(src) {
		p = markdownParser
	}
	return &renderer{src: src}, p.Parse(text.NewReader(src)), nil
}

// tablesFit reports whether src's tables stay under maxTableCells, by an
// upper bound: its widest line's columns on every line.
func tablesFit(src []byte) bool {
	lines, columns := 0, 0
	for _, line := range bytes.Split(src, []byte("\n")) {
		lines++
		columns = max(columns, bytes.Count(line, []byte("|"))+1)
	}
	return lines*columns <= maxTableCells
}

func sameText(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

type renderer struct {
	src []byte
	// levels are the body's own levels of the headings the current one
	// nests under, itself included.
	levels []int
	// graded is whether a table of results was written (gradedTable).
	graded bool
}

func esc(s string) string { return html.EscapeString(s) }

func tooDeep() error { return fmt.Errorf("%w: it is nested too deeply", errNotRenderable) }

func unsupported(n ast.Node) error {
	return fmt.Errorf("%w: it uses markdown the page does not support (%s)", errNotRenderable, n.Kind())
}

// children renders parent's block children, one a line.
func (r *renderer) children(parent ast.Node, depth int) (string, error) {
	if depth > maxDepth {
		return "", tooDeep()
	}
	var out []string
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		h, err := r.block(c, depth+1)
		if err != nil {
			return "", err
		}
		if h != "" {
			out = append(out, h)
		}
	}
	return strings.Join(out, "\n"), nil
}

func (r *renderer) block(n ast.Node, depth int) (string, error) {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		h, err := r.inlines(n, depth)
		if err != nil {
			return "", err
		}
		h = strings.TrimSuffix(h, "<br>\n")
		if _, ok := n.(*ast.TextBlock); ok || strings.TrimSpace(h) == "" {
			return h, nil
		}
		return "<p>" + h + "</p>", nil
	case *ast.Heading:
		h, err := r.inlines(n, depth)
		if err != nil {
			return "", err
		}
		h = strings.TrimSuffix(h, "<br>\n")
		if strings.TrimSpace(h) == "" {
			return "", nil
		}
		tag := "h" + strconv.Itoa(r.headingLevel(n.Level))
		return "<" + tag + ">" + h + "</" + tag + ">", nil
	case *ast.Blockquote:
		h, err := r.children(n, depth)
		if err != nil || h == "" {
			return "", err
		}
		return "<blockquote>\n" + h + "\n</blockquote>", nil
	case *ast.List:
		return r.list(n, depth)
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		code := strings.TrimRight(r.lines(n.Lines()), "\n")
		if code == "" {
			return "", nil
		}
		return "<pre><code>" + esc(code) + "</code></pre>", nil
	case *ast.HTMLBlock:
		raw := r.lines(n.Lines())
		if n.HasClosure() {
			raw += string(n.ClosureLine.Value(r.src))
		}
		raw = strings.TrimRight(raw, "\n")
		return "<p>" + strings.ReplaceAll(esc(raw), "\n", "<br>\n") + "</p>", nil
	case *ast.ThematicBreak:
		return "<hr>", nil
	case *ast.LinkReferenceDefinition:
		// Where a [text][ref] points: shown only through its links.
		return "", nil
	case *extast.Table:
		return r.table(n, depth)
	}
	return "", unsupported(n)
}

// headingLevel is the page's level for a heading the body puts at level:
// one under the heading it nests in, from h2.
func (r *renderer) headingLevel(level int) int {
	for len(r.levels) > 0 && r.levels[len(r.levels)-1] >= level {
		r.levels = r.levels[:len(r.levels)-1]
	}
	r.levels = append(r.levels, level)
	return min(len(r.levels)+1, 6)
}

func (r *renderer) lines(segs *text.Segments) string {
	var b strings.Builder
	for i := 0; i < segs.Len(); i++ {
		seg := segs.At(i)
		b.Write(seg.Value(r.src))
	}
	return b.String()
}

func (r *renderer) list(l *ast.List, depth int) (string, error) {
	tag := "ul"
	if l.IsOrdered() {
		tag = "ol"
	}
	open := "<" + tag + ">"
	if l.IsOrdered() && l.Start != 1 {
		open = `<ol start="` + strconv.Itoa(l.Start) + `">`
	}
	var items []string
	for item := l.FirstChild(); item != nil; item = item.NextSibling() {
		h, err := r.children(item, depth)
		if err != nil {
			return "", err
		}
		items = append(items, "<li>"+h+"</li>")
	}
	if len(items) == 0 {
		return "", nil
	}
	return open + "\n" + strings.Join(items, "\n") + "\n</" + tag + ">", nil
}

// table is t in a box that scrolls sideways when t is wider than the page.
// The box takes focus, so a keyboard can scroll it, and is named by its
// column headings.
func (r *renderer) table(t *extast.Table, depth int) (string, error) {
	if r.isGraded(t) {
		return r.gradedTable(t, depth)
	}
	var head string
	var rows, names []string
	for row := t.FirstChild(); row != nil; row = row.NextSibling() {
		_, header := row.(*extast.TableHeader)
		var cells strings.Builder
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			cell, ok := c.(*extast.TableCell)
			if !ok {
				return "", unsupported(c)
			}
			h, err := r.inlines(cell, depth+1)
			if err != nil {
				return "", err
			}
			name := strings.TrimSpace(r.plain(cell))
			if header && name != "" {
				names = append(names, name)
				cells.WriteString(`<th scope="col"` + alignClass(cell.Alignment) + ">" + h + "</th>")
				continue
			}
			cells.WriteString("<td" + alignClass(cell.Alignment) + ">" + h + "</td>")
		}
		if header {
			head = "<thead><tr>" + cells.String() + "</tr></thead>"
			continue
		}
		rows = append(rows, "<tr>"+cells.String()+"</tr>")
	}
	label := "Table"
	if len(names) > 0 {
		label += ": " + strings.Join(names, ", ")
	}
	out := `<div class="table" role="group" tabindex="0" aria-label="` + esc(label) + `"><table>` + "\n" + head
	if len(rows) > 0 {
		out += "\n<tbody>\n" + strings.Join(rows, "\n") + "\n</tbody>"
	}
	return out + "\n</table></div>", nil
}

// alignClass is a column's alignment as a class: the page's policy admits
// no style attribute.
func alignClass(a extast.Alignment) string {
	switch a {
	case extast.AlignRight:
		return ` class="right"`
	case extast.AlignCenter:
		return ` class="center"`
	default:
		return ""
	}
}

func (r *renderer) inlines(parent ast.Node, depth int) (string, error) {
	if depth > maxDepth {
		return "", tooDeep()
	}
	var b strings.Builder
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		h, err := r.inline(c, depth+1)
		if err != nil {
			return "", err
		}
		b.WriteString(h)
	}
	return b.String(), nil
}

func (r *renderer) inline(n ast.Node, depth int) (string, error) {
	switch n := n.(type) {
	case *ast.Text:
		h := esc(r.textOf(n))
		if n.HardLineBreak() || n.SoftLineBreak() {
			h += "<br>\n"
		}
		return h, nil
	case *ast.String:
		return esc(r.textOf(n)), nil
	case *ast.CodeSpan:
		return "<code>" + esc(r.plain(n)) + "</code>", nil
	case *ast.Emphasis:
		h, err := r.inlines(n, depth)
		if err != nil {
			return "", err
		}
		tag := "em"
		if n.Level >= 2 {
			tag = "strong"
		}
		return "<" + tag + ">" + h + "</" + tag + ">", nil
	case *ast.RawHTML:
		return esc(r.lines(n.Segments)), nil
	case *ast.Image:
		return esc(r.plain(n)), nil
	case *ast.Link:
		h, err := r.inlines(n, depth)
		if err != nil {
			return "", err
		}
		return link(string(util.URLEscape(n.Destination, true)), h), nil
	case *ast.AutoLink:
		dest := string(util.URLEscape(n.URL(r.src), false))
		if n.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(dest), "mailto:") {
			dest = "mailto:" + dest
		}
		return link(dest, esc(string(n.Label(r.src)))), nil
	}
	return "", unsupported(n)
}

// link is the anchor for dest around label (HTML), or label alone when dest
// is not an address a page may link to or label already holds a link.
func link(dest, label string) string {
	dest, ok := email.SafeURL(dest)
	if !ok || strings.Contains(label, "<a ") {
		return label
	}
	if strings.TrimSpace(label) == "" {
		label = esc(dest)
	}
	return `<a href="` + esc(dest) + `" rel="` + linkRel + `">` + label + "</a>"
}

// textOf is a text node's characters.
func (r *renderer) textOf(n ast.Node) string {
	switch n := n.(type) {
	case *ast.Text:
		value := n.Segment.Value(r.src)
		if n.IsRaw() {
			return string(value)
		}
		return email.ResolveText(value)
	case *ast.String:
		if n.IsCode() || n.IsRaw() {
			return string(n.Value)
		}
		return email.ResolveText(n.Value)
	}
	return ""
}

// plain is an inline subtree's text with no markup, on one line.
func (r *renderer) plain(parent ast.Node) string {
	var b strings.Builder
	r.writePlain(&b, parent, 0)
	return b.String()
}

func (r *renderer) writePlain(b *strings.Builder, parent ast.Node, depth int) {
	if depth > maxDepth {
		return
	}
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		r.writePlainNode(b, c, depth)
	}
}

func (r *renderer) writePlainNode(b *strings.Builder, n ast.Node, depth int) {
	switch n := n.(type) {
	case *ast.Text:
		s := r.textOf(n)
		if _, code := n.Parent().(*ast.CodeSpan); code {
			// A code span's text is literal: no escape or character
			// reference in it is resolved.
			s = string(n.Segment.Value(r.src))
		}
		b.WriteString(strings.ReplaceAll(s, "\n", " "))
		if n.HardLineBreak() || n.SoftLineBreak() {
			b.WriteString(" ")
		}
	case *ast.String:
		b.WriteString(r.textOf(n))
	case *ast.AutoLink:
		b.Write(n.Label(r.src))
	case *ast.RawHTML:
		b.WriteString(r.lines(n.Segments))
	default:
		r.writePlain(b, n, depth+1)
	}
}
