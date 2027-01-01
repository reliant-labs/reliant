// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/cmdutil"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/filepreview"
	"github.com/reliant-labs/reliant/internal/filetree"
	"github.com/reliant-labs/reliant/internal/fileutil"
	"github.com/reliant-labs/reliant/internal/pdfutil"
)

func init() {
	RegisterCommand("fs.read_file", handleFSReadFile)
	RegisterCommand("fs.read_binary_file", handleFSReadBinaryFile)
	RegisterCommand("fs.pdf_page_count", handleFSPDFPageCount)
	RegisterCommand("fs.read_pdf_pages", handleFSReadPDFPages)
	RegisterCommand("fs.write_file", handleFSWriteFile)
	RegisterCommand("fs.write_binary_file", handleFSWriteBinaryFile)
	RegisterCommand(daemon.CreateBinaryFileCommand, handleFSCreateBinaryFile)
	RegisterCommand("fs.patch_file", handleFSPatchFile)
	RegisterCommand("fs.stat", handleFSStat)
	RegisterCommand("fs.list_dir", handleFSListDir)
	RegisterCommand("fs.glob", handleFSGlob)
	RegisterCommand("fs.search", handleFSSearch)
	RegisterCommand("fs.find_replace", handleFSFindReplace)
	RegisterCommand("fs.mkdir", handleFSMkdir)
	RegisterCommand("fs.delete", handleFSDelete)
	RegisterCommand("fs.get_tree", handleFSGetTree)
	RegisterCommand("fs.preview_info", handleFSPreviewInfo)
	RegisterCommand("fs.copy", handleFSCopy)
}

// =============================================================================
// fs.read_file
// =============================================================================

type fsReadFileRequest struct {
	Path string               `json:"path"`
	Opts *daemon.ReadFileOpts `json:"opts,omitempty"`
	// ViewerRoot is set by the file viewer (internal/handlers/file_system) to
	// the workspace root of the request: such a read refuses credential stores
	// (daemonpolicy.DenyViewerRead).
	ViewerRoot string `json:"viewer_root,omitempty"`
}

func handleFSReadFile(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsReadFileRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Re-resolve through the kernel immediately before use. The dispatch-time
	// check already rejected obviously-out-of-bounds paths; this closes the
	// window between that check and this open, during which a symlink could
	// have been swapped in. A no-op for unconfined callers.
	path, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	// A viewer read reads the file its guard checked, not the path again.
	if req.ViewerRoot != "" {
		f, err := openForRead(path, req.ViewerRoot)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		resp, err := daemon.ReadOpenFileContent(f, req.Opts)
		if err != nil {
			return nil, err
		}
		return json.Marshal(struct {
			*daemon.FileContent
			viewerGuard
		}{resp, viewerGuard{true}})
	}

	resp, err := daemon.ReadFileContent(path, req.Opts)
	if err != nil {
		return nil, err
	}
	return json.Marshal(resp)
}

// =============================================================================
// fs.read_binary_file
// =============================================================================

type fsReadBinaryFileRequest struct {
	Path     string `json:"path"`
	MaxBytes int64  `json:"max_bytes"`
	// ViewerRoot: see fsReadFileRequest.
	ViewerRoot string `json:"viewer_root,omitempty"`
}

type fsReadBinaryFileResponse struct {
	Data string `json:"data"` // base64-encoded
	viewerGuard
}

func handleFSReadBinaryFile(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsReadBinaryFileRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Re-resolve through the kernel immediately before use, closing the window
	// between the dispatch-time check and this open during which a symlink
	// could have been swapped in. req.Path is replaced so every later use in
	// this handler operates on the verified path. A no-op for unconfined
	// callers.
	resolved, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	req.Path = resolved

	// A viewer read is checked on the file it opened and read from that same
	// file (openForRead).
	f, err := openForRead(req.Path, req.ViewerRoot)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", req.Path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", req.Path)
	}
	if req.MaxBytes > 0 && info.Size() > req.MaxBytes {
		return nil, fmt.Errorf("file %s is %d bytes, exceeds maximum of %d bytes", req.Path, info.Size(), req.MaxBytes)
	}

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", req.Path, err)
	}

	resp := fsReadBinaryFileResponse{
		Data:        base64.StdEncoding.EncodeToString(data),
		viewerGuard: viewerGuard{req.ViewerRoot != ""},
	}
	return json.Marshal(resp)
}

// =============================================================================
// fs.pdf_page_count
// =============================================================================

type fsPDFPageCountRequest struct {
	Path string `json:"path"`
}

type fsPDFPageCountResponse struct {
	PageCount int `json:"page_count"`
}

func handleFSPDFPageCount(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsPDFPageCountRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Re-resolve through the kernel immediately before use; a no-op for
	// unconfined callers. req.Path is replaced so every later use in this
	// handler operates on the verified path.
	resolved, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	req.Path = resolved

	data, err := os.ReadFile(req.Path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", req.Path, err)
	}
	count, err := pdfutil.PageCount(data)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fsPDFPageCountResponse{PageCount: count})
}

// =============================================================================
// fs.read_pdf_pages
// =============================================================================

type fsReadPDFPagesRequest struct {
	Path  string `json:"path"`
	Pages string `json:"pages"`
}

type fsReadPDFPagesResponse struct {
	Data string `json:"data"` // base64-encoded PDF bytes
}

