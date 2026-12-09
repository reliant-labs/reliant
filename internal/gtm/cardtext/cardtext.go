// Copyright (c) 2026 Reliant Labs

// Package cardtext holds the text-safety helpers every GTM approval card
// shares: what a card may show as it is, what it shows escaped, and the
// layout the web client parses (frontends/web/src/lib/approvalCard.ts and
// internal/handlers/trigger/activation_card.go). A card lays out a lead
// sentence, "Label: value" rows, a body behind BodyMarker, then "\n\n" +
// DetailsHeading + "\n" and the technical lines.
//
// It is pure: each card (the email card in internal/gtm/email, and the ones
// after it) decides what to refuse and how to word it; this package only
// answers what a string looks like on the card.
//
//forge:exclude-contract: pure string helpers over values the caller passes in; no state, no I/O, nothing to mock
package cardtext

import (
	"fmt"
	"strings"
	"unicode"
)

// Card layout, in step with the web client: a "Label: value" line under the
// lead is a row, and "\n\n" + DetailsHeading + "\n" starts the technical
// lines.
const (
	DetailsHeading = "Technical details"
	// BodyMarker starts every body line, so no line of the body can read as
	// a row ("To: someone@else") or, with an empty line before it, as the
	// technical-details heading.
	BodyMarker = "│"
)

// Invisible reports a rune that changes or hides text without showing
// itself: a format character (unicode.Cf: bidi overrides and isolates,
// zero-width joiners and spaces, the BOM, tag characters) or a line or
// paragraph separator.
func Invisible(r rune) bool {
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

// Filler reports a character that is not a format character yet renders as
// nothing, or as a blank, wherever it stands: the combining grapheme joiner,
// the Hangul fillers, the Khmer inherent vowels, the braille blank, and the
// variation selectors.
func Filler(r rune) bool {
	switch {
	case r == 0x034F, r == 0x115F, r == 0x1160, r == 0x17B4, r == 0x17B5,
		r == 0x2800, r == 0x3164, r == 0xFFA0:
		return true
	case r >= 0xFE00 && r <= 0xFE0F, r >= 0xE0100 && r <= 0xE01EF:
		return true
	}
	return false
}

// BlankLooking reports a character that shows no visible mark: white space,
// an invisible character, a control or a filler.
func BlankLooking(r rune) bool {
	return unicode.IsSpace(r) || Invisible(r) || unicode.IsControl(r) || Filler(r)
}

// ShownEscaped reports a character the card shows as its escape.
func ShownEscaped(r rune) bool {
	return Invisible(r) || Filler(r) || (unicode.IsControl(r) && r != '\t')
}

// HasVisibleText reports whether s has a character that is not
// BlankLooking: false for an empty s, or one of only characters that render
// as nothing (spaces, Hangul fillers, the braille blank), which reads as no
// text at all.
func HasVisibleText(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return !BlankLooking(r) }) >= 0
}

// HasHidden reports whether s has a control (line breaks included) or an
// Invisible character: what a one-line field shown as it is may not hold.
func HasHidden(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || Invisible(r) }) >= 0
}

// EscapeInvisible shows each invisible character, filler and control but
// tab as its escape (\u202E, \U000E0041).
func EscapeInvisible(s string) string {
	if strings.IndexFunc(s, ShownEscaped) < 0 {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case !ShownEscaped(r):
			b.WriteRune(r)
		case r > 0xFFFF:
			fmt.Fprintf(&b, "\\U%08X", r)
		default:
			fmt.Fprintf(&b, "\\u%04X", r)
		}
	}
	return b.String()
}

// OneLine is s (a name a person typed: a channel's, an account's) as a card
// row shows it: its white space runs folded to single spaces, its invisible
// characters escaped, bounded to n runes.
func OneLine(s string, n int) string {
	return Clip(EscapeInvisible(strings.Join(strings.Fields(s), " ")), n)
}

// BodyLines is body (the text as it will be read) as the card shows it:
// every line, blank ones too, behind BodyMarker, trailing spaces and tabs
// trimmed, invisible characters escaped.
func BodyLines(body string) []string {
	raw := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	out := make([]string, len(raw))
	for i, line := range raw {
		line = EscapeInvisible(strings.TrimRight(line, " \t"))
		if line == "" {
			out[i] = BodyMarker
			continue
		}
		out[i] = BodyMarker + " " + line
	}
	return out
}

// Clip bounds s to n runes, marking a cut with "…".
func Clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
