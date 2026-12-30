// Copyright (c) 2025 Reliant Labs
package heavyjob

import (
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/shellparse"
)

// pattern is one heavy-command pattern, split into words.
type pattern []string

func parsePatterns(src []string) []pattern {
	out := make([]pattern, 0, len(src))
	for _, s := range src {
		if f := strings.Fields(s); len(f) > 0 {
			out = append(out, f)
		}
	}
	return out
}

// classify reports whether any simple command in a shell line starts with a
// pattern's words (the rules are on Gate.Heavy).
func classify(patterns []pattern, line string) bool {
	// A heredoc body is data fed to a command, not commands: `cat >> notes
	// <<'EOF'` followed by a line reading "forge lint" is not a lint run.
	for _, words := range simpleCommands(shellparse.StripHeredocs(line)) {
		if matchWords(patterns, words) {
			return true
		}
	}
	return false
}

// matchWords reports whether a simple command's words start with a pattern.
func matchWords(patterns []pattern, words []string) bool {
	words = skipModifiers(words)
	if len(words) == 0 {
		return false
	}
	// A program run by path (/usr/local/go/bin/go, node_modules/.bin/vitest)
	// is the program.
	words = append([]string{filepath.Base(words[0])}, words[1:]...)
	for _, p := range patterns {
		if len(words) < len(p) {
			continue
		}
		ok := true
		for i, w := range p {
			if !matchWord(w, words[i]) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

func matchWord(pat, word string) bool {
	if prefix, ok := strings.CutSuffix(pat, "*"); ok {
		return strings.HasPrefix(word, prefix)
	}
	return pat == word
}

// shellKeywords precede a command without being one.
var shellKeywords = map[string]bool{
	"do": true, "then": true, "else": true, "elif": true, "if": true,
	"while": true, "until": true, "!": true, "{": true,
}

// skipModifiers drops the leading words that only say how the real command
// runs: assignments, shell keywords and the common wrappers with their flags.
func skipModifiers(words []string) []string {
	for len(words) > 0 {
		w := words[0]
		switch {
		case isAssignment(w), shellKeywords[w]:
			words = words[1:]
		case w == "env":
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0], "-") || isAssignment(words[0])) {
				words = words[1:]
			}
		case w == "time", w == "nohup", w == "command", w == "exec":
			words = skipFlags(words[1:])
		case w == "nice", w == "ionice":
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0], "-") {
				// -n 10 and -n10 both occur; a bare -n takes the next word.
				if (words[0] == "-n" || words[0] == "-c") && len(words) > 1 {
					words = words[1:]
				}
				words = words[1:]
			}
		case w == "timeout":
			words = skipFlags(words[1:])
			if len(words) > 0 {
				words = words[1:] // the duration
			}
		default:
			return words
		}
	}
	return words
}

func skipFlags(words []string) []string {
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		words = words[1:]
	}
	return words
}

// isAssignment reports a VAR=value word.
func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, r := range name {
		if r != '_' && (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}

// simpleCommands splits a shell line into the word lists of its simple
// commands, honouring quotes and backslashes, and dropping comments. A
// substitution inside double quotes has quotes of its own ("$(tr -d '"')"), so
// it stays in its word whole: read as the outer string's end, an odd quote in
// it would turn the rest of the line inside out, quoted text into commands.
func simpleCommands(line string) [][]string {
	return splitCommands(line, false)
}

// splitCommands can retain shell operators for callers that need to reason
// about assignment scope rather than just recognize command words.
func splitCommands(line string, operators bool) [][]string {
	var (
		out   [][]string
		words []string
		word  strings.Builder
		inW   bool
		quote byte
	)
	endWord := func() {
		if inW {
			words = append(words, word.String())
			word.Reset()
			inW = false
		}
	}
	endCmd := func() {
		endWord()
		if len(words) > 0 {
			out = append(out, words)
			words = nil
		}
	}
	for i := 0; i < len(line); i++ {
		r := line[i]
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else if r == '\\' && quote == '"' && i+1 < len(line) {
				i++
				word.WriteByte(line[i])
			} else if end := closedSubstitution(line, i); end > 0 && quote == '"' {
				word.WriteString(line[i:end])
				i = end - 1
			} else {
				word.WriteByte(r)
			}
		case r == '\'' || r == '"':
			quote, inW = r, true
		case r == '\\' && i+1 < len(line):
			i++
			if line[i] != '\n' {
				word.WriteByte(line[i])
				inW = true
			}
		case r == '#' && !inW:
			// A comment runs to the end of the line.
			for i+1 < len(line) && line[i+1] != '\n' {
				i++
			}
		case strings.IndexByte(";&|()`\n", r) >= 0:
			endCmd()
			if operators {
				op := string(r)
				if i+1 < len(line) && ((r == '&' || r == '|') && line[i+1] == r || r == '|' && line[i+1] == '&') {
					i++
					op += string(line[i])
				}
				out = append(out, []string{op})
			}
		case r == ' ' || r == '\t' || r == '\r':
			endWord()
		default:
			word.WriteByte(r)
			inW = true
		}
	}
	endCmd()
	return out
}

// closedSubstitution is the index just past the command substitution that
// starts at line[i], 0 when none starts there or it never closes.
func closedSubstitution(line string, i int) int {
	if line[i] != '$' && line[i] != '`' {
		return 0
	}
	_, end, ok := shellparse.SubstitutionAt(line, i)
	if !ok || end-i < 2 || line[end-1] != ')' && line[end-1] != '`' {
		return 0
	}
	return end
}
