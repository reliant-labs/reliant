// Copyright (c) 2025 Reliant Labs
// Package secretprepare describes local commands on the user's machine.
// Server roles import secretexec's wire types without linking this executor.
package secretprepare

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/gitutil"

	"github.com/reliant-labs/reliant/internal/secretexec"
)

const (
	// MaxPrepareDiff bounds the diff Describe returns for the card.
	MaxPrepareDiff = 16 << 10
	// prepareGitTimeout bounds each git command Describe runs.
	prepareGitTimeout = 15 * time.Second
)

// Describe is what a secret_use card shows about argv run in dir: the argv
// digest, every file argv names with its sha256, and the checkout of the
// first such file. The daemon's exec.prepare and `reliant secret exec` (which
// is the machine it runs on) both call it, so a card is the same whichever
// raised it. dir must already be resolved and validated.
func Describe(ctx context.Context, argv []string, dir string) (secretexec.PrepareResponse, error) {
	resp := secretexec.PrepareResponse{ArgvSHA256: secretexec.ArgvDigest(argv), Argv0Resolved: resolveArgv(0, argv[0], dir)}
	files, err := PreparedFiles(argv, dir)
	if err != nil {
		return resp, err
	}
	resp.Files, resp.ScriptSHA256 = files, secretexec.FilesDigest(files)
	for _, f := range files {
		if ok, err := describeCheckout(ctx, f.Path, &resp); err != nil || ok {
			return resp, err
		}
	}
	return resp, nil
}

// resolveArgv is the path argv element i names from dir: a relative path is
// relative to dir, as the child resolves it after changing into dir; a bare
// argv[0] is looked up on this process's PATH, as os/exec looks it up. "" when
// it names nothing.
func resolveArgv(i int, arg, dir string) string {
	if strings.TrimSpace(arg) == "" {
		return ""
	}
	p := arg
	if i == 0 && !strings.ContainsAny(arg, `/\`) {
		found, err := exec.LookPath(arg)
		if err != nil {
			return ""
		}
		p = found
	} else if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return p
}

// PreparedFiles are the argv elements that resolve to regular files, each
// hashed, in argv order: the program and any script or file it is handed, so
// `bash scripts/x.sh` binds the script and not only the interpreter.
func PreparedFiles(argv []string, dir string) ([]secretexec.PreparedFile, error) {
	var files []secretexec.PreparedFile
	for i, arg := range argv {
		path := resolveArgv(i, arg, dir)
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		sum, err := fileSHA256(path)
		if err != nil {
			return nil, err
		}
		files = append(files, secretexec.PreparedFile{ArgvIndex: i, Path: path, SHA256: sum})
	}
	return files, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // a file the approved command runs or reads, hashed to bind it to the card
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// describeCheckout fills the checkout fields for the file at path: HEAD,
// whether the file differs from it (or is untracked), and that diff, bounded.
// ok is false, and nothing is filled, for a file outside any checkout.
//
// Diffs are taken with no external diff driver and no textconv, so a
// checkout's own .gitattributes cannot make the card show something other
// than the bytes that run.
func describeCheckout(ctx context.Context, path string, resp *secretexec.PrepareResponse) (ok bool, err error) {
	dir, base := filepath.Dir(path), filepath.Base(path)
	if _, err := prepareGit(ctx, dir, nil, "rev-parse", "--show-toplevel"); err != nil {
		return false, nil
	}
	resp.InCheckout = true
	if head, err := prepareGit(ctx, dir, nil, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		resp.Head = strings.TrimSpace(head)
	}
	_, untracked := prepareGit(ctx, dir, nil, "ls-files", "--error-unmatch", "--", base)

	diff := &boundedBuffer{limit: MaxPrepareDiff}
	if untracked != nil || resp.Head == "" {
		// Nothing in HEAD to compare with: the whole file is the change.
		resp.Dirty = true
		if _, err := prepareGit(ctx, dir, diff, "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--", os.DevNull, base); err != nil && exitCode(err) != 1 {
			return true, fmt.Errorf("exec.prepare: diff %s: %w", path, err)
		}
	} else {
		_, err := prepareGit(ctx, dir, diff, "diff", "--exit-code", "--no-color", "--no-ext-diff", "--no-textconv", "HEAD", "--", base)
		switch {
		case err == nil:
		case exitCode(err) == 1:
			resp.Dirty = true
		default:
			return true, fmt.Errorf("exec.prepare: diff %s: %w", path, err)
		}
	}
	if resp.Dirty {
		resp.Diff, resp.DiffTruncated = diff.text()
	}
	return true, nil
}

// prepareGit runs one read-only git command in dir. Output goes to out when
// set, else it is returned. Optional locks are off so it never takes
// index.lock from an agent's git command in the same checkout.
func prepareGit(ctx context.Context, dir string, out io.Writer, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, prepareGitTimeout)
	defer cancel()
	cmd := gitutil.Command(ctx, "", append([]string{"-C", dir, "-c", "core.fsmonitor=false"}, args...)...)
	// cmd.Environ is this process's environment, which git inherits as
	// any child does; these only turn off what git would otherwise do.
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_LITERAL_PATHSPECS=1", "GIT_PAGER=cat")
	var buf strings.Builder
	if out == nil {
		out = &buf
	}
	cmd.Stdout = out
	err := cmd.Run()
	return buf.String(), err
}

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// boundedBuffer keeps the first limit bytes written to it and counts the rest.
type boundedBuffer struct {
	limit     int
	buf       []byte
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if room := b.limit - len(b.buf); room > 0 {
		if len(p) > room {
			b.buf = append(b.buf, p[:room]...)
			b.truncated = true
		} else {
			b.buf = append(b.buf, p...)
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

// text is the kept bytes, cut back to a whole UTF-8 character when truncated.
func (b *boundedBuffer) text() (string, bool) {
	s := b.buf
	if b.truncated {
		// The last character starts at most UTFMax-1 bytes from the end;
		// drop it when the cut left it incomplete.
		for i := len(s) - 1; i >= 0 && i >= len(s)-utf8.UTFMax; i-- {
			if utf8.RuneStart(s[i]) {
				if !utf8.FullRune(s[i:]) {
					s = s[:i]
				}
				break
			}
		}
	}
	return string(s), b.truncated
}
