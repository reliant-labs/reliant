// Copyright (c) 2026 Reliant Labs

package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/fileutil"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/pdfutil"
)

// WithFileScope returns c with its file operations limited to scope
// (daemonpolicy.FileScope); its commands are unchanged. A nil scope is c.
//
// A client this does not know how to limit is nil: the tool then says it has
// no machine, rather than running without the limit.
func WithFileScope(c Client, scope *daemonpolicy.FileScope) Client {
	if scope == nil || c == nil {
		return c
	}
	switch c := c.(type) {
	case *RemoteClient:
		scoped := *c
		scoped.files = scope
		return &scoped
	case *LocalClient:
		return scopedLocalClient{Executor: c, scope: scope}
	case refusedClient:
		// It opens no file.
		return c
	}
	return nil
}

// scopedLocalClient is a LocalClient whose file operations are ScopedFiles,
// with the rules read per call: a call can change them (the first write to the
// scratch directory makes it).
type scopedLocalClient struct {
	Executor
	scope *daemonpolicy.FileScope
}

func (c scopedLocalClient) files(ctx context.Context) *ScopedFiles {
	return NewScopedFiles(ctx, c.scope)
}

func (c scopedLocalClient) ReadFile(ctx context.Context, path string, opts *ReadFileOpts) (*FileContent, error) {
	return c.files(ctx).ReadFile(ctx, path, opts)
}
func (c scopedLocalClient) ReadBinaryFile(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	return c.files(ctx).ReadBinaryFile(ctx, path, maxBytes)
}
func (c scopedLocalClient) PDFPageCount(ctx context.Context, path string) (int, error) {
	return c.files(ctx).PDFPageCount(ctx, path)
}
func (c scopedLocalClient) ReadPDFPages(ctx context.Context, path, pages string) ([]byte, error) {
	return c.files(ctx).ReadPDFPages(ctx, path, pages)
}
func (c scopedLocalClient) StatFile(ctx context.Context, path string) (*FileStat, error) {
	return c.files(ctx).StatFile(ctx, path)
}
func (c scopedLocalClient) ListDirectory(ctx context.Context, path string) ([]DirEntry, error) {
	return c.files(ctx).ListDirectory(ctx, path)
}
func (c scopedLocalClient) WriteFile(ctx context.Context, path, content string) (*WriteResult, error) {
	return c.files(ctx).WriteFile(ctx, path, content)
}
func (c scopedLocalClient) WriteBinaryFile(ctx context.Context, path string, content []byte) (*WriteResult, error) {
	return c.files(ctx).WriteBinaryFile(ctx, path, content)
}
func (c scopedLocalClient) CreateBinaryFile(ctx context.Context, path string, content []byte) (*WriteResult, error) {
	return c.files(ctx).CreateBinaryFile(ctx, path, content)
}
func (c scopedLocalClient) CreateDirectory(ctx context.Context, path string) error {
	return c.files(ctx).CreateDirectory(ctx, path)
}
func (c scopedLocalClient) FindReplace(ctx context.Context, pattern, replacement string, opts *FindReplaceOpts) (*FindReplaceResult, error) {
	return c.files(ctx).FindReplace(ctx, pattern, replacement, opts)
}
func (c scopedLocalClient) PatchFile(context.Context, string, []PatchEdit) (*PatchResult, error) {
	return nil, ErrNotScoped("fs.patch_file")
}
func (c scopedLocalClient) DeletePath(context.Context, string) error {
	return ErrNotScoped("fs.delete")
}
func (c scopedLocalClient) GlobFiles(context.Context, string, *GlobOpts) (*GlobResult, error) {
	return nil, ErrNotScoped("fs.glob")
}
func (c scopedLocalClient) SearchFiles(context.Context, string, *SearchOpts) (*SearchResult, error) {
	return nil, ErrNotScoped("fs.search")
}

// ErrNotScoped refuses an operation asked for with a file scope that this
// build does not know how to limit. No tool uses one today; one that starts to
// needs it added to ScopedFiles.
func ErrNotScoped(command string) error {
	return fmt.Errorf("%w: %s is not available to it", credsandbox.ErrFileScope, command)
}

// ScopedFiles are the file operations of an agent with a FileScope: the
// daemon's fs.* commands sent with one, and a LocalClient's. Each works on the
// file its check opened, never on the path again.
type ScopedFiles struct{ rules *credsandbox.FileRules }

// NewScopedFiles is ScopedFiles for scope, by the rules as they are now.
func NewScopedFiles(ctx context.Context, scope *daemonpolicy.FileScope) *ScopedFiles {
	return &ScopedFiles{rules: credsandbox.FileRulesFor(ctx, scope)}
}

