package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pmezard/go-difflib/difflib"
	"github.com/reliant-labs/reliant/internal/cgroupmem"
	"github.com/reliant-labs/reliant/internal/cmdutil"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/diskwatch"
	"github.com/reliant-labs/reliant/internal/fileutil"
	"github.com/reliant-labs/reliant/internal/ghshim"
	"github.com/reliant-labs/reliant/internal/heavyjob"
	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/osutil"
	"github.com/reliant-labs/reliant/internal/pdfutil"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// localMemReader reads the workspace cgroup's memory accounting for
// OOM-kill attribution and victim steering. LocalClient is the exec path for
// LLM tool calls executed ON the daemon (the daemon runtime hands its local
// executor a LocalClient), so on cloud workspace daemons this is the primary
// place heavy commands like docker builds run. Inert on hosts without cgroup
// v2 memory files (macOS, uncontained local daemons).
var localMemReader = cgroupmem.NewReader(cgroupmem.DefaultRoot)

// Compile-time check that LocalClient implements Client.
var _ Client = (*LocalClient)(nil)

// LocalClient implements Client by making direct OS and exec calls.
// It is used when running on the daemon itself.
type LocalClient struct {
	// heavy queues heavy commands behind the machine's heavy slots. Nil runs
	// every command at once.
	heavy *heavyjob.Gate
}

// NewLocalClient creates a new LocalClient.
func NewLocalClient() *LocalClient {
	return &LocalClient{}
}

// WithHeavyGate makes the client queue heavy commands — foreground and
// background — behind g. Returns the client.
func (c *LocalClient) WithHeavyGate(g *heavyjob.Gate) *LocalClient {
	c.heavy = g
	return c
}

// ---------------------------------------------------------------------------
// FileSystem implementation
// ---------------------------------------------------------------------------

// ReadFile reads a file and returns the requested line window, byte for byte.
func (c *LocalClient) ReadFile(ctx context.Context, path string, opts *ReadFileOpts) (*FileContent, error) {
	if err := daemonpolicy.DenyCredentialFile(path); err != nil {
		return nil, err
	}
	return ReadFileContent(path, opts)
}

// ReadBinaryFile reads a file's raw bytes up to maxBytes.
func (c *LocalClient) ReadBinaryFile(ctx context.Context, path string, maxBytes int64) ([]byte, error) {
	if err := daemonpolicy.DenyCredentialFile(path); err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("file %s is %d bytes, exceeds maximum of %d bytes", path, info.Size(), maxBytes)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}

// PDFPageCount returns the number of pages in the PDF at path.
func (c *LocalClient) PDFPageCount(ctx context.Context, path string) (int, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", path, err)
	}
	return pdfutil.PageCount(data)
}

// ReadPDFPages extracts the given page range from the PDF at path and returns
// the resulting PDF bytes.
func (c *LocalClient) ReadPDFPages(ctx context.Context, path string, pages string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return pdfutil.ExtractPages(data, pages)
}

// WriteFile writes content to a file, creating parent directories as needed.
func (c *LocalClient) WriteFile(ctx context.Context, path string, content string) (*WriteResult, error) {
	if err := daemonpolicy.DenyCredentialFile(path); err != nil {
		return nil, err
	}
	var oldContent string
	created := true

	existing, err := os.ReadFile(path)
	if err == nil {
		oldContent = string(existing)
		created = false
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("reading existing file %s: %w", path, err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("creating parent directories for %s: %w", path, err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return nil, fmt.Errorf("writing file %s: %w", path, err)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat after write %s: %w", path, err)
	}

	return &WriteResult{
		OldContent:   oldContent,
		Created:      created,
		ModTime:      info.ModTime(),
		BytesWritten: len(content),
	}, nil
}

// WriteBinaryFile writes raw bytes to a file, creating parent directories as
// needed. OldContent is left empty: the previous bytes of a binary file are
// not a diffable string, and the remote path cannot carry them either.
func (c *LocalClient) WriteBinaryFile(ctx context.Context, path string, content []byte) (*WriteResult, error) {
	created := true
	if _, err := os.Stat(path); err == nil {
		created = false
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("creating parent directories for %s: %w", path, err)
	}

	if err := os.WriteFile(path, content, 0o644); err != nil {
		return nil, fmt.Errorf("writing file %s: %w", path, err)
	}

	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat after write %s: %w", path, err)
	}

	return &WriteResult{
		Created:      created,
		ModTime:      info.ModTime(),
		BytesWritten: len(content),
	}, nil
}

// CreateBinaryFile writes raw bytes to a new file (WriteNewFile).
func (c *LocalClient) CreateBinaryFile(ctx context.Context, path string, content []byte) (*WriteResult, error) {
	modTime, err := WriteNewFile(path, content)
	if err != nil {
		return nil, err
	}
	return &WriteResult{Created: true, ModTime: modTime, BytesWritten: len(content)}, nil
}

// PatchFile applies a set of edits to a file.
func (c *LocalClient) PatchFile(ctx context.Context, path string, edits []PatchEdit) (*PatchResult, error) {
	if err := daemonpolicy.DenyCredentialFile(path); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading file %s: %w", path, err)
	}

	content := string(data)
	var applied []PatchApplied
	var failed []PatchFailed

	for i, edit := range edits {
		if edit.ReplaceAll {
			count := strings.Count(content, edit.OldString)
			if count == 0 {
				failed = append(failed, PatchFailed{Index: i, Reason: "old_string not found"})
				continue
			}
			content = strings.ReplaceAll(content, edit.OldString, edit.NewString)
			applied = append(applied, PatchApplied{Index: i, Replaced: count})
		} else {
			idx := strings.Index(content, edit.OldString)
			if idx == -1 {
				failed = append(failed, PatchFailed{Index: i, Reason: "old_string not found"})
				continue
			}
			lastIdx := strings.LastIndex(content, edit.OldString)
			if idx != lastIdx {
				failed = append(failed, PatchFailed{
					Index:  i,
					Reason: "old_string appears multiple times; use replace_all or provide more context",
				})
				continue
			}
			content = content[:idx] + edit.NewString + content[idx+len(edit.OldString):]
			applied = append(applied, PatchApplied{Index: i, Replaced: 1})
		}
	}

	if len(applied) > 0 {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return nil, fmt.Errorf("writing patched file %s: %w", path, err)
		}
	}

	return &PatchResult{
		NewContent: content,
		Applied:    applied,
		Failed:     failed,
	}, nil
}

