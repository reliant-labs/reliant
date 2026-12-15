package eventfeed

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// cleanName trims, collapses white space, drops control characters and cuts
// to maxNameRunes.
func cleanName(s string) string {
	return cut(strings.Join(strings.Fields(stripControl(s, false)), " "), maxNameRunes)
}

var (
	tagRe      = regexp.MustCompile(`(?s)<[^>]*>`)
	blankRunRe = regexp.MustCompile(`[ \t]+`)
	blankLnRe  = regexp.MustCompile(`\n{3,}`)
	urlRe      = regexp.MustCompile(`https?://[^\s<>"']+`)
)

// cleanText makes s plain text: tags stripped, entities decoded, control
// characters other than newline dropped, runs of blanks collapsed, cut to
// maxDescRunes.
func cleanText(s string, isHTML bool) string {
	if isHTML {
		s = tagRe.ReplaceAllString(s, " ")
		s = html.UnescapeString(s)
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = stripControl(s, true)
	s = blankRunRe.ReplaceAllString(s, " ")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(l)
	}
	s = blankLnRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return cut(strings.TrimSpace(s), maxDescRunes)
}

func stripControl(s string, keepNewline bool) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "\uFFFD")
	}
	return strings.Map(func(r rune) rune {
		if r == '\n' && keepNewline {
			return r
		}
		if r == '\t' || r == '\n' || r == '\r' {
			return ' '
		}
		if unicode.IsControl(r) || r == '\u200b' || r == '\ufeff' {
			return -1
		}
		return r
	}, s)
}

func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n]))
}

// httpURL returns s if it is an absolute http(s) URL with a host, else "".
func httpURL(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}

// firstURL is the first http(s) URL in free text.
func firstURL(s string) string {
	return httpURL(strings.TrimRight(urlRe.FindString(s), ".,;)"))
}
