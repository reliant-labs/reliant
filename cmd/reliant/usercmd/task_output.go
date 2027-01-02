// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode"

	"golang.org/x/term"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A task's text is written by other people and agents, so none of it reaches a
// terminal with its control characters: an escape sequence in a title could
// rewrite what was already printed, set the clipboard or forge a line.

// hiddenRune is a character that changes how a terminal shows the text around
// it: a control character (ESC and the C1 controls included) or a
// bidirectional override.
func hiddenRune(r rune) bool {
	return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) || r == '\u2028' || r == '\u2029'
}

// multiLine is s safe to print, keeping its lines and tabs.
func multiLine(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && hiddenRune(r) {
			return -1
		}
		return r
	}, s)
}

// oneLine is s safe to print on one line, as a table cell or a header.
func oneLine(s string) string {
	return multiLine(strings.Join(strings.Fields(s), " "))
}

// shortLine is oneLine cut to a table column.
func shortLine(s string, most int) string {
	s = oneLine(s)
	if r := []rune(s); len(r) > most {
		return string(r[:most-1]) + "…"
	}
	return s
}

// printableError is err with its message safe to print: a refusal can quote a
// lane's or a task's name.
type printableError struct{ err error }

func (e printableError) Error() string { return multiLine(e.err.Error()) }

func (e printableError) Unwrap() error { return e.err }

func printable(err error) error { return printableError{err} }

// printBlock prints a heading and text under it, indented so that no line of
// someone else's text can pass for a field of ours. Nothing for empty text.
func printBlock(w io.Writer, heading, text string) {
	text = strings.Trim(multiLine(text), "\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	fmt.Fprintf(w, "\n%s:\n%s\n", heading, indent(text, "  "))
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}

func when(t *timestamppb.Timestamp) string {
	if t == nil {
		return "-"
	}
	return t.AsTime().UTC().Format("2006-01-02 15:04 UTC")
}

// protoList is messages in the API's JSON form, for a document of ours.
func protoList[M proto.Message](msgs []M) ([]json.RawMessage, error) {
	out := make([]json.RawMessage, 0, len(msgs))
	for _, m := range msgs {
		b, err := apiJSON.Marshal(m)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

func protoJSON(m proto.Message) (json.RawMessage, error) {
	b, err := apiJSON.Marshal(m)
	return b, err
}

// writeTaskJSON prints a document with no raw control characters. JSON escapes
// the C0 ones itself; DEL, the C1 ones and the bidirectional overrides are
// escaped here, which changes no value.
func writeTaskJSON(w io.Writer, doc any) error {
	var buf bytes.Buffer
	if err := writeJSON(&buf, doc); err != nil {
		return err
	}
	var out strings.Builder
	for _, r := range buf.String() {
		if r != '\n' && hiddenRune(r) {
			fmt.Fprintf(&out, "\\u%04x", r)
			continue
		}
		out.WriteRune(r)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

// readText is the value of a flag pair --name / --name-file, and whether
// either was given. A file of "-" is stdin.
func readText(stdin io.Reader, value, file string, valueSet, fileSet bool, name string) (string, bool, error) {
	switch {
	case valueSet && fileSet:
		return "", false, fmt.Errorf("pass --%s or --%s-file, not both", name, name)
	case fileSet:
		text, err := readFileOrStdin(stdin, file)
		if err != nil {
			return "", false, fmt.Errorf("reading --%s-file: %w", name, err)
		}
		return text, true, nil
	}
	return value, valueSet, nil
}

func readFileOrStdin(stdin io.Reader, path string) (string, error) {
	if path != "-" {
		b, err := os.ReadFile(path)
		return string(b), err
	}
	// A terminal would wait for an end of file nobody knows to type.
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return "", errors.New("nothing is piped in")
	}
	b, err := io.ReadAll(stdin)
	return string(b), err
}