// StatFile returns metadata about a file or directory.
func (c *LocalClient) StatFile(ctx context.Context, path string) (*FileStat, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &FileStat{Exists: false}, nil
		}
		return nil, fmt.Errorf("stat %s: %w", path, err)
	}

	return &FileStat{
		Exists:  true,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
		Mode:    info.Mode().String(),
	}, nil
}

// ListDirectory lists entries in a directory (non-recursive).
func (c *LocalClient) ListDirectory(ctx context.Context, path string) ([]DirEntry, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("reading directory %s: %w", path, err)
	}

	result := make([]DirEntry, 0, len(entries))
	for _, e := range entries {
		var size int64
		if info, err := e.Info(); err == nil {
			size = info.Size()
		}
		result = append(result, DirEntry{
			Name:  e.Name(),
			IsDir: e.IsDir(),
			Size:  size,
		})
	}
	return result, nil
}

// GlobFiles finds files matching a glob pattern. Uses ripgrep when available,
// falling back to doublestar.
func (c *LocalClient) GlobFiles(ctx context.Context, pattern string, opts *GlobOpts) (*GlobResult, error) {
	baseDir := ""
	includeIgnored := false
	maxResults := 0

	if opts != nil {
		if opts.BaseDir != "" {
			baseDir = opts.BaseDir
		}
		includeIgnored = opts.IncludeIgnored
		maxResults = opts.MaxResults
	}
	if baseDir == "" {
		var err error
		baseDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("failed to resolve working directory: %w", err)
		}
	}

	// Normalize glob pattern.
	normResult := fileutil.NormalizeGlobPattern(pattern, baseDir)
	if normResult.ErrorMessage != "" {
		return nil, fmt.Errorf("invalid glob pattern: %s", normResult.ErrorMessage)
	}
	normalizedPattern := normResult.Pattern
	if normResult.PathAdjustment != "" {
		baseDir = filepath.Join(baseDir, normResult.PathAdjustment)
	}

	limit := maxResults
	if limit <= 0 {
		limit = 200 // default
	}

	// Try ripgrep first, fall back to doublestar.
	cmd := fileutil.GetRgCmd(normalizedPattern, includeIgnored)
	if cmd != nil {
		cmd.Dir = baseDir
		files, err := runRgGlob(cmd, baseDir, limit, includeIgnored)
		if err == nil {
			truncated := len(files) >= limit
			return &GlobResult{Files: files, Truncated: truncated}, nil
		}
		// Fall through to doublestar on error.
	}

	files, truncated, err := fileutil.GlobWithDoublestar(normalizedPattern, baseDir, limit, includeIgnored)
	if err != nil {
		return nil, fmt.Errorf("glob: %w", err)
	}

	return &GlobResult{Files: files, Truncated: truncated}, nil
}

// runRgGlob executes a ripgrep --files command and parses the output.
// Mirrors the logic in tools/glob.go:runRipgrep.
func runRgGlob(cmd *exec.Cmd, searchRoot string, limit int, includeIgnored bool) ([]string, error) {
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 1 {
			return nil, nil // no matches
		}
		return nil, err
	}

	var matches []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) == 0 {
			continue
		}
		relPath := string(p)
		if !includeIgnored && fileutil.ShouldSkip(relPath) {
			continue
		}
		absPath := relPath
		if !filepath.IsAbs(relPath) {
			absPath = filepath.Join(searchRoot, relPath)
		}
		matches = append(matches, absPath)
	}

	sort.SliceStable(matches, func(i, j int) bool {
		return len(matches[i]) < len(matches[j])
	})

	if limit > 0 && len(matches) > limit {
		matches = matches[:limit]
	}
	return matches, nil
}