func handleFSReadPDFPages(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsReadPDFPagesRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Re-resolve through the kernel immediately before use; a no-op for
	// unconfined callers. req.Path is replaced so every later use in this
	// handler operates on the verified path.
	resolved, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	req.Path = resolved

	data, err := os.ReadFile(req.Path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", req.Path, err)
	}
	out, err := pdfutil.ExtractPages(data, req.Pages)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fsReadPDFPagesResponse{Data: base64.StdEncoding.EncodeToString(out)})
}

// =============================================================================
// fs.write_file
// =============================================================================

type fsWriteFileRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

func handleFSWriteFile(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsWriteFileRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Resolved with allowMissing, since a write commonly creates the file; the
	// check then applies to the parent, which is where an escaping symlink
	// would have to be. A no-op for unconfined callers.
	path, err := daemonpolicy.ResolveDir(ctx, req.Path)
	if err != nil {
		return nil, err
	}

	if err := refuseInMissingWorkspace(path); err != nil {
		return nil, err
	}

	resp := daemon.WriteResult{}

	// Read old content if file exists
	oldBytes, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("read old content %s: %w", path, err)
		}
		resp.Created = true
	} else {
		resp.OldContent = string(oldBytes)
	}

	// Ensure parent directories exist
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}

	content := []byte(req.Content)
	if err := os.WriteFile(path, content, 0644); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}

	info, err := os.Stat(path)
	if err == nil {
		resp.ModTime = info.ModTime()
	}
	resp.BytesWritten = len(content)

	return json.Marshal(resp)
}

// =============================================================================
// fs.write_binary_file
// =============================================================================

// fsWriteBinaryFileRequest carries content that is not text.
//
// Data is base64, mirroring fs.read_binary_file's response, because the daemon
// command envelope is JSON and a JSON string must be valid UTF-8. Handing raw
// image bytes to fs.write_file's Content field does not fail — encoding/json
// silently substitutes U+FFFD for every invalid byte, so the daemon writes a
// file that is the wrong length and the wrong content, with no error anywhere.
type fsWriteBinaryFileRequest struct {
	Path string `json:"path"`
	Data string `json:"data"` // base64-encoded
}

// payloadFraming reports whether the JSON envelope opens and closes, for an
// error that must not quote the payload: it is file content. An envelope that
// opens but never closes is a truncated transfer; anything else that fails to
// parse is a malformed request.
func payloadFraming(payload []byte) (opens, closes bool) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return false, false
	}
	return trimmed[0] == '{', trimmed[len(trimmed)-1] == '}'
}

// fsWriteBinaryFileResponse is daemon.WriteResult without OldContent: the
// previous content of a binary file is not a diffable string, and returning
// megabytes of base64 nobody reads would only inflate the envelope.
type fsWriteBinaryFileResponse struct {
	Created      bool      `json:"created"`
	ModTime      time.Time `json:"mod_time"`
	BytesWritten int       `json:"bytes_written"`
}

func handleFSWriteBinaryFile(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsWriteBinaryFileRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		// Self-describing: a bare "invalid payload" from a command whose
		// envelope is megabytes of base64 says nothing about WHERE it went
		// wrong, and the payload is far too large to log. The size and the
		// edges are what distinguish a truncated transfer from a malformed
		// one, and they are what this error was missing.
		opens, closes := payloadFraming(payload)
		return nil, fmt.Errorf("invalid payload (%d bytes, json_opens=%t, json_closes=%t): %w",
			len(payload), opens, closes, err)
	}

	// Resolved with allowMissing, since a write commonly creates the file; the
	// check then applies to the parent, which is where an escaping symlink
	// would have to be. A no-op for unconfined callers.
	path, err := daemonpolicy.ResolveDir(ctx, req.Path)
	if err != nil {
		return nil, err
	}

	if err := refuseInMissingWorkspace(path); err != nil {
		return nil, err
	}

	// Decoded before anything touches the filesystem, so a malformed payload
	// cannot leave a truncated file behind.
	content, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		return nil, fmt.Errorf("decode base64 content for %s: %w", path, err)
	}

	resp := fsWriteBinaryFileResponse{}
	if _, err := os.Stat(path); err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("stat %s: %w", path, err)
		}
		resp.Created = true
	}

	// Parent directories are created, matching fs.write_file — callers rely on
	// writing to a path whose directory does not exist yet.
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", filepath.Dir(path), err)
	}

	if err := os.WriteFile(path, content, 0644); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}

	if info, err := os.Stat(path); err == nil {
		resp.ModTime = info.ModTime()
	}
	resp.BytesWritten = len(content)

	return json.Marshal(resp)
}

// =============================================================================
// fs.create_binary_file
// =============================================================================

// handleFSCreateBinaryFile is fs.write_binary_file for a file that must not
// exist yet: the payload is the same, and the write is daemon.WriteNewFile,
// which refuses an existing path in the same open that creates the file.
func handleFSCreateBinaryFile(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsWriteBinaryFileRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		opens, closes := payloadFraming(payload)
		return nil, fmt.Errorf("invalid payload (%d bytes, json_opens=%t, json_closes=%t): %w",
			len(payload), opens, closes, err)
	}
	path, err := daemonpolicy.ResolveDir(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	content, err := base64.StdEncoding.DecodeString(req.Data)
	if err != nil {
		return nil, fmt.Errorf("decode base64 content for %s: %w", path, err)
	}
	if err := refuseInMissingWorkspace(path); err != nil {
		return nil, err
	}
	modTime, err := daemon.WriteNewFile(path, content)
	if err != nil {
		return nil, err
	}
	return json.Marshal(fsWriteBinaryFileResponse{Created: true, ModTime: modTime, BytesWritten: len(content)})
}

