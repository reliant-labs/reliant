// Copyright (c) 2026 Reliant Labs

package email

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	htmlrenderer "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// RenderVersion names this renderer's output format. It is part of the
// delivery hash (deliveryHash), so a change to what RenderBody emits for any
// body, which must bump it, voids every card approved under the old one.
const RenderVersion = "gtm-render-v3"

// maxRenderDepth bounds how deeply blocks and inlines nest, so a body of ten
// thousand ">" cannot exhaust the stack.
const maxRenderDepth = 32

// ErrBodyNotRenderable is a body that cannot be turned into an email: it is
// not valid UTF-8, nests too deeply, or renders to nothing.
var ErrBodyNotRenderable = errors.New("the email body cannot be rendered")

// Rendered is an email body as it is sent: the two parts of a
// multipart/alternative message, both derived from the one approved markdown.
type Rendered struct {
	// HTML is the HTML part: a fragment of block elements, nothing else.
	HTML string
	// Text is the plain-text part, and what the approval card shows as the
	// body. A link is "text (url)".
	Text string
	// Dropped counts the links and images that went out as plain text: a link
	// whose scheme is not http, https or mailto (or whose address is unsafe
	// or label spans lines), and every image.
	Dropped int
}

// RenderBody renders the email markdown md into its HTML and plain-text
// parts. It is pure and deterministic: the same md and RenderVersion always
// give the same bytes.
//
// The markdown is parsed as CommonMark (goldmark, no extensions) and the
// syntax tree is walked into a closed set of output; nothing is passed
// through:
//
//   - every character of text is HTML-escaped, and raw HTML in the markdown
//     (inline or block) is shown as the literal text it is, never as markup;
//   - the elements are p, br, strong, em, code, pre, ul, ol, li, blockquote,
//     hr and a. There are no attributes beyond a's href and an ordered
//     list's start, no inline styles, no classes, no ids;
//   - a link is kept only for an http or https address that has a host and no
//     user info, or a mailto address; any other scheme, a relative address
//     and an address that does not parse go out as the link's text, with no
//     address. Labels spanning lines also go out as unlinked text, so the
//     card never associates a destination with only the label's last line;
//   - an image is never sent: its alt text goes out as plain text;
//   - bare URLs are not linked, only [text](url) and <url> are.
//
// Every line break in the markdown is a line break in both parts (the text
// without trailing white space on a line or around the whole), and the
// plain text reads the same as the HTML: emphasis and code lose their
// markers, a bullet is "- ", a number "1. ", a quote "> ", a heading is its
// text, and a link is "text (url)" ("url" alone when the text is the url).
func RenderBody(md string) (Rendered, error) {
	if !utf8.ValidString(md) {
		return Rendered{}, fmt.Errorf("%w: it is not valid UTF-8", ErrBodyNotRenderable)
	}
	src := []byte(strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n"))
	doc := goldmark.DefaultParser().Parse(text.NewReader(src))
	r := &renderer{src: src}
	h, t, err := r.children(doc, 0, "\n", "\n\n")
	if err != nil {
		return Rendered{}, err
	}
	t = tidyText(t)
	if t == "" || strings.TrimSpace(h) == "" {
		return Rendered{}, fmt.Errorf("%w: it has no text", ErrBodyNotRenderable)
	}
	return Rendered{HTML: h, Text: t, Dropped: r.dropped}, nil
}

type renderer struct {
	src     []byte
	dropped int
}

// tidyText is t as it is sent: no trailing white space on a line and none
// around the whole, which is what the Gmail executor would trim anyway, so
// that what the card shows is the bytes that go out.
func tidyText(t string) string {
	lines := strings.Split(t, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func tooDeep() error {
	return fmt.Errorf("%w: it is nested too deeply", ErrBodyNotRenderable)
}

func unsupported(n ast.Node) error {
	return fmt.Errorf("%w: it uses markdown this email format does not support (%s)", ErrBodyNotRenderable, n.Kind())
}

func esc(s string) string { return html.EscapeString(s) }

// children renders parent's block children, joined by hsep in the HTML and
// tsep in the text. A child that renders to nothing is left out.
func (r *renderer) children(parent ast.Node, depth int, hsep, tsep string) (string, string, error) {
	if depth > maxRenderDepth {
		return "", "", tooDeep()
	}
	var hs, ts []string
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		h, t, err := r.block(c, depth+1)
		if err != nil {
			return "", "", err
		}
		if h == "" && t == "" {
			continue
		}
		hs, ts = append(hs, h), append(ts, t)
	}
	return strings.Join(hs, hsep), strings.Join(ts, tsep), nil
}

func (r *renderer) block(n ast.Node, depth int) (string, string, error) {
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock:
		h, t, err := r.inlines(n, depth)
		if err != nil {
			return "", "", err
		}
		h, t = strings.TrimSuffix(h, "<br>\n"), strings.TrimRight(t, "\n")
		if _, ok := n.(*ast.TextBlock); ok {
			return h, t, nil
		}
		if t == "" {
			return "", "", nil
		}
		return "<p>" + h + "</p>", t, nil
	case *ast.Heading:
		h, t, err := r.inlines(n, depth)
		if err != nil {
			return "", "", err
		}
		return "<p><strong>" + strings.TrimSuffix(h, "<br>\n") + "</strong></p>", strings.TrimRight(t, "\n"), nil
	case *ast.Blockquote:
		h, t, err := r.children(n, depth, "\n", "\n\n")
		if err != nil {
			return "", "", err
		}
		if t == "" {
			return "", "", nil
		}
		return "<blockquote>\n" + h + "\n</blockquote>", prefixLines(t, "> ", ">"), nil
	case *ast.List:
		return r.list(n, depth)
	case *ast.CodeBlock, *ast.FencedCodeBlock:
		code := strings.TrimRight(r.lines(n.Lines()), "\n")
		if code == "" {
			return "", "", nil
		}
		return "<pre><code>" + esc(code) + "</code></pre>", prefixLines(code, "    ", ""), nil
	case *ast.HTMLBlock:
		raw := r.lines(n.Lines())
		if n.HasClosure() {
			raw += string(n.ClosureLine.Value(r.src))
		}
		raw = strings.TrimRight(raw, "\n")
		return "<p>" + strings.ReplaceAll(esc(raw), "\n", "<br>\n") + "</p>", raw, nil
	case *ast.ThematicBreak:
		return "<hr>", "---", nil
	}
	return "", "", unsupported(n)
}

func (r *renderer) lines(segs *text.Segments) string {
	var b strings.Builder
	for i := 0; i < segs.Len(); i++ {
		seg := segs.At(i)
		b.Write(seg.Value(r.src))
	}
	return b.String()
}

func (r *renderer) list(l *ast.List, depth int) (string, string, error) {
	tag := "ul"
	if l.IsOrdered() {
		tag = "ol"
	}
	open := "<" + tag + ">"
	if l.IsOrdered() && l.Start != 1 {
		open = "<ol start=\"" + strconv.Itoa(l.Start) + "\">"
	}
	tsep := "\n\n"
	if l.IsTight {
		tsep = "\n"
	}
	number := l.Start
	var hs, ts []string
	for item := l.FirstChild(); item != nil; item = item.NextSibling() {
		h, t, err := r.children(item, depth, "\n", tsep)
		if err != nil {
			return "", "", err
		}
		marker := "- "
		if l.IsOrdered() {
			marker = strconv.Itoa(number) + ". "
			number++
		}
		hs = append(hs, "<li>"+h+"</li>")
		ts = append(ts, marker+strings.ReplaceAll(t, "\n", "\n"+strings.Repeat(" ", len(marker))))
	}
	if len(hs) == 0 {
		return "", "", nil
	}
	return open + "\n" + strings.Join(hs, "\n") + "\n</" + tag + ">", strings.Join(ts, "\n"), nil
}

// prefixLines puts prefix before every line of s, and blank before an empty
// one.
func prefixLines(s, prefix, blank string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		if line == "" {
			lines[i] = blank
			continue
		}
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

// inlines renders parent's inline children.
func (r *renderer) inlines(parent ast.Node, depth int) (string, string, error) {
	if depth > maxRenderDepth {
		return "", "", tooDeep()
	}
	var h, t strings.Builder
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		ch, ct, err := r.inline(c, depth+1)
		if err != nil {
			return "", "", err
		}
		h.WriteString(ch)
		t.WriteString(ct)
	}
	return h.String(), t.String(), nil
}

func (r *renderer) inline(n ast.Node, depth int) (string, string, error) {
	switch n := n.(type) {
	case *ast.Text:
		value := n.Segment.Value(r.src)
		s := string(value)
		if !n.IsRaw() {
			s = resolveText(value)
		}
		h, t := esc(s), s
		if n.HardLineBreak() || n.SoftLineBreak() {
			h, t = h+"<br>\n", t+"\n"
		}
		return h, t, nil
	case *ast.String:
		s := string(n.Value)
		if !n.IsCode() && !n.IsRaw() {
			s = resolveText(n.Value)
		}
		return esc(s), s, nil
	case *ast.CodeSpan:
		var b strings.Builder
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			seg, ok := c.(*ast.Text)
			if !ok {
				return "", "", unsupported(c)
			}
			b.WriteString(strings.ReplaceAll(string(seg.Segment.Value(r.src)), "\n", " "))
		}
		return "<code>" + esc(b.String()) + "</code>", b.String(), nil
	case *ast.Emphasis:
		h, t, err := r.inlines(n, depth)
		if err != nil {
			return "", "", err
		}
		tag := "em"
		if n.Level >= 2 {
			tag = "strong"
		}
		return "<" + tag + ">" + h + "</" + tag + ">", t, nil
	case *ast.RawHTML:
		s := r.lines(n.Segments)
		return esc(s), s, nil
	case *ast.Image:
		_, t, err := r.inlines(n, depth)
		if err != nil {
			return "", "", err
		}
		r.dropped++
		return esc(t), t, nil
	case *ast.Link:
		ch, ct, err := r.inlines(n, depth)
		if err != nil {
			return "", "", err
		}
		dest, ok := safeURL(string(util.URLEscape(n.Destination, true)))
		if !ok {
			r.dropped++
			return ch, ct, nil
		}
		return r.link(dest, ch, ct)
	case *ast.AutoLink:
		label := string(n.Label(r.src))
		dest := string(util.URLEscape(n.URL(r.src), false))
		if n.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(dest), "mailto:") {
			dest = "mailto:" + dest
		}
		dest, ok := safeURL(dest)
		if !ok {
			r.dropped++
			return esc(label), label, nil
		}
		return r.link(dest, esc(label), label)
	}
	return "", "", unsupported(n)
}