// SearchFiles searches file contents using ripgrep.
func (c *LocalClient) SearchFiles(ctx context.Context, pattern string, opts *SearchOpts) (*SearchResult, error) {
	rgPath, err := cmdutil.FindRipgrep()
	if err != nil {
		return nil, fmt.Errorf("ripgrep not found: %w", err)
	}

	baseDir := ""
	outputMode := "files_with_matches"
	maxResults := 200
	if opts != nil {
		if opts.BaseDir != "" {
			baseDir = opts.BaseDir
		}
		if opts.OutputMode != "" {
			outputMode = opts.OutputMode
		}
		if opts.MaxResults > 0 {
			maxResults = opts.MaxResults
		}
	}
	if baseDir == "" {
		var err error
		baseDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("failed to resolve working directory: %w", err)
		}
	}

	args := buildRgSearchArgs(pattern, outputMode, opts)

	// When using glob, run from the search directory and use "." as path.
	searchArg := baseDir
	cmdDir := ""
	if opts != nil && opts.FileGlob != "" {
		cmdDir = baseDir
		searchArg = "."
	}
	args = append(args, searchArg)

	cmd := exec.CommandContext(ctx, rgPath, args...)
	if cmdDir != "" {
		cmd.Dir = cmdDir
	}
	output, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			if ee.ExitCode() == 1 {
				return &SearchResult{}, nil // no matches
			}
			if ee.ExitCode() == 2 {
				stderr := string(ee.Stderr)
				if stderr == "" || strings.Contains(stderr, "No files were searched") {
					return &SearchResult{}, nil
				}
				return nil, fmt.Errorf("ripgrep error: %s", strings.TrimSpace(stderr))
			}
		}
		return nil, fmt.Errorf("ripgrep failed: %w", err)
	}

	matches := parseRgOutput(string(output), outputMode, baseDir)

	// Filter ignored dirs unless IncludeIgnored is set.
	includeIgnored := opts != nil && opts.IncludeIgnored
	if !includeIgnored {
		filtered := make([]SearchMatch, 0, len(matches))
		for _, m := range matches {
			pathToCheck := m.File
			if filepath.IsAbs(m.File) {
				if rel, relErr := filepath.Rel(baseDir, m.File); relErr == nil {
					pathToCheck = rel
				}
			}
			pathToCheck = strings.TrimPrefix(pathToCheck, "./")
			if !fileutil.ShouldSkip(pathToCheck) {
				filtered = append(filtered, m)
			}
		}
		matches = filtered
	}

	truncated := len(matches) > maxResults
	if truncated {
		matches = matches[:maxResults]
	}

	return &SearchResult{Matches: matches, Truncated: truncated}, nil
}

// buildRgSearchArgs constructs ripgrep arguments from search options.
func buildRgSearchArgs(pattern, outputMode string, opts *SearchOpts) []string {
	args := []string{"--no-ignore", "--no-config", "--hidden"}

	switch outputMode {
	case "files_with_matches":
		args = append(args, "-l")
	case "count":
		args = append(args, "-c")
	case "content":
		// Force the context-line separator to ":" so context lines use the
		// same file:line:content format as match lines. Without this, ripgrep
		// emits file-line-content for context lines, which parseRgOutput
		// fails to split correctly when the path itself contains "-" (common
		// on macOS, where t.TempDir() lives under /var/folders/<two chars>/
		// often containing dashes).
		args = append(args, "-H", "-n", "--field-context-separator", ":")
		if opts != nil {
			if opts.ContextBefore > 0 {
				args = append(args, "-B", strconv.Itoa(opts.ContextBefore))
			}
			if opts.ContextAfter > 0 {
				args = append(args, "-A", strconv.Itoa(opts.ContextAfter))
			}
		}
	}

	if opts != nil {
		if opts.CaseInsensitive {
			args = append(args, "-i")
		}
		if opts.WordBoundary {
			args = append(args, "-w")
		}
		if opts.FixedStrings {
			args = append(args, "-F")
		}
		if opts.Multiline {
			args = append(args, "-U", "--multiline-dotall")
		}
		if opts.FileType != "" {
			args = append(args, "--type", normalizeFileType(opts.FileType))
		}
		if opts.FileGlob != "" {
			args = append(args, "--glob", opts.FileGlob)
		}
	}

	// End of flags, then pattern.
	args = append(args, "--", pattern)
	return args
}

// normalizeFileType maps common type aliases to ripgrep type names.
func normalizeFileType(ft string) string {
	typeMap := map[string]string{
		"tsx":        "ts",
		"jsx":        "js",
		"typescript": "ts",
		"javascript": "js",
		"python":     "py",
		"golang":     "go",
		"csharp":     "cs",
		"cpp":        "c++",
	}
	if mapped, ok := typeMap[strings.ToLower(ft)]; ok {
		return mapped
	}
	return ft
}