// =============================================================================
// fs.patch_file
// =============================================================================

type fsPatchFileRequest struct {
	Path  string             `json:"path"`
	Edits []daemon.PatchEdit `json:"edits"`
}

func handleFSPatchFile(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsPatchFileRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Resolved through the kernel immediately before use; a no-op for
	// unconfined callers. req.Path is replaced so every later use in this
	// handler operates on the verified path.
	resolved, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	req.Path = resolved

	data, err := os.ReadFile(req.Path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", req.Path, err)
	}

	content := string(data)
	resp := daemon.PatchResult{}

	for i, edit := range req.Edits {
		count := strings.Count(content, edit.OldString)
		if count == 0 {
			resp.Failed = append(resp.Failed, daemon.PatchFailed{
				Index:  i,
				Reason: "old_string not found",
			})
			continue
		}
		if edit.ReplaceAll {
			content = strings.ReplaceAll(content, edit.OldString, edit.NewString)
			resp.Applied = append(resp.Applied, daemon.PatchApplied{Index: i, Replaced: count})
		} else {
			if count > 1 {
				resp.Failed = append(resp.Failed, daemon.PatchFailed{
					Index:  i,
					Reason: fmt.Sprintf("old_string matches %d times (use replace_all for multiple)", count),
				})
				continue
			}
			content = strings.Replace(content, edit.OldString, edit.NewString, 1)
			resp.Applied = append(resp.Applied, daemon.PatchApplied{Index: i, Replaced: 1})
		}
	}

	if len(resp.Applied) > 0 {
		if err := os.WriteFile(req.Path, []byte(content), 0644); err != nil {
			return nil, fmt.Errorf("write %s: %w", req.Path, err)
		}
	}

	resp.NewContent = content
	return json.Marshal(resp)
}

// =============================================================================
// fs.stat
// =============================================================================

type fsStatRequest struct {
	Path string `json:"path"`
	// ViewerRoot: see fsReadFileRequest.
	ViewerRoot string `json:"viewer_root,omitempty"`
}

func handleFSStat(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsStatRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Re-resolve through the kernel immediately before the stat; a no-op for
	// unconfined callers. Without this a confined caller could probe for the
	// existence, size, and mtime of any file on the machine — the Exists:false
	// answer below is exactly the oracle that makes an ungated stat useful to
	// an attacker. A path that is in bounds but absent still resolves, so the
	// Exists:false contract is unchanged for those.
	resolved, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	req.Path = resolved
	if err := denyViewerRead(req.Path, req.ViewerRoot); err != nil {
		return nil, err
	}

	guard := viewerGuard{req.ViewerRoot != ""}
	info, err := os.Stat(req.Path)
	if err != nil {
		if os.IsNotExist(err) {
			return json.Marshal(struct {
				daemon.FileStat
				viewerGuard
			}{daemon.FileStat{Exists: false}, guard})
		}
		return nil, fmt.Errorf("stat %s: %w", req.Path, err)
	}

	resp := daemon.FileStat{
		Exists:  true,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		IsDir:   info.IsDir(),
		Mode:    info.Mode().String(),
	}
	return json.Marshal(struct {
		daemon.FileStat
		viewerGuard
	}{resp, guard})
}

// =============================================================================
// fs.list_dir
// =============================================================================

type fsListDirRequest struct {
	Path string `json:"path"`
}

type fsListDirResponse struct {
	Path    string            `json:"path"`
	Entries []daemon.DirEntry `json:"entries"`
}

func handleFSListDir(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsListDirRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	path := req.Path
	if path == "" {
		// For a confined caller an absent path means the allowed directory,
		// NOT the daemon's home — the daemon is never chdir'd into the grant,
		// so defaulting to $HOME would list a directory outside it.
		if daemonpolicy.FromContext(ctx) == nil {
			home, err := os.UserHomeDir()
			if err != nil {
				return nil, fmt.Errorf("failed to get home directory: %w", err)
			}
			path = home
		}
	}

	resolved, err := daemonpolicy.ResolveDir(ctx, path)
	if err != nil {
		return nil, err
	}
	path = resolved

	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", path, err)
	}

	result := make([]daemon.DirEntry, 0, len(entries))
	for _, e := range entries {
		isDir := e.IsDir()
		info, err := e.Info()
		// A symbolic link is listed as what it points at: e.IsDir reports the
		// link itself, so a link to a directory was a file the directory
		// picker could not enter. A dangling link stays a file.
		if e.Type()&fs.ModeSymlink != 0 {
			if target, statErr := os.Stat(filepath.Join(path, e.Name())); statErr == nil {
				info, err = target, nil
				isDir = target.IsDir()
			}
		}
		var size int64
		if err == nil && !isDir {
			size = info.Size()
		}
		result = append(result, daemon.DirEntry{
			Name:  e.Name(),
			IsDir: isDir,
			Size:  size,
		})
	}
	return json.Marshal(fsListDirResponse{
		Path:    path,
		Entries: result,
	})
}

// =============================================================================
// fs.glob
// =============================================================================

type fsGlobRequest struct {
	Pattern string           `json:"pattern"`
	Opts    *daemon.GlobOpts `json:"opts,omitempty"`
}

