// Package secretmask replaces secret values, and the common encodings of
// them, in text about to be shown: a command's output, a response a workflow
// step records. It matches exact bytes only; a value that is reworded,
// encrypted or split by the program printing it is out of its reach.
//
// A Masker is built once from the secrets in play and is safe for concurrent
// use. It masks one buffer (String, Bytes) or a stream (Writer); a stream's
// output is byte for byte what masking the whole stream at once would give,
// however it is chunked.
//
//forge:exclude-contract: pure helpers used in-process by the daemon, the CLI and the workflow step activities
package secretmask

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
)

// MinValueLen is the shortest value New accepts. Masking a shorter one (and
// its encodings) would shred ordinary output; not masking it would be a
// silent leak, so it is refused instead.
const MinValueLen = 8

// ErrTooShort is returned by New for a value shorter than MinValueLen.
var ErrTooShort = fmt.Errorf("value is shorter than %d bytes", MinValueLen)

// errClosed is returned by a Writer used after Close.
var errClosed = errors.New("secretmask: write after close")

// Secret is one value to mask. Name is shown in its place; it is never the
// value.
type Secret struct {
	Name  string
	Value []byte
}

// Option configures New.
type Option func(*options)

type options struct {
	replacement func(name string) string
	allowShort  bool
}

// WithReplacement sets the text a match is replaced with, given the secret's
// name. The default is "[secret:NAME]".
func WithReplacement(replacement func(name string) string) Option {
	return func(o *options) { o.replacement = replacement }
}

// AllowShort masks a value shorter than MinValueLen in its raw form only,
// instead of refusing it. It exists for callers that masked raw values of any
// length before this package (a workflow step's header credential); anything
// that hands a value to a command must not use it.
func AllowShort() Option {
	return func(o *options) { o.allowShort = true }
}

// Masker masks the forms of a fixed set of secrets.
type Masker struct {
	// forms holds every distinct form, longest first.
	forms []form
	// byFirst indexes forms by first byte, each list longest first.
	byFirst [256][]int32
	// replacements is indexed by form.secret.
	replacements [][]byte
}

// form is one byte string to replace: a secret's value or one encoding of it.
type form struct {
	text   []byte
	secret int
}

// New builds a Masker for secrets; forms lists what it masks for each value.
// A value shorter than MinValueLen (see AllowShort) or a secret with no name
// is an error naming the secret, never its value. Several secrets may share a
// form; the first one names it. Of the forms that start at one position, the
// longest wins.
func New(secrets []Secret, opts ...Option) (*Masker, error) {
	o := options{replacement: func(name string) string { return "[secret:" + name + "]" }}
	for _, opt := range opts {
		opt(&o)
	}
	m := &Masker{replacements: make([][]byte, len(secrets))}
	seen := map[string]bool{}
	for i, s := range secrets {
		if s.Name == "" {
			return nil, fmt.Errorf("secretmask: secret %d has no name", i)
		}
		var texts []string
		switch {
		case len(s.Value) >= MinValueLen:
			texts = forms(s.Value)
		case o.allowShort && len(s.Value) > 0:
			texts = []string{string(s.Value)}
		default:
			return nil, fmt.Errorf("secretmask: secret %s: %w", s.Name, ErrTooShort)
		}
		m.replacements[i] = []byte(o.replacement(s.Name))
		for _, t := range texts {
			if t == "" || seen[t] {
				continue
			}
			seen[t] = true
			m.forms = append(m.forms, form{text: []byte(t), secret: i})
		}
	}
	sort.SliceStable(m.forms, func(i, j int) bool { return len(m.forms[i].text) > len(m.forms[j].text) })
	for i, f := range m.forms {
		m.byFirst[f.text[0]] = append(m.byFirst[f.text[0]], int32(i))
	}
	return m, nil
}

