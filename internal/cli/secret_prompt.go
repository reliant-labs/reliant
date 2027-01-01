package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"unicode/utf8"

	"golang.org/x/term"

	"github.com/reliant-labs/forge/internal/cliutil"
)

// `forge env secret set` reads the value from stdin. Piped, that is silent and
// right. At a terminal it used to be silent too: the command printed its
// [render] lines and then sat waiting for input with nothing on screen saying
// so, which reads as a hang, and whatever was typed was echoed. On a terminal
// it now says what it is waiting for and reads with no echo. Enter submits
// single-line input; bracketed pastes retain newlines. Without paste markers,
// or with --multiline, Ctrl-D submits instead so unmarked pastes stay whole.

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

// readTerminalHidden reads a terminal with echo off. multiline requires an
// explicit Ctrl-D (or Ctrl-Z) to submit. A seam, for the same reason.
var readTerminalHidden = func(fd int, in io.Reader, multiline bool) ([]byte, error) {
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, fmt.Errorf("turn off echo on the terminal: %w", err)
	}
	defer func() { _ = term.Restore(fd, state) }()
	return readHiddenInput(in, multiline)
}

// promptOnTerminal returns stdin unchanged unless it is a terminal. Then it
// returns a reader that, on its first Read (after the render, when the value
// is actually wanted), writes the prompt to prompt and reads the value with no
// echo.
func promptOnTerminal(stdin io.Reader, prompt io.Writer, key string, multiline bool) io.Reader {
	fd, ok := secretTerminal(stdin)
	if !ok {
		return stdin
	}
	return &promptedReader{in: stdin, fd: fd, prompt: prompt, key: key, multiline: multiline}
}

type promptedReader struct {
	in        io.Reader
	fd        int
	prompt    io.Writer
	key       string
	multiline bool

	once sync.Once
	buf  *bytes.Reader
	err  error
}

func (p *promptedReader) Read(b []byte) (int, error) {
	p.once.Do(func() {
		// A legacy Windows console prints the escape instead of obeying it.
		marksPastes := runtime.GOOS != "windows" && cliutil.IsTerminal(p.prompt)
		if marksPastes {
			fmt.Fprint(p.prompt, pasteMarkersOn)
		}
		multiline := p.multiline || !marksPastes
		ending := "Enter submits; unmarked multiline pastes require --multiline"
		if multiline {
			ending = "Ctrl-D or Ctrl-Z submits; Enter adds a newline"
		}
		fmt.Fprintf(p.prompt, "Enter the value for %s (input hidden; %s): ", p.key, ending)
		raw, err := readTerminalHidden(p.fd, p.in, multiline)
		if marksPastes {
			fmt.Fprint(p.prompt, pasteMarkersOff)
		}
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

// Bracketed paste: while it is on, the terminal wraps what is pasted in
// pasteStart and pasteEnd, which tells a pasted newline from a pressed Enter.
const (
	pasteMarkersOn  = "\x1b[?2004h"
	pasteMarkersOff = "\x1b[?2004l"
	pasteStart      = "\x1b[200~"
	pasteEnd        = "\x1b[201~"
)

// readHiddenInput is the line discipline the raw terminal no longer applies:
// Ctrl-D (or Ctrl-Z) ends the value, Ctrl-C abandons it, and Backspace deletes
// the last character. Enter submits only outside a bracketed paste and outside
// multiline mode. Read boundaries never distinguish pastes from keystrokes.
func readHiddenInput(in io.Reader, multiline bool) ([]byte, error) {
	var (
		out     []byte
		buf     [4096]byte
		pasting bool
		lastCR  bool
	)
	for {
		n, err := in.Read(buf[:])
		for _, c := range buf[:n] {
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
			case '\r', '\n':
				if !pasting && !multiline {
					return out, nil
				}
				out = append(out, '\n')
			default:
				out = append(out, c)
				marker := pasteStart
				if pasting {
					marker = pasteEnd
				}
				if value, ok := bytes.CutSuffix(out, []byte(marker)); ok {
					out, pasting = value, !pasting
				}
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
