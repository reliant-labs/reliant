// Copyright (c) 2026 Reliant Labs

package conditions

import (
	"regexp"
	"strings"
)

// MaxGlobLen bounds a ref or tag glob.
const MaxGlobLen = 200

// ValidGlob reports whether g is a glob a condition accepts: 1 to
// MaxGlobLen printable characters, with * (any run of characters, / too)
// and ? (one character) the only wildcards. Brackets, braces and
// backslashes are refused rather than read literally, so a pattern means
// the same here as an agent expects from a shell.
func ValidGlob(g string) bool {
	if g == "" || len(g) > MaxGlobLen {
		return false
	}
	for _, r := range g {
		if r < 0x21 || r == 0x7f || strings.ContainsRune(`[]{}\`, r) {
			return false
		}
	}
	return true
}

// GlobPrefix is g up to its first wildcard: what a matching-refs read can
// narrow by.
func GlobPrefix(g string) string {
	if i := strings.IndexAny(g, "*?"); i >= 0 {
		return g[:i]
	}
	return g
}

// MatchGlob reports whether s matches the glob g (ValidGlob) whole.
func MatchGlob(g, s string) bool {
	if !strings.ContainsAny(g, "*?") {
		return g == s
	}
	var b strings.Builder
	b.WriteString(`\A`)
	for _, r := range g {
		switch r {
		case '*':
			b.WriteString(`.*`)
		case '?':
			b.WriteString(`.`)
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString(`\z`)
	re, err := regexp.Compile(b.String())
	return err == nil && re.MatchString(s)
}
