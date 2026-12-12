// Copyright (c) 2026 Reliant Labs

package evidence

import (
	"bytes"
	"html"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// pageText is a page's text: an HTML page's text content (outside scripts,
// styles and templates), or a text, JSON or XML body as it is. isHTML says
// which, since only HTML decodes entities.
func pageText(body []byte, mediaType string) (text string, isHTML bool, err error) {
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml" ||
		mediaType == "" && bytes.Contains(bytes.ToLower(body[:min(len(body), 1024)]), []byte("<html")):
		return htmlText(body), true, nil
	case strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" || mediaType == "application/xml" ||
		strings.HasSuffix(mediaType, "+json") || strings.HasSuffix(mediaType, "+xml"):
		return strings.ToValidUTF8(string(body), " "), false, nil
	}
	return "", false, refused("the source is not a page of text, so the excerpt cannot be found in it")
}

// skipped are the elements whose content is not the page's text.
var skipped = map[atom.Atom]bool{atom.Script: true, atom.Style: true, atom.Template: true}

// htmlText is the text content of an HTML document, entities decoded, with
// a space at every tag (spacing is ignored when matching).
func htmlText(body []byte) string {
	z := xhtml.NewTokenizer(bytes.NewReader(body))
	var b strings.Builder
	depth := 0
	for {
		switch z.Next() {
		case xhtml.ErrorToken:
			return strings.ToValidUTF8(b.String(), " ")
		case xhtml.TextToken:
			if depth == 0 {
				b.Write(z.Text())
			}
		case xhtml.StartTagToken:
			name, _ := z.TagName()
			if skipped[atom.Lookup(name)] {
				depth++
			}
			b.WriteByte(' ')
		case xhtml.EndTagToken:
			name, _ := z.TagName()
			if skipped[atom.Lookup(name)] && depth > 0 {
				depth--
			}
			b.WriteByte(' ')
		case xhtml.SelfClosingTagToken:
			b.WriteByte(' ')
		}
	}
}

// fold maps the characters a quote may differ in without saying anything
// else: typographic quotes and dashes to ASCII.
var fold = strings.NewReplacer(
	"\u2018", "'", "\u2019", "'", "\u201A", "'", "\u2032", "'",
	"\u201C", `"`, "\u201D", `"`, "\u201E", `"`, "\u2033", `"`,
	"\u2010", "-", "\u2011", "-", "\u2012", "-", "\u2013", "-", "\u2014", "-", "\u2212", "-",
	"\u2026", "...",
)

// normalize is s as matched: entities decoded (for HTML), quotes and dashes
// folded, and whitespace, zero-width characters and markdown emphasis
// markers (*, _, `) dropped.
func normalize(s string, isHTML bool) string {
	if isHTML {
		s = html.UnescapeString(s)
	}
	s = fold.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case unicode.IsSpace(r), r == '\u200B', r == '\u200C', r == '\u200D', r == '\uFEFF', r == utf8.RuneError:
		case isHTML && (r == '*' || r == '_' || r == '`'):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// contains reports whether text holds excerpt, as normalize matches them.
// An excerpt with nothing left after normalizing is never found.
func contains(text, excerpt string, isHTML bool) bool {
	want := normalize(excerpt, isHTML)
	return want != "" && strings.Contains(normalize(text, isHTML), want)
}
