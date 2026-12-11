// Copyright (c) 2026 Reliant Labs

package blogsite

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

// ErrNotRenderable is a post whose markdown cannot be published.
var ErrNotRenderable = errors.New("blogsite: the post cannot be rendered")

const maxDepth = 32

// RenderMarkdown is a post body as the blog serves it: CommonMark (no
// extensions) walked over a closed set of elements, so nothing a post holds
// can put markup, script or style on the page.
//
//   - raw HTML (inline or block) is shown as the literal text it is;
//   - the elements are p, br, h2, h3, h4, strong, em, code, pre, ul, ol, li,
//     blockquote, hr, a and img. The only attributes are a's href and rel,
//     img's src and alt, an ordered list's start and a code block's
//     language class; no inline style, no id;
//   - a heading of level 1 is an h2 (the page's h1 is the post's title), and
//     5 and 6 are h4;
//   - a link keeps an http, https or mailto address with a host and no user
//     info; any other goes out as its text;
//   - an image keeps an https address with a host and no user info; any
//     other goes out as its alt text.
func RenderMarkdown(md string) (string, error) {
	if !utf8.ValidString(md) {
		return "", fmt.Errorf("%w: it is not valid UTF-8", ErrNotRenderable)
	}
	src := []byte(strings.ReplaceAll(strings.ReplaceAll(md, "\r\n", "\n"), "\r", "\n"))
	doc := goldmark.DefaultParser().Parse(text.NewReader(src))
	r := &renderer{src: src}
	return r.children(doc, 0)
}

type renderer struct{ src []byte }

func esc(s string) string { return html.EscapeString(s) }

func (r *renderer) children(parent ast.Node, depth int) (string, error) {
	if depth > maxDepth {
		return "", fmt.Errorf("%w: it is nested too deeply", ErrNotRenderable)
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
		level := min(max(n.Level+1, 2), 4)
		tag := "h" + strconv.Itoa(level)
		return "<" + tag + ">" + strings.TrimSuffix(h, "<br>\n") + "</" + tag + ">", nil
	case *ast.Blockquote:
		h, err := r.children(n, depth)
		if err != nil || h == "" {
			return "", err
		}
		return "<blockquote>\n" + h + "\n</blockquote>", nil
	case *ast.List:
		return r.list(n, depth)
	case *ast.FencedCodeBlock:
		code := strings.TrimRight(r.lines(n.Lines()), "\n")
		class := ""
		if lang := string(n.Language(r.src)); lang != "" && isWord(lang) {
			class = ` class="language-` + esc(lang) + `"`
		}
		return "<pre><code" + class + ">" + esc(code) + "</code></pre>", nil
	case *ast.CodeBlock:
		code := strings.TrimRight(r.lines(n.Lines()), "\n")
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
	}
	return "", fmt.Errorf("%w: it uses markdown the blog does not support (%s)", ErrNotRenderable, n.Kind())
}

func isWord(s string) bool {
	if len(s) > 32 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '+') {
			return false
		}
	}
	return true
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

func (r *renderer) inlines(parent ast.Node, depth int) (string, error) {
	if depth > maxDepth {
		return "", fmt.Errorf("%w: it is nested too deeply", ErrNotRenderable)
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

// plain is an inline subtree's text, with no markup: an image's alt text.
func (r *renderer) plain(parent ast.Node) string {
	var b strings.Builder
	for c := parent.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			b.WriteString(resolveText(c.Segment.Value(r.src)))
		case *ast.String:
			b.Write(c.Value)
		default:
			b.WriteString(r.plain(c))
		}
	}
	return b.String()
}

func (r *renderer) inline(n ast.Node, depth int) (string, error) {
	switch n := n.(type) {
	case *ast.Text:
		value := n.Segment.Value(r.src)
		s := string(value)
		if !n.IsRaw() {
			s = resolveText(value)
		}
		h := esc(s)
		if n.HardLineBreak() {
			h += "<br>\n"
		} else if n.SoftLineBreak() {
			h += "\n"
		}
		return h, nil
	case *ast.String:
		s := string(n.Value)
		if !n.IsCode() && !n.IsRaw() {
			s = resolveText(n.Value)
		}
		return esc(s), nil
	case *ast.CodeSpan:
		var b strings.Builder
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			seg, ok := c.(*ast.Text)
			if !ok {
				return "", fmt.Errorf("%w: a code span holds %s", ErrNotRenderable, c.Kind())
			}
			b.WriteString(strings.ReplaceAll(string(seg.Segment.Value(r.src)), "\n", " "))
		}
		return "<code>" + esc(b.String()) + "</code>", nil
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
		alt := r.plain(n)
		src, ok := safeURL(string(util.URLEscape(n.Destination, true)), "https")
		if !ok {
			return esc(alt), nil
		}
		return `<img src="` + esc(src) + `" alt="` + esc(alt) + `" loading="lazy">`, nil
	case *ast.Link:
		h, err := r.inlines(n, depth)
		if err != nil {
			return "", err
		}
		dest, ok := safeURL(string(util.URLEscape(n.Destination, true)), "http", "https", "mailto")
		if !ok {
			return h, nil
		}
		if strings.TrimSpace(h) == "" {
			h = esc(dest)
		}
		return `<a href="` + esc(dest) + `" rel="noopener">` + h + `</a>`, nil
	case *ast.AutoLink:
		label := string(n.Label(r.src))
		dest := string(util.URLEscape(n.URL(r.src), false))
		if n.AutoLinkType == ast.AutoLinkEmail && !strings.HasPrefix(strings.ToLower(dest), "mailto:") {
			dest = "mailto:" + dest
		}
		dest, ok := safeURL(dest, "http", "https", "mailto")
		if !ok {
			return esc(label), nil
		}
		return `<a href="` + esc(dest) + `" rel="noopener">` + esc(label) + `</a>`, nil
	}
	return "", fmt.Errorf("%w: it uses markdown the blog does not support (%s)", ErrNotRenderable, n.Kind())
}

// resolveText is a text node's characters: backslash escapes and character
// references resolved, as CommonMark reads them.
func resolveText(value []byte) string {
	var buf bytes.Buffer
	w := bufio.NewWriter(&buf)
	htmlrenderer.DefaultWriter.Write(w, value)
	_ = w.Flush()
	return html.UnescapeString(buf.String())
}

// safeURL is dest normalized when its scheme is one of schemes and it names
// a host with no user info (an opaque address for mailto); ok is false for
// anything else, a relative address included.
func safeURL(dest string, schemes ...string) (string, bool) {
	decoded, err := url.PathUnescape(dest)
	if err != nil || decoded == "" || strings.IndexFunc(decoded, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", false
	}
	u, err := url.Parse(dest)
	if err != nil {
		return "", false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	allowed := false
	for _, s := range schemes {
		allowed = allowed || u.Scheme == s
	}
	switch {
	case !allowed:
		return "", false
	case u.Scheme == "mailto":
		if u.Opaque == "" {
			return "", false
		}
	case u.Hostname() == "" || u.User != nil:
		return "", false
	}
	return u.String(), true
}