func (s *ScopedFiles) openFile(path string) (*os.File, os.FileInfo, error) {
	f, err := s.rules.OpenRead(path)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err == nil && info.IsDir() {
		err = fmt.Errorf("%s is a directory", path)
	}
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	return f, info, nil
}

func (s *ScopedFiles) ReadFile(_ context.Context, path string, opts *ReadFileOpts) (*FileContent, error) {
	f, _, err := s.openFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadOpenFileContent(f, opts)
}

func (s *ScopedFiles) ReadBinaryFile(_ context.Context, path string, maxBytes int64) ([]byte, error) {
	f, info, err := s.openFile(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("file %s is %d bytes, exceeds maximum of %d bytes", path, info.Size(), maxBytes)
	}
	return io.ReadAll(f)
}

func (s *ScopedFiles) PDFPageCount(ctx context.Context, path string) (int, error) {
	data, err := s.ReadBinaryFile(ctx, path, 0)
	if err != nil {
		return 0, err
	}
	return pdfutil.PageCount(data)
}

func (s *ScopedFiles) ReadPDFPages(ctx context.Context, path, pages string) ([]byte, error) {
	data, err := s.ReadBinaryFile(ctx, path, 0)
	if err != nil {
		return nil, err
	}
	return pdfutil.ExtractPages(data, pages)
}

func (s *ScopedFiles) StatFile(_ context.Context, path string) (*FileStat, error) {
	if err := s.rules.CheckRead(path); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	switch {
	case os.IsNotExist(err):
		return &FileStat{}, nil
	case err != nil:
		return nil, err
	}
	return &FileStat{Exists: true, Size: info.Size(), ModTime: info.ModTime(), IsDir: info.IsDir(), Mode: info.Mode().String()}, nil
}

func (s *ScopedFiles) ListDirectory(_ context.Context, path string) ([]DirEntry, error) {
	f, err := s.rules.OpenRead(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", path, err)
	}
	out := make([]DirEntry, 0, len(entries))
	for _, e := range entries {
		entry := DirEntry{Name: e.Name(), IsDir: e.IsDir()}
		// A link is listed as what it points at, as fs.list_dir does.
		info, err := e.Info()
		if e.Type()&fs.ModeSymlink != 0 {
			if target, statErr := os.Stat(filepath.Join(path, e.Name())); statErr == nil {
				info, err, entry.IsDir = target, nil, target.IsDir()
			}
		}
		if err == nil && !entry.IsDir {
			entry.Size = info.Size()
		}
		out = append(out, entry)
	}
	return out, nil
}

func (s *ScopedFiles) WriteFile(_ context.Context, path, content string) (*WriteResult, error) {
	old, result, err := s.write(path, []byte(content))
	if err != nil {
		return nil, err
	}
	result.OldContent = string(old)
	return result, nil
}

func (s *ScopedFiles) WriteBinaryFile(_ context.Context, path string, content []byte) (*WriteResult, error) {
	_, result, err := s.write(path, content)
	return result, err
}

// write replaces path's content, making it and its parents when it is missing,
// and returns what it held.
func (s *ScopedFiles) write(path string, content []byte) ([]byte, *WriteResult, error) {
	t, err := s.rules.Target(path)
	if err != nil {
		return nil, nil, err
	}
	defer t.Close()
	f, err := t.Open()
	if errors.Is(err, fs.ErrNotExist) {
		result, err := create(t, content)
		return nil, result, err
	}
	if err != nil {
		return nil, nil, fmt.Errorf("write %s: %w", path, err)
	}
	old, err := io.ReadAll(f)
	if err == nil {
		err = rewrite(f, content)
	}
	result, err := written(f, len(content), err)
	if err != nil {
		return nil, nil, fmt.Errorf("write %s: %w", path, err)
	}
	return old, result, nil
}

// create writes content to a file it makes at t, and removes it when that
// fails.
func create(t *credsandbox.WriteTarget, content []byte) (*WriteResult, error) {
	f, err := t.Create()
	if err != nil {
		return nil, err
	}
	result, err := written(f, len(content), rewrite(f, content))
	if err != nil {
		t.Remove()
		return nil, err
	}
	result.Created = true
	return result, nil
}

// rewrite replaces the content of f, open for writing.
func rewrite(f *os.File, content []byte) error {
	if err := f.Truncate(0); err != nil {
		return err
	}
	_, err := f.WriteAt(content, 0)
	return err
}

// written closes f and is the result of a write of n bytes that ended in err.
func written(f *os.File, n int, err error) (*WriteResult, error) {
	info, statErr := f.Stat()
	if err = errors.Join(err, statErr, f.Close()); err != nil {
		return nil, err
	}
	return &WriteResult{ModTime: info.ModTime(), BytesWritten: n}, nil
}