func handleFSGlob(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsGlobRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	baseDir := ""
	includeIgnored := false
	maxResults := 0
	if req.Opts != nil {
		if req.Opts.BaseDir != "" {
			baseDir = req.Opts.BaseDir
		}
		includeIgnored = req.Opts.IncludeIgnored
		maxResults = req.Opts.MaxResults
	}
	if baseDir == "" {
		// For a confined caller an absent base directory means the allowed
		// directory, NOT the daemon's cwd — the daemon is never chdir'd into
		// the grant, so falling back to cwd would search outside it.
		if daemonpolicy.FromContext(ctx) == nil {
			var cwdErr error
			baseDir, cwdErr = os.Getwd()
			if cwdErr != nil {
				return nil, fmt.Errorf("failed to resolve working directory: %w", cwdErr)
			}
		}
	}
	if resolved, err := daemonpolicy.ResolveDir(ctx, baseDir); err != nil {
		return nil, err
	} else {
		baseDir = resolved
	}

	// Use ripgrep for fast glob (same approach as glob tool)
	rgCmd := fileutil.GetRgCmd(req.Pattern, includeIgnored)
	if rgCmd != nil {
		rgCmd.Dir = baseDir
		out, err := rgCmd.Output()
		if err == nil {
			var files []string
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
					absPath = filepath.Join(baseDir, relPath)
				}
				files = append(files, absPath)
				if maxResults > 0 && len(files) >= maxResults {
					break
				}
			}
			truncated := maxResults > 0 && len(files) >= maxResults
			return json.Marshal(daemon.GlobResult{Files: withoutCredentialFiles(files), Truncated: truncated})
		}
		// Fall through to doublestar on rg failure
	}

	// Fallback: use doublestar
	limit := maxResults
	if limit == 0 {
		limit = 10000 // sensible default
	}
	files, truncated, err := fileutil.GlobWithDoublestar(req.Pattern, baseDir, limit, includeIgnored)
	if err != nil {
		return nil, fmt.Errorf("glob: %w", err)
	}
	return json.Marshal(daemon.GlobResult{Files: withoutCredentialFiles(files), Truncated: truncated})
}

// =============================================================================
// fs.search
// =============================================================================

type fsSearchRequest struct {
	Pattern string             `json:"pattern"`
	Opts    *daemon.SearchOpts `json:"opts,omitempty"`
}

func handleFSSearch(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsSearchRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	baseDir := ""
	outputMode := "files_with_matches"
	var fileGlob, fileType string
	var contextBefore, contextAfter, maxResults int
	var caseInsensitive, fixedStrings, wordBoundary bool

	if req.Opts != nil {
		if req.Opts.BaseDir != "" {
			baseDir = req.Opts.BaseDir
		}
		if req.Opts.OutputMode != "" {
			outputMode = req.Opts.OutputMode
		}
		fileGlob = req.Opts.FileGlob
		fileType = req.Opts.FileType
		contextBefore = req.Opts.ContextBefore
		contextAfter = req.Opts.ContextAfter
		caseInsensitive = req.Opts.CaseInsensitive
		fixedStrings = req.Opts.FixedStrings
		wordBoundary = req.Opts.WordBoundary
		maxResults = req.Opts.MaxResults
	}
	if baseDir == "" {
		// For a confined caller an absent base directory means the allowed
		// directory, NOT the daemon's cwd — the daemon is never chdir'd into
		// the grant, so falling back to cwd would search outside it.
		if daemonpolicy.FromContext(ctx) == nil {
			var cwdErr error
			baseDir, cwdErr = os.Getwd()
			if cwdErr != nil {
				return nil, fmt.Errorf("failed to resolve working directory: %w", cwdErr)
			}
		}
	}
	if resolved, err := daemonpolicy.ResolveDir(ctx, baseDir); err != nil {
		return nil, err
	} else {
		baseDir = resolved
	}

	rgPath, err := cmdutil.FindRipgrep()
	if err != nil {
		return nil, fmt.Errorf("ripgrep not found: %w", err)
	}

	args := []string{"--no-ignore", "--no-config", "--hidden"}

	switch outputMode {
	case "files_with_matches":
		args = append(args, "-l")
	case "count":
		args = append(args, "-c")
	case "content":
		args = append(args, "-H", "-n")
		if contextBefore > 0 {
			args = append(args, "-B", strconv.Itoa(contextBefore))
		}
		if contextAfter > 0 {
			args = append(args, "-A", strconv.Itoa(contextAfter))
		}
	}

	if caseInsensitive {
		args = append(args, "-i")
	}
	if wordBoundary {
		args = append(args, "-w")
	}
	if fixedStrings {
		args = append(args, "-F")
	}
	if fileType != "" {
		args = append(args, "--type", fileType)
	}
	if fileGlob != "" {
		args = append(args, "--glob", fileGlob)
	}

	// End of flags, then pattern
	args = append(args, "--", req.Pattern)

	// Set up search dir
	cmdDir := ""
	searchArg := baseDir
	if fileGlob != "" {
		cmdDir = baseDir
		searchArg = "."
	}
	args = append(args, searchArg)

	cmd := exec.Command(rgPath, args...)
	if cmdDir != "" {
		cmd.Dir = cmdDir
	}
	// Snapshot the cgroup oom_kill counter so a SIGKILLed ripgrep can be
	// reported as a workspace OOM instead of a bare "signal: killed".
	oomSnap := memReader.SnapshotOOMKills()
	output, err := cmd.Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			if exitErr.ExitCode() == 1 || exitErr.ExitCode() == 2 {
				// No matches found or no files matched filter
				return json.Marshal(daemon.SearchResult{})
			}
		}
		return nil, fmt.Errorf("ripgrep failed: %w", wrapChildOOMKill(err, oomSnap))
	}

	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	var matches []daemon.SearchMatch

	for _, line := range lines {
		if line == "" || line == "--" {
			continue
		}

		switch outputMode {
		case "files_with_matches":
			fullPath := line
			if strings.HasPrefix(line, "./") {
				fullPath = filepath.Join(baseDir, strings.TrimPrefix(line, "./"))
			} else if !filepath.IsAbs(line) {
				fullPath = filepath.Join(baseDir, line)
			}
			matches = append(matches, daemon.SearchMatch{File: fullPath})

		case "count":
			parts := strings.SplitN(line, ":", 2)
			if len(parts) == 2 {
				filePath := parts[0]
				if strings.HasPrefix(filePath, "./") {
					filePath = filepath.Join(baseDir, strings.TrimPrefix(filePath, "./"))
				} else if !filepath.IsAbs(filePath) {
					filePath = filepath.Join(baseDir, filePath)
				}
				cnt, _ := strconv.Atoi(strings.TrimSpace(parts[1]))
				matches = append(matches, daemon.SearchMatch{File: filePath, MatchCount: cnt})
			}

		case "content":
			// Format: file:line:content
			parts := strings.SplitN(line, ":", 3)
			if len(parts) >= 3 {
				filePath := parts[0]
				if strings.HasPrefix(filePath, "./") {
					filePath = filepath.Join(baseDir, strings.TrimPrefix(filePath, "./"))
				} else if !filepath.IsAbs(filePath) {
					filePath = filepath.Join(baseDir, filePath)
				}
				lineNum, _ := strconv.Atoi(parts[1])
				matches = append(matches, daemon.SearchMatch{
					File:    filePath,
					Line:    lineNum,
					Content: parts[2],
				})
			}
		}

		if maxResults > 0 && len(matches) >= maxResults {
			break
		}
	}

	truncated := maxResults > 0 && len(matches) >= maxResults
	return json.Marshal(daemon.SearchResult{Matches: withoutCredentialMatches(matches), Truncated: truncated})
}

