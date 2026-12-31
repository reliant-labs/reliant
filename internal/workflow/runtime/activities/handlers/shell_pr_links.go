// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"time"

	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// ShellPRLinker links a chat to the pull requests its machine reports one of
// its shell commands opened. chatprlinks.Service satisfies it.
type ShellPRLinker interface {
	LinkShellPRs(ctx context.Context, chatID, runID string, urls []string) (int, error)
}

// shellPRLinkTimeout bounds the links' write: a slow database must not hold
// up the command's result.
const shellPRLinkTimeout = 5 * time.Second

// linkShellPRs links chatID to the pull requests a finished shell command
// reported (tools.ShellResponseMetadata.PRURLs; none from an older daemon). A
// backgrounded command reports them when it ends, to the reconciler
// (reconcileBackgroundedProcesses).
//
// Only the shell tool's metadata is Reliant's own: an MCP server's could name
// any pull request. A failed write is logged and dropped, because the pull
// request exists either way.
func linkShellPRs(ctx context.Context, links ShellPRLinker, chatID, toolName string, result *toolexec.ToolResult) {
	if links == nil || chatID == "" || toolName != names.ToolShell || result == nil || result.Metadata == "" {
		return
	}
	var meta struct {
		PRURLs []string `json:"pr_urls"`
	}
	if json.Unmarshal([]byte(result.Metadata), &meta) != nil || len(meta.PRURLs) == 0 {
		return
	}
	// Detached: a cancelled step's command may still have opened one.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shellPRLinkTimeout)
	defer cancel()
	if _, err := links.LinkShellPRs(wctx, chatID, usageRunOf(ctx).WorkflowID, meta.PRURLs); err != nil {
		logging.WarnContext(ctx, "could not link a shell command's pull requests to its chat", "chatID", chatID, "error", err)
	}
}