// link is the anchor for dest around the label whose HTML is ch and text ct.
func (r *renderer) link(dest, ch, ct string) (string, string, error) {
	// A destination appended to the last line would not identify the full
	// clickable label on the card. Keep multiline labels as unlinked text
	// in both parts instead.
	if strings.ContainsAny(ct, "\r\n") {
		r.dropped++
		return ch, ct, nil
	}
	if strings.TrimSpace(ct) == "" {
		ch, ct = esc(dest), dest
	}
	h := `<a href="` + esc(dest) + `">` + ch + `</a>`
	if ct == dest || "mailto:"+ct == dest {
		return h, ct, nil
	}
	return h, ct + " (" + dest + ")", nil
}

// resolveText is a text node's characters: backslash escapes and character
// references resolved, as CommonMark reads them. goldmark's own writer does
// the resolving (it HTML-escapes what it writes, so one unescape undoes
// exactly that and no more).
func resolveText(value []byte) string {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	htmlrenderer.DefaultWriter.Write(w, value)
	_ = w.Flush()
	return html.UnescapeString(buf.String())
}

// safeURL normalizes an allowed destination once for both the HTML anchor
// and the plain-text approval card. Controls and white space are forbidden
// even when percent-encoded; unescaping here is for validation only, never
// to turn escaped URL delimiters into structural characters.
func safeURL(dest string) (string, bool) {
	decoded, err := url.PathUnescape(dest)
	if err != nil || decoded == "" || strings.IndexFunc(decoded, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", false
	}
	u, err := url.Parse(dest)
	if err != nil {
		return "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	switch u.Scheme {
	case "http", "https":
		// User info can disguise the actual host; an empty hostname (such
		// as https://:443) is not a destination even though Host is set.
		if u.Hostname() == "" || u.User != nil {
			return "", false
		}
	case "mailto":
		if u.Opaque == "" {
			return "", false
		}
	default:
		return "", false
	}
	return u.String(), true
}
