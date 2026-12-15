// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
	"golang.org/x/net/html"
)

// The UTM tagger: the pure half of automatic link tagging
// (research/gtm/phase4/design-utm-attribution.md, §4). It appends utm_*
// parameters to every https link in a markdown body whose host is one of
// the org's first-party domains (or a subdomain of one), and leaves the rest
// of the body byte for byte as it was. links.go decides whether an item is
// tagged and with what.
//
// A link is an inline link's destination ([text](url)), an autolink
// (<url>) or a bare URL: a manual channel shows the text as written, so a
// bare URL is what a reader clicks there. Left alone:
//
//   - mailto: and every non-https link;
//   - a link to any other host;
//   - a link that already carries a utm_* parameter: that is the per-link
//     override (write your own), and what makes tagging idempotent;
//   - a link in code (a code span, a code block) or in raw HTML: a command
//     such as curl https://example.com/install.sh must run as written;
//   - a link that tagged would be longer than MaxURLLen.
//
// The parameters go before the fragment, after any query the link has.

// UTMParams are the utm_* values a tag carries; an empty one is left out.
type UTMParams struct {
	Source   string
	Medium   string
	Campaign string
	Content  string
}

// query is p as a query string, in utm_source, utm_medium, utm_campaign,
// utm_content order; "" when every value is empty.
func (p UTMParams) query() string {
	var b strings.Builder
	for _, kv := range [][2]string{{"utm_source", p.Source}, {"utm_medium", p.Medium}, {"utm_campaign", p.Campaign}, {"utm_content", p.Content}} {
		if kv[1] == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('&')
		}
		b.WriteString(kv[0] + "=" + url.QueryEscape(kv[1]))
	}
	return b.String()
}

// TagResult is what TagLinks did to a body.
type TagResult struct {
	// Body is the body with its links tagged; the body as given when
	// nothing was tagged.
	Body string
	// Tagged is how many links this call tagged.
	Tagged int
	// Notes say why a first-party link, or the whole body, was left
	// untagged; each note once.
	Notes []string
}

// Notes TagLinks gives.
const (
	noteNotUTF8     = "the body is not valid UTF-8; its links were left untagged"
	noteURLTooLong  = "a link tagged would be longer than 2048 characters; it was left untagged"
	noteBodyTooLong = "the body tagged would be longer than its limit; its links were left untagged"
)

// TagLinks tags body's first-party links with p. domains are bare
// lower-cased hosts, each covering its subdomains. It never fails: a body it
// cannot tag comes back unchanged, with a note.
func TagLinks(body string, domains []string, p UTMParams) TagResult {
	res := TagResult{Body: body}
	q := p.query()
	if q == "" || len(domains) == 0 {
		return res
	}
	if !utf8.ValidString(body) {
		res.Notes = []string{noteNotUTF8}
		return res
	}
	var b strings.Builder
	last := 0
	for _, l := range findLinks(body) {
		u := body[l.start:l.end]
		if !firstPartyLink(u, domains) || hasUTM(u) {
			continue
		}
		tagged := addQuery(u, q)
		if len(tagged) > MaxURLLen {
			res.Notes = addNote(res.Notes, noteURLTooLong)
			continue
		}
		b.WriteString(body[last:l.start])
		b.WriteString(tagged)
		last = l.end
		res.Tagged++
	}
	if res.Tagged == 0 {
		return res
	}
	b.WriteString(body[last:])
	if b.Len() > MaxBodyLen {
		res.Tagged = 0
		res.Notes = addNote(res.Notes, noteBodyTooLong)
		return res
	}
	res.Body = b.String()
	return res
}

// CountTaggedLinks counts body's first-party https links that carry a utm_*
// parameter: what the item drawer's "links tagged" note shows.
func CountTaggedLinks(body string, domains []string) int {
	if len(domains) == 0 || !utf8.ValidString(body) {
		return 0
	}
	n := 0
	for _, l := range findLinks(body) {
		if u := body[l.start:l.end]; firstPartyLink(u, domains) && hasUTM(u) {
			n++
		}
	}
	return n
}

func addNote(notes []string, n string) []string {
	if slices.Contains(notes, n) {
		return notes
	}
	return append(notes, n)
}

// reHTTPS finds where an https link may start.
var reHTTPS = regexp.MustCompile(`(?i)https://`)

// linkSpan is one link: body[start:end] is its URL.
type linkSpan struct{ start, end int }

// findLinks finds the https links in body outside code and raw HTML, in
// order, none overlapping.
func findLinks(body string) []linkSpan {
	skip := codeRanges(body)
	var out []linkSpan
	for _, m := range reHTTPS.FindAllStringIndex(body, -1) {
		start := m[0]
		if len(out) > 0 && start < out[len(out)-1].end {
			continue // a URL inside the last one's query
		}
		if inRanges(skip, start) {
			continue
		}
		// A scheme glued to a word ("xhttps://") starts no link.
		if r, _ := utf8.DecodeLastRuneInString(body[:start]); start > 0 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			continue
		}
		if end := linkEnd(body, start); end-start > len("https://") {
			out = append(out, linkSpan{start, end})
		}
	}
	return out
}

