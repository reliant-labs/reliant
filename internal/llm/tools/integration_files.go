// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// integrationFiles is httpaction.Files over the chat's daemon, for an
// integration param that takes a file path where the vendor takes a file's
// bytes (McpAttachmentParam.path_param: Gmail MCP's attachments[].path).
// The servers never see the user's disk, so the file is read through the
// daemon, as view and present_image read one, under the daemon's per-chat
// path policy. Nil without a daemon: such a param is then refused.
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
