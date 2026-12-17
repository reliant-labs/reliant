// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// integrationFiles is httpaction.Files over the chat's daemon: for an
// integration param that takes a file path where the vendor takes a file's
// bytes (McpAttachmentParam.path_param: Gmail MCP's attachments[].path), and
// for one that saves a fetched file to a path (gmail__attachment_get's
// save_to). The servers never see the user's disk, so files are read and
// created through the daemon, as view, present_image and the daemon-saved MCP
// outputs do, under the daemon's per-chat path policy. Nil without a daemon:
// such a param is then refused.
func integrationFiles(tc *rctx.ToolContext) httpaction.Files {
	if tc == nil || tc.Daemon == nil {
		return nil
	}
	return &daemonFiles{tc: tc}
}

type daemonFiles struct{ tc *rctx.ToolContext }

// Read resolves path as save_attachment and the daemon-saved MCP outputs do
// (absolute as given, relative against the chat's workspace), stats it so a
// missing, directory or oversized path is refused without moving any bytes,
// then reads it raw: ReadBinaryFile, never ReadFile, whose text path would
// corrupt a PDF or an image at its first byte that is not UTF-8.
func (f *daemonFiles) Read(ctx context.Context, path string, maxBytes int64) (*httpaction.AttachmentFile, error) {
	resolved, err := resolveSavePath(f.tc, strings.TrimSpace(path))
	if err != nil {
		return nil, err
	}
	stat, err := f.tc.Daemon.StatFile(ctx, resolved)
	if err != nil {
		return nil, fmt.Errorf("could not check %s: %w", resolved, err)
	}
	if !stat.Exists || stat.IsDir {
		return nil, fmt.Errorf("%w: %s", httpaction.ErrFileNotFound, resolved)
	}
	if maxBytes > 0 && stat.Size > maxBytes {
		return nil, fmt.Errorf("%w: %s is %d bytes, over the %d byte limit", httpaction.ErrAttachmentTooLarge, resolved, stat.Size, maxBytes)
	}
	data, err := f.tc.Daemon.ReadBinaryFile(ctx, resolved, maxBytes)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(resolved)
	return &httpaction.AttachmentFile{Filename: name, MimeType: attachment.GetMimeType(filepath.Ext(name)), Content: data}, nil
}

// Create writes content to a new file at path, never replacing one, as the
// daemon-saved MCP outputs do (writeSavedOutputLocked): the stat is the fast
// path that names an existing file and suggests a free name, and the daemon's
// CreateBinaryFile, one atomic exclusive create, is what guarantees nothing
// is overwritten. It runs under the path lock the file tools share, and
// records the file as one this chat wrote.
func (f *daemonFiles) Create(ctx context.Context, path string, content []byte) (string, error) {
	resolved, err := resolveSavePath(f.tc, strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	exists := func() error {
		if free := freeSiblingPath(f.tc, resolved); free != "" {
			return fmt.Errorf("%w: %s; nothing was replaced. Save to a new path instead, such as %s", httpaction.ErrFileExists, resolved, free)
		}
		return fmt.Errorf("%w: %s; nothing was replaced. Save to a new path instead", httpaction.ErrFileExists, resolved)
	}
	var createErr error
	resp, err := withPathLock(f.tc, resolved, func() (ToolResponse, error) {
		stat, err := f.tc.Daemon.StatFile(ctx, resolved)
		if err != nil {
			createErr = fmt.Errorf("could not check %s: %w", resolved, err)
			return ToolResponse{}, nil
		}
		if stat.Exists {
			createErr = exists()
			return ToolResponse{}, nil
		}
		_, err = f.tc.Daemon.CreateBinaryFile(ctx, resolved, content)
		switch {
		case errors.Is(err, daemon.ErrFileExists):
			createErr = exists()
		case errors.Is(err, daemon.ErrCreateUnsupported):
			// Never a racy overwrite instead.
			createErr = fmt.Errorf("this machine's Reliant is too old to create %s without risking replacing a file there; "+
				"update Reliant on this machine, or write the attachment with save_attachment", resolved)
		case err != nil:
			createErr = err
		default:
			thread := f.tc.Thread
			if thread == "" {
				thread = "0"
			}
			recordFileAwareness(f.tc.ChatID, thread, resolved)
		}
		return ToolResponse{}, nil
	})
	if err != nil {
		return "", err
	}
	if resp.IsError {
		return "", errors.New(resp.Content)
	}
	if createErr != nil {
		return "", createErr
	}
	return resolved, nil
}