// withoutCredentialFiles drops the Reliant credential files from a list of
// paths a search or glob found. A search rooted at the home directory would
// otherwise print the daemon's PAT as a match.
func withoutCredentialFiles(files []string) []string {
	out := files[:0:0]
	for _, f := range files {
		if !daemonpolicy.IsReliantCredentialFile(f) {
			out = append(out, f)
		}
	}
	return out
}

func withoutCredentialMatches(matches []daemon.SearchMatch) []daemon.SearchMatch {
	out := matches[:0:0]
	for _, m := range matches {
		if !daemonpolicy.IsReliantCredentialFile(m.File) {
			out = append(out, m)
		}
	}
	return out
}

// =============================================================================
// fs.find_replace
// =============================================================================

type fsFindReplaceRequest struct {
	Pattern     string                  `json:"pattern"`
	Replacement string                  `json:"replacement"`
	Opts        *daemon.FindReplaceOpts `json:"opts,omitempty"`
}

func handleFSFindReplace(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsFindReplaceRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	fileGlob := "**/*"
	var useRegex, ignoreCase, preview bool
	if req.Opts != nil {
		if req.Opts.FileGlob != "" {
			fileGlob = req.Opts.FileGlob
		}
		useRegex = req.Opts.UseRegex
		ignoreCase = req.Opts.IgnoreCase
		preview = req.Opts.Preview
	}

	// Compile the pattern
	var re *regexp.Regexp
	if useRegex {
		pattern := req.Pattern
		if ignoreCase {
			pattern = "(?i)" + pattern
		}
		var err error
		re, err = regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid regex pattern: %w", err)
		}
	}

	baseDir := ""
	if req.Opts != nil && req.Opts.BaseDir != "" {
		baseDir = req.Opts.BaseDir
	}
	if baseDir == "" {
		// For a confined caller an absent base directory means the allowed
		// directory, NOT the daemon's cwd — the daemon is never chdir'd into
		// the grant, so falling back to cwd would search outside it.
		if daemonpolicy.FromContext(ctx) == nil {
			var cwdErr error
			baseDir, cwdErr = os.Getwd()
			if cwdErr != nil {
				return nil, fmt.Errorf("failed to resolve working directory: %w", cwdErr)
			}
		}
	}
	if resolved, err := daemonpolicy.ResolveDir(ctx, baseDir); err != nil {
		return nil, err
	} else {
		baseDir = resolved
	}

	// Find matching files using glob
	files, _, err := fileutil.GlobWithDoublestar(fileGlob, baseDir, 10000, false)
	if err != nil {
		return nil, fmt.Errorf("glob files: %w", err)
	}

	resp := daemon.FindReplaceResult{}

	for _, filePath := range withoutCredentialFiles(files) {
		data, err := os.ReadFile(filePath)
		if err != nil {
			continue
		}

		content := string(data)
		var newContent string
		var replacements int

		if useRegex && re != nil {
			matches := re.FindAllStringIndex(content, -1)
			replacements = len(matches)
			if replacements > 0 {
				newContent = re.ReplaceAllString(content, req.Replacement)
			}
		} else {
			findStr := req.Pattern
			searchIn := content
			if ignoreCase {
				searchIn = strings.ToLower(content)
				findStr = strings.ToLower(findStr)
			}
			replacements = strings.Count(searchIn, findStr)
			if replacements > 0 {
				if ignoreCase {
					// Case-insensitive literal replace
					re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(req.Pattern))
					if err == nil {
						newContent = re.ReplaceAllString(content, req.Replacement)
					}
				} else {
					newContent = strings.ReplaceAll(content, req.Pattern, req.Replacement)
				}
			}
		}

		if replacements == 0 {
			continue
		}

		change := daemon.FindReplaceChange{
			File:         filePath,
			Replacements: replacements,
		}

		if !preview {
			if err := os.WriteFile(filePath, []byte(newContent), 0644); err != nil {
				continue
			}
		}

		resp.FilesChanged++
		resp.Changes = append(resp.Changes, change)
	}

	return json.Marshal(resp)
}