// linkEnd is where the link starting at start ends. Three contexts decide
// it: an inline link's destination ("](" before it) ends at white space or
// the parenthesis that closes it, balanced ones and backslash-escaped ones
// being part of it; an autolink ("<" before it) ends at ">"; a bare URL ends
// at white space, a quote, an angle bracket, a backtick, "]" or an unbalanced
// ")", less any punctuation that trails it (a sentence's full stop).
func linkEnd(body string, start int) int {
	inline := start >= 2 && body[start-2:start] == "]("
	angle := !inline && start >= 1 && body[start-1] == '<'
	depth := 0
	i := start
scan:
	for i < len(body) {
		r, size := utf8.DecodeRuneInString(body[i:])
		switch {
		case unicode.IsSpace(r):
			break scan
		case angle:
			if r == '>' || r == '<' {
				break scan
			}
		case r == '\\' && i+1 < len(body) && (body[i+1] == '(' || body[i+1] == ')'):
			i += 2
			continue
		case r == '<' || r == '>' || r == '"' || r == '`':
			break scan
		case r == ']' && !inline:
			break scan
		case r == '(':
			depth++
		case r == ')':
			if depth == 0 {
				break scan
			}
			depth--
		}
		i += size
	}
	if inline || angle {
		return i
	}
	for i > start && strings.ContainsRune(".,;:!?'*_~", rune(body[i-1])) {
		i--
	}
	return i
}

// codeRanges are the byte ranges of body that are code or raw HTML, as
// CommonMark parses it: no link in them is touched.
func codeRanges(body string) [][2]int {
	src := []byte(body)
	doc := goldmark.New().Parser().Parse(text.NewReader(src))
	var out [][2]int
	// Inline HTML's tags and text are separate AST nodes. Keep opening
	// elements until their closing tags, including nested HTML contents.
	type element struct {
		name  string
		start int
	}
	var open []element
	addLines := func(n ast.Node) {
		lines := n.Lines()
		for i := range lines.Len() {
			s := lines.At(i)
			out = append(out, [2]int{s.Start, s.Stop})
		}
	}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.FencedCodeBlock, *ast.CodeBlock, *ast.HTMLBlock:
			addLines(n)
			if f, ok := v.(*ast.FencedCodeBlock); ok && f.Info != nil {
				out = append(out, [2]int{f.Info.Segment.Start, f.Info.Segment.Stop})
			}
			return ast.WalkSkipChildren, nil
		case *ast.CodeSpan:
			for c := v.FirstChild(); c != nil; c = c.NextSibling() {
				if t, ok := c.(*ast.Text); ok {
					out = append(out, [2]int{t.Segment.Start, t.Segment.Stop})
				}
			}
			return ast.WalkSkipChildren, nil
		case *ast.RawHTML:
			for i := range v.Segments.Len() {
				s := v.Segments.At(i)
				out = append(out, [2]int{s.Start, s.Stop})
			}
			start := v.Segments.At(0).Start
			stop := v.Segments.At(v.Segments.Len() - 1).Stop
			z := html.NewTokenizer(strings.NewReader(body[start:stop]))
			switch z.Next() {
			case html.StartTagToken:
				name, _ := z.TagName()
				// Void elements have no contents; they must not hide later links.
				if !slices.Contains([]string{"area", "base", "br", "col", "embed", "hr", "img", "input", "link", "meta", "param", "source", "track", "wbr"}, string(name)) {
					open = append(open, element{string(name), start})
				}
			case html.EndTagToken:
				name, _ := z.TagName()
				for i := len(open) - 1; i >= 0; i-- {
					if open[i].name == string(name) {
						out = append(out, [2]int{open[i].start, stop})
						open = open[:i]
						break
					}
				}
			}
			return ast.WalkSkipChildren, nil
		}
		return ast.WalkContinue, nil
	})
	for _, e := range open {
		out = append(out, [2]int{e.start, len(body)})
	}
	return out
}

func inRanges(rs [][2]int, at int) bool {
	for _, r := range rs {
		if at >= r[0] && at < r[1] {
			return true
		}
	}
	return false
}

// firstPartyLink reports whether the https URL u's host is one of domains or
// a subdomain of one. A URL with user info, an IP literal or no host is
// never first-party.
func firstPartyLink(u string, domains []string) bool {
	if len(u) < len("https://") || !strings.EqualFold(u[:len("https://")], "https://") {
		return false
	}
	rest := u[len("https://"):]
	if i := strings.IndexAny(rest, "/?#\\"); i >= 0 {
		rest = rest[:i]
	}
	if strings.ContainsAny(rest, "@[]") {
		return false
	}
	if i := strings.LastIndexByte(rest, ':'); i >= 0 {
		rest = rest[:i]
	}
	host := strings.TrimSuffix(strings.ToLower(rest), ".")
	if host == "" {
		return false
	}
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// hasUTM reports whether u's query names any utm_* parameter.
func hasUTM(u string) bool {
	if i := strings.IndexByte(u, '#'); i >= 0 {
		u = u[:i]
	}
	i := strings.IndexByte(u, '?')
	if i < 0 {
		return false
	}
	for _, kv := range strings.Split(u[i+1:], "&") {
		k, _, _ := strings.Cut(kv, "=")
		if len(k) >= 4 && strings.EqualFold(k[:4], "utm_") {
			return true
		}
	}
	return false
}

// addQuery appends q to u's query, before its fragment.
func addQuery(u, q string) string {
	base, frag := u, ""
	if i := strings.IndexByte(u, '#'); i >= 0 {
		base, frag = u[:i], u[i:]
	}
	switch {
	case !strings.Contains(base, "?"):
		base += "?" + q
	case strings.HasSuffix(base, "?") || strings.HasSuffix(base, "&"):
		base += q
	default:
		base += "&" + q
	}
	return base + frag
}
