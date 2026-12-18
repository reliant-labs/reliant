package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"unicode/utf8"

	"golang.org/x/term"
)

// `forge env secret set` reads the value from stdin. Piped, that is silent and
// right. At a terminal it used to be silent too: the command printed its
// [render] lines and then sat waiting for input with nothing on screen saying
// so, which reads as a hang, and whatever was typed was echoed. On a terminal
// it now says what it is waiting for, and reads with no echo until Ctrl-D, so
// a multi-line value (a PEM key) can still be typed or pasted.

// secretTerminal reports whether r is a terminal, and its descriptor. A seam:
// tests drive the prompt without one.
var secretTerminal = func(r io.Reader) (int, bool) {
	f, ok := r.(*os.File)
	if !ok || f == nil {
		return 0, false
	}
	fd := int(f.Fd())
	return fd, term.IsTerminal(fd)
}

// readTerminalHidden reads a terminal with echo off until Ctrl-D. A seam, for
// the same reason.
var readTerminalHidden = func(fd int, in io.Reader) ([]byte, error) {
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("turn off echo on the terminal: %w", err)
	}
	defer func() { _ = term.Restore(fd, state) }()
	return readHiddenInput(in)
}

// promptOnTerminal returns stdin unchanged unless it is a terminal. Then it
// returns a reader that, on its first Read (after the render, when the value
// is actually wanted), writes the prompt to prompt and reads the value with no
// echo.
func promptOnTerminal(stdin io.Reader, prompt io.Writer, key string) io.Reader {
	fd, ok := secretTerminal(stdin)
	if !ok {
		return stdin
	}
	return &promptedReader{in: stdin, fd: fd, prompt: prompt, key: key}
}

type promptedReader struct {
	in     io.Reader
	fd     int
	prompt io.Writer
	key    string

	once sync.Once
	buf  *bytes.Reader
	err  error
}

func (p *promptedReader) Read(b []byte) (int, error) {
	p.once.Do(func() {
		fmt.Fprintf(p.prompt, "Enter the value for %s, then press Ctrl-D (input hidden): ", p.key)
		raw, err := readTerminalHidden(p.fd, p.in)
		// The terminal echoed nothing, not even the Enter: end the line.
		fmt.Fprintln(p.prompt)
		p.buf, p.err = bytes.NewReader(raw), err
	})
	if p.err != nil {
		return 0, p.err
	}
	return p.buf.Read(b)
}

// errSecretInputInterrupted is Ctrl-C at the prompt: raw mode delivers it as
// a byte rather than a signal, so it is turned back into a refusal here.
var errSecretInputInterrupted = errors.New("interrupted: nothing was written")

// readHiddenInput is the line discipline the raw terminal no longer applies:
// Ctrl-D (or Ctrl-Z) ends the value, Ctrl-C abandons it, Backspace deletes the
// last character, and Enter (CR, or a pasted CRLF) is a newline. Everything else is the value.
func readHiddenInput(in io.Reader) ([]byte, error) {
	var (
		out    []byte
		one    [1]byte
		lastCR bool
	)
	for {
		n, err := in.Read(one[:])
		if n == 1 {
			c := one[0]
			// A pasted CRLF is one newline, not two.
			if c == '\n' && lastCR {
				lastCR = false
				continue
			}
			lastCR = c == '\r'
			switch c {
			case 0x04, 0x1a: // Ctrl-D, Ctrl-Z
				return out, nil
			case 0x03: // Ctrl-C
				return nil, errSecretInputInterrupted
			case 0x7f, 0x08: // Backspace, Ctrl-H
				if len(out) > 0 {
					_, size := utf8.DecodeLastRune(out)
					out = out[:len(out)-size]
				}
			case '\r':
				out = append(out, '\n')
			default:
				out = append(out, c)
			}
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("read value from the terminal: %w", err)
		}
	}
}
