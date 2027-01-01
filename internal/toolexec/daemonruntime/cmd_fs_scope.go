// Copyright (c) 2026 Reliant Labs

package daemonruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/copypath"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// Commands sent for an agent with a file scope (daemonpolicy.FileScope).
//
// A command without one runs its handler exactly as before. One with a scope
// runs here: an fs.* command through daemon.ScopedFiles, and refused when
// there is no scoped form of it, so a new fs.* command cannot quietly run
// without the limit. The reply says the scope was applied
// (daemonpolicy.FileScopeAppliedKey), which a daemon older than this never
// says.

// withFileScope runs handler for a command, under the file scope its payload
// carries, if it carries one.
func withFileScope(ctx context.Context, commandType string, payload []byte, handler CommandHandler) ([]byte, error) {
	scope, err := daemonpolicy.PayloadFileScope(payload)
	if err != nil {
		return nil, err
	}
	if scope == nil {
		return handler(ctx, payload)
	}
	var reply []byte
	switch {
	case strings.HasPrefix(commandType, "fs."):
		var result any
		if result, err = scopedFS(ctx, scope, commandType, payload); err == nil {
			reply, err = json.Marshal(result)
		}
	case commandType == "worktree.copy_paths":
		reply, err = handler(daemonpolicy.WithFileScope(ctx, scope), payload)
	default:
		return nil, daemon.ErrNotScoped(commandType)
	}
	if err != nil {
		return nil, err
	}
	return daemonpolicy.WithJSONKey(reply, daemonpolicy.FileScopeAppliedKey, true)
}

func scopedFS(ctx context.Context, scope *daemonpolicy.FileScope, commandType string, payload []byte) (any, error) {
	// Every scoped command's fields; each reads its own.
	var req struct {
		Path        string          `json:"path"`
		MaxBytes    int64           `json:"max_bytes"`
		Pages       string          `json:"pages"`
		Content     string          `json:"content"`
		Data        string          `json:"data"`
		Pattern     string          `json:"pattern"`
		Replacement string          `json:"replacement"`
		Opts        json.RawMessage `json:"opts"`
	}
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, fmt.Errorf("invalid payload: %w", err)
	}
	files := daemon.NewScopedFiles(ctx, scope)

	if commandType == "fs.find_replace" {
		var opts daemon.FindReplaceOpts
		if len(req.Opts) > 0 {
			if err := json.Unmarshal(req.Opts, &opts); err != nil {
				return nil, fmt.Errorf("invalid payload: %w", err)
			}
		}
		if !filepath.IsAbs(opts.BaseDir) {
			return nil, errors.New("base_dir must be an absolute path")
		}
		// Whatever confined the caller before the scope still does.
		dir, err := daemonpolicy.ResolveDir(ctx, opts.BaseDir)
		if err != nil {
			return nil, err
		}
		opts.BaseDir = dir
		return files.FindReplace(ctx, req.Pattern, req.Replacement, &opts)
	}

	if !filepath.IsAbs(req.Path) {
		return nil, errors.New("path must be absolute")
	}
	path, err := daemonpolicy.ResolveDir(ctx, req.Path)
	if err != nil {
		return nil, err
	}
	switch commandType {
	case "fs.write_file", "fs.write_binary_file", daemon.CreateBinaryFileCommand, "fs.mkdir":
		if err := refuseInMissingWorkspace(path); err != nil {
			return nil, err
		}
	}
	switch commandType {
	case "fs.read_file":
		var opts *daemon.ReadFileOpts
		if len(req.Opts) > 0 {
			if err := json.Unmarshal(req.Opts, &opts); err != nil {
				return nil, fmt.Errorf("invalid payload: %w", err)
			}
		}
		return files.ReadFile(ctx, path, opts)
	case "fs.read_binary_file":
		data, err := files.ReadBinaryFile(ctx, path, req.MaxBytes)
		return fsReadBinaryFileResponse{Data: base64.StdEncoding.EncodeToString(data)}, err
	case "fs.pdf_page_count":
		n, err := files.PDFPageCount(ctx, path)
		return fsPDFPageCountResponse{PageCount: n}, err
	case "fs.read_pdf_pages":
		data, err := files.ReadPDFPages(ctx, path, req.Pages)
		return fsReadPDFPagesResponse{Data: base64.StdEncoding.EncodeToString(data)}, err
	case "fs.stat":
		return files.StatFile(ctx, path)
	case "fs.list_dir":
		entries, err := files.ListDirectory(ctx, path)
		return fsListDirResponse{Path: path, Entries: entries}, err
	case "fs.write_file":
		return files.WriteFile(ctx, path, req.Content)
	case "fs.write_binary_file", daemon.CreateBinaryFileCommand:
		content, err := base64.StdEncoding.DecodeString(req.Data)
		if err != nil {
			return nil, fmt.Errorf("decode base64 content for %s: %w", path, err)
		}
		if commandType == daemon.CreateBinaryFileCommand {
			return files.CreateBinaryFile(ctx, path, content)
		}
		return files.WriteBinaryFile(ctx, path, content)
	case "fs.mkdir":
		return struct{}{}, files.CreateDirectory(ctx, path)
	}
	return nil, daemon.ErrNotScoped(commandType)
}

func copyPathsWithScope(ctx context.Context, src, dst string, paths []string) copypath.Result {
	if scope := daemonpolicy.FileScopeFromContext(ctx); scope != nil {
		return copypath.CopyWithRead(src, dst, paths, credsandbox.FileRulesFor(ctx, scope).OpenRead)
	}
	return copypath.Copy(src, dst, paths)
}

// scopedCopyPaths is the copy_paths entries the scope on ctx lets a workspace
// bring from root, and why each of the others may not be. A copy is a read of
// everything in the entry: its new place is not one the sandbox hides.
func scopedCopyPaths(ctx context.Context, root string, paths []string) (allowed []string, refused map[string]string) {
	scope := daemonpolicy.FileScopeFromContext(ctx)
	if scope == nil {
		return paths, nil
	}
	rules := credsandbox.FileRulesFor(ctx, scope)
	for _, p := range paths {
		if err := rules.CheckReadTree(filepath.Join(root, filepath.FromSlash(p))); err != nil {
			if refused == nil {
				refused = map[string]string{}
			}
			refused[p] = err.Error()
			continue
		}
		allowed = append(allowed, p)
	}
	return allowed, refused
}