// forms lists the byte strings that stand for value in output, deduplicated:
//
//   - the raw value;
//   - lower- and upper-case hex;
//   - base64, standard and URL-safe, padded and unpadded, of the value alone;
//   - the base64 characters that depend on the value alone when it sits at
//     byte offset 0, 1 or 2 of a longer base64-encoded stream, in both
//     alphabets: the partial characters at each edge, which mix in the
//     neighbouring bytes, are trimmed;
//   - url.QueryEscape and url.PathEscape, when they differ from the value;
//   - JSON string escaping (encoding/json's, with and without its HTML
//     escaping of <, > and &), when it differs from the value.
func forms(value []byte) []string {
	v := string(value)
	out := []string{v, hex.EncodeToString(value), strings.ToUpper(hex.EncodeToString(value))}
	encodings := []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.RawURLEncoding}
	for _, enc := range encodings {
		out = append(out, enc.EncodeToString(value))
	}
	for align := 0; align < 3; align++ {
		shifted := append(make([]byte, align), value...)
		// Character i covers bits [6i, 6i+6); the value covers bits
		// [8*align, 8*(align+len)). Keep the characters wholly inside it.
		first, end := (8*align+5)/6, 8*(align+len(value))/6
		for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
			if core := enc.EncodeToString(shifted)[first:end]; core != "" {
				out = append(out, core)
			}
		}
	}
	out = append(out, url.QueryEscape(v), url.PathEscape(v))
	for _, escapeHTML := range []bool{true, false} {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(escapeHTML)
		if enc.Encode(v) == nil {
			quoted := strings.TrimSuffix(b.String(), "\n")
			out = append(out, quoted[1:len(quoted)-1])
		}
	}
	seen := make(map[string]bool, len(out))
	uniq := out[:0]
	for _, f := range out {
		if f != "" && !seen[f] {
			seen[f] = true
			uniq = append(uniq, f)
		}
	}
	return uniq
}

// String returns s with every form replaced.
func (m *Masker) String(s string) string {
	out, _ := m.mask(nil, []byte(s), true)
	return string(out)
}

// Bytes returns a copy of b with every form replaced.
func (m *Masker) Bytes(b []byte) []byte {
	out, _ := m.mask(make([]byte, 0, len(b)), b, true)
	return out
}

// mask appends src to out with every form replaced, scanning left to right
// and taking the longest form that starts at each position. It stops at the
// first position it cannot decide yet: when src from there is a proper prefix
// of a form, only more input (or eof) says whether the form completes. It
// returns out and how many bytes of src it consumed.
//
// The decision at a position depends only on the bytes from there to the end
// of the longest form, so masking a stream piecewise gives the same output as
// masking it whole.
func (m *Masker) mask(out, src []byte, eof bool) ([]byte, int) {
	start := 0
	for i := 0; i < len(src); {
		matched := -1
		rest := src[i:]
		for _, fi := range m.byFirst[src[i]] {
			text := m.forms[fi].text
			if len(text) > len(rest) {
				if !eof && bytes.HasPrefix(text, rest) {
					return append(out, src[start:i]...), i
				}
				continue
			}
			// Longest first: every longer form was ruled out above.
			if bytes.HasPrefix(rest, text) {
				matched = int(fi)
				break
			}
		}
		if matched < 0 {
			i++
			continue
		}
		out = append(out, src[start:i]...)
		out = append(out, m.replacements[m.forms[matched].secret]...)
		i += len(m.forms[matched].text)
		start = i
	}
	return append(out, src[start:]...), len(src)
}

// Writer masks a stream into dst. Give each stream (a command's stdout, its
// stderr) its own Writer; one Writer is not safe for concurrent use.
//
// Write passes on at once every byte that cannot be part of a form, and
// holds back only a tail that could still begin one: at most the longest
// form's length less one, so a value split across writes is still caught.
// Because a byte is held only while it could begin a form, output never waits
// on a timer; an idle stream has already shown everything that cannot be a
// secret. Close masks and writes the held tail.
type Writer struct {
	m      *Masker
	dst    io.Writer
	held   []byte
	out    []byte
	err    error
	closed bool
}

var _ io.WriteCloser = (*Writer)(nil)

// Writer returns a Writer that masks into dst.
func (m *Masker) Writer(dst io.Writer) *Writer {
	return &Writer{m: m, dst: dst}
}

// Write masks p into the stream. It reports len(p) once p is accepted, even
// when part of it is held back for the next Write or Close.
func (w *Writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, errClosed
	}
	if w.err != nil {
		return 0, w.err
	}
	w.held = append(w.held, p...)
	if err := w.emit(false); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Close masks and writes the held tail: the end of the stream decides it. It
// does not close dst.
func (w *Writer) Close() error {
	if w.closed {
		return w.err
	}
	w.closed = true
	if w.err != nil {
		return w.err
	}
	return w.emit(true)
}

// Held reports how many bytes are held back, undecided.
func (w *Writer) Held() int { return len(w.held) }

func (w *Writer) emit(eof bool) error {
	var n int
	w.out, n = w.m.mask(w.out[:0], w.held, eof)
	w.held = w.held[:copy(w.held, w.held[n:])]
	if len(w.out) == 0 {
		return nil
	}
	if _, err := w.dst.Write(w.out); err != nil {
		w.err = err
		return err
	}
	return nil
}