func (s *ScopedFiles) CreateBinaryFile(_ context.Context, path string, content []byte) (*WriteResult, error) {
	t, err := s.rules.Target(path)
	if err != nil {
		return nil, err
	}
	defer t.Close()
	result, err := create(t, content)
	if errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("%w: %s", ErrFileExists, path)
	}
	return result, err
}

func (s *ScopedFiles) CreateDirectory(_ context.Context, path string) error {
	t, err := s.rules.Target(path)
	if err != nil {
		return err
	}
	defer t.Close()
	return t.MkdirAll()
}

// FindReplace replaces in every file it matches or in none: a match the agent
// may not write is a refusal before anything is written.
func (s *ScopedFiles) FindReplace(_ context.Context, pattern, replacement string, opts *FindReplaceOpts) (*FindReplaceResult, error) {
	if opts == nil || opts.BaseDir == "" {
		return nil, errors.New("find and replace needs a directory to work in")
	}
	replace, err := newReplacer(pattern, replacement, opts.UseRegex, opts.IgnoreCase)
	if err != nil {
		return nil, err
	}
	glob := opts.FileGlob
	if glob == "" {
		glob = "**/*"
	}
	files, _, err := fileutil.GlobWithDoublestar(glob, opts.BaseDir, 10000, false)
	if err != nil {
		return nil, fmt.Errorf("glob files: %w", err)
	}

	result := &FindReplaceResult{}
	contents := map[string]string{}
	for _, path := range files {
		f, _, err := s.openFile(path)
		if err != nil {
			// An allowed pathname can still be unsafe once opened (for
			// example, a hard link). Do not partially rewrite the other
			// matches when its contents could not be checked safely.
			if !opts.Preview && errors.Is(err, credsandbox.ErrFileScope) && s.rules.CheckRead(path) == nil {
				return nil, fmt.Errorf("nothing was replaced: %w", err)
			}
			continue // unreadable, or a credential file: not one it may match
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			continue
		}
		content, n := replace(string(data))
		if n == 0 {
			continue
		}
		if !opts.Preview {
			if err := s.rules.CheckRewrite(path); err != nil {
				return nil, fmt.Errorf("nothing was replaced: %w", err)
			}
		}
		contents[path] = content
		result.Changes = append(result.Changes, FindReplaceChange{File: path, Replacements: n})
	}
	result.FilesChanged = len(result.Changes)
	if opts.Preview {
		return result, nil
	}
	for i, c := range result.Changes {
		if _, _, err := s.write(c.File, []byte(contents[c.File])); err != nil {
			return nil, fmt.Errorf("replaced in %d of %d files, then: %w", i, len(result.Changes), err)
		}
	}
	return result, nil
}

// unscopedNoted are the run and machine pairs noteUnscoped has logged.
var unscopedNoted = struct {
	sync.Mutex
	seen map[string]bool
}{seen: map[string]bool{}}

// maxUnscopedNoted bounds unscopedNoted: past it the set starts over, and a
// long run may be logged again.
const maxUnscopedNoted = 10_000

// NoteFileScope logs, once per run and machine, that the machine answered a
// command sent with scope without applying it: its daemon is older than the
// scope, and the command ran as it always did.
func NoteFileScope(ctx context.Context, scope *daemonpolicy.FileScope, commandType string, reply []byte) {
	// Quotes inside a JSON string are escaped, so file content never matches.
	if scope == nil || bytes.Contains(reply, []byte(`"`+daemonpolicy.FileScopeAppliedKey+`":true`)) {
		return
	}
	key := scope.ChatID + "\x00" + scope.Machine
	unscopedNoted.Lock()
	seen := unscopedNoted.seen[key]
	if !seen {
		if len(unscopedNoted.seen) >= maxUnscopedNoted {
			unscopedNoted.seen = map[string]bool{}
		}
		unscopedNoted.seen[key] = true
	}
	unscopedNoted.Unlock()
	if !seen {
		logging.WarnContext(ctx, "This machine's Reliant is too old to limit the file tools of a credentials-none agent; they run without the limit until it is updated",
			"chat_id", scope.ChatID, "machine", scope.Machine, "command_type", commandType)
	}
}

// newReplacer returns content with every match replaced, and how many there
// were.
func newReplacer(pattern, replacement string, useRegex, ignoreCase bool) (func(string) (string, int), error) {
	expr := pattern
	if !useRegex {
		expr = regexp.QuoteMeta(pattern)
	}
	if ignoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, fmt.Errorf("invalid regex pattern: %w", err)
	}
	return func(content string) (string, int) {
		n := len(re.FindAllStringIndex(content, -1))
		switch {
		case n == 0:
			return content, 0
		case useRegex:
			return re.ReplaceAllString(content, replacement), n
		}
		return re.ReplaceAllLiteralString(content, replacement), n
	}, nil
}