// parseRgOutput parses ripgrep output into SearchMatch slices.
func parseRgOutput(output, outputMode, baseDir string) []SearchMatch {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	var matches []SearchMatch

	for _, line := range lines {
		if line == "" || line == "--" {
			continue
		}

		switch outputMode {
		case "files_with_matches":
			filePath := resolveRgPath(line, baseDir)
			matches = append(matches, SearchMatch{File: filePath})

		case "count":
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				filePath := resolveRgPath(parts[0], baseDir)
				count, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
				matches = append(matches, SearchMatch{
					File:       filePath,
					MatchCount: count,
				})
			}

		case "content":
			// Both match lines (file:line:content) and context lines
			// (file:line:content, normalized via --field-context-separator
			// in buildRgSearchArgs) share the same colon-delimited format.
			parts := strings.SplitN(line, ":", 3)
			if len(parts) == 3 {
				filePath := resolveRgPath(parts[0], baseDir)
				lineNum, _ := strconv.Atoi(parts[1])
				matches = append(matches, SearchMatch{
					File:    filePath,
					Line:    lineNum,
					Content: parts[2],
				})
			}
		}
	}

	// Sort by mod time for files_with_matches mode.
	if outputMode == "files_with_matches" {
		type fileMod struct {
			match   SearchMatch
			modTime time.Time
		}
		fms := make([]fileMod, 0, len(matches))
		for _, m := range matches {
			var mt time.Time
			if info, err := os.Stat(m.File); err == nil {
				mt = info.ModTime()
			}
			fms = append(fms, fileMod{match: m, modTime: mt})
		}
		sort.Slice(fms, func(i, j int) bool {
			return fms[i].modTime.After(fms[j].modTime)
		})
		for i, fm := range fms {
			matches[i] = fm.match
		}
	}

	return matches
}

// resolveRgPath resolves a ripgrep output path to an absolute path.
func resolveRgPath(path, baseDir string) string {
	if filepath.IsAbs(path) {
		return path
	}
	path = strings.TrimPrefix(path, "./")
	return filepath.Join(baseDir, path)
}

// FindReplace performs find-and-replace across files matching a glob.
func (c *LocalClient) FindReplace(ctx context.Context, pattern string, replacement string, opts *FindReplaceOpts) (*FindReplaceResult, error) {
	baseDir := ""
	if opts != nil && opts.BaseDir != "" {
		baseDir = opts.BaseDir
	}
	if baseDir == "" {
		var err error
		baseDir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("failed to resolve working directory: %w", err)
		}
	}
	var searchRegex *regexp.Regexp
	var err error

	if opts != nil && opts.UseRegex {
		flags := ""
		if opts.IgnoreCase {
			flags = "(?i)"
		}
		searchRegex, err = regexp.Compile(flags + pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid regex pattern: %w", err)
		}
	} else {
		escaped := regexp.QuoteMeta(pattern)
		flags := ""
		if opts != nil && opts.IgnoreCase {
			flags = "(?i)"
		}
		searchRegex, err = regexp.Compile(flags + escaped)
		if err != nil {
			return nil, fmt.Errorf("error compiling pattern: %w", err)
		}
	}

	// Find files to process.
	var filesToProcess []string
	if opts != nil && opts.FileGlob != "" {
		matches, _, err := fileutil.GlobWithDoublestar(opts.FileGlob, baseDir, 0, false)
		if err != nil {
			return nil, fmt.Errorf("invalid glob pattern: %w", err)
		}
		filesToProcess = matches
	} else {
		// Use common text file patterns.
		patterns := []string{
			"**/*.go", "**/*.js", "**/*.ts", "**/*.tsx", "**/*.jsx",
			"**/*.py", "**/*.java", "**/*.c", "**/*.cpp", "**/*.h",
			"**/*.rs", "**/*.rb", "**/*.php", "**/*.swift",
			"**/*.json", "**/*.yaml", "**/*.yml", "**/*.toml",
			"**/*.xml", "**/*.html", "**/*.css", "**/*.scss",
			"**/*.md", "**/*.txt", "**/*.sql", "**/*.sh",
			"**/*.proto",
			"**/*.env", "**/.env*",
			"**/*.dockerfile", "**/Dockerfile", "**/Dockerfile.*",
			"**/Makefile", "**/*.mk",
			"**/*.graphql", "**/*.gql",
			"**/*.tf", "**/*.hcl",
			"**/*.conf", "**/*.cfg", "**/*.ini",
			"**/*.gitignore", "**/*.dockerignore", "**/*.editorconfig",
			"**/*.mod", "**/*.sum",
			"**/*.lock",
			"**/*.k",
		}
		seen := make(map[string]bool)
		for _, p := range patterns {
			matches, _, err := fileutil.GlobWithDoublestar(p, baseDir, 0, false)
			if err != nil {
				continue
			}
			for _, m := range matches {
				if !seen[m] {
					seen[m] = true
					filesToProcess = append(filesToProcess, m)
				}
			}
		}
	}

	var changes []FindReplaceChange
	for _, filePath := range filesToProcess {
		if daemonpolicy.IsReliantCredentialFile(filePath) {
			continue
		}
		info, err := os.Stat(filePath)
		if err != nil || info.IsDir() {
			continue
		}

		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}

		oldContent := string(data)
		matchIndices := searchRegex.FindAllStringIndex(oldContent, -1)
		if len(matchIndices) == 0 {
			continue
		}

		newContent := searchRegex.ReplaceAllString(oldContent, replacement)
		if oldContent == newContent {
			continue
		}

		preview := opts != nil && opts.Preview
		if !preview {
			if err := os.WriteFile(filePath, []byte(newContent), 0o644); err != nil {
				return nil, fmt.Errorf("writing file %s: %w", filePath, err)
			}
		}

		var diff string
		if preview && len(matchIndices) <= 50 {
			diff = generateUnifiedDiff(filePath, oldContent, newContent)
		}

		changes = append(changes, FindReplaceChange{
			File:         filePath,
			Replacements: len(matchIndices),
			Diff:         diff,
		})
	}

	return &FindReplaceResult{
		FilesChanged: len(changes),
		Changes:      changes,
	}, nil
}