// =============================================================================
// fs.mkdir
// =============================================================================

type fsMkdirRequest struct {
	Path string `json:"path"`
}

func handleFSMkdir(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsMkdirRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Resolved with allowMissing, since mkdir is by definition a create; the
	// check then applies to the parent, which is where an escaping symlink
	// would have to be. A no-op for unconfined callers.
	path, err := daemonpolicy.ResolveDir(ctx, req.Path)
	if err != nil {
		return nil, err
	}

	if err := refuseInMissingWorkspace(path); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(path, 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", path, err)
	}
	return json.Marshal(struct{}{})
}

// =============================================================================
// fs.delete
// =============================================================================

type fsDeleteRequest struct {
	Path string `json:"path"`
}

func handleFSDelete(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsDeleteRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	// Re-resolve through the kernel immediately before the removal — this is
	// the most destructive fs command, and os.RemoveAll follows a directory
	// symlink's target when it recurses. A target that no longer exists still
	// resolves, so the tolerated-missing behavior below is unchanged. A no-op
	// for unconfined callers.
	path, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}

	if err := os.RemoveAll(path); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("delete %s: %w", path, err)
	}
	return json.Marshal(struct{}{})
}

// =============================================================================
// fs.get_tree
// =============================================================================

type fsGetTreeRequest struct {
	Path       string `json:"path"`
	ShowHidden bool   `json:"show_hidden"`
	// Depth bounds how many levels of children to include below Path:
	//   0  = the daemon default (filetree.DefaultTreeDepth) — NOT unlimited
	//   N  = N levels of descendants (1 = immediate children only)
	//   -1 = as deep as the node budget allows
	Depth int `json:"depth"`
	// ViewerRoot is the workspace root of the GetFileTree request. When set,
	// listing a credential store (~/.ssh, ~/.aws, …), directly or through a
	// symlink, is refused as the viewer refuses to open one
	// (daemonpolicy.DenyViewerRead). A server that predates it sends none,
	// and the listing behaves as it did.
	ViewerRoot string `json:"viewer_root,omitempty"`
}

type fsFileNode struct {
	Name     string        `json:"name"`
	Path     string        `json:"path"`
	Type     string        `json:"type"`
	Children []*fsFileNode `json:"children,omitempty"`
	Size     int64         `json:"size"`
	Modified string        `json:"modified,omitempty"`
	// HasChildren is a hint for directory nodes at the depth boundary: true when
	// the directory holds at least one visible entry. Lets the UI show an expand
	// chevron without eagerly loading the subtree.
	HasChildren bool `json:"has_children"`
	// SymlinkTarget is the link's text when the entry is a symbolic link;
	// Type then describes what it resolves to.
	SymlinkTarget string `json:"symlink_target,omitempty"`
	// SymlinkStatus is set for a symbolic link: "resolved", or why it cannot
	// be followed ("broken", "loop", "denied").
	SymlinkStatus string `json:"symlink_status,omitempty"`
}

// symlinkStatusWire names a filetree.LinkStatus on the wire.
func symlinkStatusWire(s filetree.LinkStatus) string {
	switch s {
	case filetree.LinkResolved:
		return "resolved"
	case filetree.LinkBroken:
		return "broken"
	case filetree.LinkLoop:
		return "loop"
	case filetree.LinkDenied:
		return "denied"
	default:
		return ""
	}
}

type fsGetTreeResponse struct {
	Nodes []*fsFileNode `json:"nodes"`
	// Truncated is true when the node budget stopped the walk early, so Nodes
	// is a prefix of the tree rather than the whole of it.
	Truncated bool `json:"truncated"`
	// NodeCount is how many nodes the walk produced, at every level.
	NodeCount int `json:"node_count"`
}

// toFSFileNodes maps the shared walker's transport-neutral nodes onto the JSON
// shape the proxy consumes. The walk itself lives in internal/filetree, shared
// with the server's GetFileTree, so the two can no longer drift apart.
func toFSFileNodes(nodes []*filetree.Node) []*fsFileNode {
	out := make([]*fsFileNode, 0, len(nodes))
	for _, n := range nodes {
		node := &fsFileNode{
			Name:        n.Name,
			Path:        n.Path,
			Modified:    n.ModTime.Format(time.RFC3339),
			HasChildren: n.HasChildren,
		}
		if n.Link != nil {
			node.SymlinkTarget = n.Link.Target
			node.SymlinkStatus = symlinkStatusWire(n.Link.Status)
		}
		if n.IsDir {
			node.Type = "directory"
			if len(n.Children) > 0 {
				node.Children = toFSFileNodes(n.Children)
			}
		} else {
			node.Type = "file"
			node.Size = n.Size
		}
		out = append(out, node)
	}
	return out
}

// maxTreeReplyReserve caps how much of a request's remaining time the walk
// leaves for the reply: marshalling, the gateway stream, NATS, the API's
// conversion and the browser's download of a tree that can hold
// filetree.MaxTreeNodes nodes.
const maxTreeReplyReserve = 2 * time.Second

