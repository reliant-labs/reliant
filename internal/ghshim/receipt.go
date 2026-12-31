// Copyright (c) 2026 Reliant Labs
package ghshim

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"
)

const (
	// receiptsDir holds the receipts, in the shim's own directory.
	receiptsDir = "receipts"
	// maxReceiptBytes and maxReceiptURLs bound what is read of a receipt:
	// anything the command ran could have written to it.
	maxReceiptBytes = 64 << 10
	maxReceiptURLs  = 50
)

// writeReceipt appends url to the receipt at path. Best effort: the pull
// request exists whatever happens here.
func writeReceipt(path, url string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(url + "\n")
	_ = f.Close()
}

// ReadReceipt is the URLs of the pull requests a command reported in the
// receipt at path, in order, each once. None for "" and for a command that
// opened none.
func ReadReceipt(path string) []string {
	if path == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close() //nolint:errcheck // read-only
	b, err := io.ReadAll(io.LimitReader(f, maxReceiptBytes))
	if err != nil {
		return nil
	}
	var urls []string
	for line := range strings.Lines(string(b)) {
		url := strings.TrimSpace(line)
		if len(urls) == maxReceiptURLs {
			break
		}
		if pullURLRe.FindString(url) == url && url != "" && !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}
	return urls
}

// TakeReceipt is ReadReceipt, and removes the receipt.
func TakeReceipt(path string) []string {
	urls := ReadReceipt(path)
	if path != "" {
		_ = os.Remove(path)
	}
	return urls
}

// pruneReceipts removes the receipts in dir last written before before.
func pruneReceipts(dir string, before time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() && fi.ModTime().Before(before) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// opensPullRequest reports whether `gh args` opens a pull request itself:
// `pr create`, but not a dry run, the help or the browser form, whose output
// can hold the URL of another.
func opensPullRequest(args []string) bool {
	if len(args) < 2 || args[0] != "pr" || (args[1] != "create" && args[1] != "new") {
		return false
	}
	fl, ok := parseCreateFlags(args[2:])
	if ok {
		return !fl.isSet("dry-run") && !fl.isSet("web") && !fl.isSet("help")
	}
	// Flags the shim does not know: go by the ones it must not miss.
	return !slices.ContainsFunc(args[2:], func(a string) bool {
		name, _, _ := strings.Cut(a, "=")
		return slices.Contains([]string{"--dry-run", "--web", "-w", "--help", "-h"}, name)
	})
}

// isTerminal reports whether w is a terminal. gh writes to one differently
// from a pipe, so its output is then left alone.
func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// tee passes gh's output on to w and keeps a copy. It never fails: a write
// error here would become gh's exit status.
type tee struct{ w, keep io.Writer }

func (t tee) Write(p []byte) (int, error) {
	_, _ = t.w.Write(p)
	_, _ = t.keep.Write(p)
	return len(p), nil
}