// generateUnifiedDiff produces a unified diff between old and new content.
func generateUnifiedDiff(filename, oldContent, newContent string) string {
	diff := difflib.UnifiedDiff{
		A:        difflib.SplitLines(oldContent),
		B:        difflib.SplitLines(newContent),
		FromFile: "a/" + filepath.Base(filename),
		ToFile:   "b/" + filepath.Base(filename),
		Context:  3,
	}
	text, err := difflib.GetUnifiedDiffString(diff)
	if err != nil {
		return ""
	}
	return text
}

// CreateDirectory creates a directory and all parent directories.
func (c *LocalClient) CreateDirectory(ctx context.Context, path string) error {
	return os.MkdirAll(path, 0o755)
}

// DeletePath removes a file or directory recursively.
func (c *LocalClient) DeletePath(ctx context.Context, path string) error {
	err := os.RemoveAll(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// Executor implementation
// ---------------------------------------------------------------------------

// errLocalSecretEnv refuses a command with secrets in-process: only a daemon
// advertising secretexec.Capability opens and masks them.
var errLocalSecretEnv = errors.New("this machine runs commands in-process, which cannot run a command with secrets yet; use a machine with a Reliant daemon")

// RunCommand executes a command synchronously using the system shell.
func (c *LocalClient) RunCommand(ctx context.Context, req *RunCommandRequest) (*CommandResult, error) {
	if req.SecretEnv != nil {
		return nil, errLocalSecretEnv
	}
	if req.Command == "" {
		return nil, fmt.Errorf("command is required")
	}

	timeoutMs := req.TimeoutMs
	if timeoutMs <= 0 {
		timeoutMs = 60000 // 60s default
	}

	// The daemon updated itself while this command ran: it runs on (carry.go).
	carry := carryFrom(ctx)
	if res, resumed, err := c.resumeCommand(ctx, req, carry, time.Duration(timeoutMs)*time.Millisecond); resumed {
		return res, err
	}

	// Name a bad working directory before spawning, or the kernel's ENOENT
	// comes back attributed to the shell binary instead of the directory.
	if wdErr := osutil.ValidateWorkingDir(req.WorkingDir); wdErr != nil {
		msg := wdErr.Error()
		return &CommandResult{ExitCode: 1, Stderr: msg, Combined: msg}, nil
	}

	// Not context.WithTimeout: that deadline runs on the monotonic clock, which
	// stops while the machine sleeps, and its deferred cancel would kill a
	// command adopted into the background below. See ExecDeadline.
	deadline := StartExecDeadline(ctx, time.Duration(timeoutMs)*time.Millisecond)
	defer deadline.Release()
	// A stop of the daemon ends the command, unless it ended by itself.
	running, err := BeginCommand(ctx, deadline)
	if err != nil {
		return nil, err
	}
	defer running.End()

	cmd := createShellCmd(deadline.Context(), req.Command)
	if req.WorkingDir != "" {
		cmd.Dir = req.WorkingDir
	}

	credentials, err := daemonpolicy.ParseCredentials(req.Credentials)
	if err != nil {
		return nil, err
	}
	// The same environment the daemon's exec and background paths build
	// (daemonpolicy.ChildEnv): never the daemon's own identity or connection
	// settings, so nothing the command runs can act as the hosting daemon
	// (#2823), and always the agent-shell marker.
	cmd.Env = daemonpolicy.ChildEnv(ctx, req.Env, credentials)
	// A chat's command finds the gh shim first on PATH, and reports the pull
	// requests it opens with it (internal/ghshim).
	var prReceipt string
	cmd.Env, prReceipt = ghshim.Default().Command(cmd.Env)

	// A heavy command runs under the slot wrapper, waiting for one of the
	// machine's heavy slots first; its timeout counts the wait. On a nearly
	// full disk a heavy command is refused instead.
	job := heavyjob.Job{Command: req.Command, Declared: req.Heavy, Timeout: time.Duration(timeoutMs) * time.Millisecond}
	var laneNote string
	cmd.Env, laneNote = c.heavy.HoldLane(cmd.Env, job)
	heavy, err := c.heavy.Prepare(cmd, job)
	if err != nil {
		// Refused (a nearly full disk): it never starts, and says why.
		return &CommandResult{ExitCode: heavyjob.RefusedExitCode, Stderr: err.Error(), Combined: err.Error()}, nil
	}
	// credentials: none runs where the daemon's credential files are absent; see
	// credsandbox. Outside the heavy-slot rewrite above.
	wrap := credsandbox.Wrap
	if req.NoNetwork {
		wrap = credsandbox.WrapNoNetwork
	}
	if refusal := wrap(cmd, credentials, req.SandboxWritable()); refusal != "" {
		return &CommandResult{ExitCode: credsandbox.RefusedExitCode, Stderr: refusal, Combined: refusal}, nil
	}
	// A return before Start must not keep the sandbox's descriptors open.
	defer credsandbox.Release(cmd)

	var stdoutBuf, stderrBuf bytes.Buffer
	stderrBuf.WriteString(laneNote)
	// Output stamps activity, so if the command is detached into the
	// background its idle time starts from its last output, not the detach.
	activity := shell.NewOutputActivity(nil)
	cmd.Stdout = activity.Writer(&stdoutBuf)
	cmd.Stderr = activity.Writer(&stderrBuf)

	// A bytes.Buffer stdout means os/exec reads through an OS pipe, and
	// cmd.Wait() blocks until the LAST holder of that pipe exits — which is not
	// the shell if the shell spawned something that outlives it. Bound that
	// wait, or a finished command hangs for a grandchild's lifetime and
	// TimeoutMs stops bounding anything. Shared with the daemon's exec.run
	// handler so the two paths cannot bound it differently.
	cmd.WaitDelay = ExecWaitDelay

	// A call that may cross a self-update runs its command so that it can
	// (carry.go).
	var run *carriedRun
	var pipes *hotswap.Pipes
	if carry != nil {
		if pipes, err = hotswap.Attach(cmd); err != nil {
			logging.WarnContext(ctx, "This command's output pipes could not be made; an update waits for it", "error", err)
		} else {
			run = newCarriedRun(carry)
			run.stderr.WriteString(laneNote)
		}
	}

	// Its own cgroup with a process limit where the machine allows, so a
	// runaway command fails alone (internal/proctree), and a cancel's
	// escalation reaches everything it started, wherever it went (below).
	// After the heavy-slot and sandbox rewrites above, which change what cmd
	// execs.
	tree := proctree.Default().Prepare(cmd, treeOwner(req))

	// Cancellation terminates the process GROUP and escalates to a kill only
	// after ExecGraceDelay, instead of os/exec's default of SIGKILL with no
	// warning. A SIGKILLed child runs no signal handler, so a cancelled `git
	// add` leaves .git/index.lock behind and poisons every later write in
	// that repository; every other tool loses its cleanup just as completely,
	// only without the evidence. The escalation is on its own timer so
	// WaitDelay above keeps meaning only the pipe drain — see ExecGraceDelay.
	// Not deferred: this command may be ADOPTED into the background manager
	// below, outliving this function, and the timer must stay armed for as long
	// as cancellation can still fire. Stopped on every path where this function
	// owns the command through to completion.
	stopGrace := osutil.ApplyGracefulCancelIn(cmd, ExecGraceDelay, tree)

	// Snapshot the cgroup's oom_kill counter so a SIGKILL during the
	// command's lifetime can be attributed to the kernel OOM killer.
	// Invalid (and therefore inert) on hosts without cgroup v2 accounting.
	oomSnap := localMemReader.SnapshotOOMKills()

	start := time.Now()
	err = tree.Start(deadline.Context(), cmd)
	// The child holds its own copies of the sandbox's descriptors now.
	credsandbox.Release(cmd)
	if err != nil && pipes != nil {
		pipes.Close()
	}
	if err == nil {
		running.Started(cmd.Process)
		// Steer the kernel OOM killer toward the workload (and descendants,
		// which inherit the score) rather than the daemon. No-op outside
		// Linux; best-effort everywhere.
		if cmd.Process != nil {
			if adjErr := osutil.AdjustChildOOMScore(cmd.Process.Pid); adjErr != nil {
				logging.DebugContext(ctx, "Failed to adjust command oom_score_adj", "pid", cmd.Process.Pid, "error", adjErr)
			}
			// Yield to the daemon, the UI and Docker when the machine is saturated.
			if err := osutil.LowerChildPriority(cmd.Process.Pid); err != nil {
				logging.DebugContext(ctx, "Failed to lower command priority", "pid", cmd.Process.Pid, "error", err)
			}
			if err := osutil.LowerChildIOPriority(cmd.Process.Pid); err != nil {
				logging.DebugContext(ctx, "Failed to lower command I/O priority", "pid", cmd.Process.Pid, "error", err)
			}
		}

		if run != nil {
			run.cmd, run.tree = cmd, tree
			run.meta = carriedCommand{Start: start.Round(0), Heavy: heavy, Cgroup: tree.Cgroup(), Footprint: tree.Footprint(), PRReceipt: prReceipt}
			run.child = pipes.Watch(cmd, run.activity.Writer(run.stdout), run.activity.Writer(run.stderr), ExecWaitDelay)
			detached, waitErr := run.wait(ctx, deadline, detachOptions(req))
			if detached != nil || errors.Is(waitErr, hotswap.ErrFrozen) {
				return detached, waitErr
			}
			tree.Release()
			deadline.Release()
			stopGrace()
			return commandResult(commandEnd{
				err: waitErr, deadline: deadline, stdout: run.stdout.String(), stderr: run.stderr.String(),
				oomSnap: oomSnap, heavy: heavy, tree: tree, state: run.child.State(), duration: time.Since(start),
				prReceipt: prReceipt,
			}), nil
		}

		// Wait in a goroutine so the command can be detached into a background
		// process while it is still running. This is the path an LLM tool call
		// takes — the daemon runtime gives its local executor a LocalClient —
		// so without it the "push to background" button reaches nothing.
		// cmd.Wait() may be called exactly once, so its result travels on this
		// channel and is handed to the background manager on adoption.
		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		bgResp, backgrounded := PollForBackgroundDetach(ctx, DetachOptions{
			Cmd:         cmd,
			Command:     req.Command,
			WorkingDir:  req.WorkingDir,
			StartTime:   start,
			StdoutBuf:   &stdoutBuf,
			StderrBuf:   &stderrBuf,
			WaitErrCh:   waitCh,
			Tree:        tree,
			ChatID:      req.ChatID,
			ThreadID:    req.ThreadID,
			Credentials: credentials,
			KeepAlive:   req.KeepAlive,
			Activity:    activity,
			PRReceipt:   prReceipt,
		})
		if backgrounded {
			// Adopted: the background manager owns the command now. Release
			// the foreground deadline so neither the timeout nor this return
			// stops it; the grace timer stays armed rather than being stopped.
			deadline.Release()
			return &bgResp, nil
		}
		err = <-waitCh
		tree.Release()
	}
	// Finished: nothing may stop it now, and Err() below stays the reason it
	// was stopped, if it was.
	deadline.Release()
	stopGrace()
	return commandResult(commandEnd{
		err: err, deadline: deadline, stdout: stdoutBuf.String(), stderr: stderrBuf.String(),
		oomSnap: oomSnap, heavy: heavy, tree: tree, state: cmd.ProcessState, duration: time.Since(start),
		prReceipt: prReceipt,
	}), nil
}

// commandEnd is how a foreground command ended.
type commandEnd struct {
	err            error // from Start or Wait
	deadline       *ExecDeadline
	stdout, stderr string
	oomSnap        cgroupmem.OOMSnapshot
	heavy          bool
	tree           *proctree.Tree
	state          *os.ProcessState // nil when it never ran
	duration       time.Duration
	prReceipt      string // ghshim.Shim.Command's
}

func commandResult(end commandEnd) *CommandResult {
	// Shared with the daemon's exec.run handler so the two exec paths cannot
	// drift on what a failure looks like — see daemon.ClassifyExecOutcome.
	outcome := ClassifyExecOutcome(end.err, end.deadline.Err(), end.stdout, end.stderr, localMemReader, end.oomSnap, diskwatch.Default())
	outcome.NoteHeavyTimeout(end.heavy)
	outcome.NoteThreadLimit(end.tree.LimitNote())

	return &CommandResult{
		ExitCode:         outcome.ExitCode,
		Stdout:           end.stdout,
		Stderr:           outcome.Stderr,
		Combined:         CombineOutput(end.stdout, outcome.Stderr),
		DurationMs:       end.duration.Milliseconds(),
		TimedOut:         outcome.TimedOut,
		OOMKilled:        outcome.OOMKilled,
		OutputIncomplete: outcome.OutputIncomplete,
		Usage:            end.tree.Usage(end.state),
		PRURLs:           ghshim.TakeReceipt(end.prReceipt),
	}
}

// StartBackground starts a command in the background via the BackgroundManager.
func (c *LocalClient) StartBackground(ctx context.Context, req *RunCommandRequest) (string, error) {
	if req.SecretEnv != nil {
		return "", errLocalSecretEnv
	}
	if req.Command == "" {
		return "", fmt.Errorf("command is required")
	}

	credentials, err := daemonpolicy.ParseCredentials(req.Credentials)
	if err != nil {
		return "", err
	}
	bgm := shell.GetBackgroundManager()
	process, err := bgm.StartProcess(ctx, shell.StartProcessOptions{
		// Its run's CPU weight and tier, for its cgroup.
		CPUWeight:   req.CPUWeight,
		CPUTier:     req.CPUTier,
		Command:     req.Command,
		WorkingDir:  req.WorkingDir,
		Env:         req.Env,
		Credentials: credentials,
		Writable:    req.SandboxWritable(),
		NoNetwork:   req.NoNetwork,
		HeavyGate:   c.heavy,
		Heavy:       req.Heavy,
		AgentID:     req.ChatID,
		// The chat that started it, so the idle reaper may stop it once
		// that chat has finished (shell/background_reaper.go).
		ChatID:         req.ChatID,
		ThreadID:       req.ThreadID,
		KeepAlive:      req.KeepAlive,
		WorktreeID:     req.WorktreeID,
		PackageCommand: req.PackageCommand,
	})
	if err != nil {
		return "", fmt.Errorf("starting background process: %w", err)
	}
	return process.ID, nil
}

// TouchProcesses records an agent's use of background processes.
func (c *LocalClient) TouchProcesses(ctx context.Context, processIDs []string) error {
	shell.GetBackgroundManager().TouchFor("", daemonpolicy.ProcessScopeFromContext(ctx), processIDs...)
	return nil
}

// GetProcessOutput retrieves output from a background process.
func (c *LocalClient) GetProcessOutput(ctx context.Context, processID string, opts *OutputOpts) (*ProcessOutput, error) {
	bgm := shell.GetBackgroundManager()
	if _, err := bgm.GetProcessFor(processID, "", daemonpolicy.ProcessScopeFromContext(ctx)); err != nil {
		return nil, err
	}

	stdout, stderr, err := bgm.GetOutput(processID)
	if err != nil {
		return nil, err
	}

	combined := stdout + stderr

	// Handle tail mode.
	if opts != nil && opts.TailLines > 0 {
		lines := strings.Split(combined, "\n")
		start := len(lines) - opts.TailLines
		if start < 0 {
			start = 0
		}
		tailContent := strings.Join(lines[start:], "\n")
		return &ProcessOutput{
			Output:     tailContent,
			HasMore:    start > 0,
			NextOffset: len(combined),
			TotalBytes: len(combined),
		}, nil
	}

	// Handle regex mode.
	if opts != nil && opts.Regex != "" {
		re, err := regexp.Compile(opts.Regex)
		if err != nil {
			return nil, fmt.Errorf("invalid regex: %w", err)
		}
		lines := strings.Split(combined, "\n")
		var filteredLines []string
		for _, line := range lines {
			if re.MatchString(line) {
				filteredLines = append(filteredLines, line)
			}
		}
		filtered := strings.Join(filteredLines, "\n")

		start := 0
		end := len(filtered)
		if opts.Offset > 0 {
			start = opts.Offset
		}
		if start > len(filtered) {
			start = len(filtered)
		}
		if opts.Limit > 0 && start+opts.Limit < end {
			end = start + opts.Limit
		}

		return &ProcessOutput{
			Output:     filtered[start:end],
			HasMore:    end < len(filtered),
			NextOffset: end,
			TotalBytes: len(filtered),
		}, nil
	}

	// Standard pagination.
	start := 0
	end := len(combined)
	if opts != nil {
		if opts.Offset > 0 {
			start = opts.Offset
		}
		if opts.Limit > 0 {
			end = start + opts.Limit
		}
	}
	if start > len(combined) {
		start = len(combined)
	}
	if end > len(combined) {
		end = len(combined)
	}

	return &ProcessOutput{
		Output:     combined[start:end],
		HasMore:    end < len(combined),
		NextOffset: end,
		TotalBytes: len(combined),
	}, nil
}

// KillProcess terminates a background process.
func (c *LocalClient) KillProcess(ctx context.Context, processID string) error {
	bgm := shell.GetBackgroundManager()
	if _, err := bgm.GetProcessFor(processID, "", daemonpolicy.ProcessScopeFromContext(ctx)); err != nil {
		return err
	}
	err := bgm.KillProcess(processID)
	if err != nil && strings.Contains(err.Error(), "not running") {
		return nil // already exited, not an error per the interface contract
	}
	return err
}

// ListProcesses lists the background processes in ctx's scope, all without one.
func (c *LocalClient) ListProcesses(ctx context.Context) ([]*ProcessInfo, error) {
	bgm := shell.GetBackgroundManager()
	all := bgm.GetAllProcesses()
	scope := daemonpolicy.ProcessScopeFromContext(ctx)

	result := make([]*ProcessInfo, 0, len(all))
	for _, p := range all {
		if !scope.Allows(p.Owner()) {
			continue
		}
		live := p.Live()
		// DaemonID stays empty: a LocalClient runs the process on the user's
		// own machine, so its loopback is directly reachable and needs no proxy.
		info := &ProcessInfo{
			ID:             p.ID,
			Command:        p.Command,
			Status:         live.Status,
			ExitCode:       live.ExitCode,
			StartTime:      p.StartTime,
			EndTime:        live.EndTime,
			Ports:          shellPortsToDaemon(live.Ports),
			WorkingDir:     p.WorkingDir,
			WorktreeID:     p.WorktreeID,
			PackageCommand: p.PackageCommand,
		}
		StampReapOutlook(info, bgm, p)
		result = append(result, info)
	}
	return result, nil
}

// StampReapOutlook fills info's chat and idle-reaper fields from p: who
// started it, how long it has been idle, and when the reaper would stop it.
func StampReapOutlook(info *ProcessInfo, bgm *shell.BackgroundManager, p *shell.BackgroundProcess) {
	info.ChatID, info.ThreadID, info.KeepAlive = p.ChatID, p.ThreadID, p.KeepAlive
	info.Credentials = p.Credentials
	outlook := bgm.ReapOutlook(p)
	info.LastActive = outlook.LastActive
	info.ChatRunning = outlook.ChatRunning
	if info.Status == "running" {
		info.StopsAfter, info.StopExempt = outlook.StopsAfter, outlook.Exempt
	}
}

// shellPortsToDaemon converts the shell package's PortInfo (internal process
// manager representation) to the daemon wire type.
func shellPortsToDaemon(ports []shell.PortInfo) []PortInfo {
	if len(ports) == 0 {
		return nil
	}
	out := make([]PortInfo, len(ports))
	for i, p := range ports {
		out[i] = PortInfo{
			Port:     p.Port,
			Protocol: p.Protocol,
			State:    p.State,
			Address:  p.Address,
		}
	}
	return out
}

// SandboxWritable is what the request declares a credentials-none command
// writes, for credsandbox.Wrap.
func (r *RunCommandRequest) SandboxWritable() credsandbox.Writable {
	return credsandbox.Writable{
		Paths:        r.WritableCheckouts,
		HandOffsOnly: r.WritableCheckoutsScope == WritableScopeBoundShell,
		Files:        r.OwnFiles,
	}
}