// treeWalkDeadline is when fs.get_tree stops walking: a fifth of the time the
// request has left before its deadline (at most maxTreeReplyReserve) is kept
// for the reply, so a partial tree arrives before the caller gives up rather
// than a whole one after (filetree.Options.Deadline). handleDaemonCommand
// bounds ctx by the command's budget, which the router has already cut to the
// RPC's own deadline. Zero, meaning no deadline, when ctx has none.
func treeWalkDeadline(ctx context.Context, now time.Time) time.Time {
	deadline, ok := ctx.Deadline()
	if !ok {
		return time.Time{}
	}
	reserve := min(max(deadline.Sub(now), 0)/5, maxTreeReplyReserve)
	return deadline.Add(-reserve)
}

func handleFSGetTree(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsGetTreeRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}

	basePath := req.Path
	if basePath == "" {
		// For a confined caller an absent path means the allowed directory,
		// NOT the daemon's cwd — the daemon is never chdir'd into the grant,
		// so falling back to cwd would walk outside it.
		if daemonpolicy.FromContext(ctx) == nil {
			var cwdErr error
			basePath, cwdErr = os.Getwd()
			if cwdErr != nil {
				return nil, fmt.Errorf("failed to resolve working directory: %w", cwdErr)
			}
		}
	}
	// The dispatch-time payload check is a fast reject, not the boundary: it
	// infers intent from argument names, and a directory that was in bounds
	// when it ran can be a symlink out by the time the walk opens it. Resolving
	// here, immediately before the walk, is what actually confines it — as
	// every sibling fs command does. A no-op for unconfined callers.
	resolved, err := daemonpolicy.ResolveDir(ctx, basePath)
	if err != nil {
		return nil, err
	}
	basePath = resolved

	// A directory the tree now expands through a symlink can lead anywhere on
	// the machine, so the tree applies the viewer's credential guard: a link
	// into ~/.ssh is listed but never expanded (DenyDir below), and a request
	// that names one anyway is refused here.
	viewerRoot := req.ViewerRoot
	if viewerRoot != "" {
		// The exemption root must obey the same grant as the listing. A
		// connector cannot claim an out-of-scope workspace to exempt a target.
		viewerRoot, err = daemonpolicy.ResolveDir(ctx, viewerRoot)
		if err != nil {
			return nil, err
		}
		if err := daemonpolicy.DenyViewerRead(basePath, viewerRoot); err != nil {
			return nil, err
		}
	} else {
		viewerRoot = basePath
	}

	// Resolve the workspace independently of caller confinement: ResolveDir is
	// a no-op for unconfined callers. Lazy expansion is a new tree request, so
	// its root must pass the same boundary as links discovered during a walk.
	viewerRoot, err = filepath.EvalSymlinks(viewerRoot)
	if err != nil {
		return nil, err
	}
	viewerRoot, err = filepath.Abs(viewerRoot)
	if err != nil {
		return nil, err
	}
	checkTreeDir := func(path string) error {
		if _, err := daemonpolicy.ResolveDir(ctx, path); err != nil {
			return err
		}
		if err := daemonpolicy.DenyViewerRead(path, viewerRoot); err != nil {
			return err
		}
		target, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		target, err = filepath.Abs(target)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(viewerRoot, target)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return fmt.Errorf("tree directory outside workspace: %w", os.ErrPermission)
		}
		return nil
	}
	if err := checkTreeDir(basePath); err != nil {
		return nil, err
	}

	// Serve from a live, bounded filesystem walk (VS Code style) rather than
	// the git index: this reads filesystem truth, so manually-removed files
	// (rm, not `git rm`) disappear and every node reports its real size. A
	// nested checkout is just another directory here — the walk recurses into
	// it and lists its contents (preserving the old embedded-repo behavior)
	// while skipping only the .git dir itself.
	//
	// The walk is bounded by depth, by the canonical skip set, by the
	// repository's own .gitignore, and finally by a hard node budget. Depth 0
	// takes the default rather than recursing without limit: an unbounded walk
	// of a large real-world project exhausted the system file table.
	result, err := filetree.Walk(filetree.Options{
		Root:       basePath,
		ShowHidden: req.ShowHidden,
		Depth:      req.Depth,
		Deadline:   treeWalkDeadline(ctx, time.Now()),
		// Discovery and lazy expansion enforce the same workspace boundary,
		// even for unconfined callers, as well as the credential guard.
		DenyDir: func(path string) bool {
			return checkTreeDir(path) != nil
		},
	})
	if err != nil {
		return nil, fmt.Errorf("read dir %s: %w", basePath, err)
	}

	return json.Marshal(fsGetTreeResponse{
		Nodes:     toFSFileNodes(result.Nodes),
		Truncated: result.Truncated,
		NodeCount: result.NodeCount,
	})
}

// isGitRepo checks if a path is a git repository.
func isGitRepo(path string) bool {
	info, err := os.Stat(filepath.Join(path, ".git"))
	if err != nil {
		return false
	}
	return info.IsDir() || info.Mode().IsRegular()
}

// =============================================================================
// fs.preview_info
// =============================================================================

type fsPreviewInfoRequest struct {
	Path string `json:"path"`
	// ViewerRoot: see fsReadFileRequest.
	ViewerRoot string `json:"viewer_root,omitempty"`
}

type fsPreviewInfoResponse struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Modified   string `json:"modified"`
	ViewerKind string `json:"viewer_kind"`
	MIMEType   string `json:"mime_type"`
	IsBinary   bool   `json:"is_binary"`
	IsEditable bool   `json:"is_editable"`
	viewerGuard
}

func handleFSPreviewInfo(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsPreviewInfoRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	if req.Path == "" {
		return nil, fmt.Errorf("path is required")
	}

	// The dispatch-time payload check is a fast reject, not the boundary: it
	// infers intent from argument names, and a file that was in bounds when it
	// ran can be a symlink out by the time this opens it. Resolving here,
	// immediately before the stat and the read, is what actually confines it —
	// as every sibling fs command does. req.Path is replaced so every later
	// use in this handler operates on the verified path. A no-op for
	// unconfined callers.
	resolved, err := daemonpolicy.ResolveFile(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	req.Path = resolved

	// The stat and the 8KB sample come from one open file, so a viewer read
	// classifies the file its guard checked (see handleFSReadBinaryFile).
	f, err := openForRead(req.Path, req.ViewerRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("file not found: %s", req.Path)
		}
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", req.Path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("path is a directory: %s", req.Path)
	}

	// Read first 8KB for classification

	buf := make([]byte, 8192)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return nil, fmt.Errorf("read %s: %w", req.Path, err)
	}
	sample := buf[:n]

	classification := filepreview.Classify(req.Path, sample)

	resp := fsPreviewInfoResponse{
		Name:        info.Name(),
		Path:        req.Path,
		Size:        info.Size(),
		Modified:    info.ModTime().Format(time.RFC3339),
		ViewerKind:  string(classification.ViewerKind),
		MIMEType:    classification.MIMEType,
		IsBinary:    classification.IsBinary,
		IsEditable:  classification.IsEditable,
		viewerGuard: viewerGuard{req.ViewerRoot != ""},
	}
	return json.Marshal(resp)
}

// =============================================================================
// fs.copy
// =============================================================================

type fsCopyRequest struct {
	Source      string `json:"source"`
	Destination string `json:"destination"`
}

func handleFSCopy(ctx context.Context, payload []byte) ([]byte, error) {
	var req fsCopyRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	if req.Source == "" || req.Destination == "" {
		return nil, fmt.Errorf("source and destination are required")
	}

	// Both ends are resolved through the kernel immediately before use, and
	// req is updated so every later use operates on the verified paths. The
	// destination goes through ResolveDir because a copy creates it: the check
	// then applies to its parent, which is where an escaping symlink would
	// have to be. A no-op for unconfined callers.
	resolvedSrc, err := daemonpolicy.ResolveFile(ctx, req.Source)
	if err != nil {
		return nil, err
	}
	req.Source = resolvedSrc
	resolvedDst, err := daemonpolicy.ResolveDir(ctx, req.Destination)
	if err != nil {
		return nil, err
	}
	req.Destination = resolvedDst
	if err := refuseInMissingWorkspace(req.Destination); err != nil {
		return nil, err
	}

	// Check source exists and is a file
	srcInfo, err := os.Stat(req.Source)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("source not found: %s", req.Source)
		}
		return nil, fmt.Errorf("stat source %s: %w", req.Source, err)
	}
	if srcInfo.IsDir() {
		return nil, fmt.Errorf("source is a directory: %s", req.Source)
	}

	// Fail if destination already exists
	if _, err := os.Stat(req.Destination); err == nil {
		return nil, fmt.Errorf("destination already exists: %s", req.Destination)
	}

	// Read source
	content, err := os.ReadFile(req.Source)
	if err != nil {
		return nil, fmt.Errorf("read source %s: %w", req.Source, err)
	}

	// Ensure parent directories exist
	if err := os.MkdirAll(filepath.Dir(req.Destination), 0755); err != nil {
		return nil, fmt.Errorf("mkdir %s: %w", filepath.Dir(req.Destination), err)
	}

	// Write destination
	if err := os.WriteFile(req.Destination, content, 0644); err != nil {
		return nil, fmt.Errorf("write destination %s: %w", req.Destination, err)
	}

	resp := struct {
		Message     string `json:"message"`
		Destination string `json:"destination"`
	}{
		Message:     "File copied successfully",
		Destination: req.Destination,
	}
	return json.Marshal(resp)
}

// denyViewerRead applies the file viewer's credential guard to a stat the
// viewer made (root is its workspace); any other caller sends no root and is
// not affected.
func denyViewerRead(path, root string) error {
	if root == "" {
		return nil
	}
	return daemonpolicy.DenyViewerRead(path, root)
}

// openForRead opens path for a read: through the viewer's credential guard
// when the viewer asked (root is its workspace), and plainly otherwise. The
// caller reads the returned file and never reopens path: the guard vets the
// open file itself (daemonpolicy.CheckViewerFile), so a symlink swapped
// between the check and the read cannot hand it a different file.
func openForRead(path, root string) (*os.File, error) {
	if root != "" {
		if err := daemonpolicy.DenyViewerRead(path, root); err != nil {
			return nil, err
		}
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, err
		}
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if root == "" {
		return f, nil
	}
	viewerOpened(path)
	if err := daemonpolicy.CheckViewerFile(f, path, root); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

// viewerOpened runs between a viewer read's open and its check. Tests swap a
// symlink in it to drive that race deterministically.
var viewerOpened = func(string) {}

// viewerGuard marks a reply to a viewer command as having passed the
// credential guard. The server shows no file from a reply without it
// (internal/handlers/file_system, requireViewerGuard).
type viewerGuard struct {
	ViewerGuarded bool `json:"viewer_guarded,omitempty"`
}
